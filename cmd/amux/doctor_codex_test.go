package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"amux/internal/access"
	"amux/internal/amuxcfg"
	"amux/internal/core"
)

func fakeControlDaemon(t *testing.T, selection *amuxcfg.Control) {
	t.Helper()
	dir, err := os.MkdirTemp("", "age233-doctor-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("AMUX_SOCK", filepath.Join(dir, "d.sock"))
	authority, err := access.OpenDefault()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := authority.EnsureHost(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = authority.Close() })
	tlsConfig, err := authority.ServerTLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", core.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		raw, err := ln.Accept()
		if err != nil {
			return
		}
		conn := tls.Server(raw, tlsConfig)
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		if err := conn.Handshake(); err != nil {
			return
		}
		challenge, err := authority.NewChallenge()
		if err != nil || json.NewEncoder(conn).Encode(challenge) != nil {
			return
		}
		var proof access.SocketProof
		if json.NewDecoder(conn).Decode(&proof) != nil {
			return
		}
		if _, err := authority.VerifyProof(context.Background(), challenge, proof, access.SubjectHost); err != nil {
			return
		}
		if json.NewEncoder(conn).Encode(access.SocketWelcome{Type: access.FrameWelcome, OK: true}) != nil {
			return
		}
		var action core.Action
		if err := json.NewDecoder(conn).Decode(&action); err != nil {
			return
		}
		reply := core.Data{Type: core.FrameData, Query: action.Query, Error: "unknown query"}
		if action.Query == core.QueryCodexControl && selection != nil {
			reply.OK, reply.Error = true, ""
			reply.Rows, _ = json.Marshal(selection)
		}
		_ = json.NewEncoder(conn).Encode(reply)
	}()
	t.Cleanup(func() { _ = ln.Close(); <-done })
}

func TestDoctorControlReportsDaemonNotShell(t *testing.T) {
	sandboxCLI(t)
	if err := amuxcfg.SetCodexControl(amuxcfg.AppServer); err != nil {
		t.Fatal(err)
	}
	t.Setenv(amuxcfg.ControlEnv, amuxcfg.AppServer)
	fakeControlDaemon(t, &amuxcfg.Control{
		ConfigPath: core.ConfigPath(), Persisted: amuxcfg.AppServer,
		Override: "pty", OverrideSet: true, Effective: "pty", Source: "environment",
	})
	out, err := captureOutput(t, func() error { reportCodexControl(); return nil })
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"saved codex.control: app-server", "next start from this shell: app-server",
		` shell AMUX_CODEX_CONTROL: "app-server" (not daemon state)`,
		"running daemon: pty (source=environment", `AMUX_CODEX_CONTROL="pty"`,
		"daemon restart is needed",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
}

func TestDoctorControlUnknownOlderDaemon(t *testing.T) {
	sandboxCLI(t)
	t.Setenv(amuxcfg.ControlEnv, amuxcfg.AppServer)
	fakeControlDaemon(t, nil)
	out, err := captureOutput(t, func() error { reportCodexControl(); return nil })
	if err != nil || !strings.Contains(out, "running daemon: selection unknown") || strings.Contains(out, "running daemon: app-server") {
		t.Fatalf("doctor guessed an older daemon's mode: %s, %v", out, err)
	}
}

func TestDoctorControlInvalidSavedAndOffline(t *testing.T) {
	sandboxCLI(t)
	t.Setenv(amuxcfg.ControlEnv, "pty")
	if err := os.MkdirAll(core.ConfigDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(core.ConfigPath(), []byte(`{"codex":{"control":false}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := captureOutput(t, func() error { reportCodexControl(); return nil })
	if err != nil || !strings.Contains(out, "startup rejected") || !strings.Contains(out, "running daemon: unknown/unreachable") {
		t.Fatalf("doctor: %s, %v", out, err)
	}
}

// Doctor flags a Codex agent home still holding a verbatim copy of the user's
// config, and not a generated one; it never follows a linked config.toml.
func TestDoctorCodexHomeHazards(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, ".amux", "codex")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(home, "config.toml")
	write := func(s string) {
		t.Helper()
		_ = os.Remove(config)
		if err := os.WriteFile(config, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("notify = [\"/Applications/Codex Computer Use.app/x\", \"turn-ended\"]\n[mcp_servers.node_repl]\ncommand = \"x\"\n")
	if h, err := codexHomeHazards(dir, home); err != nil || strings.Join(h, ",") != "computer-use,mcp_servers,notify" {
		t.Fatalf("hazards = %v, %v", h, err)
	}
	write("model = \"gpt-5.5\"\n\n[projects.\"/a\"]\ntrust_level = \"trusted\"\n")
	if h, err := codexHomeHazards(dir, home); err != nil || len(h) != 0 {
		t.Fatalf("generated config flagged: %v, %v", h, err)
	}
	outside := filepath.Join(t.TempDir(), "host.toml")
	if err := os.WriteFile(outside, []byte("notify = [\"x\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(config)
	if err := os.Symlink(outside, config); err != nil {
		t.Fatal(err)
	}
	if _, err := codexHomeHazards(dir, home); err == nil {
		t.Fatal("a linked config.toml must not be followed")
	}
}
