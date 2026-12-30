// Package launchenv constructs the environment of sandbox launcher processes.
// The returned environment is installed on bwrap itself, before its first exec;
// payload-only unset/clear options cannot sanitize the persistent namespace PID
// 1 process after it inherited the daemon's original environment.
package launchenv

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"amux/internal/envcompat"
)

// ModelAccount is a daemon-owned selection of the runtime account a child may
// use. It is deliberately separate from the generic environment overlay: a
// caller cannot acquire a credential merely by adding its variable name.
type ModelAccount uint8

const (
	NoModelAccount ModelAccount = iota
	ClaudeModelAccount
	CodexModelAccount
)

// ToolBinDir is a fresh, read-only namespace directory populated by panespec
// with the exact running amux executable. It keeps bare `amux` functional
// without retaining or mounting the host user's ~/.local/bin.
const ToolBinDir = "/amux-bin"

// ModelCapability is an opaque, daemon-owned grant for exactly one model
// account. Generic launch overlays cannot add model credentials. The optional
// explicit values exist for daemon-authorized synthetic endpoints and env-only
// account configurations; they are validated against the selected account.
type ModelCapability struct {
	account  ModelAccount
	explicit []string
}

// ForRuntime maps the daemon's authoritative harness selection onto its model
// account capability. Unknown runtimes receive no ambient model credentials.
func ForRuntime(runtime string) ModelCapability {
	switch strings.ToLower(strings.TrimSpace(runtime)) {
	case "claude":
		return ModelCapability{account: ClaudeModelAccount}
	case "codex":
		return ModelCapability{account: CodexModelAccount}
	default:
		return ModelCapability{}
	}
}

// ForModelEnvironment creates an explicit model-only capability. This is not a
// general overlay: every variable must belong to account. The daemon may use it
// for a configured env-only account, and tests may use it for a synthetic model
// endpoint without depending on ambient host credentials.
func ForModelEnvironment(account ModelAccount, entries []string) (ModelCapability, error) {
	if account == NoModelAccount {
		return ModelCapability{}, fmt.Errorf("model environment requires an account")
	}
	for _, entry := range entries {
		name, _, ok := split(entry)
		if !ok {
			return ModelCapability{}, fmt.Errorf("invalid model environment entry")
		}
		if !modelAccountNames[account][name] {
			return ModelCapability{}, fmt.Errorf("model environment variable %s does not belong to the selected account", name)
		}
	}
	return ModelCapability{account: account, explicit: append([]string(nil), entries...)}, nil
}

// ambientNames are non-authority process settings needed by ordinary command
// lookup, locale handling, and terminal rendering. Host XDG, cloud, provider,
// TLS, proxy, Git-control, dynamic-loader, and credential variables are absent
// by default. A future capability must be named explicitly here or in
// overlayNames; a secret-looking denylist is intentionally not used.
var ambientNames = map[string]bool{
	"PATH": true, "HOME": true, "USER": true, "LOGNAME": true, "SHELL": true,
	"LANG": true, "LANGUAGE": true, "TZ": true,
	"LC_ALL": true, "LC_COLLATE": true, "LC_CTYPE": true, "LC_MESSAGES": true,
	"LC_MONETARY": true, "LC_NUMERIC": true, "LC_TIME": true,
	"LC_ADDRESS": true, "LC_IDENTIFICATION": true, "LC_MEASUREMENT": true,
	"LC_NAME": true, "LC_PAPER": true, "LC_TELEPHONE": true,
	"TERM": true, "COLORTERM": true, "COLORFGBG": true,
	"TERM_PROGRAM": true, "TERM_PROGRAM_VERSION": true,
	"NO_COLOR": true, "FORCE_COLOR": true, "CLICOLOR": true, "CLICOLOR_FORCE": true,
}

// overlayNames are the typed capabilities currently emitted by wsops.AgentEnv.
// Config-home and secure-storage paths are deliberate filesystem/account grants;
// AMUX fields are non-authoritative child identity hints. Authorization never
// derives from these strings.
var overlayNames = map[string]bool{
	"AMUX_AGENT": true, "AMUX_MODE": true, "AMUX_ROLE": true,
	"AMUX_ROOT": true, "AMUX_SCOPE": true, "AMUX_SESSION_ID": true,
	"AMUX_WORKGROUP": true, "AMUX_WORKSPACE": true,
	"AMUX_SESSION_ACCESS": true, "AMUX_GOAL_FILE": true, "TMPDIR": true, "CLAUDE_CODE_TMPDIR": true,
	"CLAUDE_CONFIG_DIR": true, "CLAUDE_SECURESTORAGE_CONFIG_DIR": true,
	"CODEX_HOME": true,
	// amux owns harness updates; this only disables Claude Code's self-updater.
	"DISABLE_AUTOUPDATER": true,
	// Native shell startup hooks are daemon-owned, never inherited.
	"ZDOTDIR": true, "BASH_ENV": true,
	// Public CA bundles selected and granted by the native sandbox launcher.
	"SSL_CERT_FILE": true, "CODEX_CA_CERTIFICATE": true,
	// Protected native GitHub helper config, never ambient Git-control values.
	"GH_CONFIG_DIR": true, "GH_HOST": true, "GIT_CONFIG_GLOBAL": true,
}

var modelAccountNames = map[ModelAccount]map[string]bool{
	ClaudeModelAccount: {
		"ANTHROPIC_API_KEY": true, "ANTHROPIC_AUTH_TOKEN": true,
		"CLAUDE_CODE_OAUTH_TOKEN": true, "ANTHROPIC_BASE_URL": true,
	},
	CodexModelAccount: {
		"OPENAI_API_KEY": true, "CODEX_API_KEY": true, "OPENAI_BASE_URL": true,
	},
}

// Build filters ambient before the sandbox launcher starts, then applies the
// final caller overlay. Unknown non-empty overlay fields fail closed. Empty
// assignments are allowed because they can only remove inherited behavior (the
// Claude integration deliberately clears alternate credential variables).
func Build(ambient, overlay []string, capability ModelCapability) ([]string, error) {
	values := make(map[string]string)
	var order []string
	set := func(name, value string) {
		if _, ok := values[name]; !ok {
			order = append(order, name)
		}
		values[name] = value
	}
	for _, entry := range ambient {
		name, value, ok := split(entry)
		if !ok || (!allowedAmbient(name) && !modelAccountNames[capability.account][name]) {
			continue
		}
		if name == "PATH" {
			value = executablePath(value)
		}
		set(name, value)
	}
	for _, entry := range capability.explicit {
		name, value, _ := split(entry) // validated by ForModelEnvironment
		set(name, value)
	}
	// Validate before normalization: Merge intentionally ignores malformed ambient entries.
	for _, entry := range overlay {
		if _, _, ok := split(entry); !ok {
			return nil, fmt.Errorf("invalid launch environment entry")
		}
	}
	for _, entry := range envcompat.Merge(overlay) {
		name, value, ok := split(entry)
		if !ok {
			return nil, fmt.Errorf("invalid launch environment entry")
		}
		if value != "" && !ambientNames[name] && !overlayNames[envcompat.Legacy(name)] {
			return nil, fmt.Errorf("launch environment variable %s is not an explicit capability", name)
		}
		set(name, value)
	}
	out := make([]string, 0, len(order))
	for _, name := range order {
		out = append(out, name+"="+values[name])
	}
	return envcompat.Merge(out), nil
}

// executablePath retains only absolute host-system paths that the namespace
// deliberately mounts. Relative entries and user-home/tool-cache paths would
// let a bare payload name resolve through attacker-controlled session content;
// user-installed runtimes are instead resolved and mounted explicitly by
// panespec before the trampoline runs.
func executablePath(value string) string {
	allowedRoots := []string{"/usr", "/bin", "/sbin", "/opt", "/nix", "/home/linuxbrew"}
	var kept []string
	for _, entry := range filepath.SplitList(value) {
		clean := filepath.Clean(entry)
		if !filepath.IsAbs(clean) {
			continue
		}
		for _, root := range allowedRoots {
			if clean == root || strings.HasPrefix(clean, root+string(filepath.Separator)) {
				kept = append(kept, clean)
				break
			}
		}
	}
	if len(kept) == 0 {
		kept = []string{"/usr/local/sbin", "/usr/local/bin", "/usr/sbin", "/usr/bin", "/sbin", "/bin"}
	}
	if runtime.GOOS != "darwin" {
		kept = append([]string{ToolBinDir}, kept...)
	}
	return strings.Join(kept, string(filepath.ListSeparator))
}

// PathWithTool prepends a daemon-owned tool directory to the filtered system
// search path. Seatbelt authorizes that exact executable, never its siblings.
func PathWithTool(dir, ambient string) string {
	return dir + string(filepath.ListSeparator) + executablePath(ambient)
}

func allowedAmbient(name string) bool {
	return ambientNames[name]
}

func split(entry string) (name, value string, ok bool) {
	name, value, ok = strings.Cut(entry, "=")
	if !ok || name == "" || strings.ContainsAny(name, "\x00=") {
		return "", "", false
	}
	return name, value, true
}
