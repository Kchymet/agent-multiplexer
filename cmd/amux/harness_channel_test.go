package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"amux/internal/harnessbin"
)

type channelTestSource struct {
	calls  []string
	latest string
}

func (*channelTestSource) DefaultChannel() string { return "stable" }
func (s *channelTestSource) Latest(_ context.Context, ch string) (string, error) {
	s.calls = append(s.calls, ch)
	if ch == "stable" {
		return "2.1.352", nil
	}
	if ch == "latest" && s.latest != "" {
		return s.latest, nil
	}
	return "", errors.New("release unavailable")
}
func (*channelTestSource) Fetch(_ context.Context, v, dir string) error {
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "bin", "claude"), []byte("#!/bin/sh\necho "+v+"\n"), 0755)
}

func TestHarnessChannels(t *testing.T) {
	sandboxCLI(t)
	src := &channelTestSource{latest: "2.1.358"}
	m := harnessbin.New()
	m.Sources = map[string]harnessbin.Source{"claude": src}
	m.InUse = func() ([]string, error) { return nil, nil }
	old := harnessManager
	harnessManager = func() *harnessbin.Manager { return m }
	t.Cleanup(func() { harnessManager = old })
	run := func(command, want string) string {
		t.Helper()
		out, err := captureOutput(t, func() error { return cmdHarnessCLI(strings.Fields(command)) })
		if err != nil || !strings.Contains(out, want) {
			t.Fatalf("%s: want %q, got %q (%v)", command, want, out, err)
		}
		return out
	}
	run("install claude", "stable (default) (latest: 2.1.358)")
	run("update", "2.1.352 is already the newest on stable (default) (latest: 2.1.358)")
	run("check claude", "up to date on stable (default) (latest: 2.1.358)")
	before := len(src.calls)
	run("ls", "channel   stable (default) (latest: 2.1.358 cached)")
	run("ls --json", `"channel_source": "default"`)
	for name, fn := range map[string]func() error{"version": cmdVersion, "doctor": cmdDoctor} {
		out, _ := captureOutput(t, fn)
		if !strings.Contains(out, "stable (default) (latest: 2.1.358 cached)") {
			t.Errorf("%s: %s", name, out)
		}
	}
	if len(src.calls) != before {
		t.Fatalf("offline lookups: %v", src.calls[before:])
	}
	// A scheduled check may advertise latest, but must stay on stable.
	m.Check(t.Context(), harnessbin.Settings{})
	if st := m.LoadState("claude"); st.Latest != "2.1.358" || st.Available != "" || m.Current("claude") != "2.1.352" {
		t.Fatalf("scheduled stable check: %+v", st)
	}
	run("update claude --channel latest", "2.1.352 → 2.1.358 on latest (config)")
	run("check claude", "up to date on latest (config)")
	run("install --channel=stable claude --no-activate", "stable (config)")
	if m.Current("claude") != "2.1.358" {
		t.Fatal("activated despite --no-activate")
	}
	run("install claude latest", "latest (one-time)")
	run("ls", "channel   stable (config)")
	for _, args := range []string{"update claude --channel beta", "update --channel= claude", "install claude --channel", "install codex --channel latest", "update claude codex --channel latest", "install claude 1.0.0 --channel latest", "install --channel latest claude stable"} {
		if err := cmdHarnessCLI(strings.Fields(args)); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
	if v, err := harnessbin.Get(harnessbin.KeyClaudeChannel); err != nil || v != "stable" {
		t.Fatalf("saved %q, %v", v, err)
	}
	run("pin claude", "pinned")
	run("update --channel latest claude", "skipped on latest (config)")
	run("unpin claude", "unpinned")
	run("update claude --channel=stable", "2.1.358 → 2.1.352 on stable (config)")
	for _, v := range []string{"", "2.1.352", "2.1.99"} {
		src.latest = v
		if out := run("check claude", "stable (config)"); strings.Contains(out, "latest:") {
			t.Errorf("misleading comparison: %s", out)
		}
	}
}

func TestHarnessChannelConfig(t *testing.T) {
	sandboxCLI(t)
	out, err := captureOutput(t, func() error { return cmdConfig([]string{"ls"}) })
	if err != nil || !strings.Contains(out, "harnesses.claude.channel stable  (default)") || strings.Contains(out, "harnesses.codex.channel") {
		t.Fatalf("%s: %v", out, err)
	}
	for _, args := range []string{"set harnesses.claude.channel 1.2.3", "set harnesses.codex.channel latest"} {
		if err := cmdConfig(strings.Fields(args)); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}
