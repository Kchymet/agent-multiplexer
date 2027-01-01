package codexcfg

import (
	"os"
	"path/filepath"
	"testing"

	"amux/internal/amuxcfg"
	"amux/internal/cfghome"
)

// setGeneratedConfig saves codex.generated_config in the test's isolated amux
// config (HOME / XDG_CONFIG_HOME must already point at a temp dir).
func setGeneratedConfig(t *testing.T, on bool) {
	t.Helper()
	if err := amuxcfg.SetCodexGeneratedConfig(&on); err != nil {
		t.Fatal(err)
	}
}

// TestGeneratedConfigDefaultOffKeepsLegacyCopy pins the standing rule that the
// generated agent config ships off: with codex.generated_config unset, seed and
// reset copy the user's config.toml verbatim and an agent's edit still
// promotes, exactly as before. A copy generated while the switch was on is
// then never promoted back over the user's config, and reset re-copies it.
func TestGeneratedConfigDefaultOffKeepsLegacyCopy(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	user := filepath.Join(root, "home", ".codex")
	t.Setenv("CODEX_HOME", user)
	if err := os.MkdirAll(user, 0o700); err != nil {
		t.Fatal(err)
	}
	userConfig := filepath.Join(user, ConfigFile)
	if err := os.WriteFile(userConfig, []byte(hostileConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	agentDir := filepath.Join(root, "agent")
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	copyPath := filepath.Join(AgentHome(agentDir), ConfigFile)
	read := func(p string) string {
		t.Helper()
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	if GeneratedConfigEnabled() {
		t.Fatal("codex.generated_config must default off")
	}
	sp := Template("a1", agentDir)
	if e := sp.Entries[0]; e.Rel != ConfigFile || e.Generated || e.Seed != nil || e.RefusePromote == nil {
		t.Fatalf("legacy config.toml entry = %+v", e)
	}
	if _, err := cfghome.Seed(sp); err != nil {
		t.Fatal(err)
	}
	if got := read(copyPath); got != hostileConfig {
		t.Fatalf("legacy seed must copy verbatim, got\n%s", got)
	}
	// Legacy promote still works for an ordinary (non-generated) edit.
	edited := hostileConfig + "\nmodel_verbosity = \"low\"\n"
	if err := os.WriteFile(copyPath, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cfghome.Promote(sp, ConfigFile); err != nil {
		t.Fatalf("legacy promote: %v", err)
	}
	if got := read(userConfig); got != edited {
		t.Fatalf("legacy promote did not reach the user config:\n%s", got)
	}

	// Explicitly on: reset generates the allowlisted file.
	setGeneratedConfig(t, true)
	if err := cfghome.Reset(Template("a1", agentDir), ConfigFile); err != nil {
		t.Fatal(err)
	}
	generated := read(copyPath)
	if !IsGeneratedAgentConfig([]byte(generated)) || len(AgentConfigHazards([]byte(generated))) != 0 {
		t.Fatalf("on: reset must generate the allowlist, got\n%s", generated)
	}

	// Back off: the previously generated copy must never overwrite the user's
	// config, edited or not.
	setGeneratedConfig(t, false)
	sp = Template("a1", agentDir)
	if err := cfghome.Promote(sp, ConfigFile); err == nil {
		t.Fatal("off: promote of a previously generated copy must be refused")
	}
	if err := os.WriteFile(copyPath, []byte(generated+"model_verbosity = \"high\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cfghome.Promote(sp, ConfigFile); err == nil {
		t.Fatal("off: promote of an edited previously generated copy must be refused")
	}
	if got := read(userConfig); got != edited {
		t.Fatalf("user config changed by a refused promote:\n%s", got)
	}
	// Reset returns the agent to the legacy verbatim copy.
	if err := cfghome.Reset(sp, ConfigFile); err != nil {
		t.Fatal(err)
	}
	if got := read(copyPath); got != edited {
		t.Fatalf("off: reset must re-copy verbatim, got\n%s", got)
	}
}
