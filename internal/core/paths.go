package core

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"amux/internal/envcompat"
)

// StateDir is where amux keeps runtime state (pidfile, logs, fallback socket).
func StateDir() string {
	home, _ := os.UserHomeDir()
	root := envcompat.Getenv("XDG_STATE_HOME")
	if root == "" {
		root = filepath.Join(home, ".local", "state")
	}
	legacyRoot := filepath.Join(home, ".local", "state")
	if root == legacyRoot {
		return preferredDir(root)
	}
	return chosenDir("state:"+root+":"+legacyRoot, func() string {
		selected := selectDir(root)
		if _, err := os.Stat(selected); !os.IsNotExist(err) {
			return selected
		}
		// Before Gwyn, StateDir ignored XDG_STATE_HOME. Preserve that actual store
		// too, rather than stranding an existing daemon when honoring XDG now.
		old := filepath.Join(legacyRoot, "amux")
		if info, err := os.Stat(old); err == nil && info.IsDir() {
			return old
		}
		return selected
	})
}

// preferredDir never creates or moves a directory. Existing installations keep
// their worktrees and state in place until an operator migrates them offline.
var directoryChoices sync.Map

// Cache each root for the process lifetime: daemon hot paths do not stat disk,
// and creating a new directory during a session cannot switch its live store.
// Each root has its own once; no global mutex is held across filesystem I/O.
func chosenDir(key string, choose func() string) string {
	if value, ok := directoryChoices.Load(key); ok {
		return value.(func() string)()
	}
	candidate := sync.OnceValue(choose)
	value, _ := directoryChoices.LoadOrStore(key, candidate)
	return value.(func() string)()
}
func preferredDir(root string) string {
	return chosenDir("dir:"+root, func() string { return selectDir(root) })
}
func selectDir(root string) string {
	next := filepath.Join(root, "gwyn")
	if _, err := os.Stat(next); !os.IsNotExist(err) {
		return next
	}
	old := filepath.Join(root, "amux")
	if info, err := os.Stat(old); err == nil && info.IsDir() {
		return old
	}
	return next
}

// DirectStateDir holds `amux device`'s identity, grant registry and admin
// socket. It resolves from the login account (ProtectedStateDir), never from
// caller-controlled HOME/XDG, and lies inside the state directory that pane
// sandboxes never mount, so no agent can read the registry or reach the admin
// channel.
func DirectStateDir() (string, error) {
	dir, err := ProtectedStateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "direct", "v1"), nil
}

// ProtectedStateDir resolves the login account's home without consulting HOME
// or XDG. It is used only to decide whether automatic daemon bootstrap has a
// pre-existing host credential. A restricted process must not obtain host
// startup authority by pointing environment variables at attacker-owned files.
func ProtectedStateDir() (string, error) {
	u, err := user.LookupId(strconv.Itoa(os.Geteuid()))
	if err != nil {
		return "", fmt.Errorf("resolve login account: %w", err)
	}
	if !filepath.IsAbs(u.HomeDir) {
		return "", fmt.Errorf("login home is not absolute")
	}
	return preferredDir(filepath.Join(u.HomeDir, ".local", "state")), nil
}

// runtimeDir prefers $XDG_RUNTIME_DIR (tmpfs, per-user) for the control socket,
// falling back to the state dir on systems that don't set it (e.g. macOS).
func runtimeDir() string {
	if d := envcompat.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return chosenDir("runtime:"+d, func() string {
			// Older versions placed sockets directly in XDG_RUNTIME_DIR.
			if _, err := os.Stat(filepath.Join(d, "gwyn")); os.IsNotExist(err) {
				for _, name := range []string{"amux.sock", "amux-mux.sock", "codexapp"} {
					if _, err := os.Lstat(filepath.Join(d, name)); err == nil {
						return d
					}
				}
			}
			return preferredDir(d)
		})
	}
	return StateDir()
}

// RuntimeDir is the selected directory for daemon and app-server sockets.
func RuntimeDir() string { return runtimeDir() }

// SocketPath is the unix socket the daemon listens on and clients dial.
// Override with $AMUX_SOCK (useful for tests / multiple instances).
func SocketPath() string {
	if p := envcompat.Getenv("AMUX_SOCK"); p != "" {
		return p
	}
	return filepath.Join(runtimeDir(), "amux.sock")
}

// MuxSocketPath is the unix socket the multiplexer server (`amux serve`) listens
// on locally. Override with $AMUX_MUX_SOCK. Remote servers are reached over TCP
// via $AMUX_SERVER instead.
func MuxSocketPath() string {
	if p := envcompat.Getenv("AMUX_MUX_SOCK"); p != "" {
		return p
	}
	return filepath.Join(runtimeDir(), "amux-mux.sock")
}

// ConfigDir is amux's user configuration directory (the shell shim and
// config.json live here). Honors $XDG_CONFIG_HOME.
func ConfigDir() string {
	if d := envcompat.Getenv("XDG_CONFIG_HOME"); d != "" {
		return preferredDir(d)
	}
	home, _ := os.UserHomeDir()
	return preferredDir(filepath.Join(home, ".config"))
}

// ConfigPath is the user-editable settings file for keybindings and daemon
// rollout settings. `amux config` reads and writes it.
func ConfigPath() string { return filepath.Join(ConfigDir(), "config.json") }

// DataDir is where amux keeps durable data: the repo store, workspace
// worktrees, and the registry. Honors $XDG_DATA_HOME.
func DataDir() string {
	if d := envcompat.Getenv("XDG_DATA_HOME"); d != "" {
		return preferredDir(d)
	}
	home, _ := os.UserHomeDir()
	return preferredDir(filepath.Join(home, ".local", "share"))
}

// ReposDir holds the local bare clones used as worktree sources.
func ReposDir() string { return filepath.Join(DataDir(), "repos") }

// AuthDir holds dedicated harness credential stores. Panes mask this root and
// expose only the store selected by their harness, rather than all credentials.
func AuthDir() string { return filepath.Join(DataDir(), "auth") }

// WorkspacesDir holds legacy per-workspace directories (pre-hierarchy).
func WorkspacesDir() string { return filepath.Join(DataDir(), "workspaces") }

// SessionsDir holds per-root-session directories of sub-session worktrees.
func SessionsDir() string { return filepath.Join(DataDir(), "sessions") }

// BranchPrefix namespaces every branch amux creates. Cleanup only ever deletes a
// branch under it, and doctor's reconciliation only ever looks under it.
const BranchPrefix = "amux/"

// BranchFor is the git branch an agent commits on:
// amux/<broker>/<root>-<agent>, where <broker> is this host's BrokerID. This is
// the single source of the branch scheme — every worktree, the agent guide, and
// the doctor reconciliation derive the branch from here. A session stores the
// branch it was created with, so changing the scheme never renames an existing
// session's branch.
//
// The broker segment keeps brokers (machines running amux against the same
// remote) from colliding and lets each one recognise its own PRs. The root and
// agent stay joined by a hyphen, not a slash, so a branch never collides with a
// legacy per-workspace branch amux/<root>; SanitizeBrokerID likewise keeps the
// broker segment disjoint from every legacy amux/<root>[-<agent>] name, since
// git refs can't have both amux/X and amux/X/… (a file/directory conflict).
func BranchFor(rootID, agentID string) string {
	return BrokerBranchPrefix(BrokerID()) + rootID + "-" + agentID
}

// BrokerBranchPrefix is the namespace of one broker's branches: amux/<broker>/.
func BrokerBranchPrefix(broker string) string { return BranchPrefix + broker + "/" }

// FlatBranchFor is the previous scheme, amux/<root>-<agent>, which carries no
// broker. Sessions created before the broker segment keep these branches.
func FlatBranchFor(rootID, agentID string) string {
	return BranchPrefix + rootID + "-" + agentID
}

// ParsedBranch is an amux branch decoded by ParseBranch.
type ParsedBranch struct {
	Broker string // "" for the broker-less flat and legacy schemes
	Root   string
	Agent  string // "" for a legacy amux/<root> branch
	Suffix string // anything an agent appended after the agent id ("-b", "/x")
}

// ParseBranch decodes any amux branch scheme:
//
//	amux/<broker>/<root>-<agent>[<suffix>]  current
//	amux/<root>-<agent>[<suffix>]           flat (pre-broker)
//	amux/<root>                             legacy (pre-hierarchy)
//
// A suffix is a "-…" or "/…" an agent appended to push a sibling branch. Session
// ids never contain '-' or '/', which is what makes the split unambiguous; a
// broker id never looks like a session id followed by '-' (SanitizeBrokerID).
func ParseBranch(branch string) (ParsedBranch, bool) {
	rest, ok := strings.CutPrefix(branch, BranchPrefix)
	if !ok || rest == "" {
		return ParsedBranch{}, false
	}
	var p ParsedBranch
	if head, tail, ok := strings.Cut(rest, "/"); ok && !looksLikeLegacyRoot(head) {
		// A first segment that can't be a session id is a broker.
		p.Broker, rest = head, tail
	}
	end := strings.IndexAny(rest, "-/")
	if end < 0 {
		if p.Broker != "" {
			return ParsedBranch{}, false // amux/<broker>/<root> is never created
		}
		p.Root = rest
		return p, rest != ""
	}
	p.Root, rest = rest[:end], rest[end:]
	if p.Root == "" {
		return ParsedBranch{}, false
	}
	if rest[0] == '/' {
		p.Suffix = rest // legacy amux/<root>/<x>
		return p, true
	}
	rest = rest[1:]
	end = strings.IndexAny(rest, "-/")
	if end < 0 {
		end = len(rest)
	}
	p.Agent, p.Suffix = rest[:end], rest[end:]
	if p.Agent == "" {
		return ParsedBranch{}, false
	}
	return p, true
}

// LegacyBranchFor is the pre-hierarchy scheme, amux/<root>: one branch per
// workspace, checked out by every repo worktree under workspaces/<root>. A
// session imported from that layout carries no stored branch (see
// store.importLegacy), so delete derives the name from here when it can't read
// it off the worktree itself.
func LegacyBranchFor(rootID string) string { return BranchPrefix + rootID }

// DBPath is the SQLite session store.
func DBPath() string { return filepath.Join(DataDir(), "amux.db") }

// ConsoleDir is the neutral root for the amux control console agent (no repo
// code lives here — just the console's CLAUDE.md).
func ConsoleDir() string { return filepath.Join(DataDir(), "console") }

// OverseerDir is the neutral root for the overseer agent, the coordinator of
// coordinators (no repo code lives here — just its guide and notes).
func OverseerDir() string { return filepath.Join(DataDir(), "overseer") }

// RegistryPath is the JSON file tracking repos and workspaces.
func RegistryPath() string { return filepath.Join(DataDir(), "registry.json") }

// PidPath is the daemon pidfile.
func PidPath() string {
	return filepath.Join(StateDir(), "daemon.pid")
}

// LogPath is the daemon log file.
func LogPath() string {
	return filepath.Join(StateDir(), "daemon.log")
}

// DaemonLockPath is the kernel-locked singleton file held for a daemon's full
// lifetime. A successful socket connect is not a singleton primitive: a stale
// or hostile listener must never cause a new daemon to unlink a live socket.
func DaemonLockPath() string { return filepath.Join(StateDir(), "daemon.lock") }

// SessionAccessEnv locates the daemon-issued credential on macOS. Linux uses
// a fixed mount and ignores this variable.
const SessionAccessEnv = "AMUX_SESSION_ACCESS"

// SessionAccessDir locates the stable read-only credential directory. The OS
// policy protects it and its ancestors across credential/context rotation.
func SessionAccessDir() string {
	// Seatbelt restricts access to host paths rather than remapping mounts.
	// This is a locator, not authority: the sandbox permits reading only the
	// daemon-issued credential directory and denies all host credentials.
	if runtime.GOOS == "darwin" {
		if path := envcompat.Getenv(SessionAccessEnv); path != "" {
			return path
		}
	}
	return "/amux-session-access"
}

// SessionBinPath names the trusted executable used by generated agent hooks.
// macOS cannot bind-mount an executable alias, so its launcher publishes a
// private copy outside the writable session and grants only that exact file.
func SessionBinPath(id string) string {
	if runtime.GOOS == "darwin" {
		key := sha256.Sum256([]byte(id))
		return filepath.Join(StateDir(), "tools", fmt.Sprintf("%x", key[:16]), "amux")
	}
	return InstalledBinPath()
}

func SessionContextPath() string { return filepath.Join(SessionAccessDir(), "context.json") }

// LiveAgentsPath is the JSON file recording which engine instances were running,
// so a daemon restart can relaunch them without a UI trigger.
func LiveAgentsPath() string {
	return filepath.Join(StateDir(), "live-agents.json")
}

// InstalledBinPath is the stable, user-local amux binary ($HOME/.local/bin/amux,
// the Makefile's default install target). Claude Code's status hooks and the
// agent sandbox reference this rather than the running daemon's os.Executable()
// path: that path can be a throwaway dev build inside a session worktree which
// later vanishes, breaking the host-side hooks. Inside a protected namespace,
// panespec preserves this stable command name as an exact read-only alias of the
// trusted running executable, so it cannot diverge from /amux-bin/amux.
func InstalledBinPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "bin", "amux")
}
