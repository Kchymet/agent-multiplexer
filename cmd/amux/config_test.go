package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"amux/internal/core"
)

func TestConfigHistoryBindings(t *testing.T) {
	sandboxCLI(t)
	for _, tc := range []struct{ action, chord string }{
		{"scroll-up", "alt+pgup"},
		{"scroll-down", "alt+pgdown"},
		{"scroll-live", "alt+end"},
		{"scroll-half-up", "ctrl+u"},
		{"scroll-half-down", "ctrl+d"},
	} {
		key := "keys." + tc.action
		out, err := captureOutput(t, func() error { return cmdConfig([]string{"get", key}) })
		if err != nil || !strings.Contains(out, tc.chord) {
			t.Fatalf("get %s: %q, %v", key, out, err)
		}
		if _, err := captureOutput(t, func() error { return cmdConfig([]string{"set", key, "ctrl+g"}) }); err != nil {
			t.Fatal(err)
		}
		out, err = captureOutput(t, func() error { return cmdConfig([]string{"get", key}) })
		if err != nil || !strings.Contains(out, "ctrl+g") {
			t.Fatalf("rebound %s: %q, %v", key, out, err)
		}
		if _, err := captureOutput(t, func() error { return cmdConfig([]string{"unset", key}) }); err != nil {
			t.Fatal(err)
		}
		out, err = captureOutput(t, func() error { return cmdConfig([]string{"get", key}) })
		if err != nil || !strings.Contains(out, tc.chord) {
			t.Fatalf("restored %s: %q, %v", key, out, err)
		}
	}
}

func TestConfigControlRoundTripPreservesOtherSettings(t *testing.T) {
	sandboxCLI(t)
	t.Setenv("AMUX_CODEX_CONTROL", "pty") // get/ls describe disk, not this override.
	if err := os.MkdirAll(core.ConfigDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	initial := `{"keys":{"focus-rail":"ctrl+g","unknown-future-key":"alt+f"},"codex":{"future":{"number":9007199254740993}},"extra":{"keep":true}}`
	if err := os.WriteFile(core.ConfigPath(), []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(want string, args ...string) {
		t.Helper()
		out, err := captureOutput(t, func() error { return cmdConfig(args) })
		if err != nil || !strings.Contains(out, want) {
			t.Fatalf("config %v = %q, %v; want %q", args, out, err, want)
		}
	}
	run("daemon restart", "set", "codex.control", "app-server")
	run("app-server\n", "get", "codex.control")
	// Keymap reports unknown actions on load, but writes preserve them.
	run("keys.focus-agent", "set", "keys.focus-agent", "ctrl+l")
	run("app-server\n", "get", "codex.control")
	run("default", "unset", "keys.focus-agent")
	run("default", "unset", "codex.control")
	run("pty\n", "get", "codex.control")
	var want, got map[string]any
	if err := json.Unmarshal([]byte(initial), &want); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(core.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	// Compare raw JSON as well, so large numbers cannot be silently rounded.
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(top["codex"]), "9007199254740993") {
		t.Fatalf("unknown number changed: %s", b)
	}
	w, _ := json.Marshal(want)
	g, _ := json.Marshal(got)
	if string(w) != string(g) {
		t.Fatalf("roundtrip lost config: %s -> %s", initial, b)
	}
}

func TestConfigControlDefaultsListAndValidation(t *testing.T) {
	sandboxCLI(t)
	t.Setenv("AMUX_CODEX_CONTROL", "app-server")
	for _, args := range [][]string{{"get", "codex.control"}, {"ls"}} {
		out, err := captureOutput(t, func() error { return cmdConfig(args) })
		if err != nil || !strings.Contains(out, "pty") {
			t.Fatalf("%v: %s, %v", args, out, err)
		}
	}
	for _, value := range []string{"", "false", "APP-SERVER", "app-servre"} {
		if err := cmdConfig([]string{"set", "codex.control", value}); err == nil {
			t.Fatalf("accepted %q", value)
		}
	}
	if err := cmdConfig([]string{"set", "codex.control", "pty"}); err != nil {
		t.Fatal(err)
	}
	out, err := captureOutput(t, func() error { return cmdConfig([]string{"ls"}) })
	if err != nil || !strings.Contains(out, "codex.control pty  (saved;") {
		t.Fatalf("ls: %s, %v", out, err)
	}
}

func TestConfigAuthSettings(t *testing.T) {
	sandboxCLI(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	run := func(want string, args ...string) {
		t.Helper()
		out, err := captureOutput(t, func() error { return cmdConfig(args) })
		if err != nil || !strings.Contains(out, want) {
			t.Fatalf("config %v = %q, %v; want %q", args, out, err, want)
		}
	}
	run("central\n", "get", "claude.auth")
	run("central\n", "get", "codex.auth")
	run("claude.auth = central  (saved;", "set", "claude.auth", "central")
	run("codex.auth = central  (default;", "unset", "codex.auth")
	// The legacy sources are retired: setting one is refused with guidance.
	for _, args := range [][]string{{"set", "claude.auth", "host"}, {"set", "claude.auth", "shared"}, {"set", "codex.auth", "environment"}, {"set", "codex.auth", "shared"}, {"set", "claude.auth", ""}, {"set", "claude.auth", "oauth"}} {
		if err := cmdConfig(args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}

func TestConfigHalfPageUpgrade(t *testing.T) {
	sandboxCLI(t)
	if err := os.MkdirAll(core.ConfigDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(core.ConfigPath(), []byte(`{"keys":{"scroll-up":"ctrl+u","scroll-down":"ctrl+d"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"scroll-half-up", "scroll-half-down"} {
		out, err := captureOutput(t, func() error { return cmdConfig([]string{"get", "keys." + action}) })
		if err != nil || strings.TrimSpace(out) != "unbound" {
			t.Fatalf("upgrade %s: %q, %v", action, out, err)
		}
	}
	out, err := captureOutput(t, func() error { return cmdConfig([]string{"ls"}) })
	if err != nil || !strings.Contains(out, "default displaced by configured binding") {
		t.Fatalf("list: %q, %v", out, err)
	}
	if err := cmdConfig([]string{"set", "keys.scroll-half-up", "ctrl+u"}); err == nil {
		t.Fatal("CLI accepted explicit collision")
	}
}

func TestActionableDecisionsConfig(t *testing.T) {
	sandboxCLI(t)
	key := "questions.actionable_decisions"
	run := func(args ...string) string {
		t.Helper()
		out, err := captureOutput(t, func() error { return cmdConfig(args) })
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	for i, want := range []string{"off", "on", "off", "on", "off"} {
		switch i {
		case 1, 3:
			run("set", key, "on")
		case 2:
			run("set", key, "off")
		case 4:
			run("unset", key)
		}
		if got := run("get", key); got != want {
			t.Fatalf("got %q want %q", got, want)
		}
		if strings.Contains(buildCLITree().child("agent").Detail, "--question") != (want == "on") {
			t.Fatal("unexpected guidance", want)
		}
		if want == "off" {
			for _, id := range []string{"d-bodrlnkrvk", "it-12345678"} {
				if err := cmdQueue([]string{"answer", id}); err == nil || !strings.Contains(err.Error(), "an answer needs text") {
					t.Fatalf("unexpected bare answer behavior for %s: %v", id, err)
				}
			}
		}
	}
}
