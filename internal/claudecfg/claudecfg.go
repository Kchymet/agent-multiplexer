// Package claudecfg makes minimal, safe edits to Claude Code's user config on
// amux's behalf: pre-trusting directories amux creates (so no "trust this
// folder?" dialog) and installing the status hooks that report each agent's
// activity back to the rail.
package claudecfg

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"amux/internal/core"
	"amux/internal/envcompat"
	"amux/internal/hostprep"
	"amux/internal/prefixcache"
)

var mu sync.Mutex // serialize our own read-modify-write

// Home is one Claude Code configuration directory — the tree $CLAUDE_CONFIG_DIR
// names. It holds the user-level settings (settings.json), the mixed config/state
// file .claude.json (MCP servers, per-project trust, onboarding flags), the OAuth
// credentials (.credentials.json), and per-machine state: the projects/ transcript
// tree, history, caches, plugins.
//
// amux distinguishes two homes. User() is the user's own — the template every
// agent's config is seeded from. At(dir) is an agent's private copy, which amux
// creates under the agent's sandbox dir and points Claude at via CLAUDE_CONFIG_DIR
// (see agent.Harness.Config). Every path lookup goes through a Home so resume,
// gap-fill, listing, and trust all read the same tree Claude itself writes.
type Home struct {
	Dir string
	// split marks Claude's default layout: with CLAUDE_CONFIG_DIR unset, Claude
	// keeps .claude.json beside ~/.claude (at ~/.claude.json), not inside it. An
	// explicit config dir keeps everything under Dir.
	split bool
}

// User is the user's own Claude Code home: $CLAUDE_CONFIG_DIR when set, else
// ~/.claude with .claude.json beside it. It is the template agents are seeded
// from, and the home amux's own process-level lookups (the package-level
// functions below) read.
func User() Home {
	if d := envcompat.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return Home{Dir: d}
	}
	home, _ := os.UserHomeDir()
	return Home{Dir: filepath.Join(home, ".claude"), split: true}
}

// At is the home at an explicit config dir — what an agent launched with
// CLAUDE_CONFIG_DIR=dir uses. Claude then keeps .claude.json inside dir too.
func At(dir string) Home { return Home{Dir: dir} }

// ProjectsRoot is where this home stores per-directory session transcripts.
func (h Home) ProjectsRoot() string { return filepath.Join(h.Dir, "projects") }

// ConfigPath is this home's .claude.json — beside the dir for the default
// layout, inside it for an explicit CLAUDE_CONFIG_DIR.
func (h Home) ConfigPath() string {
	if h.split {
		return filepath.Join(filepath.Dir(h.Dir), ".claude.json")
	}
	return filepath.Join(h.Dir, ".claude.json")
}

// SettingsPath is this home's user-level settings.json (hooks, permissions,
// env, status line, enabled plugins).
func (h Home) SettingsPath() string { return filepath.Join(h.Dir, "settings.json") }

// CredentialsPath is this home's OAuth credentials file. It is auth, not config:
// amux never copies it into an agent's home — see Template.
func (h Home) CredentialsPath() string { return filepath.Join(h.Dir, CredentialsFile) }

// CredentialsFile is the name of the OAuth credentials file inside a home.
const CredentialsFile = ".credentials.json"

// projectsRoot is the user home's transcript tree (package-level convenience).
func projectsRoot() string { return User().ProjectsRoot() }

// munge maps an absolute path to Claude Code's project-dir name ('/', '.', and '_'
// become '-'), e.g. /home/u/.local/x -> -home-u--local-x.
func munge(cwd string) string {
	abs, err := filepath.Abs(cwd)
	if err != nil {
		abs = cwd
	}
	return strings.Map(func(r rune) rune {
		if r == '/' || r == '.' || r == '_' {
			return '-'
		}
		return r
	}, abs)
}

// ProjectDirName is Claude Code's project-dir name for cwd — the load-bearing path
// munge that resume detection, gap-fill, and transcript listing all depend on.
// Exposed so a contract test and the doctor drift probe can verify amux's copy of
// the convention against Claude's actual on-disk layout (see MungeDrift).
func ProjectDirName(cwd string) string { return munge(cwd) }

// MungeDrift detects divergence between Claude Code's project-dir naming scheme
// and amux's copy of it: for every discovered transcript whose originating cwd we
// can read, it flags any whose project-dir name isn't derivable from that cwd (or
// any ancestor of it) by amux's path munge. A mismatch may mean the naming
// convention changed or the transcript moved; resume and capture may be affected.
//
// The ancestor allowance matters: amux launches an agent in a dir and the agent
// may cd into a repo worktree beneath it, so Claude's project dir (keyed to the
// launch cwd) is munge(cwd) or munge of an ancestor — that's a normal cwd shift,
// not scheme drift, and must not be flagged. Transcripts with an unreadable cwd
// are skipped.
func MungeDrift() []string { return User().MungeDrift() }

// MungeDrift is the drift probe over this home's transcripts (see the
// package-level MungeDrift).
func (h Home) MungeDrift() []string {
	var out []string
	for _, s := range h.ListSessions() {
		if s.Cwd == "" || s.Project == "" {
			continue
		}
		if !mungeMatchesAncestor(s.Cwd, s.Project) {
			out = append(out, fmt.Sprintf("session %s: transcript folder does not match its working directory\n      cwd: %s\n      transcript: %s", s.ID, s.Cwd, s.Path))
		}
	}
	return out
}

// mungeMatchesAncestor reports whether project equals munge(cwd) or munge of any
// ancestor directory of cwd — i.e. whether the path conversion still explains
// where Claude stored the transcript, allowing for amux's launch-dir-vs-recorded-cwd
// shift.
func mungeMatchesAncestor(cwd, project string) bool {
	for p := cwd; ; {
		if munge(p) == project {
			return true
		}
		parent := filepath.Dir(p)
		if parent == p {
			return false
		}
		p = parent
	}
}

// sessionPresent reports whether uuid's session is resumable on disk for cwd —
// meaning an actual transcript exists. Claude Code writes it as
// <projects>/<munge(cwd)>/<uuid>.jsonl.
//
// A bare <uuid>/ directory (Claude's per-session working area, holding e.g.
// subagents/) does NOT count: it can outlive the transcript when the agent is
// killed before flushing, and `claude --resume` on such a session fails outright
// ("No conversation found") — which would leave the agent unable to open at all
// instead of falling back to a fresh start. So we require the transcript itself:
// the <uuid>.jsonl file, or a .jsonl inside the <uuid>/ working dir.
func (h Home) sessionPresent(cwd, uuid string) bool {
	base := filepath.Join(h.ProjectsRoot(), munge(cwd), uuid)
	if fi, err := os.Stat(base + ".jsonl"); err == nil && !fi.IsDir() {
		return true
	}
	return dirHasTranscript(base)
}

// dirHasTranscript reports whether dir directly contains a .jsonl transcript.
// Only the immediate entries are considered — a subagents/ subdir with its own
// .jsonl files is not the session's own transcript and must not count.
func dirHasTranscript(dir string) bool {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range ents {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl") {
			return true
		}
	}
	return false
}

// TranscriptPath returns the path where Claude Code stores uuid's transcript for
// cwd: <projects>/<munge(cwd)>/<uuid>.jsonl. It routes the munge convention
// through this package so gap-fill (restoring a captured backup into the path
// Claude expects) stays consistent with resume detection (sessionPresent), which
// reads the very same location.
func TranscriptPath(cwd, uuid string) string { return User().TranscriptPath(cwd, uuid) }

// TranscriptPath is the transcript path for uuid under cwd in this home.
func (h Home) TranscriptPath(cwd, uuid string) string {
	return filepath.Join(h.ProjectsRoot(), munge(cwd), uuid+".jsonl")
}

// ProjectDir is the directory this home keeps cwd's transcripts (and their
// per-session working areas) in: <projects>/<munge(cwd)>.
func (h Home) ProjectDir(cwd string) string {
	return filepath.Join(h.ProjectsRoot(), munge(cwd))
}

// SessionExists reports whether a saved session with uuid exists for cwd.
func SessionExists(cwd, uuid string) bool { return User().SessionExists(cwd, uuid) }

// SessionExists reports whether uuid's transcript for cwd exists in this home.
func (h Home) SessionExists(cwd, uuid string) bool {
	if uuid == "" {
		return false
	}
	return h.sessionPresent(cwd, uuid)
}

// FindSession looks for uuid's transcript under each candidate cwd in order and
// returns the first cwd it lives under. Callers launch `claude --resume` with
// that cwd so Claude's own path munge lands on the same project dir where the
// transcript was written — necessary because amux's working-dir convention has
// changed over time, so a session pinned under one convention can have its
// transcript stored under another. ok is false if no candidate has it.
func FindSession(uuid string, cwds ...string) (cwd string, ok bool) {
	return User().FindSession(uuid, cwds...)
}

// FindSession is the resume lookup within this home (see the package-level
// FindSession).
func (h Home) FindSession(uuid string, cwds ...string) (cwd string, ok bool) {
	if uuid == "" {
		return "", false
	}
	for _, c := range cwds {
		if h.sessionPresent(c, uuid) {
			return c, true
		}
	}
	return "", false
}

// FindSessionRooted looks up a private transcript through a pinned session
// root, rejecting aliases instead of following them during host preparation.
func (h Home) FindSessionRooted(root *hostprep.Root, uuid string, cwds ...string) (cwd string, ok bool, err error) {
	if uuid == "" {
		return "", false, nil
	}
	for _, candidate := range cwds {
		present, err := h.sessionPresentRooted(root, candidate, uuid)
		if err != nil {
			return "", false, err
		}
		if present {
			return candidate, true, nil
		}
	}
	return "", false, nil
}

func (h Home) sessionPresentRooted(root *hostprep.Root, cwd, uuid string) (bool, error) {
	base, err := root.Rel(filepath.Join(h.ProjectsRoot(), munge(cwd), uuid))
	if err != nil {
		return false, err
	}
	if _, err := root.StatFile(base + ".jsonl"); err == nil {
		return true, nil
	} else if hostprep.IsUnsafe(err) {
		return false, err
	}
	ents, err := root.ReadDir(base)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		if _, err := root.StatFile(filepath.Join(base, e.Name())); err == nil {
			return true, nil
		} else if hostprep.IsUnsafe(err) {
			return false, err
		}
	}
	return false, nil
}

// AnySession reports whether cwd has any saved Claude session transcript.
func AnySession(cwd string) bool { return User().AnySession(cwd) }

// AnySession reports whether cwd has any saved transcript in this home.
func (h Home) AnySession(cwd string) bool {
	ents, err := os.ReadDir(h.ProjectDir(cwd))
	if err != nil {
		return false
	}
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".jsonl") {
			return true
		}
	}
	return false
}

// AnySessionRooted is AnySession for a private session home.
func (h Home) AnySessionRooted(root *hostprep.Root, cwd string) (bool, error) {
	dir, err := root.Rel(h.ProjectDir(cwd))
	if err != nil {
		return false, err
	}
	ents, err := root.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		if _, err := root.StatFile(filepath.Join(dir, e.Name())); err == nil {
			return true, nil
		} else if hostprep.IsUnsafe(err) {
			return false, err
		}
	}
	return false, nil
}

// SessionInfo describes one saved Claude Code session transcript discovered
// under the projects root: its session id, the working directory it ran in, the
// transcript path, and file metadata. It's what `amux agent sessions` reports so
// an agent can reason across every conversation on the machine without needing
// to know Claude Code's project-dir munge convention.
type SessionInfo struct {
	ID       string    `json:"id"`       // Claude session UUID (the transcript's base name)
	Cwd      string    `json:"cwd"`      // originating working dir, read from the transcript (best-effort)
	Project  string    `json:"project"`  // Claude Code's munged project-dir name (always present)
	Path     string    `json:"path"`     // absolute path to the .jsonl transcript
	Size     int64     `json:"size"`     // transcript size in bytes
	Modified time.Time `json:"modified"` // transcript mtime (proxy for last activity)
}

// ListSessions enumerates every Claude Code session transcript across all
// projects under the projects root, most-recently-modified first. It's
// best-effort: unreadable project dirs and files are skipped rather than failing
// the whole listing, so an agent always gets whatever is readable. Only the
// per-project top-level <uuid>.jsonl transcripts are reported (mirroring
// AnySession) — a session's subagents/ working area is not itself a session.
func ListSessions() []SessionInfo { return User().ListSessions() }

// ListSessions enumerates this home's transcripts, most recent first.
func (h Home) ListSessions() []SessionInfo {
	root, err := hostprep.OpenAbsolute(h.ProjectsRoot())
	if err != nil {
		return nil
	}
	defer root.Close()
	projects, err := root.ReadDir(".")
	if err != nil {
		return nil
	}
	scan := transcriptCwds.Begin(h.ProjectsRoot())
	defer scan.Commit()
	var out []SessionInfo
	for _, p := range projects {
		if !p.IsDir() {
			continue
		}
		ents, err := root.ReadDir(p.Name())
		if err != nil {
			continue
		}
		for _, e := range ents {
			if !strings.HasSuffix(e.Name(), ".jsonl") {
				continue
			}
			rel := filepath.Join(p.Name(), e.Name())
			f, err := root.OpenFile(rel)
			if err != nil {
				continue
			}
			fi, err := f.Stat()
			if err != nil {
				f.Close()
				continue
			}
			cwd := scan.Value(rel, fi, transcriptCwdLimit, func() string {
				return transcriptCwdReader(io.LimitReader(f, transcriptCwdLimit))
			})
			f.Close()
			out = append(out, SessionInfo{
				ID: strings.TrimSuffix(e.Name(), ".jsonl"), Cwd: cwd,
				Project: p.Name(), Path: filepath.Join(h.ProjectsRoot(), rel),
				Size: fi.Size(), Modified: fi.ModTime(),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Modified.After(out[j].Modified)
	})
	return out
}

// transcriptCwds remembers each transcript's cwd across listings: discovery
// runs on every `amux agent sessions` page, and re-parsing the prefix of every
// conversation on the host made each call take tens of seconds.
var transcriptCwds prefixcache.Cache

const transcriptCwdLimit = 1 << 20

// transcriptCwd reads the originating working directory from a transcript's
// first record that carries one. Claude Code stamps its JSONL lines with the
// session's cwd; we return "" if it can't be read (the munge is lossy, so the
// caller falls back to the project-dir name for display).
func transcriptCwd(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	return transcriptCwdReader(f)
}

func transcriptCwdReader(r io.Reader) string {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024) // transcript lines can be large
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var rec struct {
			Cwd string `json:"cwd"`
		}
		if json.Unmarshal(line, &rec) == nil && rec.Cwd != "" {
			return rec.Cwd
		}
	}
	return ""
}

// ConfigPath is the user home's .claude.json (~/.claude.json, or inside
// CLAUDE_CONFIG_DIR when set).
func ConfigPath() string { return User().ConfigPath() }

// PreferredModel returns the user's configured Claude Code model (the top-level
// "model" key in ~/.claude.json), or "" if unset or unreadable. amux uses it as
// the rational default when interactively configuring a new agent, so the user
// doesn't have to retype their usual model every time. Best-effort — callers
// treat "" as "let Claude pick its own default".
func PreferredModel() string { return User().PreferredModel() }

// PreferredModel is the "model" key of this home's .claude.json, or "".
func (h Home) PreferredModel() string {
	b, err := os.ReadFile(h.ConfigPath())
	if err != nil {
		return ""
	}
	var root struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(b, &root) != nil {
		return ""
	}
	return strings.TrimSpace(root.Model)
}

// AdditionalModels returns the models Claude Code has cached as selectable for
// this account beyond its built-in aliases — the "additionalModelOptionsCache"
// entries of this home's .claude.json (a preview or org-enabled model Claude
// learned of from the API, e.g. a full model id with a context-window suffix),
// in Claude's own order, without blanks or duplicates. nil when none are cached
// or the file is unreadable: best-effort, since Claude owns the key.
func (h Home) AdditionalModels() []string {
	b, err := os.ReadFile(h.ConfigPath())
	if err != nil {
		return nil
	}
	var root struct {
		Options []struct {
			Value string `json:"value"`
		} `json:"additionalModelOptionsCache"`
	}
	if json.Unmarshal(b, &root) != nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, o := range root.Options {
		if v := strings.TrimSpace(o.Value); v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// TrustDir marks dir as trusted in ~/.claude.json. Best-effort: on any error the
// caller should proceed (Claude will just show the trust dialog once). The whole
// file is round-tripped with json.Number so large integer fields aren't mangled,
// and written atomically so a concurrent Claude process never sees a partial file.
func TrustDir(dir string) error { return User().TrustDir(dir) }

// TrustDir marks dir as trusted in this home's .claude.json (see the
// package-level TrustDir).
func (h Home) TrustDir(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	mu.Lock()
	defer mu.Unlock()

	path := h.ConfigPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	root := map[string]any{}
	if b, err := os.ReadFile(path); err == nil {
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		_ = dec.Decode(&root)
	}

	projects, ok := root["projects"].(map[string]any)
	if !ok || projects == nil {
		projects = map[string]any{}
		root["projects"] = projects
	}
	entry, ok := projects[abs].(map[string]any)
	if !ok || entry == nil {
		entry = map[string]any{}
		projects[abs] = entry
	}
	if t, _ := entry["hasTrustDialogAccepted"].(bool); t {
		return nil // already trusted; don't rewrite
	}
	entry["hasTrustDialogAccepted"] = true

	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".amux.tmp"
	if err := os.WriteFile(tmp, out, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// TrustDirRooted is TrustDir for a private session home. It refuses unsafe
// final aliases and publishes through the pinned session root.
func (h Home) TrustDirRooted(session *hostprep.Root, dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	path, err := session.Rel(h.ConfigPath())
	if err != nil {
		return err
	}
	mu.Lock()
	defer mu.Unlock()

	root := map[string]any{}
	if b, err := session.ReadFile(path); err == nil {
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		_ = dec.Decode(&root)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	projects, ok := root["projects"].(map[string]any)
	if !ok || projects == nil {
		projects = map[string]any{}
		root["projects"] = projects
	}
	entry, ok := projects[abs].(map[string]any)
	if !ok || entry == nil {
		entry = map[string]any{}
		projects[abs] = entry
	}
	if trusted, _ := entry["hasTrustDialogAccepted"].(bool); trusted {
		return nil
	}
	entry["hasTrustDialogAccepted"] = true
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	return session.AtomicWrite(path, out, 0o600)
}

// SettingsPath is the user home's settings.json (honoring CLAUDE_CONFIG_DIR).
// This is where hook configuration lives — distinct from ConfigPath's .claude.json.
func SettingsPath() string { return User().SettingsPath() }

// hookEvents maps each Claude Code hook event amux listens on to the activity
// state it implies. Driven by hooks rather than by scraping the transcript or
// pane, this is the authoritative source of an agent's status.
//
// "waiting" means blocked on the user, never merely idle: it is the attention
// chip, and a coordinator's rollup and the phone both read it as "needs you".
var hookEvents = []struct{ event, matcher, state string }{
	{"SessionStart", "", core.StateReady},       // launched, no turn yet
	{"UserPromptSubmit", "", core.StateRunning}, // a turn began
	// AskUserQuestion draws a selector in place of the composer until the user
	// answers: blocked on the user. Claude documents PreToolUse as firing for
	// it; PostToolUse (below) clears it once answered.
	{"PreToolUse", QuestionTool, core.StateWaiting},
	// A tool finished, so the turn is running again: this clears "waiting"
	// after an approved permission prompt or answered question, and restores
	// "running" mid-turn if the UserPromptSubmit report was lost (e.g. a
	// member's first turn, whose hooks fire before its mailbox is served).
	{"PostToolUse", "", core.StateRunning},
	// A prompt the user must answer. Claude also fires Notification for notices
	// that are not prompts — above all the idle reminder a minute after every
	// finished turn — so `amux agent hook` reports only the ones
	// ClassifyNotification calls blocking.
	{"Notification", "", core.StateWaiting},
	{"Stop", "", core.StateReady},      // finished the turn
	{"SessionEnd", "", core.StateIdle}, // agent exited
}

// QuestionTool is Claude Code's tool for asking the user a structured question.
const QuestionTool = "AskUserQuestion"

// HookEventMatcher returns the matcher amux installs its status hook for event
// with ("" matches everything).
func HookEventMatcher(event string) string {
	for _, he := range hookEvents {
		if he.event == event {
			return he.matcher
		}
	}
	return ""
}

// HookEventState returns the activity state a Claude Code hook event implies, and
// whether amux listens on that event. This is the authoritative status contract
// (Claude runs `amux agent hook <state>` on each event); exposed so a contract
// test pins the mapping and catches an upstream rename of a hook event.
func HookEventState(event string) (state string, ok bool) {
	for _, he := range hookEvents {
		if he.event == event {
			return he.state, true
		}
	}
	return "", false
}

// HookEventNames returns, in order, the Claude hook events amux maps to a state.
func HookEventNames() []string {
	out := make([]string, len(hookEvents))
	for i, he := range hookEvents {
		out[i] = he.event
	}
	return out
}

// HookPayload is the JSON Claude Code pipes to amux's hook commands on stdin — the
// load-bearing hook wire shape. Identity, cwd, and transcript path are retained
// for compatibility but ignored as authority; activity uses only the configured
// state, capture uses the event name, and permission diagnostics use tool/input.
// Defined here (the Claude surface) and consumed by the
// `amux agent hook`/`capture`/`permission` handlers, so a contract test can pin
// the field names against a recorded payload.
type HookPayload struct {
	SessionID      string `json:"session_id"`
	Cwd            string `json:"cwd"`
	TranscriptPath string `json:"transcript_path"`
	HookEventName  string `json:"hook_event_name"`
	// ToolName/ToolInput are carried by the tool events (PermissionRequest,
	// PostToolUse, PermissionDenied) and empty on the rest.
	ToolName  string          `json:"tool_name"`
	ToolInput json.RawMessage `json:"tool_input"`
	// ToolUseID names the tool call on the tool events (the question hold
	// binds its answer to it).
	ToolUseID string `json:"tool_use_id"`
	// NotificationType and Message are carried by the Notification event:
	// permission_prompt, idle_prompt, auth_success, elicitation_dialog, ...
	NotificationType string `json:"notification_type"`
	Message          string `json:"message"`
}

// Claude Code's Notification types: the hook's notification_type field, also
// its matcher values (https://code.claude.com/docs/en/hooks, Notification).
//
// blockingNotifications are prompts the agent cannot get past without the user.
var blockingNotifications = map[string]bool{
	"permission_prompt":      true, // a tool or network permission dialog is up
	"elicitation_dialog":     true, // an MCP server asks the user for input
	"elicitation_url_dialog": true, // an MCP server asks the user to open a URL
	"agent_needs_input":      true, // a teammate needs the user's input
}

// ignoredNotifications are documented notices that are not prompts: the state
// stands. idle_prompt is the reminder Claude sends ~60s after a finished turn
// that the user has not answered — the agent is idle, not blocked.
var ignoredNotifications = map[string]bool{
	"idle_prompt":                true,
	"auth_success":               true,
	"auth_storage_failure":       true,
	"elicitation_complete":       true,
	"elicitation_response":       true,
	"agent_completed":            true,
	"quota_auto_resume_fired":    true,
	"quota_auto_resume_stale":    true,
	"quota_auto_resume_disabled": true,
	"plugin_notification":        true,
}

// Legacy Notification messages, for a Claude Code whose payload predates
// notification_type. Those versions fired Notification only for a permission
// prompt ("Claude needs your permission to use Bash") and the idle reminder.
const (
	legacyIdleMessage       = "Claude is waiting for your input"
	legacyPermissionMessage = "Claude needs your permission"
)

// NotificationClass is how amux reads one Notification hook.
type NotificationClass int

const (
	// NotificationIgnored is a known notice that is not a prompt (the idle
	// reminder, a login): the agent's state stands.
	NotificationIgnored NotificationClass = iota
	// NotificationBlocking is a prompt the agent is blocked on: waiting.
	NotificationBlocking
	// NotificationUnrecognized is a type (or legacy message) amux does not
	// know. It leaves the state alone — a false "waiting" tells the user they
	// are needed when they are not, while a real permission or question dialog
	// still reports waiting through PermissionRequest — and the hook reports
	// it to the daemon log so a new type gets classified.
	NotificationUnrecognized
)

// ClassifyNotification decides what a Notification hook means for the agent's
// state. "waiting" means blocked on the user, so only a prompt (permission,
// elicitation, a teammate needing input) is waiting. Claude Code also fires
// Notification for its idle reminder about a minute after every finished turn;
// reporting that as waiting flipped every idle agent — and the coordinator
// above it — to the attention chip. With no notification_type (an older Claude
// Code) the message decides: the permission text is waiting, the idle text is
// ignored, anything else is unrecognized.
func ClassifyNotification(p HookPayload) NotificationClass {
	t := strings.TrimSpace(p.NotificationType)
	switch {
	case blockingNotifications[t]:
		return NotificationBlocking
	case ignoredNotifications[t]:
		return NotificationIgnored
	case t == "":
		msg := strings.TrimSpace(p.Message)
		switch {
		case strings.HasPrefix(msg, legacyPermissionMessage):
			return NotificationBlocking
		case msg == legacyIdleMessage:
			return NotificationIgnored
		}
	}
	return NotificationUnrecognized
}

// NotificationNeedsUser reports whether a Notification hook implies waiting.
func NotificationNeedsUser(p HookPayload) bool {
	return ClassifyNotification(p) == NotificationBlocking
}

// StatusLinePayload is the subset of Claude Code's status-line JSON amux needs.
// Unlike ordinary hook payloads, model.id is the live selection and changes
// immediately after `/model`.
type StatusLinePayload struct {
	RateLimits json.RawMessage `json:"rate_limits"`
	SessionID  string          `json:"session_id"`
	Model      struct {
		ID string `json:"id"`
	} `json:"model"`
}

// permissionHooks maps each Claude Code hook event that appears to move a
// permission prompt's lifecycle to the diagnostic `amux agent permission`
// report it runs. Claude writes no prompt to its transcript, and these hooks are
// the entire historical producer. Because the session can fabricate the same
// report, the daemon keeps it outside runtimeevents and never treats it as
// answerable approval authority:
//
//   - PermissionRequest fires just before the prompt is drawn — the request opens.
//   - PostToolUse means the tool actually ran, so the prompt gating it was allowed.
//   - PermissionDenied is Claude's own event for a refused call.
//   - Stop / SessionEnd prove no prompt can still be up (the turn ended), so
//     anything still open is retired without claiming to know the answer.
//
// A Claude release that renames or drops one degrades diagnostic fidelity only.
// The contract test pins the set so drift is visible.
var permissionHooks = []struct{ event, verb string }{
	{"PermissionRequest", PermissionVerbRequest},
	{"PostToolUse", core.PermissionAllow},
	{"PermissionDenied", core.PermissionDeny},
	{"Stop", PermissionVerbClear},
	{"SessionEnd", PermissionVerbClear},
}

// The `amux agent permission` verbs that are not decisions: opening a request,
// and retiring whatever is still open.
const (
	PermissionVerbRequest = "request"
	PermissionVerbClear   = "clear"
)

// PermissionHookVerb returns the `amux agent permission` verb a Claude hook event
// runs, and whether amux listens on that event for permissions at all. Exposed so
// a contract test pins the mapping and catches an upstream rename.
func PermissionHookVerb(event string) (verb string, ok bool) {
	for _, ph := range permissionHooks {
		if ph.event == event {
			return ph.verb, true
		}
	}
	return "", false
}

// PermissionHookEvents returns, in order, the Claude hook events that drive the
// diagnostic permission observation journal.
func PermissionHookEvents() []string {
	out := make([]string, len(permissionHooks))
	for i, ph := range permissionHooks {
		out[i] = ph.event
	}
	return out
}

// SummarizeToolInput reduces a tool's input to the one line a permission card
// shows as the action being asked for — the command, the path, the query. It
// falls back to the raw JSON rather than an empty string, so a tool amux does not
// know still says something about what it wants to do.
func SummarizeToolInput(input json.RawMessage) string {
	if len(input) == 0 {
		return ""
	}
	var generic map[string]any
	if err := json.Unmarshal(input, &generic); err != nil {
		return ""
	}
	for _, k := range []string{"command", "file_path", "path", "pattern", "query", "url", "prompt", "description"} {
		if v, ok := generic[k].(string); ok && v != "" {
			return v
		}
	}
	return string(input)
}

// captureEvents are the hook events on which amux snapshots the conversation
// transcript (`amux agent capture`). They span turn start, every tool boundary,
// subagent completion, compaction, and turn/session end, so a durable copy exists
// even if the agent is killed mid-turn — the case the "restarting" bug loses.
// Distinct from hookEvents, which drive activity state.
var captureEvents = []string{
	"UserPromptSubmit", "PostToolUse", "SubagentStop", "Stop", "PreCompact", "SessionEnd",
}

// CaptureHookEvent reports whether event is a Claude hook on which amux takes a
// transcript snapshot. The daemon uses the same closed set when validating an
// authenticated capture report.
func CaptureHookEvent(event string) bool {
	for _, candidate := range captureEvents {
		if event == candidate {
			return true
		}
	}
	return false
}

// ProjectSettingsLocalPath is the per-directory Claude Code settings file amux
// writes an agent's status hooks into: <dir>/.claude/settings.local.json. amux
// installs hooks here — scoped to each agent's own directory — rather than in the
// user-wide settings.json, so a stale entry can never break every session at once
// (the failure mode of the old global install). settings.local.json is the local
// scope: Claude merges its hooks with the user's, and by convention it's the
// personal/uncommitted file (amux also git-excludes it; see wsops.AgentCommand).
func ProjectSettingsLocalPath(dir string) string {
	return filepath.Join(dir, ".claude", "settings.local.json")
}

// InstallHooksIn points Claude Code's status hooks at amuxPath ("amux agent hook
// <state>") for the agent whose launch directory is dir, writing them into that
// dir's settings.local.json. Because Claude loads settings only from the launch
// directory (never a parent), dir must be the agent's actual cwd. Idempotent and
// preserves any non-amux hooks. Best-effort — callers proceed on error (status
// just falls back to "unknown").
func InstallHooksIn(dir, homeDir, amuxPath string) error {
	mu.Lock()
	defer mu.Unlock()
	return writeHooks(ProjectSettingsLocalPath(dir), dir, homeDir, amuxPath)
}

// InstallHooksInRooted installs per-project hooks through a pinned session
// root. Both the file being preserved and inherited private-home settings are
// read without following destination aliases. goal also installs the goal-mode
// hooks (see goalHooks) for a Claude workgroup coordinator; without it
// any goal hooks from an earlier install are removed with the other amux groups.
func InstallHooksInRooted(session *hostprep.Root, dir, homeDir, amuxPath string, goal bool) error {
	settingsRel, err := session.Rel(ProjectSettingsLocalPath(dir))
	if err != nil {
		return err
	}
	mu.Lock()
	defer mu.Unlock()
	root := map[string]any{}
	if b, err := session.ReadFile(settingsRel); err == nil {
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		_ = dec.Decode(&root)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	inherited, err := inheritedStatusLineRooted(session, dir, homeDir)
	if err != nil {
		return err
	}
	out, err := encodeHooks(root, amuxPath, inherited, goal)
	if err != nil {
		return err
	}
	return session.AtomicWrite(settingsRel, out, 0o644)
}

// writeHooks installs amux's status + capture hook groups into the settings.json
// at settingsPath, pointed at amuxPath. It reads any existing file, replaces
// amux's own hook groups (so a moved binary or changed event set is corrected)
// while leaving other hooks untouched, and writes the result back atomically.
func writeHooks(settingsPath, projectDir, homeDir, amuxPath string) error {
	path := settingsPath
	root := map[string]any{}
	if b, err := os.ReadFile(path); err == nil {
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		_ = dec.Decode(&root)
	}

	out, err := encodeHooks(root, amuxPath, inheritedStatusLine(projectDir, homeDir), false)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".amux.tmp"
	if err := os.WriteFile(tmp, out, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// goalHooks maps each Claude hook event goal mode listens on to the
// `amux agent goal` subcommand it runs (internal/claudegoal): UserPromptSubmit
// establishes the user's task as the goal, and Stop continues an active goal.
// The goal Stop hook also reports the turn's activity itself — ready when the
// turn really ends, running when it continues — so it replaces the plain Stop
// status hook rather than racing it (Claude runs one event's hooks in parallel).
var goalHooks = []struct{ event, sub string }{
	{"UserPromptSubmit", "prompt"},
	{"Stop", "stop"},
}

// GoalHookCommand returns the `amux agent goal` subcommand goal mode runs on a
// Claude hook event, and whether goal mode listens on that event. Exposed so a
// contract test pins the mapping.
func GoalHookCommand(event string) (sub string, ok bool) {
	for _, gh := range goalHooks {
		if gh.event == event {
			return gh.sub, true
		}
	}
	return "", false
}

// Observation hooks (status, capture, permission diagnostics) only report to
// the daemon; nothing Claude does depends on their outcome. They run async so a
// busy daemon can never stall a prompt, tool call or turn end, and are killed
// after observationHookTimeout so a wedged report cannot accumulate processes.
// Goal hooks stay blocking: their stdout is the continuation decision.
const observationHookTimeout = 15 // seconds

// QuestionHoldHookTimeout is the Claude hook timeout (seconds) of the
// question hold (docs/question-prompts.md §4.1): the blocking PreToolUse hook
// that holds an AskUserQuestion for an answer from any amux surface. The
// daemon releases the hold well before it (QuestionHoldMargin), so Claude
// never kills the hook; the hook also stops on its own deadline.
const QuestionHoldHookTimeout = 1800

// QuestionHoldMargin is how long before a timeout (the hook's, or the user's
// askUserQuestionTimeout) the hold is released to the pane.
const QuestionHoldMargin = 60 * time.Second

// questionHoldCommand marks the hold hook (blocking, long timeout).
const questionHoldCommand = " agent question hold"

func hookCommand(cmd string) map[string]any {
	h := map[string]any{"type": "command", "command": cmd}
	if strings.Contains(cmd, questionHoldCommand) {
		// Blocking: its stdout answers the AskUserQuestion call.
		h["timeout"] = QuestionHoldHookTimeout
		return h
	}
	if !strings.Contains(cmd, " agent goal ") {
		h["async"] = true
		h["timeout"] = observationHookTimeout
	}
	return h
}

func encodeHooks(root map[string]any, amuxPath string, inherited map[string]any, goal bool) ([]byte, error) {
	hooks, ok := root["hooks"].(map[string]any)
	if !ok || hooks == nil {
		hooks = map[string]any{}
		root["hooks"] = hooks
	}
	// Build the amux commands per event: the status hook (activity state), the
	// transcript-snapshot hook on the capture events, and the diagnostic
	// permission-observation hook on prompt lifecycle events. Some events (Stop,
	// SessionEnd, UserPromptSubmit, PostToolUse) get more than one.
	amuxCmds := map[string][]string{}
	matchers := map[string]string{} // status-hook command -> its matcher
	for _, he := range hookEvents {
		if goal && he.event == "Stop" {
			continue // the goal Stop hook reports this event's activity itself
		}
		cmd := amuxPath + " agent hook " + he.state
		amuxCmds[he.event] = append(amuxCmds[he.event], cmd)
		if he.matcher != "" {
			matchers[he.event+"\x00"+cmd] = he.matcher
		}
	}
	if goal {
		for _, gh := range goalHooks {
			amuxCmds[gh.event] = append(amuxCmds[gh.event], amuxPath+" agent goal "+gh.sub+" --hook")
		}
	}
	for _, ev := range captureEvents {
		amuxCmds[ev] = append(amuxCmds[ev], amuxPath+" agent capture --hook")
	}
	// The question hold: a blocking PreToolUse hook on AskUserQuestion. It is
	// always installed; the daemon releases at once when the user turned it
	// off (questions.claude_hold), and the hook fails open to Claude's dialog.
	holdCmd := amuxPath + questionHoldCommand
	amuxCmds["PreToolUse"] = append(amuxCmds["PreToolUse"], holdCmd)
	matchers["PreToolUse\x00"+holdCmd] = QuestionTool
	for _, ph := range permissionHooks {
		amuxCmds[ph.event] = append(amuxCmds[ph.event], amuxPath+" agent permission "+ph.verb+" --hook")
	}
	events := make([]string, 0, len(amuxCmds))
	for ev := range amuxCmds {
		events = append(events, ev)
	}
	sort.Strings(events) // stable settings.json output

	for _, event := range events {
		var groups []any
		if existing, ok := hooks[event].([]any); ok {
			for _, g := range existing {
				if !isAmuxHookGroup(g) { // keep the user's own hooks; drop old amux ones
					groups = append(groups, g)
				}
			}
		}
		for _, cmd := range amuxCmds[event] {
			group := map[string]any{"hooks": []any{hookCommand(cmd)}}
			if m := matchers[event+"\x00"+cmd]; m != "" {
				group["matcher"] = m
			}
			groups = append(groups, group)
		}
		hooks[event] = groups
	}

	installModelStatusLine(root, inherited, amuxPath)

	// Default Claude to the fullscreen TUI renderer. It draws on the alternate
	// screen and handles mouse-wheel scrolling; the default inline renderer does
	// not, and inside an amux mirror pane (which forwards raw wheel events to a
	// mouse-tracking child) that means the agent tab can't be scrolled at all.
	// Set only when unset so a deliberate `/tui default` choice in this file wins.
	if _, ok := root["tui"]; !ok {
		root["tui"] = "fullscreen"
	}

	return json.MarshalIndent(root, "", "  ")
}

const modelStatusLineMarker = " agent model --statusline"

// installModelStatusLine wraps the user's effective status-line command so amux
// can observe the current model without changing what Claude renders. Project-
// local settings have highest precedence, so inherited project/user status lines
// must be forwarded explicitly. Reinstall unwraps our old command first, avoiding
// wrapper nesting when the amux binary path changes.
func installModelStatusLine(root map[string]any, inherited map[string]any, amuxPath string) {
	status, _ := root["statusLine"].(map[string]any)
	if status == nil {
		status = inherited
	}
	if status == nil {
		status = map[string]any{}
	}
	command, _ := status["command"].(string)
	if downstream, ok := unwrapModelStatusLine(command); ok {
		command = downstream
	}
	wrapper := amuxPath + modelStatusLineMarker
	if strings.TrimSpace(command) != "" {
		wrapper += " --forward-base64=" + base64.RawURLEncoding.EncodeToString([]byte(command))
	}
	status["type"] = "command"
	status["command"] = wrapper
	root["statusLine"] = status
}

func inheritedStatusLineRooted(session *hostprep.Root, projectDir, homeDir string) (map[string]any, error) {
	for _, path := range []string{
		filepath.Join(projectDir, ".claude", "settings.json"),
		filepath.Join(homeDir, "settings.local.json"),
		filepath.Join(homeDir, "settings.json"),
	} {
		rel, err := session.Rel(path)
		if err != nil {
			return nil, err
		}
		b, err := session.ReadFile(rel)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var cfg map[string]any
		if json.Unmarshal(b, &cfg) != nil {
			continue
		}
		status, _ := cfg["statusLine"].(map[string]any)
		if command, _ := status["command"].(string); strings.TrimSpace(command) != "" {
			copy := make(map[string]any, len(status))
			for k, v := range status {
				copy[k] = v
			}
			return copy, nil
		}
	}
	return nil, nil
}

func inheritedStatusLine(projectDir, homeDir string) map[string]any {
	for _, path := range []string{
		filepath.Join(projectDir, ".claude", "settings.json"),
		filepath.Join(homeDir, "settings.local.json"),
		filepath.Join(homeDir, "settings.json"),
	} {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var cfg map[string]any
		if json.Unmarshal(b, &cfg) != nil {
			continue
		}
		status, _ := cfg["statusLine"].(map[string]any)
		if command, _ := status["command"].(string); strings.TrimSpace(command) != "" {
			copy := make(map[string]any, len(status))
			for k, v := range status {
				copy[k] = v
			}
			return copy
		}
	}
	return nil
}

func unwrapModelStatusLine(command string) (string, bool) {
	i := strings.Index(command, modelStatusLineMarker)
	if i < 0 {
		return "", false
	}
	for _, field := range strings.Fields(command[i+len(modelStatusLineMarker):]) {
		if encoded, ok := strings.CutPrefix(field, "--forward-base64="); ok {
			decoded, err := base64.RawURLEncoding.DecodeString(encoded)
			if err == nil {
				return string(decoded), true
			}
		}
	}
	return "", true
}

// UninstallHooks removes amux's status/capture hook groups from Claude Code's
// *user* settings.json. amux used to install its hooks there globally, pinned to
// the running binary's path — which broke every session at once once that binary
// (often a per-session dev build) vanished. Hooks now live per-agent (see
// InstallHooksIn), so this strips the stale global entries, dropping any event
// key and the hooks map itself once they're emptied. Idempotent: it writes
// nothing when there's nothing of amux's to remove. Best-effort — callers
// proceed on error.
func UninstallHooks() error {
	mu.Lock()
	defer mu.Unlock()

	path := SettingsPath()
	b, err := os.ReadFile(path)
	if err != nil {
		return nil // no user settings — nothing to clean
	}
	root := map[string]any{}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&root); err != nil {
		return err
	}
	hooks, ok := root["hooks"].(map[string]any)
	if !ok || hooks == nil {
		return nil
	}
	changed := false
	for event, v := range hooks {
		groups, ok := v.([]any)
		if !ok {
			continue
		}
		kept := make([]any, 0, len(groups))
		for _, g := range groups {
			if isAmuxHookGroup(g) {
				changed = true
				continue
			}
			kept = append(kept, g)
		}
		if len(kept) == 0 {
			delete(hooks, event) // drop the now-empty event rather than leave "Stop": []
		} else {
			hooks[event] = kept
		}
	}
	if !changed {
		return nil
	}
	if len(hooks) == 0 {
		delete(root, "hooks")
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".amux.tmp"
	if err := os.WriteFile(tmp, out, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// isAmuxHookGroup reports whether a hook group is one amux installed, recognized
// by an "amux … hook …" command — so reinstalling replaces it instead of
// stacking. The " hook " match covers both the current "amux agent hook <state>"
// form and the legacy "amux hook <state>" one, so old installs migrate cleanly.
func isAmuxHookGroup(g any) bool {
	m, ok := g.(map[string]any)
	if !ok {
		return false
	}
	hs, ok := m["hooks"].([]any)
	if !ok {
		return false
	}
	for _, h := range hs {
		hm, ok := h.(map[string]any)
		if !ok {
			continue
		}
		// Recognize both current forms — "amux agent hook <state>" and
		// "amux agent capture" — and the legacy "amux hook <state>", so a reinstall
		// replaces amux's own groups instead of stacking them.
		if cmd, _ := hm["command"].(string); strings.Contains(cmd, "amux") &&
			(strings.Contains(cmd, " agent ") || strings.Contains(cmd, " hook ")) {
			return true
		}
	}
	return false
}

// AskUserQuestionTimeout reads this home's askUserQuestionTimeout setting
// (60s, 5m, 10m, never; default never): how long Claude's own question
// dialog waits before auto-continuing. ok is false for never, unset or
// unreadable.
func (h Home) AskUserQuestionTimeout() (d time.Duration, ok bool) {
	b, err := os.ReadFile(h.SettingsPath())
	if err != nil {
		return 0, false
	}
	var s struct {
		Timeout string `json:"askUserQuestionTimeout"`
	}
	if json.Unmarshal(b, &s) != nil {
		return 0, false
	}
	v := strings.TrimSpace(s.Timeout)
	if v == "" || v == "never" {
		return 0, false
	}
	d, err = time.ParseDuration(v)
	return d, err == nil && d > 0
}
