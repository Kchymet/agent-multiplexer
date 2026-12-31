package harnessproto

// Session is a normalized agent session surfaced from any Source — the element of
// the v2 "sessions" inventory snapshot (docs/remote-provider-sessions.md §2). It
// is the published subset of amux's internal core.Session (amux aliases core.
// Session to this type), so a provider's inventory frame decodes losslessly in
// any consumer. State ∈ StateStopped|StateReady|StateWaiting|StateRunning|
// StateUnknown (the attention ladder); Section ∈ SectionWorkgroups|SectionRepos|
// SectionDetached|SectionArchived. Archived is emitted only when true.
type Session struct {
	Recovery string `json:"recovery,omitempty"` // host recovery decision, no transcript content
	// AccountBinding is safe workload routing metadata, never upstream identity.
	// Omitted means binding unknown; never infer it from the current default.
	AccountBinding *AccountBinding `json:"accountBinding,omitempty"`
	ID             string          `json:"id"`
	Title          string          `json:"title"`
	Source         string          `json:"source"`             // claude | hermes | workspace
	Kind           string          `json:"kind"`               // agent kind, e.g. claude
	Mode           string          `json:"mode,omitempty"`     // task (short) | loop (long)
	Model          string          `json:"model,omitempty"`    // runtime's current model (updated after an in-session switch)
	RootID         string          `json:"rootId,omitempty"`   // parent root for sub-sessions
	IsRoot         bool            `json:"isRoot,omitempty"`   // true => a root container row
	Repos          string          `json:"repos,omitempty"`    // agent rows: comma-joined repo names in scope
	Section        string          `json:"section,omitempty"`  // rail grouping: workgroups | repos | detached | archived
	State          string          `json:"state,omitempty"`    // stopped | ready | waiting | running | unknown
	Status         string          `json:"status"`             // human label, e.g. "ready · main"
	Archived       bool            `json:"archived,omitempty"` // set on rows in the archived section
	Cwd            string          `json:"cwd"`
	Pid            int             `json:"pid,omitempty"`
	StartedAt      int64           `json:"startedAt"`
	CanAttach      bool            `json:"canAttach"`
	CanKill        bool            `json:"canKill"`
	CanResume      bool            `json:"canResume"`

	// Runtime names the runtime backing this session — a value from the Runtime*
	// set (harnessproto/events.go: "claude" | "codex") — so a consumer gates
	// affordances and picks a transcript renderer on the actual runtime rather than
	// assuming one. Additive (AGE-178): a provider that predates this field leaves it
	// empty, and a consumer falls back to Kind (the rail's agent-kind label, which
	// has always carried the same string for agent rows) or a conservative default.
	// It is set only for rows that are a real agent (not repo/workgroup containers).
	Runtime string `json:"runtime,omitempty"`

	// Caps advertises the control verbs the daemon can actually back for THIS
	// session (docs/remote-provider-sessions.md §3.1), correlated to the live
	// runtime — NOT inferred from whether a transcript exists. It is a pointer so a
	// consumer can tell "old provider, capabilities unknown" (nil) from "known, and
	// this verb is off" (a non-nil block with the flag false), and apply a
	// conservative fallback only in the former case. Additive (AGE-178): omitted
	// entirely by a provider that predates it.
	Caps *SessionCaps `json:"caps,omitempty"`

	// ControlMode names HOW this session's steering verbs are delivered and where
	// its runtime events come from — orthogonal to Caps, which says only *which*
	// verbs work (docs/remote-provider-sessions.md §2.2). It is a value from the
	// ControlMode* set (AGE-181):
	//
	//   - ControlModePTY ("pty"): steering is keystroke injection into the agent's
	//     PTY and events are tailed from the runtime's on-disk transcript. This is
	//     the original path, so an empty ControlMode MEANS pty — a consumer must
	//     read "" as ControlModePTY, and a provider predating the field omits it.
	//   - ControlModeStructured ("structured"): steering is a JSON-RPC round-trip to
	//     an amux-supervised runtime App Server, and events are its live structured
	//     stream. Correlated permissions and in-turn interject are native here, not
	//     inferred, and the session has a durable server/thread identity a native
	//     CLI can also attach to.
	//
	// A consumer never sends verbs differently by mode — the session-action route
	// is identical — but it MAY surface a mode-specific affordance (e.g. "attach
	// native CLI") and MAY trust a structured row's correlated permissions without
	// the transcript-heuristic caveat. Additive/omitempty: unset ⇒ pty.
	ControlMode string `json:"controlMode,omitempty"`

	// Role names what kind of session a row is when it is not an ordinary agent
	// (a value from the Role* set below): the machine-wide console, a workgroup's
	// coordinator, or a repo's home session. These are the daemon's built-in
	// "default sessions" — each container the rail shows (the console, a
	// workgroup root, a tracked repo) hosts one long-lived agent scoped to that
	// container, so a consumer can open, steer, and read the transcript of a
	// workgroup or a repo exactly like an agent. Additive/omitempty: empty means
	// an ordinary agent (or a bare container row with no session: a root or repo
	// published by a daemon that predates default sessions carries no Runtime).
	Role string `json:"role,omitempty"`

	// PRs are the GitHub pull requests this session owns, as last observed by
	// the daemon's PR watcher (a workgroup member's PRs are the ones whose head
	// branch is the member's branch, or that branch plus a "-suffix"). Open PRs
	// and those amux saw open before they merged or closed are listed, newest
	// first. Additive/omitempty: absent when the session owns no tracked PR or
	// the daemon predates the watcher. A pointer, like Caps, so Session stays a
	// comparable struct.
	PRs *SessionPRs `json:"prs,omitempty"`

	// SubState refines State for a row whose presented state is not its own
	// turn's activity (a SubState* value). Today only a workgroup coordinator
	// sets it: SubStateSupervising when its own turn is between turns or
	// goal-waiting while members it dispatched are still running or waiting
	// (or, with its goal waiting, member PRs are still open), so the row reads
	// as working instead of ready/idle. Additive/omitempty: a consumer that
	// predates it keeps reading State, which already carries the workgroup's
	// most demanding state.
	SubState string `json:"subState,omitempty"`

	// Supervision details a workgroup coordinator row: its own activity, its
	// goal, and the members/PRs it is waiting on. Set on every active
	// coordinator row; nil on every other row and from a daemon that predates
	// it. A pointer, like PRs, so Session stays comparable.
	Supervision *Supervision `json:"supervision,omitempty"`

	// Enrichments is related data attached to this session — its pull
	// requests first (see enrichment.go for the wire contract). Additive/
	// omitempty: absent when there is none or the daemon predates it (or has
	// PR watching off). A pointer so Session stays comparable.
	Enrichments *Enrichments `json:"enrichments,omitempty"`

	// Rollup is a workgroup coordinator row's derived state over its members
	// and their enrichments (waiting_review, waiting_merge, pr_attention, ...).
	// Set on every active coordinator row by a daemon that emits enrichments;
	// nil elsewhere. Its state is mirrored into SubState; State keeps the
	// attention ladder.
	Rollup *Rollup `json:"rollup,omitempty"`
}

// Session sub-states (Session.SubState). The set is open: a consumer ignores a
// value it does not know.
const (
	// SubStateSupervising: a coordinator that is not itself mid-turn while the
	// work it dispatched is in flight. State is then running (or waiting, when
	// someone in the workgroup is blocked on the user — see
	// Supervision.NeedsYou), never ready/idle. Its status line leads with the
	// state word ("running · 2 agents"); daemons before needsYou led it with
	// "supervising".
	SubStateSupervising = "supervising"
	// SubStatePRAttention: open PRs need work (CI red, conflict, changes
	// requested, behind, draft) and nothing else is in flight. It is the
	// coordinator's job, not the user's: State is running (ready when the
	// coordinator is stopped).
	SubStatePRAttention = RollupPRAttention
	// SubStateWaitingReview / SubStateWaitingMerge: open PRs waiting on review
	// or on a merge are all that is outstanding. State is ready — these are not
	// the attention `waiting` badge.
	SubStateWaitingReview = RollupWaitingReview
	SubStateWaitingMerge  = RollupWaitingMerge
)

// Supervision is a coordinator row's view of its own work (Session.Supervision).
type Supervision struct {
	// OwnState is the coordinator's own turn activity (a State* value), which
	// Session.State may outrank with its members'.
	OwnState string `json:"ownState"`
	// Goal is the coordinator's goal status in goal mode: active | waiting |
	// input | blocked | budgetLimited | paused | complete, or "none" for a goal
	// coordinator with no goal; empty when not in goal mode or unknown.
	Goal string `json:"goal,omitempty"`
	// GoalNote is the coordinator's last word on a non-active goal: what it is
	// waiting on, the question it asked, why it is blocked. Bounded.
	GoalNote string `json:"goalNote,omitempty"`
	// Members lists the members still in flight — running, waiting or unknown,
	// or owning an open PR — in creation order.
	Members []SupervisedMember `json:"members,omitempty"`
	// NeedsYou names who in the workgroup is blocked on the user — member
	// labels, and "coordinator" for the coordinator itself (its own prompt or
	// question, or a goal needing input) — in creation order. Session.State is
	// waiting exactly when it is non-empty; idle agents never appear here.
	NeedsYou []string `json:"needsYou,omitempty"`
	// Reason is a one-line human summary of who needs the user and what the
	// coordinator is supervising (also appended to Session.Status).
	Reason string `json:"reason,omitempty"`
}

// SupervisedMember is one in-flight member of a coordinator (Supervision.Members).
type SupervisedMember struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
	State string `json:"state"`
	// PRs summarizes the member's open PRs, e.g. "PR #12 CI…" (the member row's
	// PRs field has the detail).
	PRs string `json:"prs,omitempty"`
}

// SessionPRs is Session.PRs' list.
type SessionPRs []SessionPR

// SessionPR is one pull request a session owns (Session.PRs), summarized from
// GitHub. Enumerated fields are lower-case renderings of GitHub's values.
type SessionPR struct {
	Repo   string `json:"repo"` // owner/name
	Number int    `json:"number"`
	URL    string `json:"url"`
	Branch string `json:"branch"`          // head branch
	State  string `json:"state"`           // open | merged | closed
	Draft  bool   `json:"draft,omitempty"` // still a draft
	// Mergeable is mergeable | conflicting | unknown.
	Mergeable string `json:"mergeable,omitempty"`
	// MergeState is GitHub's mergeStateStatus (clean, blocked, behind, dirty,
	// unstable, ...).
	MergeState string `json:"mergeState,omitempty"`
	// Checks summarizes the status-check rollup: pass | fail | pending, or empty
	// when the PR has no checks.
	Checks       string   `json:"checks,omitempty"`
	FailedChecks []string `json:"failedChecks,omitempty"`
	// ReviewDecision is approved | changes_requested | review_required, or empty.
	ReviewDecision string    `json:"reviewDecision,omitempty"`
	LastReview     *PRReview `json:"lastReview,omitempty"`
	// Updated is when amux last observed this PR change (unix millis).
	Updated int64 `json:"updated,omitempty"`

	// The fields below are additive (session enrichments): the PR's title and
	// base branch, GitHub's own timestamps (RFC 3339), the latest review per
	// reviewer and the reviewers still requested.
	Title              string     `json:"title,omitempty"`
	BaseBranch         string     `json:"baseBranch,omitempty"`
	GitHubUpdatedAt    string     `json:"githubUpdatedAt,omitempty"`
	CreatedAt          string     `json:"createdAt,omitempty"`
	MergedAt           string     `json:"mergedAt,omitempty"`
	ClosedAt           string     `json:"closedAt,omitempty"`
	Reviews            []PRReview `json:"reviews,omitempty"`
	RequestedReviewers []string   `json:"requestedReviewers,omitempty"`
}

// PRReview is the most recently submitted review on a PR.
type PRReview struct {
	Author string `json:"author,omitempty"`
	State  string `json:"state"`        // approved | changes_requested | commented | dismissed
	At     string `json:"at,omitempty"` // submittedAt (RFC 3339)
}

// Session roles (Session.Role): the built-in default sessions a daemon hosts for
// its containers. An ordinary agent has an empty role.
const (
	// RoleConsole is the machine-wide amux console: one per daemon, with context
	// over every workgroup, agent, and repo it runs (id "console").
	RoleConsole = "console"
	// RoleOverseer is the machine-wide coordinator of coordinators: it supervises
	// every workgroup coordinator, owns the global item inbox and curates the
	// user question queue, with no admin powers (id "overseer").
	RoleOverseer = "overseer"
	// RoleCoordinator is a workgroup root's own session — the coordinator or
	// supervisor of that workgroup's agents. Its id is the workgroup id.
	RoleCoordinator = "coordinator"
	// RoleRepo is a tracked repo's home session — persistent management context
	// for that repo, which can start workgroups limited to it. Its id is the
	// repo name.
	RoleRepo = "repo"
)

// SessionCaps is the per-session control surface a provider advertises for a
// published session (docs/remote-provider-sessions.md §3.1). Each flag reports
// whether the daemon's matching steering verb (VerbPrompt / VerbInterject /
// VerbStop / VerbPermission) can actually be served for this session — the honest
// control capability, so a consumer disables an affordance it would only fail on.
//
// Permission is the one that must not be conflated with transcript support: it is
// true only when the runtime raises CORRELATED permission_request events — a
// request_id the VerbPermission verb can quote back and the daemon can match to
// an open prompt (AGE-172) — not merely because the session has a durable
// transcript. A runtime that streams a transcript but cannot correlate an
// answerable approval round-trip reports Permission=false.
// Goal is the same honest reading for VerbGoal: it is true only for a session
// that runs in goal mode (a workgroup coordinator on Codex, whose runtime
// supervises a native goal, or on Claude, through amux's goal hooks), because
// that is the only session the daemon will serve the verb for. It is a property of the session, not of its kind alone — an ordinary
// agent on the same runtime reports Goal=false.
type SessionCaps struct {
	Prompt     bool `json:"prompt"`     // deliver a new user turn (may start a stopped agent)
	Interject  bool `json:"interject"`  // deliver text while a turn is already running
	Cancel     bool `json:"cancel"`     // interrupt the in-flight turn without killing the session
	Permission bool `json:"permission"` // answer a correlated permission_request (see the type doc)
	Goal       bool `json:"goal"`       // control the session's goal (see above)
	// Question: the daemon can deliver a v2 question answer (VerbAnswer) for
	// this session's runtime under its default configuration. The open form's
	// own Delivery is authoritative per prompt (it reads "pane" when amux
	// cannot deliver that one).
	Question bool `json:"question,omitempty"`
}

// Control modes for Session.ControlMode (AGE-181): how a published session's
// steering verbs are delivered and where its runtime events are sourced. The set
// is small and closed; a consumer that meets an unknown value treats the session
// as pty (the conservative, keystroke-driven baseline).
const (
	// ControlModePTY is the original path: steer by keystroke into the agent's PTY,
	// events tailed from the on-disk transcript. An EMPTY ControlMode means this —
	// a provider predating the field omits it and a consumer must read "" as pty.
	ControlModePTY = "pty"
	// ControlModeStructured routes steering as JSON-RPC to an amux-supervised
	// runtime App Server and sources events from its live structured stream, with a
	// durable server/thread identity a native CLI can also attach to.
	ControlModeStructured = "structured"
)

// Agent activity states, surfaced in Session.State. They form an attention
// ladder: a blocked agent (waiting) wants the user more than a working one. This
// is the published enum; amux's internal core re-exports these values and the
// harness orchestrator imports them instead of re-declaring the strings.
const (
	// StateStopped is a session with no live runtime: steering verbs other
	// than prompt are refused, and a prompt starts it. It is the bottom of the
	// ladder and replaces "idle" on the wire, which read as "live, between
	// turns" and hid a stopped coordinator behind a calm word.
	StateStopped = "stopped"
	// StateIdle is the legacy spelling of StateStopped. Current providers never
	// publish it as Session.State; it remains the token Claude's SessionEnd
	// status hook reports ("runtime exited"). A consumer reading an older
	// provider must treat "idle" exactly like "stopped" (see IsStopped).
	StateIdle    = "idle"
	StateReady   = "ready"   // live, turn finished, ready for the next message
	StateWaiting = "waiting" // live, blocked on a prompt awaiting user input
	StateRunning = "running" // live and the agent has an active turn
	// StateUnknown is a live agent with no hook data yet (a session predating the
	// hooks, or one that hasn't fired its first event). Shown as "unknown": live,
	// without claiming a turn is in flight.
	StateUnknown = "unknown"
)

// IsStopped reports whether a published state means "no live runtime": the
// current "stopped" or the legacy "idle" an older provider sends.
func IsStopped(state string) bool { return state == StateStopped || state == StateIdle }

// Rail sections, top to bottom (Session.Section). The console is sectionless and
// pinned above them all.
const (
	SectionWorkgroups = "workgroups" // cross-repo workgroups + nested agents
	SectionRepos      = "repos"      // tracked repos (each row is its repo home)
	SectionDetached   = "detached"   // Claude sessions amux didn't launch
	SectionArchived   = "archived"   // agents marked done/archived (reversible)
)
