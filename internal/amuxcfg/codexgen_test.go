package amuxcfg

import (
	"os"
	"testing"

	"amux/internal/core"
)

// TestCodexGeneratedConfigDefaultOff pins the standing rule: the generated
// agent config ships off. Unset and malformed values resolve off; only an
// explicit on enables it, and unsetting keeps sibling codex keys.
func TestCodexGeneratedConfigDefaultOff(t *testing.T) {
	isolate(t)
	if ResolveCodexGeneratedConfig() {
		t.Fatal("unset must resolve off")
	}
	for _, raw := range []string{`{"codex":{"generated_config":"on"}}`, `{"codex":{"generated_config":1}}`, `{"codex":"x"}`, `{`} {
		if err := os.MkdirAll(core.ConfigDir(), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(core.ConfigPath(), []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if ResolveCodexGeneratedConfig() {
			t.Fatalf("%s must resolve off", raw)
		}
	}
	if err := os.WriteFile(core.ConfigPath(), []byte(`{"codex":{"control":"pty"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	on, off := true, false
	if err := SetCodexGeneratedConfig(&off); err != nil || ResolveCodexGeneratedConfig() {
		t.Fatalf("explicit off: %v", err)
	}
	if err := SetCodexGeneratedConfig(&on); err != nil || !ResolveCodexGeneratedConfig() {
		t.Fatalf("explicit on: %v", err)
	}
	if err := SetCodexGeneratedConfig(nil); err != nil || ResolveCodexGeneratedConfig() {
		t.Fatalf("unset: %v", err)
	}
	if v, err := CodexControl(); err != nil || v != PTY {
		t.Fatalf("sibling codex.control lost: %q, %v", v, err)
	}
}
