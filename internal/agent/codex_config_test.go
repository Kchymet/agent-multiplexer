package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"amux/internal/amuxcfg"
	"amux/internal/codexcfg"
	"amux/internal/hostprep"
	"amux/internal/store"
)

// With codex.generated_config on, every launch regenerates a Codex agent's
// config.toml, so an agent seeded with a verbatim copy of the user's config is
// repaired on its next start. Off (the default) keeps the legacy behavior: the
// copy is left as it is and only the launch dir's trust entry is added.
func TestCodexPrepareLaunchRegeneratesConfig(t *testing.T) {
	for _, on := range []bool{false, true} {
		t.Run(map[bool]string{false: "legacy", true: "generated"}[on], func(t *testing.T) { testCodexPrepareLaunch(t, on) })
	}
}

func testCodexPrepareLaunch(t *testing.T, on bool) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	if on {
		if err := amuxcfg.SetCodexGeneratedConfig(&on); err != nil {
			t.Fatal(err)
		}
	}
	user := filepath.Join(root, "home", ".codex")
	t.Setenv("CODEX_HOME", user)
	dir := filepath.Join(root, "agent")
	agentHome := codexcfg.AgentHome(dir)
	for _, d := range []string{user, agentHome} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	userConfig := "model = \"gpt-5.5\"\nnotify = [\"/Applications/Codex Computer Use.app/x\", \"turn-ended\"]\n[plugins.\"computer-use\"]\nenabled = true\n"
	if err := os.WriteFile(filepath.Join(user, codexcfg.ConfigFile), []byte(userConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentHome, codexcfg.ConfigFile), []byte(userConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := hostprep.OpenSession(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := (codexHarness{}).PrepareLaunch(r, store.Session{ID: "a1", Dir: dir}, dir); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(agentHome, codexcfg.ConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	if !on {
		if !strings.HasPrefix(string(b), userConfig) || !strings.Contains(string(b), "trust_level = \"trusted\"") || codexcfg.IsGeneratedAgentConfig(b) {
			t.Fatalf("legacy launch must keep the copy and add trust only:\n%s", b)
		}
	} else if h := codexcfg.AgentConfigHazards(b); len(h) != 0 || !strings.Contains(string(b), "model = \"gpt-5.5\"\n") || !strings.Contains(string(b), "trust_level = \"trusted\"") {
		t.Fatalf("config after launch (hazards %v):\n%s", h, b)
	}
	if got, _ := os.ReadFile(filepath.Join(user, codexcfg.ConfigFile)); string(got) != userConfig {
		t.Fatalf("user config changed:\n%s", got)
	}
}
