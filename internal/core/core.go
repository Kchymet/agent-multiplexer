// Package core holds the shared types and constants used across amux:
// the normalized Session model, the daemon<->client wire protocol, and the
// well-known names/paths that pin everything to the daemon's engine.
package core

import (
	"encoding/json"

	"github.com/kchymet/agent-multiplexer/harnessproto"
)

// Session, the agent activity states, and the rail sections are the published
// wire subset: they live in the importable harnessproto module (the single source
// of truth the harness orchestrator imports instead of hand-mirroring) and are
// re-exported here so the rest of amux keeps referring to them as core.Session /
// core.State* / core.Section* unchanged.

// Session is a normalized agent session surfaced from any Source.
type Session = harnessproto.Session

// SessionCaps is the per-session control surface published alongside a Session
// (Session.Caps): the honest set of steering verbs the daemon can serve for it.
type SessionCaps = harnessproto.SessionCaps

// Agent activity states, surfaced in Session.State. They form an attention
// ladder: a blocked agent (waiting) wants the user more than a working one.
const (
	StateStopped = harnessproto.StateStopped // no live runtime (a prompt starts it)
	// StateIdle is the hook token for "runtime exited" (Claude SessionEnd) and the
	// legacy wire spelling of StateStopped; rows never publish it.
	StateIdle    = harnessproto.StateIdle
	StateReady   = harnessproto.StateReady   // live, turn finished, ready for the next message
	StateWaiting = harnessproto.StateWaiting // live, blocked on a prompt awaiting user input
	StateRunning = harnessproto.StateRunning // live and the agent has an active turn
	// StateUnknown is a live agent with no hook data yet (a session predating
	// the hooks, or one that hasn't fired its first event). Shown as "unknown":
	// live, without claiming a turn is in flight.
	StateUnknown = harnessproto.StateUnknown
	// SubStateSupervising refines a coordinator row (Session.SubState): it is
	// between turns while the members it dispatched are working.
	SubStateSupervising = harnessproto.SubStateSupervising
)

// IsStopped reports whether a state means no live runtime ("stopped", or the
// legacy "idle").
func IsStopped(state string) bool { return harnessproto.IsStopped(state) }

// Rail sections, top to bottom (Session.Section). The console is sectionless and
// pinned above them all.
const (
	SectionWorkgroups = harnessproto.SectionWorkgroups // cross-repo workgroups + nested agents
	SectionRepos      = harnessproto.SectionRepos      // tracked repository management homes
	SectionDetached   = harnessproto.SectionDetached   // Claude sessions amux didn't launch
	SectionArchived   = harnessproto.SectionArchived   // agents marked done/archived (reversible)
)

// Snapshot is the daemon -> client state push (one JSON object per line).
type Snapshot struct {
	Type      string    `json:"type"` // always "snapshot"
	Sessions  []Session `json:"sessions"`
	UpdatedAt int64     `json:"updatedAt"`
}

// Pane action verbs (Action.Action). Unlike the lifecycle verbs these are
// streamed per connection: the daemon attaches the connection to an engine-owned
// agent pane and routes its I/O. Detaching (PaneClose / disconnect) never stops
// the agent — only delete/archive do.
const (
	ActionPaneOpen   = "pane.open"   // start streaming a tab of an agent (ID=agent id, Tab, PaneID, Cols, Rows)
	ActionPaneInput  = "pane.input"  // forward input bytes to a pane (PaneID, Data)
	ActionPaneResize = "pane.resize" // resize a pane (PaneID, Cols, Rows)
	ActionPaneClose  = "pane.close"  // detach a pane (PaneID) — does not kill the agent
)

// Lifecycle verbs that aren't pane.* streaming. Most are handled by
// wsops.ApplyResult; "start" is engine-only (no store change): it launches an
// agent's process in the daemon's engine without attaching a UI, so a
// CLI-created session comes up running the way the TUI starts one on open.
const (
	ActionStart         = "start"   // ensure an agent's (or a root's agents') process is running (ID=agent or root id)
	ActionRestart       = "restart" // restart only the named agent, preserving its conversation (host only)
	ActionAccountManage = "account-manage"
	ActionAuthReload    = "auth-reload" // restart live Claude agents with the current login (conversations resume)
	// ActionCodexLogin starts (or, with Fields["cancel"]="true", cancels) the
	// daemon-owned central Codex ChatGPT login. Host only; poll QueryCodexAuth
	// for the authorization URL and the outcome.
	ActionCodexLogin = "codex-login"
	ActionQuery      = "query" // read a store-backed model over the socket (Query names it); the daemon replies with a Data frame
	// ActionSteer drives the agent *inside* a running session rather than the
	// session itself: send it a prompt, interject mid-turn, interrupt the turn, or
	// answer its permission prompt. ID is the agent id and Fields[SteerVerb] names
	// which (SteerPrompt|SteerInterject|SteerStop|SteerPermission). Like
	// ActionStart it is engine-only — it changes no store state, so daemon.handle
	// serves it and it never reaches wsops.
	ActionSteer = "steer"
)

// ActionSteer field keys and the verbs they carry. They mirror the published
// wire vocabulary (harnessproto's steering verbs and field keys) so the provider
// maps a session-action onto a core.Action without inventing a second spelling,
// and `amux do steer` speaks the same words as the remote orchestrator.
const (
	SteerVerb      = "verb"       // which steering verb (Steer* below)
	SteerText      = "text"       // prompt/interject: the text to deliver
	SteerDecision  = "decision"   // permission: SteerAllow | SteerDeny
	SteerRequestID = "request_id" // permission: the request the decision answers; a stale one is refused
	SteerReason    = "reason"     // permission: optional free-text rationale

	SteerGoalStatus    = "status"       // goal: active | paused | complete | clear
	SteerGoalObjective = "objective"    // goal: optional replacement objective
	SteerGoalBudget    = "token_budget" // goal: optional token budget (positive integer)

	SteerPrompt     = "prompt"     // deliver a new user turn
	SteerInterject  = "interject"  // deliver text while a turn is running
	SteerStop       = "stop"       // interrupt the turn without killing the session
	SteerPermission = "permission" // answer a pending permission prompt
	// SteerGoal controls a goal session's native goal explicitly (host/console
	// only): SteerGoalStatus active | paused | complete | clear, with an optional
	// SteerGoalObjective and SteerGoalBudget. Pausing and resuming here are the
	// user's decisions; ordinary prompts never override them.
	SteerGoal = "goal"
	// SteerAnswer answers a question form (harnessproto.VerbAnswer):
	// SteerRequestID names the queue entry, SteerAnswerField carries the
	// JSON-encoded harnessproto.FormAnswer. The daemon serves it as a queue
	// answer bound to this session.
	SteerAnswer      = "answer"
	SteerAnswerField = "answer"

	SteerAllow = "allow"
	SteerDeny  = "deny"
	// SteerAllowSession allows for the rest of the session
	// (harnessproto.DecisionAllowSession): structured Codex only.
	SteerAllowSession = "allow_session"
)

// Lifecycle action verbs (Action.Action values) — the control vocabulary the CLI,
// the TUI, the daemon, and the mux server all speak. Defined here, each with a
// descriptor (see actionDescriptors), so every dispatch path derives behavior
// from one table instead of re-deciding from raw strings and drifting — which
// they did: the CLI's archive once skipped the engine stop the TUI's performed.
const (
	ActionRefresh             = "refresh"               // re-poll only; no store change
	ActionSubscribe           = "subscribe"             // transport subscribe; a no-op in the store dispatch
	ActionDelete              = "delete"                // permanently remove a session (worktrees + branch)
	ActionKill                = "kill"                  // alias of delete
	ActionArchive             = "archive"               // TUI one-key toggle: archive⇄restore
	ActionSetArchived         = "set-archived"          // CLI explicit archive/unarchive (Fields["archived"]=="true")
	ActionMove                = "move"                  // re-parent an agent into another workgroup (Target)
	ActionHandoff             = "accept-handoff"        // authenticated service owner only
	ActionRename              = "rename"                // set a session's display name (Fields["name"])
	ActionRmRepo              = "rm-repo"               // stop tracking a repo
	ActionAgentSetRepos       = "agent-set-repos"       // re-scope an agent to exactly Fields["repos"]
	ActionCoordinatorSetRepos = "coordinator-set-repos" // host-only: replace a coordinator's repo grant ceiling
	ActionAddAgent            = "add-agent"             // add an agent to an existing workgroup
	ActionAddRepo             = "add-repo"              // track a new repo (Fields["source"])
	ActionNewWorkgroup        = "new-workgroup"         // create a workgroup (+ optional first agent); Fields["repos"] sets its repo ceiling
	ActionCreateWorkspace     = "create-workspace"      // CLI create: workgroup + optional default agent
)

// controlActions is the vocabulary a caller may drive from outside the UI —
// every lifecycle verb above plus "start" and "steer" (both engine-only). It is the single list
// behind the "valid actions" an unknown-verb error teaches, so the CLI and the
// daemon can never disagree about what `amux do` accepts. Order is the order we
// print: the everyday verbs first, then the create/attach ones. The pane.*
// streaming verbs and "query" are deliberately absent — they answer with frames
// a one-shot caller can't consume.
var controlActions = []string{
	ActionRefresh,
	ActionStart,
	ActionRestart,
	ActionAuthReload,
	ActionSteer,
	ActionHandoff,
	ActionRename,
	ActionMove,
	ActionArchive,
	ActionSetArchived,
	ActionDelete,
	ActionKill,
	ActionAddRepo,
	ActionRmRepo,
	ActionAgentSetRepos,
	ActionCoordinatorSetRepos,
	ActionAddAgent,
	ActionNewWorkgroup,
	ActionCreateWorkspace,
	ActionRaiseItem,
	ActionItemState,
	ActionEscalateItem,
	ActionQueueAnswer,
	ActionQueueDismiss,
	ActionQueueRelease,
}

// ControlActions returns the action verbs a caller may drive over the socket
// (`amux do <action>`), in print order. Callers get a copy, so an error message
// that annotates the list can't mutate the vocabulary.
func ControlActions() []string {
	out := make([]string, len(controlActions))
	copy(out, controlActions)
	return out
}

// KnownAction reports whether action is one of ControlActions().
func KnownAction(action string) bool {
	for _, a := range controlActions {
		if a == action {
			return true
		}
	}
	return false
}

// ActionDescriptor declares what a lifecycle verb does, so every dispatch path
// (daemon, mux server, CLI) reads one table instead of its own string switch.
type ActionDescriptor struct {
	// StopsEngine: applying this verb must stop the target's running process(es)
	// first — the daemon kills the engine instance, the mux server tears down the
	// agent's live panes — so a removed/archived session doesn't leak a PTY. For a
	// verb targeting a workgroup root the stop cascades to its agents. Unarchive
	// (also set-archived) targets an already-stopped session, so its stop is a
	// harmless no-op — the flag stays per-verb, not per-field.
	StopsEngine bool
	// CreatesSession: the verb creates a new session and returns its id in
	// Result.NewID, so a client can switch to (and start) it.
	CreatesSession bool
	// TargetsRoot: the created session (CreatesSession) is a workgroup root the
	// client resolves to its first agent, rather than an agent id directly.
	TargetsRoot bool
}

// actionDescriptors is the per-verb dispatch table. A verb absent here (refresh,
// move, rename, agent-set-repos, add-repo) has the zero descriptor: no engine
// stop, creates nothing.
var actionDescriptors = map[string]ActionDescriptor{
	ActionDelete:          {StopsEngine: true},
	ActionRmRepo:          {StopsEngine: true}, // the repo's home session (id = repo name) goes with it
	ActionKill:            {StopsEngine: true},
	ActionArchive:         {StopsEngine: true},
	ActionSetArchived:     {StopsEngine: true},
	ActionAddAgent:        {CreatesSession: true},
	ActionNewWorkgroup:    {CreatesSession: true, TargetsRoot: true},
	ActionCreateWorkspace: {CreatesSession: true, TargetsRoot: true},
}

// DescriptorFor returns the dispatch descriptor for a lifecycle verb (the zero
// descriptor for verbs with no special dispatch behavior).
func DescriptorFor(action string) ActionDescriptor { return actionDescriptors[action] }

// Query names for ActionQuery — the read models the daemon serves so processes
// that don't own the store (the CLI and forms, and the provider peer) read
// through the daemon instead of opening SQLite themselves. (The daemon and the
// standalone mux server own store access directly; the CLI/provider do not.)
const (
	// QueryCodexControl reports the running daemon's startup selection.
	QueryCodexControl  = "codex-control"
	QueryRepos         = "repos"          // tracked repositories -> []RepoRow
	QueryAgentSessions = "agent-sessions" // cross-session conversation discovery, read-only
	QuerySessions      = "sessions"       // workgroups + their agents -> []WorkgroupRow
	// QuerySnapshot returns the daemon's current session rail ([]Session) — the same
	// inventory it broadcasts to subscribers — so a peer process (the provider)
	// publishes it without opening the store itself.
	QuerySnapshot = "snapshot"
	// QueryRuntimePath resolves Action.ID (a session id) to the on-disk transcript
	// path a runtime-event stream tails, as a JSON string ("" when the session has
	// no supported record). Lets the provider resolve transcripts via the daemon
	// instead of reading the store directly.
	QueryRuntimePath = "runtime-path"
	// QueryRuntimeRecord is QueryRuntimePath plus the runtime that wrote the
	// record (-> RuntimeRecord), so the provider picks the right reader and can
	// tell the orchestrator which runtime a session's events came from. Path is ""
	// when the session has no supported record.
	QueryRuntimeRecord = "runtime-record"
	// QueryRuntimeEvents returns a daemon-normalized event projection for the
	// session named by Action.ID. Restricted policy may authorize this scoped
	// projection; it never exposes the underlying host path or runtime record.
	QueryRuntimeEvents = "runtime-events"
	// QueryVersion reports the daemon build, its CLI protocol, and the schema
	// version of the database it owns. It is intentionally additive: a new CLI
	// can identify an older daemon by the latter's unknown-query response.
	QueryVersion = "version"
	// QueryCodexAuth reports central Codex auth (-> CodexAuthStatus). Host only.
	QueryAccounts        = "accounts"
	QueryAccountManage   = "account-manage"
	QueryAccountCeremony = "account-ceremony"
	QueryCodexAuth       = "codex-auth"
	// QueryResources returns the daemon's latest cached process resource sample
	// (-> procstat.Snapshot): per-session and per-workgroup CPU/memory and amux's
	// own overhead. The sampler runs in the background; the query never samples.
	// Host only.
	QueryResources = "resources"
	// QueryRPCBudget returns the daemon's session RPC response budget: usage
	// against its ceilings and what it refused (-> RPCBudget). Host only.
	QueryRPCBudget = "rpc-budget"
)

// RPCBudget is the QueryRPCBudget read model: the daemon-wide response budget
// every session mailbox draws on, and the admissions it refused since start.
type RPCBudget struct {
	Files           int   `json:"files"`
	MaxFiles        int   `json:"maxFiles"`
	Bytes           int64 `json:"bytes"`
	MaxBytes        int64 `json:"maxBytes"`
	Receipts        int   `json:"receipts"`
	MaxReceipts     int   `json:"maxReceipts"`
	SessionMaxFiles int   `json:"sessionMaxFiles"`
	// Sessions counts sessions holding any response capacity.
	Sessions int `json:"sessions"`
	// ByPriority counts live leases per class (telemetry, normal, control).
	ByPriority         map[string]int    `json:"byPriority,omitempty"`
	Admitted           uint64            `json:"admitted"`
	Rejected           uint64            `json:"rejected"`
	RejectedByPriority map[string]uint64 `json:"rejectedByPriority,omitempty"`
	RejectedByVerb     map[string]uint64 `json:"rejectedByVerb,omitempty"`
	RejectedBySession  map[string]uint64 `json:"rejectedBySession,omitempty"`
	LastRejectedAt     int64             `json:"lastRejectedAt,omitempty"`
	// Top is the sessions holding the most capacity, heaviest first.
	Top []RPCBudgetSession `json:"top,omitempty"`
}

// RPCBudgetSession is one session's share of the response budget.
type RPCBudgetSession struct {
	ID    string `json:"id"`
	Files int    `json:"files"`
	Bytes int64  `json:"bytes"`
}

// CodexAuthStatus is the QueryCodexAuth read model. It never carries a token.
type CodexAuthStatus struct {
	Mode string `json:"mode"`
	// Error explains why the central provider is unavailable, if it is.
	Error   string           `json:"error,omitempty"`
	Account CodexAccount     `json:"account"`
	Login   CodexLoginStatus `json:"login"`
}

// CodexAccount is the central login's identity, without credentials.
type CodexAccount struct {
	Type     string `json:"type,omitempty"` // "chatgpt", "apiKey", or "" when logged out
	Email    string `json:"email,omitempty"`
	PlanType string `json:"planType,omitempty"`
}

// CodexLoginStatus is the state of the daemon-owned interactive login.
type CodexLoginStatus struct {
	State string `json:"state"` // idle | pending | succeeded | failed | cancelled
	URL   string `json:"url,omitempty"`
	Error string `json:"error,omitempty"`
}

// VersionInfo is the QueryVersion read model. Protocol compatibility is a
// CLI-to-daemon concern; the schema range states what the reporting daemon can
// safely open. Product version strings are diagnostic rather than compatibility
// gates, since patch/minor releases may retain the same contracts.
type VersionInfo struct {
	DaemonVersion     string `json:"daemonVersion"`
	DaemonProtocol    int    `json:"daemonProtocol"`
	DatabaseSchema    int    `json:"databaseSchema"`
	DatabaseMinSchema int    `json:"databaseMinSchema"`
	DatabaseMaxSchema int    `json:"databaseMaxSchema"`
	DatabaseError     string `json:"databaseError,omitempty"`
	// LiveAgents is how many agents the daemon hosts right now (a restart stops
	// them). Additive: nil from a daemon that predates it, and unknown is
	// treated as "agents may be running".
	LiveAgents *int `json:"liveAgents,omitempty"`
	// UpdatePending is a release the daemon has installed or staged but not
	// loaded yet, with the reason it is waiting.
	UpdatePending       string `json:"updatePending,omitempty"`
	UpdatePendingReason string `json:"updatePendingReason,omitempty"`
	// HarnessRestarts are running sessions waiting to move onto a newer
	// amux-managed harness version, with why each is waiting. Additive.
	HarnessRestarts []HarnessRestart `json:"harnessRestarts,omitempty"`
}

// HarnessRestart is one running session whose harness has a newer managed
// version active: the daemon restarts it onto that version (resuming its
// conversation) once it is idle between turns.
type HarnessRestart struct {
	Session string `json:"session"`
	Kind    string `json:"kind"`
	From    string `json:"from"`
	To      string `json:"to"`
	Reason  string `json:"reason,omitempty"`
}

// RuntimeRecord is the QueryRuntimeRecord read model: a session's on-disk runtime
// transcript and the runtime (agent kind) that wrote it. A zero Path means the
// session has no transcript a runtime-event reader supports — it may still carry
// a Journal, which is all a never-started session has.
type RuntimeRecord struct {
	Runtime string `json:"runtime,omitempty"`
	Path    string `json:"path,omitempty"`
	// PermissionBindings maps only currently answerable permission occurrence
	// ItemIDs to the exact live runtime generation that owns them. Request IDs are
	// not keys because a runtime may reuse one after restart. Historical requests
	// from an earlier runtime are deliberately absent.
	PermissionBindings map[string]string `json:"permissionBindings"`
	// Permissions is amux's own permission journal for the session, when its
	// runtime resolves permission prompts without recording them (Claude Code).
	// The reader tails it alongside Path so the prompts reach the stream at all;
	// empty for a runtime that records its own (Codex). It is additive: a client
	// older than the field simply reads the transcript alone.
	Permissions string `json:"permissions,omitempty"`
	// Journal is amux's own session journal (journal.go): what amux did to the
	// session, which no runtime records. The reader tails it alongside Path, and
	// it is resolvable for a session with no transcript at all — which is the
	// point, since that is the stopped agent an accepted `prompt` is starting.
	Journal string `json:"journal,omitempty"`
	// Structured marks Path as a supervisor-written event record whose lines are
	// already normalized runtime events (AGE-181, structured control mode), so the
	// reader decodes them with the identity mapper. Additive/omitempty: a client
	// older than the field reads Path as a raw runtime transcript, as before.
	Structured bool `json:"structured,omitempty"`
}

// Action is the client -> daemon control request. It carries both the lifecycle
// verbs and the pane.* streaming verbs; the pane fields apply only to the latter.
type Action struct {
	Action string            `json:"action"`           // lifecycle verb (attach|delete|…) or a pane.* verb
	ID     string            `json:"id,omitempty"`     // target session id (root id for add-agent; agent id for pane.open)
	Kind   string            `json:"kind,omitempty"`   // for "new": agent kind to spawn
	Cwd    string            `json:"cwd,omitempty"`    // for "new": working directory
	Target string            `json:"target,omitempty"` // for "move": destination workgroup id ("" = a new workgroup of the agent's own)
	Query  string            `json:"query,omitempty"`  // for ActionQuery: which read model to return (QueryRepos|QuerySessions)
	Fields map[string]string `json:"fields,omitempty"` // form-driven actions (add-agent, new-workgroup, add-repo, rename)

	// Pane streaming fields (pane.* verbs only).
	PaneID string `json:"paneId,omitempty"` // client-minted stream id, scoped to the connection
	Tab    int    `json:"tab,omitempty"`    // pane.open: which tab (agent|editor|terminal)
	Cols   int    `json:"cols,omitempty"`   // pane.open/resize
	Rows   int    `json:"rows,omitempty"`   // pane.open/resize
	Data   []byte `json:"data,omitempty"`   // pane.input bytes (base64 over JSON)
}

// Result is the daemon -> client action response.
type Result struct {
	Type        string `json:"type"` // always "result"
	OK          bool   `json:"ok"`
	NewID       string `json:"newId,omitempty"`       // id of a session the action created (so a client can switch to it)
	RestartedID string `json:"restartedId,omitempty"` // replace the client's agent pane after a restart
	Error       string `json:"error,omitempty"`
	// Code is a stable machine-readable failure class, set only where a caller
	// must tell a failure apart (e.g. "open_pull_requests" from the archive guard).
	Code      string          `json:"code,omitempty"`
	Lifecycle json.RawMessage `json:"lifecycle,omitempty"`
	// Item is the item an item verb (ActionRaiseItem, ActionItemState,
	// ActionEscalateItem) produced, as JSON (items.Item).
	Item json.RawMessage `json:"item,omitempty"`
}

// Pane frame types (PaneFrame.Type), streamed daemon -> client for an attached
// pane.
const (
	FramePaneOutput = "pane.output" // pane produced output (PaneID, Data)
	FramePaneExit   = "pane.exit"   // pane's process ended (PaneID, Error)
	FramePaneReset  = "pane.reset"  // client must reset its emulator before the next output (PaneID)
)

// PaneFrame is a daemon -> client message carrying one agent pane's output or its
// exit. PaneID echoes the id the client minted in pane.open.
type PaneFrame struct {
	Type   string `json:"type"`
	PaneID string `json:"paneId"`
	Data   []byte `json:"data,omitempty"`  // pane.output bytes (base64 over JSON)
	Error  string `json:"error,omitempty"` // pane.exit error, if any
}

// FrameData is the daemon -> client reply to an ActionQuery: the requested read
// model, marshalled as Rows. The CLI decodes Rows into the matching row type
// (RepoRow / WorkgroupRow) so it never opens the store itself.
const FrameData = "data"

// Data carries one query's result. Query echoes the request; on success Rows
// holds the JSON-encoded slice, otherwise Error explains the failure.
type Data struct {
	Type  string          `json:"type"`  // always FrameData
	Query string          `json:"query"` // echoes Action.Query
	OK    bool            `json:"ok"`
	Rows  json.RawMessage `json:"rows,omitempty"`
	Error string          `json:"error,omitempty"`
}

// RepoRow is one tracked repository, the QueryRepos element type. It's the
// display subset of store.Repo — the CLI only prints name and source.
type RepoRow struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	// Granted is set only on a coordinator's restricted listing, which shows
	// every tracked repo (visibility) and marks the ones its workgroup may give
	// members worktrees of (authority). Nil on host listings.
	Granted *bool `json:"granted,omitempty"`
}

// WorkgroupRow is one workgroup root plus its agents, the QuerySessions element
// type. It flattens the store's root/child rows into what `session ls` prints,
// so the CLI renders the listing without a store handle.
type WorkgroupRow struct {
	ID      string     `json:"id"`
	Scope   string     `json:"scope"`   // work | repo
	Display string     `json:"display"` // name if set, else id
	Agents  []AgentRow `json:"agents"`
	// Role is the root's own session role: coordinator for a workgroup or repo
	// for a repo's management home. Dir is the session's private sandbox, empty
	// only when provisioning predates default sessions.
	Role string `json:"role,omitempty"`
	// Grants is a workgroup coordinator's repository ceiling — the repos its
	// agents may check out — and Granted whether that ceiling was ever
	// initialized (a legacy coordinator may have none yet). This is what makes a
	// workgroup "limited to one repo" visible in a listing: there is no separate
	// scope for it, the ceiling simply names one repo. Additive/omitempty.
	Grants  []string `json:"grants,omitempty"`
	Granted bool     `json:"granted,omitempty"`
	// GrantsAll says the ceiling follows every repository tracked on the host
	// (Grants then lists the current set) — the default for a workgroup created
	// without naming repos.
	GrantsAll bool   `json:"grantsAll,omitempty"`
	Agent     string `json:"agent,omitempty"` // the root session's runtime kind
	Dir       string `json:"dir,omitempty"`
}

// AgentRow is one agent (child session) under a WorkgroupRow.
type AgentRow struct {
	ID       string `json:"id"`
	Agent    string `json:"agent"`         // claude | hermes
	Mode     string `json:"mode"`          // task | interactive
	Repos    string `json:"repos"`         // comma-joined repo names
	Branch   string `json:"branch"`        // the agent's git branch (for doctor reconciliation)
	Dir      string `json:"dir,omitempty"` // the agent's sandbox dir (holds its worktrees and private config homes)
	Archived bool   `json:"archived"`
}
