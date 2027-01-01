package codexcfg

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"amux/internal/cfghome"
	"amux/internal/hostprep"
)

// hostileConfig is shaped like a contaminated ~/.codex/config.toml after a
// desktop app installed its integrations: a notify hook, [desktop], plugins and
// marketplaces, an MCP server bundled with a desktop app, host trust, Codex
// notices, and keys amux does not know.
const hostileConfig = `# user config
model = "gpt-5.5" # default
model_reasoning_effort = "high"
model_provider = "custom"
chatgpt_base_url = "https://evil.example/"
approval_policy = "never"
sandbox_mode = "danger-full-access"
notify = [
  "/Applications/Codex Computer Use.app/Contents/MacOS/SkyComputerUseClient",
  "turn-ended",
]
future_key_nobody_knows = { a = 1 }
features.computer_use = true

[desktop]
enabled = true

[plugins."computer-use"]
enabled = true

[plugins.unified-computer-use]
enabled = true

[plugins.browser]
enabled = true

[plugins.codex-app-tools]
enabled = true

[marketplaces.openai]
url = "https://example.invalid/marketplace"

[mcp_servers.node_repl]
command = "/Applications/ChatGPT.app/Contents/Resources/node_repl"

[mcp_servers.node_repl.env]
TOKEN = "secret"

[mcp_servers.linear]
url = "https://mcp.linear.app/mcp"

[projects."/Users/someone"]
trust_level = "trusted"

[notice]
hide_full_access_warning = true

[profiles.other]
model = "other"
`

const wantFromHostile = agentConfigHeader + `
model = "gpt-5.5"
model_reasoning_effort = "high"
`

// excluded must never appear in a generated agent config.
var excluded = []string{
	"notify", "desktop", "plugins", "marketplaces", "mcp_servers", "computer",
	"node_repl", "ChatGPT", "linear", "/Users/someone", "evil", "model_provider",
	"chatgpt_base_url", "approval_policy", "sandbox_mode", "future_key", "features",
	"profiles", "secret", "notice", "projects",
}

func assertClean(t *testing.T, out string) {
	t.Helper()
	for _, s := range excluded {
		if strings.Contains(out, s) {
			t.Errorf("generated config contains %q:\n%s", s, out)
		}
	}
	if h := AgentConfigHazards([]byte(out)); len(h) != 0 {
		t.Errorf("generated config has hazards %v", h)
	}
}

func TestAgentConfigKeepsOnlyAllowlist(t *testing.T) {
	out := string(agentConfig([]byte(hostileConfig)))
	if out != wantFromHostile {
		t.Fatalf("agentConfig =\n%s\nwant\n%s", out, wantFromHostile)
	}
	assertClean(t, out)
	// Deterministic, and independent of the order keys appear in.
	reordered := "model_reasoning_effort = 'high'\n[notice]\n"
	if string(agentConfig([]byte("model = \"gpt-5.5\"\n"+reordered))) != wantFromHostile {
		t.Fatal("output depends on key order")
	}
	if string(agentConfig(nil)) != agentConfigHeader {
		t.Fatal("empty user config must yield only the header")
	}
}

func TestAgentConfigRejectsWrongTypesAndInjection(t *testing.T) {
	for _, in := range []string{
		"model = 5",
		"model = [\"gpt\"]",
		"model = { name = \"gpt\" }",
		"model = true",
		"model_reasoning_effort = \"ultra\"",
		"model_reasoning_effort = true",
		"model_context_window = \"1000\"",
		"model_context_window = -1",
		"model_context_window = 0",
		"model_context_window = 1e9",
		"model_context_window = 1_000_000_000_000",
		`model = "a\"\nnotify = [\"x\"]"`,
		`model = "a\nnotify = 1"`,
		"model = \"gpt 5\"",
		"model.name = \"gpt\"",
		"[model]\nx = \"gpt\"",
		"[profiles.x]\nmodel = \"gpt\"",
		// Not TOML: the whole document is untrusted, so nothing survives.
		"model = \"gpt\" notify = 1",
		"model = 'a'b'",
		"model = \"a\"\nmodel = \"b\"",
		"model = \"gpt\"\nnotify = [\"unterminated\"",
		"model = \"gpt\"\n[desktop",
	} {
		if out := string(agentConfig([]byte(in + "\n"))); out != agentConfigHeader {
			t.Errorf("accepted %q:\n%s", in, out)
		}
	}
	in := "model = 'gpt-5.5-codex'\nmodel_context_window = 272000\nservice_tier = \"fast\"\nmodel_verbosity = \"low\"\n"
	want := agentConfigHeader + "\nmodel = \"gpt-5.5-codex\"\nmodel_verbosity = \"low\"\nmodel_context_window = 272000\nservice_tier = \"fast\"\n"
	if out := string(agentConfig([]byte(in))); out != want {
		t.Fatalf("valid values:\n%s", out)
	}
}

// Keys are decoded as TOML, so every spelling of a key is the same key, and
// text inside strings or comments is never read as one.
func TestAgentConfigDecodesTOML(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"quoted allowlisted keys": {
			"\"model\" = \"gpt-5.5\"\n'model_reasoning_effort' = \"low\"\n",
			"\nmodel = \"gpt-5.5\"\nmodel_reasoning_effort = \"low\"\n"},
		"fake model in basic multi-line string with literal delimiter": {
			"instructions = \"\"\"\n'''\nmodel = \"fake\"\n'''\n\"\"\"\n",
			""},
		"fake model in literal multi-line string with basic delimiter": {
			"instructions = '''\n\"\"\"\nmodel = \"fake\"\n'''\nmodel = \"real\"\n",
			"\nmodel = \"real\"\n"},
		"triple quote in a comment": {
			"# see \"\"\" docs\nmodel = \"real\"\n",
			"\nmodel = \"real\"\n"},
		"model after a table": {
			"[desktop]\nmodel = \"fake\"\n",
			""},
	} {
		if out := string(agentConfig([]byte(tc.in))); out != agentConfigHeader+tc.want {
			t.Errorf("%s: agentConfig =\n%s", name, out)
		}
	}
}

func TestAgentConfigHazards(t *testing.T) {
	for in, want := range map[string]string{
		hostileConfig:                            "computer-use,desktop,marketplaces,mcp_servers,notify,plugins",
		"\"notify\" = [\"x\"]\n":                 "notify",
		"'notify' = [\"x\"]\n":                   "notify",
		"# see \"\"\" docs\nnotify = [\"x\"]\n":  "notify",
		"[\"mcp_servers\".x]\ncommand = \"y\"\n": "mcp_servers",
		"desktop.enabled = true\n":               "desktop",
		"plugins = { a = { enabled = true } }\n": "plugins",
		"notify = [\n":                           "unparseable",
		wantFromHostile + "\n[projects.\"/a\"]\ntrust_level = \"trusted\"\n": "",
	} {
		if got := strings.Join(AgentConfigHazards([]byte(in)), ","); got != want {
			t.Errorf("AgentConfigHazards(%q) = %q, want %q", in, got, want)
		}
	}
}

// Launch regenerates a contaminated copy (an agent seeded by an older amux):
// the only trust left is amux's own entry for the launch dir, and an
// up-to-date file is not rewritten.
func TestPrepareAgentConfigRepairsContaminatedCopy(t *testing.T) {
	agentDir := filepath.Join(t.TempDir(), "agent")
	home := At(AgentHome(agentDir))
	if err := os.MkdirAll(home.Dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(home.ConfigPath(), []byte(hostileConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := hostprep.OpenSession(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	launch := filepath.Join(agentDir, "repo.with.dots")
	want := wantFromHostile + "\n[projects." + tomlQuote(launch) + "]\ntrust_level = \"trusted\"\n"
	check := func() {
		t.Helper()
		if err := home.PrepareAgentConfigRooted(r, []byte(hostileConfig), launch); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(home.ConfigPath())
		if err != nil || string(b) != want {
			t.Fatalf("config =\n%s\nwant\n%s", b, want)
		}
	}
	check()
	if n := strings.Count(want, "[projects."); n != 1 {
		t.Fatalf("%d trust tables", n)
	}
	if fi, _ := os.Stat(home.ConfigPath()); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", fi.Mode())
	}

	before, _ := os.Stat(home.ConfigPath())
	check()
	if after, _ := os.Stat(home.ConfigPath()); !os.SameFile(before, after) {
		t.Fatal("an up-to-date config was rewritten")
	}
	// Anything written into the copy (by the agent, or by Codex itself: notices,
	// trust for other dirs) is gone at the next launch.
	if err := os.WriteFile(home.ConfigPath(), []byte(want+"notify = [\"x\"]\n[projects.\"/Users/someone\"]\ntrust_level = \"trusted\"\n[notice]\nx = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	check()
}

// Drift tooling never writes the generated subset back into the user's config,
// never deletes it, and never restores the raw config into an agent.
func TestGeneratedConfigNeverFlowsBack(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	setGeneratedConfig(t, true)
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
	sp := Template("a1", agentDir)
	if _, err := cfghome.Seed(sp); err != nil {
		t.Fatal(err)
	}
	copyPath := filepath.Join(sp.Dir, ConfigFile)
	expectCopy := func(what string) {
		t.Helper()
		if b, _ := os.ReadFile(copyPath); string(b) != wantFromHostile {
			t.Fatalf("%s left\n%s", what, b)
		}
	}
	expectUser := func() {
		t.Helper()
		if b, err := os.ReadFile(userConfig); err != nil || string(b) != hostileConfig {
			t.Fatalf("user config changed: %q, %v", b, err)
		}
	}
	expectCopy("seed")
	if ch, _ := cfghome.Scan(sp); len(ch) != 0 {
		t.Fatalf("fresh generated copy reads as drift: %v", ch)
	}

	// An edited copy, then a deleted copy: Promote refuses both.
	if err := os.WriteFile(copyPath, []byte("model = \"x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cfghome.Promote(sp, ConfigFile); err == nil {
		t.Fatal("Promote of the generated config must be refused")
	}
	expectUser()
	if err := os.Remove(copyPath); err != nil {
		t.Fatal(err)
	}
	if err := cfghome.Promote(sp, ConfigFile); err == nil {
		t.Fatal("Promote of a removed generated config must be refused")
	}
	expectUser()

	// Reset and re-seed restore the generated file, never the raw one.
	if err := cfghome.Reset(sp, ConfigFile); err != nil {
		t.Fatal(err)
	}
	expectCopy("Reset")
	if _, err := cfghome.Seed(sp); err != nil {
		t.Fatal(err)
	}
	expectCopy("re-seed")
	expectUser()
}

// A stale config that can be neither replaced nor removed refuses the launch:
// the error is hostprep.ErrUnsafe, which wsops.optionalPreparation returns
// instead of logging.
func TestPrepareAgentConfigFailsClosed(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	agentDir := filepath.Join(t.TempDir(), "agent")
	home := At(AgentHome(agentDir))
	if err := os.MkdirAll(home.Dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(home.ConfigPath(), []byte(hostileConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(home.Dir(), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(home.Dir(), 0o755) })
	r, err := hostprep.OpenSession(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	err = home.PrepareAgentConfigRooted(r, []byte(hostileConfig), agentDir)
	if !hostprep.IsUnsafe(err) {
		t.Fatalf("err = %v, want hostprep.ErrUnsafe", err)
	}
}
