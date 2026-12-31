// Package harnessproto is the Multiplexer Server <-> Agent Harness wire protocol:
// the server tells a harness to spawn/feed/kill PTY-backed panes, and the harness
// streams their output back. See docs/client-server.md. One JSON object per line;
// pane bytes ride in Data ([]byte, base64-encoded by encoding/json).
//
// This is the published source of truth for the wire. It lives in its own nested
// module (github.com/kchymet/agent-multiplexer/harnessproto) with a stdlib-only
// dependency surface so external consumers — notably the harness orchestrator in
// a separate repo — import these exact types, tags, verbs, and vocabulary rather
// than maintaining a byte-for-byte hand copy. Renaming a JSON tag here changes the
// golden fixtures in golden_test.go and breaks this module's own tests, so drift
// fails PR CI in the repo that owns the wire.
package harnessproto

import (
	"bufio"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// Version is the current protocol version. v1 is the in-process/stdio harness
// handshake (hello/ready, no auth, no seq). v2 is the additive remote-provider
// extension (register/registered, ping/pong, per-pane monotonic output seq, and
// reset for replay-buffer overflow); see docs/remote-provider.md.
const (
	Version = 1
	// Version2 is the remote-provider protocol. The two are wire-compatible: a v2
	// peer opens with register/registered instead of hello/ready.
	Version2 = 2
)

// Server -> harness message types. In v2 the "server" role is the remote
// orchestrator and these travel orchestrator -> provider.
const (
	MHello      = "hello"
	MSpawn      = "spawn"
	MInput      = "input"
	MResize     = "resize"
	MKill       = "kill"
	MRegistered = "registered" // v2: accept/reject a register, negotiate version, resolve resume
	MPong       = "pong"       // v2: heartbeat reply

	MProviderRevoked = "provider-revoked" // v2: result of a standalone provider-revoke

	// v2 "sessions" feature (opt-in, see docs/remote-provider-sessions.md):
	// orchestrator -> provider. Never sent unless the provider advertised the
	// "sessions" feature in register.
	MSessionsSubscribe = "sessions-subscribe" // begin receiving the provider's session inventory
	MSessionAction     = "session-action"     // a session lifecycle verb to execute

	// v2 "runtime-events" feature (opt-in, docs/remote-provider-sessions.md §4):
	// orchestrator -> provider. Never sent unless the provider advertised
	// "runtime-events". The orchestrator subscribes per published session (and
	// resumes from afterSeq); read-only — there is no input counterpart.
	MRuntimeEventsSubscribe = "runtime-events-subscribe" // begin receiving a session's structured transcript events

	// v2 "runtime-events-history" feature (opt-in, docs/remote-provider-
	// sessions.md §4.7): orchestrator -> provider. Asks for one page of a
	// published session's events ending just before beforeSeq (absent = the
	// newest page). Answered by exactly one runtime-events-page with the same reqId.
	MRuntimeEventsHistory = "runtime-events-history"
)

// Harness -> server message types. In v2 the "harness" role is the provider and
// these travel provider -> orchestrator.
const (
	HReady    = "ready"
	HOutput   = "output"
	HExit     = "exit"
	HRegister = "register" // v2: first frame — offer versions, token, caps, resumable panes
	HReset    = "reset"    // v2: replay buffer overflowed; frames before Seq are gone
	HPing     = "ping"     // v2: heartbeat

	HProviderRevoke = "provider-revoke" // v2: standalone first frame; versions + token only

	// v2 "sessions" feature: provider -> orchestrator.
	HSessions      = "sessions"       // full session-inventory snapshot (replaces the previous one)
	HSessionResult = "session-result" // result of a session-action

	// v2 "runtime-events" feature: provider -> orchestrator. A batch of structured
	// transcript events for one published session, seq-ordered (docs/
	// remote-provider-sessions.md §4).
	HRuntimeEvents = "runtime-events"
	// v2 "runtime-events-history" feature: provider -> orchestrator. The answer to
	// one runtime-events-history request (§4.7).
	HRuntimeEventsPage = "runtime-events-page"
)

// SessionsFeature is the feature string a provider advertises in
// register.capabilities.features to opt into publishing its session inventory
// and accepting session lifecycle verbs (docs/remote-provider-sessions.md §1).
const SessionsFeature = "sessions"

// EmptyWorkgroupFeature says the provider accepts VerbNewWorkgroupEmpty. That
// verb separates a coordinator's explicit repository grant ceiling from member
// creation, so clients never have to create a broadly granted root and widen it
// later. Clients MUST gate the verb on this feature: an older daemon does not
// know the verb and must fail closed rather than reinterpret its fields. It also
// guarantees that IDs minted by creation verbs are valid follow-up targets on
// the same authenticated connection before the next inventory poll publishes
// them; only daemon-minted IDs receive that provisional grant.
const EmptyWorkgroupFeature = "sessions-new-workgroup-empty"

// RuntimeEventsFeature is the feature string a provider advertises to opt into
// streaming structured transcript events for the sessions it publishes
// (docs/remote-provider-sessions.md §1/§4). It is independent of and additive to
// "sessions": a provider may advertise "sessions" alone (status-only inventory).
const RuntimeEventsFeature = "runtime-events"

// RuntimeEventsHistoryFeature is the feature string a provider advertises when it
// also answers runtime-events-history: newest-first, on-demand pages of a
// published session's events in the same ordinal space as the runtime-events
// stream (docs/remote-provider-sessions.md §4.7). It is only advertised alongside
// RuntimeEventsFeature.
const RuntimeEventsHistoryFeature = "runtime-events-history"

// Session lifecycle verbs the "sessions" feature accepts (spec §3). Anything
// else — including any pane/terminal verb — is rejected with
// session-result{ok:false,error:"unsupported"}.
const (
	VerbNewWorkgroup      = "new-workgroup"
	VerbNewWorkgroupEmpty = "new-workgroup-empty"
	VerbAddAgent          = "add-agent"
	VerbRename            = "rename"
	VerbArchive           = "archive"
	VerbUnarchive         = "unarchive"
	VerbStart             = "start"
)

// Session steering verbs (spec §3.1): they act on the agent *inside* a running
// session rather than on the session's lifecycle. They are still session verbs —
// they carry no pane access, and the daemon decides how to deliver them.
//
//   - VerbPrompt delivers a new user turn to the session's agent. FieldText
//     carries the text. If the agent is not running the daemon MAY start it with
//     the text as its initial prompt, and MAY answer before that start finishes
//     (ResultAccepted) rather than holding the caller for a runtime cold start.
//   - VerbInterject delivers text to the agent while a turn is already running
//     (a steer, not a new turn). FieldText carries the text.
//   - VerbStop interrupts the current turn without killing the session. It
//     takes no fields; the session stays alive and ready for the next verb.
//   - VerbPermission resolves a permission request the runtime surfaced on the
//     runtime-events stream as a TypePermissionRequest event (§4).
//     FieldRequestID echoes that event's request_id, FieldDecision is
//     DecisionAllow or DecisionDeny, and FieldReason is optional free text.
//     FieldRequestID is correlated, not decorative: a daemon MUST refuse an id
//     that does not name the request the runtime currently has open (the prompt
//     it named has since been answered, so the keystroke would land on a
//     different one) rather than answering blind.
//   - VerbGoal controls the native goal of a goal session (SessionCaps.Goal):
//     FieldGoalStatus is GoalActive | GoalPaused | GoalComplete | GoalClear,
//     with an optional FieldGoalObjective and FieldGoalBudget. Pausing, resuming
//     and clearing a goal are the USER's decisions — the runtime and the agent
//     never make them — so a remote consumer needs this verb to offer the same
//     control a host terminal has. A daemon MUST refuse it for a session that is
//     not a goal session rather than steering something else.
//
// Steering is inherently asynchronous: a successful result means the daemon
// accepted the verb (ResultAccepted), not that the agent has finished acting on
// it — and, for a VerbPrompt that has to start a stopped agent, not even that it
// has been delivered yet. See HarnessMsg.Result and HarnessMsg.Accepted.
const (
	VerbPrompt     = "prompt"
	VerbInterject  = "interject"
	VerbStop       = "stop"
	VerbPermission = "permission"
	VerbGoal       = "goal"
	// VerbAnswer answers (or dismisses) a question form the runtime surfaced as
	// a TypeQuestionRequest event (question.go): FieldRequestID echoes its
	// request_id, FieldRuntimeGeneration its runtime_generation, and
	// FieldAnswer carries the JSON-encoded FormAnswer. Like VerbPermission it is
	// correlated: a daemon MUST refuse a request_id that does not name an open
	// form ("asker_gone") and a second answer to one ("answered").
	VerbAnswer = "answer"
)

// SessionVerbs is the closed set of accepted session-action verbs. A consumer
// (the orchestrator) uses it to reject a pane/terminal verb before a wasted
// round-trip; the provider rejects anything outside it with ErrUnsupported. A
// verb *in* this set that a particular daemon does not implement is rejected
// with ErrUnsupportedVerb instead — the distinction is how an orchestrator tells
// "never valid" from "this daemon is older than this verb" (spec §3.2).
var SessionVerbs = map[string]bool{
	VerbNewWorkgroup:      true,
	VerbNewWorkgroupEmpty: true,
	VerbAddAgent:          true,
	VerbRename:            true,
	VerbArchive:           true,
	VerbUnarchive:         true,
	VerbStart:             true,
	VerbPrompt:            true,
	VerbInterject:         true,
	VerbStop:              true,
	VerbPermission:        true,
	VerbGoal:              true,
	VerbAnswer:            true,
}

// SteeringVerbs is the subset of SessionVerbs that steers the agent inside a
// running session (as opposed to managing the session's lifecycle). A daemon
// publishing read-only rejects these exactly as it rejects the lifecycle verbs;
// the set exists so both peers can name the group without re-listing it.
var SteeringVerbs = map[string]bool{
	VerbPrompt:     true,
	VerbInterject:  true,
	VerbStop:       true,
	VerbPermission: true,
	VerbGoal:       true,
	VerbAnswer:     true,
}

// session-action field keys (MuxMsg.Fields) for the steering verbs. Lifecycle
// verbs mirror the daemon's own form fields and have no published key set; these
// four are protocol, so both peers spell them the same way.
const (
	FieldText      = "text"       // prompt / interject: the text to deliver
	FieldRequestID = "request_id" // permission: the request_id from the permission_request event
	FieldDecision  = "decision"   // permission: DecisionAllow | DecisionDeny
	FieldReason    = "reason"     // permission: optional free-text rationale
	FieldAnswer    = "answer"     // answer: the JSON-encoded FormAnswer
	// FieldRuntimeGeneration is the daemon-issued opaque identity of the live
	// runtime that published a permission request. A permission decision must
	// echo it so a request id cannot be replayed against a replacement runtime;
	// the matching permission_resolved payload carries the same original value.
	FieldRuntimeGeneration = "runtime_generation"

	// goal: the native goal controls (VerbGoal). A goal is identified by the
	// session it belongs to, so there is no goal id to quote back.
	FieldGoalStatus    = "status"       // one of the Goal* statuses below
	FieldGoalObjective = "objective"    // optional: replace the objective text
	FieldGoalBudget    = "token_budget" // optional: a positive token budget
)

// Goal statuses a VerbGoal action may set (the FieldGoalStatus value). This is
// the control vocabulary only — the set of transitions a USER may ask for — not
// the full status machine a runtime reports back on its own (blocked,
// usageLimited and budgetLimited are runtime observations that no caller sets).
// Anything outside this set is rejected rather than guessed at.
const (
	GoalActive   = "active"   // start, or resume, pursuing the objective
	GoalPaused   = "paused"   // stop pursuing it until the user resumes
	GoalComplete = "complete" // the objective is met
	GoalClear    = "clear"    // remove the goal entirely
)

// GoalStatuses is the closed set of GoalActive/GoalPaused/GoalComplete/GoalClear,
// for a peer that validates before a round-trip.
var GoalStatuses = map[string]bool{
	GoalActive:   true,
	GoalPaused:   true,
	GoalComplete: true,
	GoalClear:    true,
}

// Permission decisions (the FieldDecision value on a VerbPermission action).
// Anything else is rejected: the daemon must never guess at an ambiguous
// decision on a permission prompt.
const (
	DecisionAllow = "allow"
	DecisionDeny  = "deny"
	// DecisionAllowSession allows the request and every later one like it
	// for the rest of the session. Only a runtime whose permission_request
	// options list an option of kind "allow_session" accepts it (Codex
	// structured: acceptForSession); a daemon refuses it elsewhere.
	DecisionAllowSession = "allow_session"
)

// DecisionCleared is the resolution a TypePermissionResolved event carries when
// the producer knows the prompt closed but not which way it went (the turn
// ended, the session exited). It is NOT a decision a caller may send on a
// VerbPermission action — the daemon accepts only DecisionAllow / DecisionDeny.
const DecisionCleared = "cleared"

// session-result dispositions (HarnessMsg.Result), distinguishing a verb whose
// effect is already observable from one that was merely delivered. Absent (the
// empty string) means ResultApplied — every lifecycle verb predating this field
// is synchronous, so an older daemon's bare {ok:true} reads correctly.
const (
	// ResultApplied: the verb ran to completion and its effect is in the next
	// sessions snapshot. The lifecycle verbs are all applied.
	ResultApplied = "applied"
	// ResultAccepted: the verb was validated and taken on, and its effect is
	// asynchronous — watch the runtime-events stream (or the session's state) for
	// it. The steering verbs are accepted, not applied.
	//
	// Accepted deliberately promises less than "delivered": a `prompt` to a
	// stopped agent is acknowledged as soon as it is known to be deliverable, and
	// the daemon then cold-starts the runtime (seconds) and types the text in
	// afterwards, reporting its progress as `notice` events on the session. A
	// daemon that answered only once the agent was up would blow past the
	// client-side dispatch timeouts sitting in front of this relay for the most
	// ordinary case there is — prompting an idle session.
	ResultAccepted = "accepted"
)

// ErrUnsupported is the session-result error for a verb the provider does not
// accept (spec §3) — one outside SessionVerbs, including every pane/terminal
// verb. It means "never valid on this protocol", so an orchestrator should not
// retry it against another daemon.
const ErrUnsupported = "unsupported"

// ErrUnsupportedVerb is the session-result error for a verb that *is* in
// SessionVerbs but this daemon does not implement (spec §3.2) — typically a
// daemon older than the verb. Distinct from ErrUnsupported: the verb is valid
// protocol, so an orchestrator may offer it again after the daemon upgrades, and
// should degrade its UI rather than treat the connection as broken.
const ErrUnsupportedVerb = "unsupported verb"

// Terminal registration errors (MuxMsg.Error on a rejected registered): the
// provider exits with the message instead of retrying.
const (
	ErrBadToken   = "bad-token"
	ErrRevoked    = "revoked"
	ErrBadVersion = "unsupported-version"
)

// Capabilities advertises what a provider can run, for orchestrator scheduling.
type Capabilities struct {
	Accounts  *AccountCapabilities   `json:"accounts,omitempty"`
	Execution *ExecutionCapabilities `json:"execution,omitempty"`
	// Compute is the explicit local grant for spawn/input/resize/kill. Absence is
	// false: a registration bearer, labels, MaxPanes, or Execution metadata must
	// never imply arbitrary command execution on the provider host.
	Compute  bool     `json:"compute,omitempty"`
	MaxPanes int      `json:"maxPanes,omitempty"`
	Bwrap    bool     `json:"bwrap,omitempty"`
	OS       string   `json:"os,omitempty"`
	Arch     string   `json:"arch,omitempty"`
	Features []string `json:"features,omitempty"`
	// Direct is present only with DirectEnrollV1 (see directenroll.go).
	Direct *DirectCapabilities `json:"direct,omitempty"`
	// DirectWake is present only with DirectWakeV1 (see directwake.go).
	DirectWake *DirectWakeCapabilities `json:"directWake,omitempty"`
}

// PaneOffer is a still-running pane a reconnecting provider offers for resume.
// OutSeq is the last output frame the provider emitted (per-pane, monotonic).
type PaneOffer struct {
	PaneID  string `json:"paneId"`
	OutSeq  int64  `json:"outSeq,omitempty"`
	Running bool   `json:"running,omitempty"`
}

// AdoptPane is one entry in registered.adopt: the orchestrator adopts PaneID and
// wants output frames after AfterSeq retransmitted.
type AdoptPane struct {
	PaneID   string `json:"paneId"`
	AfterSeq int64  `json:"afterSeq,omitempty"`
}

// MuxMsg is a server -> harness message (v2: orchestrator -> provider).
type MuxMsg struct {
	Account *AccountRequest `json:"account,omitempty"`
	Type    string          `json:"type"`
	Version int             `json:"version,omitempty"` // hello / registered: negotiated version
	PaneID  string          `json:"paneId,omitempty"`
	Dir     string          `json:"dir,omitempty"`  // spawn: working directory
	Env     []string        `json:"env,omitempty"`  // spawn: KEY=VALUE additions
	Argv    []string        `json:"argv,omitempty"` // spawn: command + args
	Cols    int             `json:"cols,omitempty"` // spawn/resize
	Rows    int             `json:"rows,omitempty"` // spawn/resize
	Data    []byte          `json:"data,omitempty"` // input bytes

	// v2 registered fields.
	OK               bool        `json:"ok,omitempty"`
	Error            string      `json:"error,omitempty"`            // registered: terminal reject reason
	ProviderID       string      `json:"providerId,omitempty"`       // registered: assigned id
	HeartbeatSeconds int         `json:"heartbeatSeconds,omitempty"` // registered: ping cadence
	GraceSeconds     int         `json:"graceSeconds,omitempty"`     // registered: pane survival after disconnect
	Adopt            []AdoptPane `json:"adopt,omitempty"`            // registered: resumed panes to replay
	Kill             []string    `json:"kill,omitempty"`             // registered: offered panes to terminate
	// Owner is the registered owner of this provider, from the orchestrator's
	// live provider row at this registration. It is present only for an owned,
	// unshared, unrevoked provider, and absent otherwise (or from an older
	// orchestrator). The host uses it to default `amux direct cloud enable`
	// pins; it never authorizes anything by itself.
	Owner *RegisteredOwner `json:"owner,omitempty"`
	// Features are the registration features the orchestrator accepted
	// (registered only). A provider uses only echoed features that need an
	// orchestrator-side handler (DirectWakeV1); absent means none, which is
	// what an older orchestrator sends.
	Features []string `json:"features,omitempty"`
	// WebOrigin is the orchestrator web app's exact origin (registered only;
	// Harness's HARNESS_PUBLIC_ORIGIN). A host serving direct access allows it
	// as a browser origin. Absent from an older orchestrator.
	WebOrigin string `json:"webOrigin,omitempty"`

	// v2 pong.
	T int64 `json:"t,omitempty"` // pong: echoes the ping timestamp

	// v2 "sessions" feature (session-action).
	ReqID  string            `json:"reqId,omitempty"`  // session-action: correlation id, echoed in the result
	Action string            `json:"action,omitempty"` // session-action: lifecycle verb
	ID     string            `json:"id,omitempty"`     // session-action: target session id
	Target string            `json:"target,omitempty"` // session-action: move destination (reserved)
	Fields map[string]string `json:"fields,omitempty"` // session-action: form fields (mirror the daemon's own clients)

	// v2 "runtime-events" feature (runtime-events-subscribe).
	SessionID string `json:"sessionId,omitempty"` // runtime-events-subscribe: the published session to stream
	AfterSeq  int64  `json:"afterSeq,omitempty"`  // runtime-events-subscribe: resume cursor (emit events with seq > afterSeq)

	// v2 "runtime-events-history" feature (runtime-events-history; also uses
	// ReqID and SessionID). BeforeSeq is the exclusive upper ordinal of the page —
	// absent or 0 asks for the newest page; Limit caps its event count (absent =
	// the provider's default; the provider also clamps it).
	BeforeSeq int64 `json:"beforeSeq,omitempty"`
	Limit     int   `json:"limit,omitempty"`

	// direct-enroll-v1 (direct-enroll; also uses ReqID).
	DirectEnroll *DirectEnrollRequest `json:"directEnroll,omitempty"`

	// direct-wake-v1 (direct-wake-result; also uses ReqID).
	DirectWakeResult *DirectWakeResult `json:"directWakeResult,omitempty"`

	// direct-approval-v1 (direct-approval-result; also uses ReqID).
	DirectApprovalResult *DirectApprovalResult `json:"directApprovalResult,omitempty"`
}

// RegisteredOwner identifies the account that owns a provider registration.
// UserID is the orchestrator's stable user id (the value a direct-enroll
// requester carries). Email is display-only: it is never an identity input.
type RegisteredOwner struct {
	UserID string `json:"userId"`
	Email  string `json:"email,omitempty"`
}

// HarnessMsg is a harness -> server message (v2: provider -> orchestrator).
type HarnessMsg struct {
	Account *AccountResult `json:"account,omitempty"`
	Type    string         `json:"type"`
	Version int            `json:"version,omitempty"` // ready
	PaneID  string         `json:"paneId,omitempty"`
	Data    []byte         `json:"data,omitempty"`  // output bytes
	Error   string         `json:"error,omitempty"` // exit

	// v2 fields.
	Seq          int64             `json:"seq,omitempty"`      // output/exit/reset: per-pane, monotonic from 1
	Versions     []int             `json:"versions,omitempty"` // register: protocol versions offered
	Token        string            `json:"token,omitempty"`    // register: bearer credential
	Name         string            `json:"name,omitempty"`     // register: provider display name
	Labels       map[string]string `json:"labels,omitempty"`   // register: scheduling labels
	Capabilities *Capabilities     `json:"capabilities,omitempty"`
	Panes        []PaneOffer       `json:"panes,omitempty"` // register: resumable panes
	T            int64             `json:"t,omitempty"`     // ping: timestamp

	// v2 "sessions" feature.
	Sessions []Session `json:"sessions,omitempty"` // sessions: full inventory snapshot (Seq is per-connection monotonic)
	ReqID    string    `json:"reqId,omitempty"`    // session-result: echoes the session-action reqId
	OK       bool      `json:"ok,omitempty"`       // session-result: verb succeeded
	// Code is a failed session-result's stable failure class, when the daemon
	// gave one — the question answer refusals asker_gone, answered,
	// needs_newer_client, delivery_failed and answer_in_pane (question.go) —
	// so a relaying consumer can tell them apart without parsing Error.
	Code  string `json:"code,omitempty"`
	NewID string `json:"newId,omitempty"` // session-result: id of any session the verb created
	// Result is the disposition of a successful verb: ResultApplied (effect is
	// complete) or ResultAccepted (validated and taken on; the effect is
	// asynchronous). Empty means applied, so a daemon predating the field is read
	// correctly. Unset on a failure — Error carries that.
	Result string `json:"result,omitempty"` // session-result: applied | accepted
	// Accepted is the boolean form of Result == ResultAccepted, set on exactly the
	// same results. It is not decoration: an accepted verb may now be answered
	// *before* it is delivered — a `prompt` to a stopped agent acks and then cold-
	// starts the runtime — so "did this succeed?" and "is the work finished?" have
	// become genuinely different questions, and a consumer that must not block on
	// the second one should be able to ask the first without string-matching a
	// disposition vocabulary that may grow. Additive and omitempty: a consumer
	// predating it reads Result exactly as before.
	Accepted bool `json:"accepted,omitempty"` // session-result: work continues after this reply

	// v2 "runtime-events" feature (runtime-events frame). SessionID names the
	// published session; Seq is per-session monotonic (the ordinal of the last
	// event in Events); Events is a seq-ordered batch of structured transcript
	// events. A resuming consumer subscribes with afterSeq and receives only
	// events whose ordinal exceeds it. Runtime names the runtime whose record
	// produced the batch (Runtime* — "claude", "codex", …); it is additive and
	// omitted by a producer that predates it, so a consumer that needs a runtime
	// falls back to its own default when the field is absent.
	SessionID string `json:"sessionId,omitempty"`
	Runtime   string `json:"runtime,omitempty"`
	// Incarnation is the daemon store incarnation of SessionID when the batch
	// was read (runtime-events, runtime-events-page). It distinguishes a reused
	// session id from the session that produced these events. Additive: absent
	// from a provider that predates it or when the store has no identity.
	Incarnation string         `json:"incarnation,omitempty"`
	Events      []RuntimeEvent `json:"events,omitempty"`

	// v2 "runtime-events-history" feature (runtime-events-page; also uses ReqID,
	// OK, Error, SessionID, Runtime, Seq and Events). Events are ascending and Seq
	// is the ordinal of the last one, exactly as in a runtime-events frame. HeadSeq
	// is the session's newest ordinal when the page was read: subscribing with
	// afterSeq = HeadSeq continues live with no gap and no overlap. HasMore says
	// older events exist; request them with beforeSeq = Seq-len(Events)+1.
	HeadSeq int64 `json:"headSeq,omitempty"`
	HasMore bool  `json:"hasMore,omitempty"`

	// direct-enroll-v1 (direct-enroll-result; also uses ReqID).
	DirectEnroll *DirectEnrollResult `json:"directEnroll,omitempty"`

	// direct-wake-v1 (direct-wake; also uses ReqID).
	DirectWake *DirectWake `json:"directWake,omitempty"`

	// direct-approval-v1 (direct-approval-verify; also uses ReqID).
	DirectApproval *DirectApprovalVerify `json:"directApproval,omitempty"`
}

// Frame limits (GSR-027, GSR-049). A connection with a read limit fails a line
// that would exceed it, so a peer that never sends a newline, or sends one
// oversized line, cannot grow the reader's memory without bound. The limit is
// opt-in: NewConn keeps the historical unbounded behavior until a caller sets
// one with SetReadLimit.
const (
	// MaxFrameBytes is the suggested bound on one JSON line, newline included,
	// once the peer is authenticated. It matches amux's internal line codec and
	// leaves room for base64 pane payloads.
	MaxFrameBytes = 8 << 20
	// HandshakeFrameBytes is the suggested bound for a connection's first,
	// unauthenticated frame (hello, register, provider-revoke). A server applies
	// it with SetReadLimit before authentication and raises the limit once the
	// peer is authenticated.
	HandshakeFrameBytes = 64 << 10
	// HandshakeTimeout is the suggested deadline for completing the opening
	// exchange. Apply it with SetDeadline and clear it (zero time) afterwards.
	HandshakeTimeout = 10 * time.Second
)

// ErrFrameTooLarge reports a line longer than the connection's read limit. The
// stream position is undefined after it: close the connection.
var ErrFrameTooLarge = errors.New("harnessproto: frame exceeds read limit")

// ErrDeadlineUnsupported reports a deadline request on a stream that has no
// deadlines (for example plain stdio). net.Conn and *tls.Conn support them.
var ErrDeadlineUnsupported = errors.New("harnessproto: stream does not support deadlines")

// FrameTooLargeError carries the limit that was exceeded. It matches
// ErrFrameTooLarge with errors.Is.
type FrameTooLargeError struct{ Limit int }

func (e *FrameTooLargeError) Error() string {
	return fmt.Sprintf("harnessproto: frame exceeds read limit of %d bytes", e.Limit)
}

// Is makes errors.Is(err, ErrFrameTooLarge) true.
func (e *FrameTooLargeError) Is(target error) bool { return target == ErrFrameTooLarge }

// Conn is a typed harnessproto connection: one JSON object per line over any byte
// stream (unix socket, TCP under TLS, stdio, net.Pipe). Writes are serialized.
// Reads return whole lines, so large base64 pane payloads stream fine. With a
// read limit set (SetReadLimit), an oversized or newline-free line fails with
// ErrFrameTooLarge instead. Reads are meant for one goroutine at a time.
type Conn struct {
	rwc   io.ReadWriteCloser
	r     *bufio.Reader
	mu    sync.Mutex   // serializes concurrent writers
	limit atomic.Int64 // per-line read bound; 0 means unbounded
}

// NewConn wraps a stream for harnessproto framing. It has no read limit, as
// before; call SetReadLimit to bound reads.
func NewConn(rwc io.ReadWriteCloser) *Conn {
	return &Conn{rwc: rwc, r: bufio.NewReaderSize(rwc, 64*1024)}
}

// SetReadLimit bounds each later line read to n bytes, newline included; n <= 0
// removes the bound. Typical server use: HandshakeFrameBytes until the peer
// authenticates, then MaxFrameBytes or a configured value. A client can apply
// MaxFrameBytes for the whole connection.
func (c *Conn) SetReadLimit(n int) {
	if n < 0 {
		n = 0
	}
	c.limit.Store(int64(n))
}

// ReadLimit reports the current per-line read bound; 0 means unbounded.
func (c *Conn) ReadLimit() int { return int(c.limit.Load()) }

// SetDeadline sets the read and write deadline of the underlying stream; the
// zero time clears it. It returns ErrDeadlineUnsupported when the stream has
// no deadlines. A read or write past the deadline fails with an error matching
// os.ErrDeadlineExceeded; close the connection then.
func (c *Conn) SetDeadline(t time.Time) error {
	if d, ok := c.rwc.(interface{ SetDeadline(time.Time) error }); ok {
		return d.SetDeadline(t)
	}
	return ErrDeadlineUnsupported
}

// SetReadDeadline is SetDeadline for reads only (for example a rolling idle
// deadline).
func (c *Conn) SetReadDeadline(t time.Time) error {
	if d, ok := c.rwc.(interface{ SetReadDeadline(time.Time) error }); ok {
		return d.SetReadDeadline(t)
	}
	return ErrDeadlineUnsupported
}

// SetWriteDeadline is SetDeadline for writes only.
func (c *Conn) SetWriteDeadline(t time.Time) error {
	if d, ok := c.rwc.(interface{ SetWriteDeadline(time.Time) error }); ok {
		return d.SetWriteDeadline(t)
	}
	return ErrDeadlineUnsupported
}

func (c *Conn) Close() error { return c.rwc.Close() }

func (c *Conn) write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err = c.rwc.Write(b)
	return err
}

// readLine returns the next line, newline included, or a *FrameTooLargeError as
// soon as the line would exceed a set read limit. With a limit it never holds
// more than the limit plus the reader's fixed buffer.
func (c *Conn) readLine() ([]byte, error) {
	limit := int(c.limit.Load())
	var line []byte
	for {
		fragment, err := c.r.ReadSlice('\n')
		if limit > 0 && len(line)+len(fragment) > limit {
			return nil, &FrameTooLargeError{Limit: limit}
		}
		switch err {
		case nil:
			if line == nil {
				// Aliases the reader's buffer; valid until the next read, and
				// read decodes it before returning.
				return fragment, nil
			}
			return append(line, fragment...), nil
		case bufio.ErrBufferFull:
			line = append(line, fragment...)
		default:
			return nil, err
		}
	}
}

func (c *Conn) read(v any) error {
	line, err := c.readLine()
	if err != nil {
		return err
	}
	return json.Unmarshal(line, v)
}

// Server-side helpers.
func (c *Conn) WriteMux(m MuxMsg) error { return c.write(m) }
func (c *Conn) ReadHarness() (HarnessMsg, error) {
	var m HarnessMsg
	err := c.read(&m)
	return m, err
}

// Harness-side helpers.
func (c *Conn) WriteHarness(m HarnessMsg) error { return c.write(m) }
func (c *Conn) ReadMux() (MuxMsg, error) {
	var m MuxMsg
	err := c.read(&m)
	return m, err
}

// TokenOK reports whether a registering provider's token authenticates against
// the configured one, in constant time. An empty configured token disables auth.
// Used by the orchestrator (server) side of a v2 registration.
func TokenOK(configured, presented string) bool {
	if configured == "" {
		return true
	}
	return subtle.ConstantTimeCompare([]byte(configured), []byte(presented)) == 1
}

// Negotiate picks the highest version common to the provider's offer and the
// versions the orchestrator supports, or ok=false when there is no overlap
// (fail loudly — the caller replies with ErrBadVersion). Supported must be
// sorted ascending or unordered; the max common value wins regardless.
func Negotiate(offered, supported []int) (version int, ok bool) {
	for _, o := range offered {
		for _, s := range supported {
			if o == s && o > version {
				version, ok = o, true
			}
		}
	}
	return version, ok
}
