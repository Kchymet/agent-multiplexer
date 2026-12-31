// Package panespec resolves what to run for one tab of an agent: the Claude agent
// process, an editor, or a shell jailed to the agent's worktree. It is shared by
// the native TUI (legacy direct-spawn) and the multiplexer server (which hands the
// spec to a harness), so pane launch behavior stays identical everywhere.
package panespec

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"amux/internal/access"
	"amux/internal/accounts"
	"amux/internal/agent"
	"amux/internal/amuxcfg"
	"amux/internal/centralauth"
	"amux/internal/cfghome"
	"amux/internal/claudecfg"
	"amux/internal/codexcfg"
	"amux/internal/codexsocket"
	"amux/internal/core"
	"amux/internal/envcompat"
	"amux/internal/git"
	"amux/internal/harnessbin"
	"amux/internal/launchenv"
	"amux/internal/store"
	"amux/internal/wsops"
)

var (
	ErrAccessRequired       = errors.New("daemon-provisioned session access is required")
	ErrIsolationUnsupported = errors.New("protected filesystem isolation is unsupported")
)

// Replaced by manifest tests to exercise both backends on either build host.
var isolationPlatform = runtime.GOOS

// LaunchSpec is the complete daemon-authorized input to a pane launch. The
// session row and access grant are captured together so panespec never reopens
// the store or invents authority from an id, environment variable, or cwd.
type LaunchSpec struct {
	Session    store.Session
	Access     access.SessionAccess
	GitObjects []git.GitObjectMount
	ResumeWork bool // host restart intent; never inferred from session-controlled environment
	// ResumePrompt is the continuation ResumeWork submits; empty means the
	// harness default (agent.ResumeWorkPrompt). Host-decided like ResumeWork.
	ResumePrompt string
}

// Tabs an agent exposes.
const (
	TabAgent    = 0
	TabEditor   = 1
	TabTerminal = 2
)

// Resolve returns the launch spec (working dir, extra env KEY=VALUE, argv) for a
// tab of the agent: 0 the agent (Claude), 1 an editor, 2 a shell. Every pane is
// scoped to its working dir (see scope) so it can't read outside it.
//
// The Claude agent pane launches in the workspace root (where amux keeps the
// agent's .claude config and CLAUDE.md), the dir AgentCommand returns. The editor
// and terminal instead drop into the per-repo worktree subdir (AgentWorkdir), so
// the human lands directly in the repo.
func Resolve(spec LaunchSpec, tab int) (dir string, env, argv []string, err error) {
	s, err := validateLaunchSpec(spec)
	if err != nil {
		return "", nil, nil, err
	}
	// Only the agent tab runs AgentCommand: it has launch side effects (the
	// resume-vs-fresh decision can rewrite the pinned conversation id, plus trust
	// and hook installs) that must not fire from merely viewing another tab.
	switch tab {
	case TabEditor:
		dir, env, argv = wsops.AgentWorkdir(s), wsops.AgentEnv(s), []string{editorBin()}
	case TabTerminal:
		dir, env, argv = wsops.AgentWorkdir(s), wsops.AgentEnv(s), []string{shellBin()}
	default:
		// Refuse before AgentCommand's launch side effects when the selected
		// Claude authentication cannot work, with guidance instead of a login
		// prompt inside the session.
		if err := agentAuthError(s, s.Dir); err != nil {
			return "", nil, nil, err
		}
		dir, env, argv, err = wsops.AgentCommand(s, wsops.ResumeWork{Work: spec.ResumeWork, Prompt: spec.ResumePrompt})
		if err != nil {
			return "", nil, nil, err
		}
		// A resumed conversation can launch in its recorded cwd, whose project
		// settings are then the layer Claude actually reads.
		if dir != s.Dir {
			if err := agentAuthError(s, dir); err != nil {
				return "", nil, nil, err
			}
		}
	}
	if isolationPlatform == "darwin" {
		argv = seatbeltHarnessArgv(s, tab, argv)
	}
	argv, err = scope(dir, tab, s, spec.Access, spec.GitObjects, argv)
	env = append(env, platformLaunchEnv(spec)...)
	return dir, env, argv, err
}

// AppServerCommand resolves the launch spec for a Codex App Server supervising an
// agent (AGE-181): the same working dir, env, and — crucially — the same sandbox
// scope and config binds as the agent's own pane, but running `codex app-server
// --listen <endpoint>` instead of the interactive TUI. Running it through scope()
// (not a bare exec) is what preserves the session's mount/config/identity grants;
// cwd alone does not. The codex binary is taken from the agent's resolved command
// so AMUX_CODEX_BIN and PATH resolution stay identical.
//
// The returned Unix-WebSocket endpoint lives in a dedicated socket tree. Every
// pane hides that tree, then mounts only its own session's socket directory. A
// read-only mount of a sibling's socket would still permit connecting to it.
func AppServerCommand(spec LaunchSpec) (dir string, env, argv []string, endpoint string, err error) {
	s, err := validateLaunchSpec(spec)
	if err != nil {
		return "", nil, nil, "", err
	}
	dir, env, agentArgv, err := wsops.AgentCommand(s)
	if err != nil {
		return "", nil, nil, "", err
	}
	sock := appServerSocketPath(s.ID)
	if err := os.MkdirAll(filepath.Dir(sock), 0700); err != nil {
		return "", nil, nil, "", fmt.Errorf("create App Server socket directory: %w", err)
	}
	// Supervisor.Start removes stale sockets under Manager.Ensure's startup lock.
	// Resolving argv here may race with an existing launch; never unlink its socket.
	endpoint = "unix://" + sock
	inner := []string{codexBin(agentArgv), "app-server", "--listen", endpoint}
	if accounts.Mode(s.ID, "codex") == amuxcfg.AuthCentral {
		inner = codexcfg.CentralChatGPTEndpoint(inner)
	}
	if agent.NativeGoals(s) {
		// The goal session's server owns the thread goal; enable the feature for
		// this process regardless of the templated user config.
		inner = codexcfg.NativeGoals(inner)
	}
	if isolationPlatform == "darwin" {
		inner = seatbeltHarnessArgv(s, TabAgent, inner)
	}
	argv, err = scope(dir, TabAgent, s, spec.Access, spec.GitObjects, inner)
	env = append(env, platformLaunchEnv(spec)...)
	return dir, env, argv, endpoint, err
}

// The socket root stays outside every session directory. It is never mounted;
// each namespace receives only its hashed own socket directory, so current and
// future sibling sockets remain absent without enumeration or masks.
func appServerSocketRoot() string { return filepath.Join(core.DataDir(), "cx") }

func appServerSocketPath(sessionID string) string {
	// Fixed-length, filesystem-safe keys also keep Unix paths short. The root is
	// already scoped by amux's data directory, including isolated daemon instances.
	key := sha256.Sum256([]byte(sessionID))
	return filepath.Join(appServerSocketRoot(), fmt.Sprintf("%x", key[:8]), "cx.sock")
}

// AppServerEndpoint returns the endpoint AppServerCommand would choose for a
// session, without launching — for a native `--remote` attach or diagnostics.
func AppServerEndpoint(agentID string) (string, error) {
	s, err := sessionFor(agentID)
	if err != nil {
		return "", err
	}
	return "unix://" + appServerSocketPath(s.ID), nil
}

// AttachCommand resolves the launch spec for a native Codex CLI attaching to the
// supervised server/thread from a pane: `codex --remote <endpoint> resume
// <threadID>`, in the agent's sandbox scope. This is the pane path for a structured
// session — it never starts a standalone Codex runtime. threadID may be empty
// (attach without a resume, e.g. a thread not yet created).
func AttachCommand(spec LaunchSpec, endpoint, threadID string) (dir string, env, argv []string, err error) {
	s, err := validateLaunchSpec(spec)
	if err != nil {
		return "", nil, nil, err
	}
	dir, env, agentArgv, err := wsops.AgentCommand(s)
	if err != nil {
		return "", nil, nil, err
	}
	inner := []string{codexBin(agentArgv), "--remote", endpoint}
	if threadID != "" {
		inner = append(inner, "resume", threadID)
	}
	// The existing server thread owns permissions. Codex rejects permission
	// overrides on remote resume; only TUI presentation belongs on this client.
	inner = codexcfg.NoSelfUpdate(codexcfg.FullscreenTUI(inner))
	if agent.NativeGoals(s) {
		inner = codexcfg.NativeGoals(inner) // render the goal state the server supervises
	}
	argv, err = scope(dir, TabAgent, s, spec.Access, spec.GitObjects, inner)
	env = append(env, platformLaunchEnv(spec)...)
	return dir, env, argv, err
}

// codexBin is the resolved codex executable from an agent's command argv (argv[0]),
// so the App Server and the --remote attach launch the exact binary the agent
// would. Falls back to the bare name if the argv is somehow empty.
func codexBin(agentArgv []string) string {
	if len(agentArgv) > 0 && agentArgv[0] != "" {
		return agentArgv[0]
	}
	return "codex"
}

// systemRoots are the host trees every pane sees read-only, in bind order: the
// first two (/usr, /etc) are required, the rest are bound with -try so a system
// that lacks one (non-merged /usr, no Nix, no linuxbrew) still scopes. Anything
// a pane runs — the harness, the editor, $BROWSER — has to live under one of
// these or an exact explicit runtime/config grant; the rest of $HOME is a tmpfs
// inside the scope. ScopeReaches is the query side of the system-root list.
var systemRoots = []string{"/usr", "/etc", "/bin", "/sbin", "/lib", "/lib64", "/opt", "/nix", "/home/linuxbrew"}

// jail selects Seatbelt on macOS or bubblewrap >= 0.12.0 on Linux/WSL2.
// Unsupported or disabled isolation never silently grants host filesystem access.
// Older bubblewrap follows destination symlinks (GHSA-pxhw-h44j-8pfx).
func jail() (bwrap, home string, disabled bool, err error) {
	if envOr("AMUX_JAIL", "on") == "off" {
		return "", "", true, nil
	}
	if isolationPlatform == "darwin" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return "", "", false, fmt.Errorf("%w: resolve home directory", ErrIsolationUnsupported)
		}
		if _, err := os.Stat("/usr/bin/sandbox-exec"); err != nil {
			return "", "", false, fmt.Errorf("%w: macOS sandbox-exec unavailable: %v", ErrIsolationUnsupported, err)
		}
		return "/usr/bin/sandbox-exec", home, false, nil
	}
	if isolationPlatform != "linux" {
		return "", "", false, fmt.Errorf("%w: %s; use Linux/WSL2 or macOS", ErrIsolationUnsupported, isolationPlatform)
	}
	bw, err := exec.LookPath("bwrap")
	if err != nil {
		return "", "", false, fmt.Errorf("%w: bubblewrap not found", ErrIsolationUnsupported)
	}
	home, err = os.UserHomeDir()
	if err != nil || home == "" {
		return "", "", false, fmt.Errorf("%w: resolve home directory", ErrIsolationUnsupported)
	}
	if err := requireBubblewrapVersion(bw); err != nil {
		return "", "", false, err
	}
	return bw, home, false, nil
}

func requireBubblewrapVersion(binary string) error {
	out, err := exec.Command(binary, "--version").Output()
	if err != nil {
		return fmt.Errorf("%w: query bubblewrap version: %v", ErrIsolationUnsupported, err)
	}
	fields := strings.Fields(strings.TrimSpace(string(out)))
	if len(fields) == 0 {
		return fmt.Errorf("%w: unrecognized bubblewrap version", ErrIsolationUnsupported)
	}
	version := fields[len(fields)-1]
	parts := strings.SplitN(version, ".", 3)
	if len(parts) < 2 {
		return fmt.Errorf("%w: unrecognized bubblewrap version %q", ErrIsolationUnsupported, version)
	}
	major, majorErr := strconv.Atoi(parts[0])
	minor, minorErr := strconv.Atoi(parts[1])
	if majorErr != nil || minorErr != nil || major < 0 || minor < 0 {
		return fmt.Errorf("%w: unrecognized bubblewrap version %q", ErrIsolationUnsupported, version)
	}
	if major == 0 && minor < 12 {
		return fmt.Errorf("%w: bubblewrap %s is vulnerable to destination symlink traversal; require >= 0.12.0", ErrIsolationUnsupported, version)
	}
	return nil
}

// Jailed reports whether this host supports its protected OS scope. False no
// longer means a transparent fallback: typed launches return an explicit error.
func Jailed() bool {
	_, _, disabled, err := jail()
	return !disabled && err == nil
}

// IsolationSupport reports why protected launches cannot run on this host.
// AMUX_JAIL=off is a deliberate unprotected development mode, not support.
func IsolationSupport() error {
	_, _, disabled, err := jail()
	if disabled {
		return fmt.Errorf("%w: disabled by AMUX_JAIL=off", ErrIsolationUnsupported)
	}
	return err
}

// ScopeReaches reports whether a path falls under a platform's read-only system
// roots. Exact session, runtime and config grants need a LaunchSpec and cannot
// be inferred here. Callers should also check symlink targets.
func ScopeReaches(_ string, path string) bool {
	path = filepath.Clean(path)
	under := func(root string) bool {
		root = filepath.Clean(root)
		return path == root || strings.HasPrefix(path, root+string(os.PathSeparator))
	}
	roots := systemRoots
	if isolationPlatform == "darwin" {
		roots = darwinReadRoots()
	}
	for _, r := range roots {
		if under(r) {
			return true
		}
	}
	return false
}

func validateLaunchSpec(spec LaunchSpec) (store.Session, error) {
	s := spec.Session
	g := spec.Access
	if s.ID == "" || s.Dir == "" || g.SubjectID == "" {
		return store.Session{}, ErrAccessRequired
	}
	if g.SubjectID != s.ID {
		return store.Session{}, fmt.Errorf("%w: grant subject %q does not match session %q", ErrAccessRequired, g.SubjectID, s.ID)
	}
	if err := requireRealDirectory(s.Dir); err != nil {
		return store.Session{}, fmt.Errorf("session %q own directory: %w", s.ID, err)
	}
	wantMailbox := filepath.Join(s.Dir, ".amux", access.MailboxDirName)
	wantRequests := filepath.Join(wantMailbox, "requests")
	wantCredential := filepath.Join(wantMailbox, access.CredentialDirName)
	for label, pair := range map[string][2]string{
		"mailbox":    {g.MailboxMountDir, wantMailbox},
		"requests":   {g.RequestsMountDir, wantRequests},
		"credential": {g.CredentialMountDir, wantCredential},
	} {
		if !sameCleanAbsolute(pair[0], pair[1]) {
			return store.Session{}, fmt.Errorf("%w: %s target %q is not authoritative %q", ErrAccessRequired, label, pair[0], pair[1])
		}
	}
	for label, source := range map[string]string{
		"mailbox": g.MailboxHostDir, "requests": g.RequestsHostDir, "credential": g.CredentialHostDir,
	} {
		if err := requireRealDirectory(source); err != nil {
			return store.Session{}, fmt.Errorf("%w: %s source: %v", ErrAccessRequired, label, err)
		}
		if pathWithin(s.Dir, source) {
			return store.Session{}, fmt.Errorf("%w: %s source overlaps session directory", ErrAccessRequired, label)
		}
	}
	if !sameCleanAbsolute(g.RequestsHostDir, filepath.Join(g.MailboxHostDir, "requests")) {
		return store.Session{}, fmt.Errorf("%w: requests source is not the mailbox child", ErrAccessRequired)
	}
	if filepath.Clean(g.CredentialHostDir) == filepath.Clean(g.MailboxHostDir) || pathWithin(g.MailboxHostDir, g.CredentialHostDir) {
		return store.Session{}, fmt.Errorf("%w: credential source must be independent from mailbox", ErrAccessRequired)
	}
	if err := validateExistingDestinationParents(s.Dir,
		".amux",
		filepath.Join(".amux", access.MailboxDirName),
		filepath.Join(".amux", access.MailboxDirName, "requests"),
		filepath.Join(".amux", access.MailboxDirName, access.CredentialDirName),
	); err != nil {
		return store.Session{}, fmt.Errorf("session %q access destination: %w", s.ID, err)
	}
	if err := validateGitObjectMounts(spec.GitObjects, s, g); err != nil {
		return store.Session{}, err
	}
	if err := IsolationSupport(); err != nil {
		return store.Session{}, err
	}
	return s, nil
}

func validateGitObjectMounts(mounts []git.GitObjectMount, s store.Session, grant access.SessionAccess) error {
	seen := make(map[string]bool, len(mounts))
	for i, mount := range mounts {
		if !singlePathComponent(mount.RepoKey) || !singlePathComponent(mount.Generation) {
			return fmt.Errorf("invalid Git object grant %d: missing or unsafe repository/generation identity", i)
		}
		if !sameCleanAbsolute(mount.ObjectsHostDir, mount.ObjectsMountDir) {
			return fmt.Errorf("invalid Git object grant %d: source and destination must be the same clean absolute path", i)
		}
		if filepath.Base(mount.ObjectsHostDir) != "objects" {
			return fmt.Errorf("invalid Git object grant %d: path must name only an objects directory", i)
		}
		if seen[mount.ObjectsHostDir] {
			return fmt.Errorf("invalid Git object grant %d: duplicate objects directory", i)
		}
		seen[mount.ObjectsHostDir] = true
		if err := requireRealDirectory(mount.ObjectsHostDir); err != nil {
			return fmt.Errorf("invalid Git object grant %d: %w", i, err)
		}
		canonical, err := filepath.EvalSymlinks(mount.ObjectsHostDir)
		if err != nil || canonical != mount.ObjectsHostDir {
			return fmt.Errorf("invalid Git object grant %d: objects directory is not canonical", i)
		}
		if pathWithin(s.Dir, mount.ObjectsHostDir) || pathWithin(mount.ObjectsHostDir, s.Dir) {
			return fmt.Errorf("invalid Git object grant %d: objects directory overlaps the session", i)
		}
		for _, authority := range []string{grant.MailboxHostDir, grant.RequestsHostDir, grant.CredentialHostDir} {
			if pathWithin(authority, mount.ObjectsHostDir) || pathWithin(mount.ObjectsHostDir, authority) {
				return fmt.Errorf("invalid Git object grant %d: objects directory overlaps access authority", i)
			}
		}
	}
	return nil
}

func singlePathComponent(s string) bool {
	return s != "" && s != "." && s != ".." && filepath.Base(s) == s
}

func sameCleanAbsolute(got, want string) bool {
	return filepath.IsAbs(got) && got == filepath.Clean(got) && filepath.Clean(got) == filepath.Clean(want)
}

func pathWithin(root, path string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func requireRealDirectory(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return fmt.Errorf("path %q is not absolute and clean", path)
	}
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	if canonical != path {
		return fmt.Errorf("path %q contains a symlink", path)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("path %q is not a real directory", path)
	}
	return nil
}

// validateExistingDestinationParents rejects attacker-planted aliases without
// creating or rewriting anything on the host. Missing components are safe:
// bubblewrap >= 0.12 creates mount destinations relative to the fresh namespace
// root without following an attacker symlink through /oldroot.
func validateExistingDestinationParents(root string, paths ...string) error {
	for _, rel := range paths {
		path := root
		for _, part := range strings.Split(rel, string(filepath.Separator)) {
			path = filepath.Join(path, part)
			info, err := os.Lstat(path)
			if errors.Is(err, os.ErrNotExist) {
				break
			}
			if err != nil {
				return err
			}
			if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("%q is not a real directory", path)
			}
		}
	}
	return nil
}

// scope wraps a pane command in a fresh user, mount, and PID namespace. Only
// the authoritative own directory, exact daemon-issued access directories, the
// own App Server socket directory, and explicit runtime/account capabilities
// enter the namespace. Network remains shared for provider and Git access.
func scope(dir string, tab int, s store.Session, grant access.SessionAccess, gitObjects []git.GitObjectMount, argv []string) ([]string, error) {
	if len(argv) == 0 {
		return argv, nil
	}
	bw, home, disabled, err := jail()
	if err != nil {
		return nil, err
	}
	if disabled {
		return nil, fmt.Errorf("%w: AMUX_JAIL=off cannot receive session credentials", ErrIsolationUnsupported)
	}
	if isolationPlatform == "darwin" {
		return scopeSeatbelt(dir, tab, s, grant, gitObjects, argv, home)
	}

	args := []string{bw, "--die-with-parent", "--unshare-user", "--unshare-pid"}
	// Required core for a functional sandbox: binaries/libraries (/usr) and system
	// config (/etc — provides resolv.conf for DNS and passwd for user resolution).
	args = append(args, "--ro-bind", "/usr", "/usr", "--ro-bind", "/etc", "/etc")
	// Non-merged-/usr systems also need these as real dirs; on merged systems they
	// are symlinks already covered by /usr, so -try skips whatever's absent. /opt,
	// /nix, and /home/linuxbrew cover additional host toolchains without exposing
	// the host's runtime-service namespace under /run.
	for _, p := range systemRoots[2:] {
		args = append(args, "--ro-bind-try", p, p)
	}
	// Network is shared (not unshared), but DNS needs the *real* resolv.conf: on
	// WSL2 /etc/resolv.conf is a symlink to /mnt/wsl/... which the binds above
	// don't reach. Bind the symlink target at its own path so /etc/resolv.conf
	// (already present via the /etc bind) resolves through it.
	if real, err := filepath.EvalSymlinks("/etc/resolv.conf"); err == nil && real != "/etc/resolv.conf" {
		args = append(args, "--ro-bind-try", real, real)
	}
	args = append(args, "--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp")
	// Empty $HOME, then restore only the exact runtime and authoritative own dir.
	args = append(args, "--tmpfs", home)
	// Bubblewrap deliberately preserves descriptors passed to it. Execute every
	// payload through this binary once inside the private namespace so the init
	// trampoline can mark all descriptors above stderr close-on-exec. Mount the
	// exact executable after /tmp and $HOME are hidden because test/development
	// binaries commonly live beneath one of those tmpfs roots.
	self, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolve payload trampoline: %w", err)
	}
	self, err = filepath.EvalSymlinks(self)
	if err != nil {
		return nil, fmt.Errorf("resolve payload trampoline path: %w", err)
	}
	args = append(args,
		"--ro-bind", self, self,
		"--tmpfs", launchenv.ToolBinDir,
		"--ro-bind", self, filepath.Join(launchenv.ToolBinDir, "amux"),
		"--symlink", "amux", filepath.Join(launchenv.ToolBinDir, "gwyn"),
		"--remount-ro", launchenv.ToolBinDir,
		"--setenv", payloadExecEnv, "1",
		"--setenv", "GWYN_PAYLOAD_CLEAN_EXEC", "1",
	)
	// Claude's generated hooks and model-status command deliberately use the
	// stable install path so they also work outside a protected pane. Inside the
	// pane that path must identify the same trusted running executable supplied by
	// /amux-bin, even when the host installation is absent or older. Restore only
	// that exact-file alias; never expose its ~/.local/bin parent.
	installed := core.InstalledBinPath()
	if installed != self {
		args = append(args, "--ro-bind", self, installed)
	}
	// A launcher may resolve into a different home subtree (for example Codex's
	// ~/.local/bin launcher into ~/.codex/packages). Bind the resolved package or
	// executable and run it directly, without exposing the launcher subtree too.
	// Otherwise retain the normal runtime subtree bind, e.g. Claude under ~/.nvm.
	// These mounts precede the writable data/worktree/git mounts.
	// An amux-managed harness (internal/harnessbin) is already resolved to one
	// concrete version directory; mount exactly that version, read-only, so the
	// pane can run its bundled helpers but never sees or modifies other versions.
	launchArgv := argv
	if root, ok := harnessbin.ManagedVersionRoot(argv[0]); ok {
		args = append(args, "--ro-bind", root, root)
	} else if real, root := resolvedInstallRoot(home, argv[0]); root != "" {
		args = append(args, "--ro-bind-try", root, root)
		launchArgv = append([]string{real}, argv[1:]...)
	} else if root := directInstallRoot(home, argv[0]); root != "" {
		args = append(args, "--ro-bind-try", root, root)
	}
	args = append(args, "--bind", s.Dir, s.Dir)
	for _, mount := range gitObjects {
		args = append(args, "--ro-bind", mount.ObjectsHostDir, mount.ObjectsMountDir)
	}
	// The namespace starts with a clean HOME and no host XDG_DATA_HOME.
	if binary := hostStackBinary(); binary != "" {
		args = append(args, "--ro-bind-try", binary, filepath.Join(home, ".local/share", stackExecutable))
	}
	for _, b := range configBinds(tab, s, home) {
		args = append(args, b...)
	}
	// A Claude invoked from a terminal/editor inherits the same auth environment
	// as the agent. It needs the directory writable for refresh and lock creation.
	if tab != TabAgent {
		if spec, ok := agent.HarnessFor(s.Agent).Config(s); ok && spec.AuthDir != "" {
			args = append(args, "--bind", spec.AuthDir, spec.AuthDir)
		}
	}
	if s.ID != "" {
		ownSockets := filepath.Dir(appServerSocketPath(s.ID))
		// Mount the directory even before the server exists, so a terminal opened
		// first can attach when its session starts the server later.
		if err := os.MkdirAll(ownSockets, 0700); err != nil {
			return nil, fmt.Errorf("create own App Server socket directory: %w", err)
		}
		ownSocketsSource, err := filepath.EvalSymlinks(ownSockets)
		if err != nil {
			return nil, fmt.Errorf("resolve own App Server socket directory: %w", err)
		}
		if err := requireRealDirectory(ownSocketsSource); err != nil {
			return nil, fmt.Errorf("validate own App Server socket directory: %w", err)
		}
		args = append(args, "--bind", ownSocketsSource, ownSockets)
		if isolationPlatform == "linux" && agent.HarnessFor(s.Agent).Kind() == "codex" {
			physicalSource, physicalTarget, err := codexsocket.PrepareNamespaceMount(appServerSocketPath(s.ID))
			if err != nil {
				return nil, fmt.Errorf("prepare own Codex physical socket mount: %w", err)
			}
			// Codex 0.157 binds its listener below this fixed /tmp directory.
			// The source contains only this session's endpoint; /tmp itself stays
			// private and no host or sibling Codex daemon directory is mounted.
			args = append(args, "--bind", physicalSource, physicalTarget)
		}
	}
	// The daemon-private parent is never mounted. Mailbox is read-only, requests
	// is its only writable overlay, and the independent credential source is
	// mounted at the immutable immediate-root context path. Do not add a nested
	// credential overlay below the read-only mailbox: bubblewrap would either
	// need to mutate the private mailbox source to manufacture that mountpoint or
	// fail closed with EROFS before the payload starts.
	args = append(args,
		"--ro-bind", grant.CredentialHostDir, core.SessionAccessDir(),
		"--ro-bind", grant.MailboxHostDir, grant.MailboxMountDir,
		"--bind", grant.RequestsHostDir, grant.RequestsMountDir,
		"--chdir", dir,
	)
	args = append(args, "--")
	launchArgv, err = centralLauncher(tab, s, launchArgv)
	if err != nil {
		return nil, err
	}
	return append(args, append([]string{self, payloadExecArg}, launchArgv...)...), nil
}

// agentAuthError reports why a Claude agent pane launched in launchDir cannot
// authenticate with its selected method.
func agentAuthError(s store.Session, launchDir string) error {
	if agent.HarnessFor(s.Agent).Kind() != "claude" {
		return nil
	}
	sp, ok := agent.HarnessFor(s.Agent).Config(s)
	if !ok {
		return nil
	}
	return claudecfg.LaunchAuthError(sp, launchDir, envcompat.Environ())
}

// centralLauncher routes a central-mode Claude agent pane through the payload
// trampoline's credential launcher, which runs after inherited descriptors are
// closed. The token is fetched there, so it never appears in this argv, the
// sandbox launcher's environment, or the engine spec. Each resolved launch
// gets its own account launch: the pane's process receives the newest central
// credential once, and repeated requests from it receive that same version.
// A resolve whose pane the engine then reuses retires its launch
// (AccountLaunchOf), so every process actually started holds a fresh one.
func centralLauncher(tab int, s store.Session, argv []string) ([]string, error) {
	if tab != TabAgent || agent.HarnessFor(s.Agent).Kind() != "claude" || accounts.Mode(s.ID, "claude") != amuxcfg.AuthCentral {
		return argv, nil
	}
	launch, err := accounts.BeginLaunch(s.ID, "claude")
	if err != nil {
		return nil, fmt.Errorf("allocate Claude account launch: %w", err)
	}
	return append([]string{centralauth.LauncherArg, centralauth.LaunchArgPrefix + strconv.FormatUint(launch.Seq, 10) + ":" + launch.Nonce}, argv...), nil
}

// AccountLaunchOf returns the account launch a resolved agent argv carries.
func AccountLaunchOf(argv []string) (accounts.Launch, bool) {
	for i, a := range argv {
		if a != centralauth.LauncherArg || i+1 >= len(argv) {
			continue
		}
		v, ok := strings.CutPrefix(argv[i+1], centralauth.LaunchArgPrefix)
		seq, nonce, ok2 := strings.Cut(v, ":")
		n, err := strconv.ParseUint(seq, 10, 64)
		if ok && ok2 && err == nil {
			return accounts.Launch{Seq: n, Nonce: nonce}, true
		}
	}
	return accounts.Launch{}, false
}

const (
	payloadExecEnv = "AMUX_PAYLOAD_CLEAN_EXEC"
	payloadExecArg = "--amux-payload-clean-exec"
)

// resolvedInstallRoot handles a launcher symlink. A nested package's bin
// directory gets its package root (sibling resources may be required); other
// layouts get only the resolved executable. The target is run directly, so no
// writable or attacker-controlled launcher ancestor is needed in the namespace.
func resolvedInstallRoot(home, p string) (real, root string) {
	r, err := filepath.EvalSymlinks(p)
	if err != nil || r == p {
		return "", ""
	}
	if homeSubtree(home, r) == "" {
		return "", ""
	}
	dir := filepath.Dir(r)
	if filepath.Base(dir) == "bin" {
		pkg := filepath.Dir(dir)
		if pkg != filepath.Clean(home) && pkg != homeSubtree(home, r) {
			return r, pkg
		}
	}
	return r, r
}

// directInstallRoot returns the narrowest useful mount for a non-symlinked
// executable under HOME. Node installed by nvm needs its selected version tree;
// ordinary user binaries are mounted as one file. In particular, ~/.local is
// never restored wholesale because it commonly contains amux data and state.
func directInstallRoot(home, p string) string {
	clean := filepath.Clean(p)
	if homeSubtree(home, clean) == "" {
		return ""
	}
	rel, err := filepath.Rel(home, clean)
	if err == nil {
		parts := strings.Split(rel, string(filepath.Separator))
		if len(parts) >= 5 && parts[0] == ".nvm" && parts[1] == "versions" && parts[2] == "node" {
			return filepath.Join(home, parts[0], parts[1], parts[2], parts[3])
		}
	}
	return clean
}

// configBinds is the minimal per-tool config/state mounted into the scope so the
// tool can run: for the agent, the harness's shared auth paths (its config is a
// private copy inside the agent's dir, already writable — nothing of the user's
// ~/.claude or $CODEX_HOME is mounted); the editor's config/state for the
// editor; nothing for the shell.
func configBinds(tab int, s store.Session, home string) [][]string {
	j := filepath.Join
	switch tab {
	case TabAgent:
		// Shared auth files or a dedicated credential directory. Credentials and
		// refresh locks must not diverge per agent. Everything below is shared by
		// every agent pane regardless of harness.
		var binds [][]string
		if spec, ok := agent.HarnessFor(s.Agent).Config(s); ok {
			binds = cfghome.Binds(spec)
		}
		return append(binds, gitBinds(home)...)
	case TabEditor:
		name := filepath.Base(editorBin())
		return [][]string{
			{"--ro-bind-try", j(home, ".config", name), j(home, ".config", name)},
			{"--bind-try", j(home, ".local/share", name), j(home, ".local/share", name)},
			{"--bind-try", j(home, ".local/state", name), j(home, ".local/state", name)},
			{"--bind-try", j(home, ".cache", name), j(home, ".cache", name)},
			{"--ro-bind-try", j(home, "."+name), j(home, "."+name)},
			{"--ro-bind-try", j(home, "."+name+"rc"), j(home, "."+name+"rc")},
		}
	case TabTerminal:
		// The user's shell config (read-only) so the terminal picks up their
		// prompt theme, aliases, plugins (e.g. oh-my-zsh) — without exposing the
		// rest of $HOME. Frameworks/plugins are sourced from these or from system
		// dirs already bound read-only (e.g. /home/linuxbrew).
		var binds [][]string
		files := []string{
			".oh-my-zsh", ".p10k.zsh", ".zsh", ".config/zsh", ".fzf.zsh", ".fzf",
			".bash_aliases", ".inputrc",
		}
		// Seatbelt handles startup files separately, with literal-only grants.
		if isolationPlatform != "darwin" {
			files = append(files, ".zshrc", ".zshenv", ".zprofile", ".zlogin", ".zlogout",
				".bashrc", ".bash_profile", ".bash_login", ".profile")
		}
		for _, p := range files {
			binds = append(binds, []string{"--ro-bind-try", j(home, p), j(home, p)})
		}
		return append(binds, gitBinds(home)...)
	}
	return nil
}

// gitBinds mounts the user's git + GitHub-CLI auth read-only so agents inherit
// the host's authentication instead of each one having to log in: ~/.gitconfig
// (identity + the `gh auth git-credential` helper for HTTPS) and ~/.config/gh
// (hosts.yml may contain a token; macOS Keychain tokens use the daemon broker).
// The gh binary itself is already on the read-only system path.
// NB: this hands the agent your GitHub token — it can act on GitHub
// as you (push, open PRs, etc.), which is the point.
func gitBinds(home string) [][]string {
	j := filepath.Join
	return [][]string{
		{"--ro-bind-try", j(home, ".gitconfig"), j(home, ".gitconfig")},
		{"--ro-bind-try", j(home, ".config", "git"), j(home, ".config", "git")},
		{"--ro-bind-try", j(home, ".config", "gh"), j(home, ".config", "gh")},
	}
}

// homeSubtree returns home/<first component> if p is under home, else "". Used to
// bind a pane binary's tree (e.g. ~/.nvm for claude) back through the tmpfs.
func homeSubtree(home, p string) string {
	rel, err := filepath.Rel(home, p)
	if err != nil {
		return ""
	}
	parts := strings.Split(rel, string(os.PathSeparator))
	if len(parts) == 0 || parts[0] == "" || parts[0] == ".." {
		return ""
	}
	return filepath.Join(home, parts[0])
}

// sessionFor resolves the session for an id: an agent, or one of the built-in
// default sessions — the console (synthetic, not in the store), a workgroup's
// coordinator (its root row), or a repo's home (created on first open for a repo
// tracked before default sessions). Every pane of a session — the agent process,
// the editor, the shell — derives its launch dir and argv from this one record.
func sessionFor(id string) (store.Session, error) {
	s, ok, err := wsops.ResolveSession(id)
	if err != nil {
		return store.Session{}, err
	}
	if !ok {
		return store.Session{}, fmt.Errorf("no such agent %q", id)
	}
	if err := wsops.ValidateAgentGit(s); err != nil {
		return store.Session{}, err
	}
	return s, nil
}

// EditorBin is the configured editor, defaulting to nvim.
func editorBin() string { return envOr("AMUX_EDITOR", "nvim") }

// shellBin is the user's shell, defaulting to a sane fallback.
func shellBin() string { return envOr("SHELL", "/bin/bash") }

func envOr(key, def string) string {
	if v := strings.TrimSpace(envcompat.Getenv(key)); v != "" {
		return v
	}
	return def
}
