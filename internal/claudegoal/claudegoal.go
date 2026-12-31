// Package claudegoal is goal mode for a Claude Code workgroup coordinator.
//
// Claude Code has no native goal engine, so amux supplies one from two Claude
// hooks and a small state file in the coordinator's own session directory
// (StatePath):
//
//   - UserPromptSubmit (`amux agent goal prompt --hook`): every user task becomes
//     the active goal. A reply to a question the coordinator asked keeps the
//     current objective and re-activates it; a prompt that is not the user's —
//     an amux wake-up (Marker) or a Claude Code harness notification such as a
//     background <task-notification> — is never mistaken for a new task.
//   - Stop (`amux agent goal stop --hook`): while the goal is active the hook
//     blocks the stop and hands Claude a continuation prompt, so the coordinator
//     keeps working across turns until it marks the goal complete, asks the user
//     for input, reports itself blocked, or the user pauses it. A continuation
//     budget (MaxContinuations) bounds a goal that never converges. A goal
//     marked waiting lets exactly the next Stop through and is active again
//     after it, so the turn a background wake-up starts continues the goal.
//
// The model moves its own goal with `amux agent goal complete|ask|blocked`; the
// user pauses, resumes, replaces or clears it with the host's `goal` steer verb.
// A restart of the runtime (agent restart, daemon restart, `amux do start`)
// relaunches an eligible goal with RestartPrompt so it continues without a user
// turn (ContinueOnRestart / OnRestart); the daemon decides that from this file,
// which is the goal's durable record across restarts.
// The file is session-local state, not an authority boundary: it lives in the
// coordinator's writable sandbox, exactly like the model's own update_goal on
// Codex, and nothing outside the coordinator's goal loop trusts it.
//
// This package is pure state and wording; callers do the file I/O (the hook
// commands inside the sandbox, the daemon through a pinned session root).
package claudegoal

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"amux/internal/continuation"
)

// Goal statuses. active, paused, blocked, budgetLimited and complete share the
// Codex App Server's spellings so status surfaces read the same on both
// runtimes. input and waiting are Claude-only: input means the coordinator
// asked the user something and waits for the reply; waiting means it is idle
// until a wake-up — amux's own (a member's turn ended, a member PR moved; see
// docs/pr-watch.md) or one it armed for something amux does not watch — and
// lets exactly one Stop through so it can idle instead of busy-polling under
// goal pressure.
const (
	StatusActive        = "active"
	StatusPaused        = "paused"
	StatusInput         = "input"
	StatusWaiting       = "waiting"
	StatusBlocked       = "blocked"
	StatusBudgetLimited = "budgetLimited"
	StatusComplete      = "complete"
)

// User-side goal controls (the host `goal` steer verb's status field).
const (
	ControlActive   = StatusActive
	ControlPaused   = StatusPaused
	ControlComplete = StatusComplete
	ControlClear    = "clear"
)

// MaxContinuations bounds how many times the Stop hook continues one goal
// without a user turn in between. Codex bounds a goal by tokens; Claude Code
// exposes no usage to a hook, so amux bounds the loop by continuations. Any user
// prompt (a new task, an answer, a resume) resets the count.
const MaxContinuations = 100

// MaxObjectiveBytes caps the objective kept in the state file. The full task is
// already in Claude's conversation; the file only needs enough to show and to
// restate it in a continuation prompt.
const MaxObjectiveBytes = 4 << 10

// ResumePrompt is the text amux types into an idle coordinator when the user
// resumes its goal (after Control has made it active). Its marker prefix tells
// the prompt hook it is a continuation, not a new task.
const ResumePrompt = Marker + "\nThe user resumed this goal. Continue working toward it."

// Marker opens every prompt amux itself types into a Claude goal coordinator
// (ResumePrompt, RestartPrompt, the daemon's PR watcher wake-ups). OnPrompt
// treats a prompt with this exact prefix as a wake-up, never as the user's
// task, so every amux-generated prompt to a hook-goal coordinator must start
// with it. Typed prompts put it on a line of its own, and amux types only into
// an empty composer (daemon/typed_delivery.go), so the marker is never appended
// to text someone else wrote.
const Marker = "[amux goal]"

// RestartPrompt is the continuation a restarted coordinator is launched with
// (the daemon's host-side restart intent, see daemon.restartIntent). It carries
// the marker so the prompt hook treats it as a continuation, never as a new
// task: a restart must not turn the goal into "this session was restarted".
// It is worded for both outcomes because the same launch argument is used
// whether the goal is still eligible (OnRestart continues it) or the user had
// paused or finished it (the state is left exactly as it was).
const RestartPrompt = Marker + " This session was restarted. If your goal is still active, continue working toward it from the existing conversation and current workspace state; any background wake-up you had armed died with the runtime, so re-check what you were waiting on and re-arm it if needed. Do not resume a goal the user paused or that is complete, blocked, or waiting for the user's input, and do not repeat work already completed."

// EnvFile names the goal state file in a Claude goal coordinator's environment
// (wsops.AgentEnv sets it). Its absence means the session is not in Claude goal
// mode.
const EnvFile = "AMUX_GOAL_FILE"

// StatePath is the goal file under a coordinator's session directory. It sits
// beside the session's other private amux state (.amux/claude, the mailbox).
func StatePath(sessionDir string) string { return filepath.Join(sessionDir, StateRel) }

// StateRel is StatePath relative to the session directory.
var StateRel = filepath.Join(".amux", "goal.json")

// State is the persisted goal. The zero value means "no goal".
type State struct {
	Objective     string `json:"objective,omitempty"`
	Status        string `json:"status,omitempty"`
	Continuations int    `json:"continuations,omitempty"`
	// Note is the model's last word on a non-active status: the question it
	// asked (input), why it is blocked, or its completion summary.
	Note    string `json:"note,omitempty"`
	Created int64  `json:"created,omitempty"`
	Updated int64  `json:"updated,omitempty"`
}

// None reports whether there is no goal.
func (s State) None() bool { return s.Status == "" }

// Decode reads a state file's bytes. Missing or empty content is no goal; a
// corrupt file is an error so a caller never silently drops a goal.
func Decode(b []byte) (State, error) {
	var s State
	if len(strings.TrimSpace(string(b))) == 0 {
		return s, nil
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return State{}, fmt.Errorf("goal state: %w", err)
	}
	return s, nil
}

// Encode renders the state for the file.
func Encode(s State) []byte {
	b, _ := json.MarshalIndent(s, "", "  ")
	return append(b, '\n')
}

// OnPrompt applies one submitted prompt. Claude Code's UserPromptSubmit hook
// fires for every prompt it submits, not only the user's, and its payload
// carries no origin field (hook_event_name, prompt, session_title and the
// common session fields only), so the origin is read from the text itself
// (Origin):
//
//   - The restart continuation (RestartPrompt) applies OnRestart.
//   - Any other amux-originated prompt (the Marker prefix: the user's resume
//     nudge, a PR watcher wake-up) and a prompt made only of Claude Code harness
//     blocks (a background task notification, see HarnessTags) are wake-ups
//     (OnWake): they never replace the objective, never reset Created or the
//     continuation count, and only move a waiting goal back to active.
//   - Anything else is the user's. A reply to a pending question (status
//     input) is appended to the objective; any other user prompt — including
//     one while the goal is waiting on members, which was not waiting on the
//     user — is a new task and becomes the goal, replacing whatever was there
//     (a completed, blocked or paused goal included — the user sending a task
//     is the user's instruction to work on it). Harness blocks leading a user
//     prompt are dropped from it.
func OnPrompt(s State, prompt string, now time.Time) State {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return s
	}
	if strings.HasPrefix(prompt, RestartPrompt) || continuation.IsPrompt(prompt) {
		return OnRestart(s, now)
	}
	user, origin := Origin(prompt)
	if origin != OriginUser {
		return OnWake(s, now)
	}
	if !s.None() && s.Objective != "" && s.Status == StatusInput {
		// The reply is input to the goal, not a new task: keep it beside the
		// objective so continuation prompts restate both.
		s.Objective = truncate(s.Objective + "\n\nUser reply: " + user)
		s.Status = StatusActive
		s.Continuations = 0
		s.Note = ""
		s.Updated = now.Unix()
		return s
	}
	return State{Objective: truncate(user), Status: StatusActive, Created: now.Unix(), Updated: now.Unix()}
}

// OnWake applies a prompt that is not the user's: an amux wake-up or a Claude
// Code harness notification. It is the turn a background wake-up the
// coordinator armed (goal wait) starts, so a waiting goal is active again with
// its objective, creation time and continuation count kept — a wake-up is not
// a user turn and earns no fresh budget. Every other state, and no goal at all,
// is left exactly as it was: a wake-up never establishes, replaces, resumes a
// paused goal, or answers a question the coordinator asked the user. (The
// user's own resume goes through Control, which activates the goal before amux
// types ResumePrompt.)
func OnWake(s State, now time.Time) State {
	if s.Status != StatusWaiting || s.Objective == "" {
		return s
	}
	s.Status = StatusActive
	s.Note = ""
	s.Updated = now.Unix()
	return s
}

// Prompt origins (Origin).
const (
	// OriginUser is a prompt the user submitted (typed in the terminal, or
	// sent through the rail, web or a steer prompt).
	OriginUser = "user"
	// OriginAmux is a prompt amux typed: it opens with Marker.
	OriginAmux = "amux"
	// OriginHarness is a prompt Claude Code submitted on its own: nothing but
	// HarnessTags blocks.
	OriginHarness = "harness"
)

// HarnessTags are the XML-style blocks Claude Code submits as a prompt of its
// own (pinned against Claude Code 2.1.x): a background task, Monitor or agent
// notification, a system reminder, a local command's or `!` shell command's
// echoed input and output, and a message from a teammate agent. None of them
// is a task from the user. A slash command (<command-name>) is deliberately
// absent: the user types it.
var HarnessTags = []string{
	"task-notification",
	"system-reminder",
	"local-command-stdout",
	"local-command-stderr",
	"local-command-caveat",
	"bash-input",
	"bash-stdout",
	"bash-stderr",
	"teammate-message",
}

// Origin classifies a submitted prompt and returns the user's text in it. The
// match is strict and structural: an amux prompt must start with Marker
// exactly, and harness blocks are recognised only as complete
// `<tag>…</tag>` blocks from HarnessTags at the very start of the prompt. A
// prompt that is nothing but such blocks (or an unterminated one) is the
// harness's; text after them is the user's, with the blocks dropped.
func Origin(prompt string) (user, origin string) {
	prompt = strings.TrimSpace(prompt)
	if strings.HasPrefix(prompt, Marker) || continuation.IsPrompt(prompt) {
		return "", OriginAmux
	}
	rest, stripped := prompt, false
	for {
		tag, ok := leadingHarnessTag(rest)
		if !ok {
			break
		}
		end := strings.Index(rest, "</"+tag+">")
		if end < 0 {
			return "", OriginHarness // unterminated: everything is inside the block
		}
		rest = strings.TrimSpace(rest[end+len("</"+tag+">"):])
		stripped = true
	}
	if rest == "" && stripped {
		return "", OriginHarness
	}
	return rest, OriginUser
}

func leadingHarnessTag(s string) (string, bool) {
	for _, tag := range HarnessTags {
		if strings.HasPrefix(s, "<"+tag+">") {
			return tag, true
		}
	}
	return "", false
}

// ContinueOnRestart reports whether a restart of the coordinator's runtime
// should continue this goal without a user turn. Only a goal that was being
// worked (active) or idling on a background wake-up (waiting — the wake-up died
// with the runtime, so nothing else would resume it) qualifies, and only while
// it has continuation budget left. Paused, complete, blocked, budget-limited
// goals and one waiting for the user's input are the user's to move.
func ContinueOnRestart(s State) bool {
	if s.None() || s.Objective == "" {
		return false
	}
	switch s.Status {
	case StatusActive, StatusWaiting:
		return s.Continuations < MaxContinuations
	}
	return false
}

// OnRestart applies the restart continuation (RestartPrompt) the daemon
// launches a restarted coordinator with. An eligible goal (ContinueOnRestart)
// is active again and the restart is counted as a continuation: a restart is
// amux's turn, not the user's, so it spends budget rather than earning a fresh
// one — a coordinator that crashes and restarts in a loop is bounded by the
// same MaxContinuations as one that never converges. Any other state is left
// untouched: the prompt then merely reopens the conversation.
func OnRestart(s State, now time.Time) State {
	if !ContinueOnRestart(s) {
		return s
	}
	s.Status = StatusActive
	s.Continuations++
	s.Note = ""
	s.Updated = now.Unix()
	return s
}

// OnStop decides whether Claude may end its turn. While the goal is active it
// returns cont=true with the continuation prompt the Stop hook hands back to
// Claude, and the state with the continuation counted; past MaxContinuations
// the goal becomes budgetLimited and the turn ends.
//
// A waiting goal lets this one Stop through and becomes active again, so the
// next turn — the one the coordinator's armed wake-up starts — ends under goal
// pressure. The continuation count is kept, not reset: the budget bounds turns
// the hook forced, and a wake-up turn is not one of them, but a coordinator
// that only ever waits and wakes must not earn a fresh budget each cycle.
func OnStop(s State, now time.Time) (next State, reason string, cont bool) {
	if s.Status == StatusWaiting {
		s.Status = StatusActive
		s.Updated = now.Unix()
		return s, "", false
	}
	if s.Status != StatusActive {
		return s, "", false
	}
	if s.Continuations >= MaxContinuations {
		s.Status = StatusBudgetLimited
		s.Note = fmt.Sprintf("stopped after %d continuations without a user turn", s.Continuations)
		s.Updated = now.Unix()
		return s, "", false
	}
	s.Continuations++
	s.Updated = now.Unix()
	return s, ContinuationPrompt(s), true
}

// ContinuationPrompt is what the Stop hook feeds Claude to keep the goal going.
// It restates the objective and the only honest ways out of the loop.
func ContinuationPrompt(s State) string {
	return fmt.Sprintf(`amux goal mode: your goal is still active (continuation %d of at most %d), so this turn continues.

Objective: %s

Keep making real progress toward the verified end state: check members' evidence, dispatch or steer work, fix what falls short. Do not restate a plan without acting on it.
- Track every member PR to merged or closed in your COORDINATION.md PR ledger (member, repo#PR, state). Record stack number, order, operator, bases and published heads. Keep dependent layers draft until native retarget and verification. Re-prompt the member on red CI, a conflict, review activity, a landing-base PR left draft, or silence. Never archive a member that still owns an open PR.
- Done and verified: every member PR is merged or closed, or green, marked ready for review (`+"`gh pr ready <n>`"+`) — not left draft; "do not merge" never means draft — and explicitly handed to the user with what needs a human (e.g. merge approval). Then give your final summary with the PR ledger and wrap up as below, which says when to run `+"`amux agent goal complete \"<summary>\"`"+`.
- Wrap up the workgroup (guide: "Wrapping up this workgroup"). Auto-archive only when every PR is verified MERGED on GitHub (`+"`gh pr view <n> --json state,mergedAt`"+`) — never on "opened", "ready" or a member's word — and nothing is pending: no follow-up, open decision, running member or unanswered user message. Then, without asking: final summary in COORDINATION.md, goal complete, final message, and `+"`amux agent done`"+` as the last tool call (never --force). When every PR is green and ready and the only remaining step is the user's merge, do not ask and do not complete the goal yet (a completed goal gets no PR wake-ups): run `+"`amux agent goal wait \"awaiting merge of <repo#PR, …>\"`"+` and end your turn; on each wake re-verify from GitHub and archive without asking once all are MERGED. Ask only when unsure the work is done — a PR closed without merging, partial results, skipped steps, open decisions, follow-ups or inbox items, a member with an unclear outcome, the user seeming to want to continue: before completing the goal, run `+"`amux agent goal ask \"Archive this workgroup?\"`"+`, then AskUserQuestion with Archive now / Keep open: I have more work. Never guess.
- Need a decision only the user can make, or information you cannot find: run `+"`amux agent goal ask \"<question>\"`"+`, then ask it plainly and end your turn. Choose a sensible default for anything optional instead.
- Waiting on members or CI: never busy-poll across continuations, and do not arm a Monitor or run_in_background loop polling member events or gh. If nothing can move until they report, run `+"`amux agent goal wait \"<what you are waiting on>\"`"+` — naming the member/PR awaited — and end your turn: amux wakes you with an [amux goal] update when a member finishes its turn, needs a permission or answer, or stops, and when a member PR's CI, mergeability, review or state changes. To block on one member inside a turn, use `+"`amux agent wait <member> --until ready,idle`"+`, never a sleep loop. Arm your own wake-up only for something amux does not watch.
- Hard blocker that repeats and needs the user: run `+"`amux agent goal blocked \"<reason>\"`"+` and explain it.`,
		s.Continuations, MaxContinuations, s.Objective)
}

// Mark applies one of the model's own transitions: complete, ask (input),
// wait (waiting) or blocked. They need a goal to act on.
func Mark(s State, status, note string, now time.Time) (State, error) {
	if s.None() {
		return s, fmt.Errorf("no goal is set: a goal is established by the user's next task")
	}
	switch status {
	case StatusComplete, StatusInput, StatusWaiting, StatusBlocked:
	default:
		return s, fmt.Errorf("unknown goal transition %q", status)
	}
	s.Status = status
	s.Note = truncate(strings.TrimSpace(note))
	s.Updated = now.Unix()
	return s, nil
}

// Control applies a user-side goal control (the host `goal` steer verb):
// pause, resume (active), complete, clear, optionally replacing the objective.
// resume reports whether the goal is now active after not being active, so the
// caller can nudge an idle coordinator back to work.
func Control(s State, status, objective string, now time.Time) (next State, resume bool, err error) {
	status = strings.TrimSpace(status)
	objective = strings.TrimSpace(objective)
	if status == ControlClear {
		if objective != "" {
			return s, false, fmt.Errorf("goal: status=clear takes no objective")
		}
		return State{}, false, nil
	}
	if status == "" && objective == "" {
		return s, false, fmt.Errorf("goal: nothing to set (need status or objective)")
	}
	switch status {
	case "", ControlActive, ControlPaused, ControlComplete:
	default:
		return s, false, fmt.Errorf("goal: status must be active, paused, complete or clear, got %q", status)
	}
	was := s.Status
	if objective != "" {
		if s.None() {
			s = State{Created: now.Unix(), Status: StatusActive}
		}
		s.Objective = truncate(objective)
	}
	if s.None() {
		return s, false, fmt.Errorf("goal: the coordinator has no goal; give it an objective")
	}
	if status != "" {
		s.Status = status
	}
	if s.Status == StatusActive {
		s.Continuations = 0
	}
	s.Note = ""
	s.Updated = now.Unix()
	return s, s.Status == StatusActive && was != StatusActive, nil
}

// Summary is one human line for `amux agent goal` and status surfaces.
func Summary(s State) string {
	if s.None() {
		return "no goal"
	}
	line := s.Status
	if s.Status == StatusActive && s.Continuations > 0 {
		line += fmt.Sprintf(" (continuation %d/%d)", s.Continuations, MaxContinuations)
	}
	line += ": " + firstLine(s.Objective)
	if s.Note != "" {
		line += " — " + firstLine(s.Note)
	}
	return line
}

func truncate(s string) string {
	if len(s) <= MaxObjectiveBytes {
		return s
	}
	cut := MaxObjectiveBytes
	for cut > 0 && (s[cut]&0xC0) == 0x80 { // do not split a UTF-8 sequence
		cut--
	}
	return s[:cut] + "…"
}

func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if t := strings.Join(strings.Fields(line), " "); t != "" {
			if len(t) > 120 {
				t = t[:117] + "…"
			}
			return t
		}
	}
	return ""
}
