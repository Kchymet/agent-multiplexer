package daemon

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"amux/internal/access"
	"amux/internal/agent"
	"amux/internal/claudegoal"
	"amux/internal/codexapp"
	"amux/internal/core"
	"amux/internal/engine"
	"amux/internal/hostprep"
	"amux/internal/panespec"
	"amux/internal/runtimeevents"
	"amux/internal/store"
	"amux/internal/wsops"
)

// This file serves core.ActionSteer: driving the agent *inside* a running
// session (docs/remote-provider-sessions.md §3.1). Like ActionStart it is
// engine-only — it changes no store state — so daemon.handle serves it directly
// and it never reaches wsops.
//
// Delivery is by keystroke to the agent pane's PTY, because that is the only
// input an interactive runtime (the Claude Code and Codex TUIs) actually has.
// Which bytes each runtime expects is the agent-kind registry's business
// (agent.Harness.Keys), not a switch here: adding a kind must not mean editing
// the daemon.

// steerStartSettle is how long a just-started runtime is given to paint its
// composer before the text is typed into it. A TUI that hasn't finished booting
// drops keystrokes, so typed text waits until the runtime is this old — whether
// the `prompt` started the agent or found it already launched (creation starts
// an agent before a remote client's follow-up prompt arrives).
// It is a heuristic, which is exactly why a steering verb reports "accepted"
// rather than "applied".
const steerStartSettle = 2 * time.Second

// steerEffectAdmissionTimeout bounds only a deferred launch or structured
// turn/start admission. The model turn itself waits outside the global daemon
// admission lock.
const steerEffectAdmissionTimeout = 10 * time.Second

// steer delivers one steering verb to a session's agent pane. It returns an
// error the caller surfaces verbatim, so every refusal says why: an unsteerable
// agent kind, a stopped agent, a missing field, an unparseable decision.
//
// It never blocks on the PTY: engine.Instance.InputSequence queues and returns, so
// a child that has stopped draining its input can't stall the connection loop
// that called this.
func (d *Daemon) steer(ctx context.Context, a core.Action) error {
	verb := a.Fields[core.SteerVerb]
	if a.ID == "" {
		return fmt.Errorf("steer: need a session id")
	}
	// Whatever the verb, the session is not at a safe point for a harness
	// restart or a daemon self-update until its effect has settled.
	d.noteSteer(a.ID)
	if d.selfUpdate.restart.Load() {
		// The daemon committed to restarting into an update with every agent
		// idle; typed input now could be lost with the old process.
		return fmt.Errorf("the daemon is restarting to load an amux update; agents resume their conversations in a few seconds, retry then")
	}
	if d.engine == nil {
		return fmt.Errorf("engine unavailable")
	}
	if d.recovery != nil && verb == core.SteerStop {
		if err := d.recordRecoveryStop(a.ID); err != nil {
			journal(a.ID, core.JournalError, "could not persist stop for automatic recovery")
		}
	}
	return d.steerUnconsumed(ctx, a, verb)
}

func (d *Daemon) steerUnconsumed(ctx context.Context, a core.Action, verb string) error {

	h, sess, err := d.steerTarget(a.ID)
	if err != nil {
		return err
	}
	// The goal verb is scoped to exactly what amux advertises a goal for: a
	// session whose role and runtime give it a supervised native goal (a
	// workgroup coordinator on the goal runtime). An ordinary App Server worker
	// keeps its upstream native goal tracking and restart behaviour untouched —
	// amux simply does not establish or control goals on its behalf.
	if verb == core.SteerGoal && !agent.GoalMode(sess) {
		return fmt.Errorf("goal: agent %s is not a goal session (goal mode is the workgroup coordinator's, on the %s or %s runtime)", a.ID, agent.GoalRuntime, agent.HookGoalRuntime)
	}
	// A Claude coordinator's goal is amux's own (internal/claudegoal): the
	// control is a state change in its session-local goal file. Resuming a goal
	// on an idle coordinator also nudges it back to work, since no Stop hook
	// will fire until a turn runs; the nudge is an ordinary prompt below.
	if verb == core.SteerGoal && agent.HookGoals(sess) {
		resume, err := steerHookGoal(sess, a.Fields)
		if err != nil || !resume {
			return err
		}
		in, ok := d.engine.Lookup(engine.Key{AgentID: a.ID, Tab: panespec.TabAgent})
		if !ok || in == nil || h.Activity(sess) != engine.ActivitySafe {
			return nil // stopped or mid-turn: the next turn's Stop hook continues it
		}
		verb = core.SteerPrompt
		a.Fields = map[string]string{core.SteerVerb: verb, core.SteerText: claudegoal.ResumePrompt, steerOriginField: steerOriginAmux}
		// The goal is resumed either way. If the composer is not free the nudge
		// is not typed: the user is at the keyboard, and their next prompt
		// continues the goal.
		if err := d.steerPTY(ctx, a, verb, h, sess); err != nil {
			var busy *composerBusyError
			if errors.As(err, &busy) {
				journal(a.ID, core.JournalInfo, "goal resumed; amux did not type its nudge: "+err.Error())
				return nil
			}
			return err
		}
		return nil
	}

	// Structured control (AGE-181): a Codex session under the App Server supervisor
	// is steered by JSON-RPC, not keystrokes. Route to the supervisor and skip the
	// entire PTY path. A structured session whose supervisor is not live yet is
	// started by `prompt` alone, mirroring the PTY "prompt starts a stopped agent"
	// rule.
	if d.codex != nil {
		if sup, ok := d.codex.Get(a.ID); ok {
			if verb == core.SteerPermission {
				requestID := a.Fields[core.SteerRequestID]
				if err := checkStructuredPermissionRequest(sup, requestID); err != nil {
					return err
				}
				return d.permissions.consume(a.ID, a.Fields[access.RuntimeGenerationField], requestID, sup, func() error {
					if err := revalidateDeferred(ctx); err != nil {
						return err
					}
					current, ok := d.codex.Get(a.ID)
					if !ok || current != sup {
						return fmt.Errorf("permission runtime was replaced")
					}
					return checkStructuredPermissionRequest(sup, requestID)
				}, func() error {
					return d.steerStructured(ctx, a.ID, sup, verb, a.Fields)
				})
			}
			return d.steerStructured(ctx, a.ID, sup, verb, a.Fields)
		}
		if d.structuredControl(sess) {
			if verb != core.SteerPrompt {
				return fmt.Errorf("agent %s is not running (only %q starts a stopped agent)", a.ID, core.SteerPrompt)
			}
			return d.startStructuredForPrompt(ctx, sess, a.Fields)
		}
	}

	if verb == core.SteerGoal {
		return fmt.Errorf("goal: agent %s has no supervised runtime to hold a goal (start it first)", a.ID)
	}
	return d.steerPTY(ctx, a, verb, h, sess)
}

// steerPTY serves a verb by keystroke to the agent pane's PTY.
func (d *Daemon) steerPTY(ctx context.Context, a core.Action, verb string, h agent.Harness, sess store.Session) error {
	keys := h.Keys()
	if !keys.Steerable() {
		return fmt.Errorf("agent kind %q has no steering keys", agent.Canonical(sess.Agent))
	}
	payload, err := steerPayload(verb, keys, a.Fields)
	if err != nil {
		return err
	}

	key := engine.Key{AgentID: a.ID, Tab: panespec.TabAgent}
	in, ok := d.engine.Lookup(key)
	if ok {
		// The agent is up. An interrupt key that is destructive at an idle prompt
		// (Claude Code's Ctrl+C exits on a second press) is only ever sent mid-turn
		// — which is also the honest reading of the verb: `stop` interrupts the
		// current turn, and there isn't one.
		if verb == core.SteerStop && keys.InterruptOnlyWhileBusy &&
			h.Activity(sess) != engine.ActivityBusy {
			return fmt.Errorf("agent %s has no turn running to stop", a.ID)
		}
		if verb == core.SteerPermission {
			if err := checkPermissionRequest(h, sess, a.Fields[core.SteerRequestID]); err != nil {
				return err
			}
			requestID := a.Fields[core.SteerRequestID]
			return d.permissions.consume(a.ID, a.Fields[access.RuntimeGenerationField], requestID, in, func() error {
				if err := revalidateDeferred(ctx); err != nil {
					return err
				}
				current, ok := d.engine.Lookup(key)
				if !ok || current != in {
					return fmt.Errorf("permission runtime was replaced")
				}
				return checkPermissionRequest(h, sess, requestID)
			}, func() error {
				in.InputSequence(payload)
				return nil
			})
		}
		if verb == core.SteerPrompt || verb == core.SteerInterject {
			// A held Claude question has no dialog drawn: the text answers or
			// dismisses it instead of being typed (question_hold.go).
			if handled, err := d.steerHeldQuestion(ctx, sess, a.Fields[core.SteerText], a.Fields[steerOriginField] == steerOriginAmux); handled {
				return err
			}
			// Typed text goes through the one safe delivery path, which never
			// mixes it with a draft in the composer (typed_delivery.go). It also
			// dismisses a question selector (Claude's AskUserQuestion) first: while
			// one is up, typed text would drive the selector and Submit would pick
			// its focused option, so a remote client's typed answer never reached
			// the agent. And "up" is not "booted": creation auto-starts the agent,
			// so a remote client's prompt that follows its add-agent/new-workgroup
			// finds a runtime launched milliseconds ago, and a Claude Code that is
			// still painting drops the submit key; typed text is held until the
			// runtime is as old as the cold-start settle.
			// A person's steer the agent cannot take now is queued for
			// automatic delivery (steer_queue.go).
			return d.queueSteer(a, verb, d.deliverTyped(ctx, typedRequest{
				harness: h, session: sess, instance: in, keys: keys, payload: payload,
				text: a.Fields[core.SteerText], automated: a.Fields[steerOriginField] == steerOriginAmux,
			}))
		}
		in.InputSequence(payload)
		return nil
	}

	// Only `prompt` starts a stopped agent — it reads as "talk to this session",
	// and having to start it first would be a distinction the caller can't see
	// from a remote rail. Interject/stop/permission all act on a turn that must
	// already be in flight, so starting one for them would be a surprise, not a
	// convenience.
	if verb != core.SteerPrompt {
		return fmt.Errorf("agent %s is not running (only %q starts a stopped agent)", a.ID, core.SteerPrompt)
	}
	// Everything this verb can be refused for has now been checked. The cold
	// start it needs takes seconds (a Claude Code boot) and reacquires the
	// session's admission, so it runs as deferred work. A caller that can wait
	// gets its outcome as the action's result once handle has released the
	// action's admission (steer_verify.go): "ok" only once the runtime is up and
	// took the prompt. Progress also reaches the session's runtime-events stream.
	report := coldStartReporter(ctx)
	if !d.startDeferredContext(ctx, func(workCtx context.Context) {
		d.startForSteer(workCtx, a.ID, key, payload, report)
	}) {
		return context.Canceled
	}
	return nil
}

type structuredApprovalReader interface {
	OpenApprovals() []string
}

func checkStructuredPermissionRequest(runtime structuredSteerer, requestID string) error {
	if requestID == "" {
		return fmt.Errorf("permission: request_id is required")
	}
	reader, ok := runtime.(structuredApprovalReader)
	if !ok {
		return fmt.Errorf("permission: structured runtime cannot prove its open requests")
	}
	open := reader.OpenApprovals()
	for _, id := range open {
		if id == requestID {
			return nil
		}
	}
	if len(open) == 0 {
		return fmt.Errorf("permission: no pending request %q (the runtime has no prompt open)", requestID)
	}
	return fmt.Errorf("permission: no pending request %q (the runtime is waiting on %s)", requestID, strings.Join(open, ", "))
}

// bindPermissionRequest is the production seam used by permission-event
// producers before emitting runtime_generation. It binds only an exact request
// proven open on the exact currently published runtime handle; replayed history
// after a restart cannot acquire the replacement generation.
func (d *Daemon) bindPermissionRequest(id, requestID string) (string, error) {
	if d.codex != nil {
		if sup, ok := d.codex.Get(id); ok {
			return d.permissions.bindRequest(id, requestID, sup, func() error {
				current, currentOK := d.codex.Get(id)
				if !currentOK || current != sup {
					return fmt.Errorf("permission runtime was replaced")
				}
				return checkStructuredPermissionRequest(sup, requestID)
			})
		}
	}
	if d.engine == nil {
		return "", fmt.Errorf("engine unavailable")
	}
	h, session, err := d.steerTarget(id)
	if err != nil {
		return "", err
	}
	key := engine.Key{AgentID: id, Tab: panespec.TabAgent}
	in, ok := d.engine.Lookup(key)
	if !ok {
		return "", fmt.Errorf("agent %s is not running", id)
	}
	return d.permissions.bindRequest(id, requestID, in, func() error {
		current, currentOK := d.engine.Lookup(key)
		if !currentOK || current != in {
			return fmt.Errorf("permission runtime was replaced")
		}
		return checkPermissionRequest(h, session, requestID)
	})
}

// steerStructured serves a steering verb for a session under the App Server
// supervisor (AGE-181). Delivery is JSON-RPC, not keystrokes, so this is a
// complete alternative to the PTY payload path — same verbs, same "accepted"
// semantics. `prompt` runs a whole turn, so it is dispatched asynchronously (its
// progress arrives on the runtime-events stream) exactly like the PTY cold-start;
// the shorter verbs answer synchronously with the supervisor's own error. The
// permission verb correlates through the supervisor's approval tracker, which
// rejects a stale or duplicate request id (§3.1), so no separate open-prompt check
// is needed.
// structuredSteerer is the supervisor surface steering needs — the four verbs,
// nothing more. *codexapp.Supervisor satisfies it; a test injects a mock, so the
// routing/dispatch is covered without a real App Server.
type structuredSteerer interface {
	Prompt(ctx context.Context, text string) error
	Interject(ctx context.Context, text string) error
	Cancel(ctx context.Context) error
	Resolve(ctx context.Context, requestID, decision string) error
}

type structuredPromptStarter interface {
	BeginPrompt(ctx context.Context, text string) (func(context.Context) error, error)
}

// goalSteerer is the surface the `goal` verb needs: only a goal session's
// supervisor (codexapp.Config.Goals) meaningfully serves it.
type goalSteerer interface {
	SetGoal(ctx context.Context, u codexapp.GoalUpdate) error
}

func (d *Daemon) steerStructured(ctx context.Context, id string, sup structuredSteerer, verb string, fields map[string]string) error {
	switch verb {
	case core.SteerPrompt:
		text := fields[core.SteerText]
		if text == "" {
			return fmt.Errorf("%s: need %q", verb, core.SteerText)
		}
		if !d.startDeferredContext(ctx, func(workCtx context.Context) {
			d.runStructuredPrompt(workCtx, id, sup, text)
		}) {
			return context.Canceled
		}
		return nil
	case core.SteerInterject:
		text := fields[core.SteerText]
		if text == "" {
			return fmt.Errorf("%s: need %q", verb, core.SteerText)
		}
		return sup.Interject(ctx, text)
	case core.SteerStop:
		// A native interrupt only. Codex keeps the goal active but defers its
		// continuation until the next user turn; nothing here re-triggers it.
		return sup.Cancel(ctx)
	case core.SteerGoal:
		g, ok := sup.(goalSteerer)
		if !ok {
			return fmt.Errorf("goal: agent %s is not a goal session", id)
		}
		u := codexapp.GoalUpdate{Status: fields[core.SteerGoalStatus], Objective: fields[core.SteerGoalObjective]}
		if b := strings.TrimSpace(fields[core.SteerGoalBudget]); b != "" {
			n, err := strconv.ParseInt(b, 10, 64)
			if err != nil || n <= 0 {
				return fmt.Errorf("goal: %q must be a positive integer, got %q", core.SteerGoalBudget, b)
			}
			u.TokenBudget = n
		}
		return g.SetGoal(ctx, u)
	case core.SteerPermission:
		switch fields[core.SteerDecision] {
		case core.SteerAllow, core.SteerDeny, core.SteerAllowSession:
			return sup.Resolve(ctx, fields[core.SteerRequestID], fields[core.SteerDecision])
		default:
			return fmt.Errorf("permission: %q must be %q or %q, got %q",
				core.SteerDecision, core.SteerAllow, core.SteerDeny, fields[core.SteerDecision])
		}
	default:
		return fmt.Errorf("unknown steer verb %q", verb)
	}
}

// runStructuredPrompt drives one turn on a live supervisor after the verb was
// acknowledged. Like startForSteer it runs under the daemon's lifetime (not the
// caller's connection) and reports any failure to the session journal — the
// caller has already been told "accepted".
func (d *Daemon) runStructuredPrompt(ctx context.Context, id string, sup structuredSteerer, text string, onBegin ...func(error)) {
	begun := func(err error) {
		for _, f := range onBegin {
			if f != nil {
				f(err)
			}
		}
	}
	starter, ok := sup.(structuredPromptStarter)
	if !ok {
		structuredJournal(id, core.JournalError, "prompt cancelled: runtime lacks bounded admission")
		begun(fmt.Errorf("prompt to %s cancelled: runtime lacks bounded admission", id))
		return
	}
	var wait func(context.Context) error
	err := d.admitDeferredEffect(ctx, id, func(admitCtx context.Context) error {
		if d.codex != nil {
			current, currentOK := d.codex.Get(id)
			if !currentOK || current != sup {
				return fmt.Errorf("prompt runtime was replaced")
			}
		}
		var beginErr error
		wait, beginErr = starter.BeginPrompt(admitCtx, text)
		if beginErr == nil && wait == nil {
			beginErr = fmt.Errorf("prompt runtime returned no turn waiter")
		}
		return beginErr
	})
	if err != nil {
		structuredJournal(id, core.JournalError, fmt.Sprintf("prompt cancelled before turn start: %v", err))
		begun(fmt.Errorf("prompt to %s cancelled before turn start: %w", id, err))
		return
	}
	// turn/start was accepted: the runtime took the prompt.
	begun(nil)
	if d.steerStarted != nil {
		defer func() {
			select {
			case d.steerStarted <- id:
			default:
			}
		}()
	}
	if err := wait(ctx); err != nil {
		structuredJournal(id, core.JournalError, fmt.Sprintf("prompt: %v", err))
	}
}

// startStructuredForPrompt starts a stopped structured session's App Server and
// delivers the first prompt, all after the verb is acknowledged (a cold start
// takes seconds). Progress and any failure reach the caller as journal/notice
// events on the session's runtime-events stream, mirroring startForSteer.
func (d *Daemon) startStructuredForPrompt(ctx context.Context, sess store.Session, fields map[string]string) error {
	text := fields[core.SteerText]
	if text == "" {
		return fmt.Errorf("%s: need %q", core.SteerPrompt, core.SteerText)
	}
	// Like the PTY cold start, a caller that can wait gets the outcome: "ok"
	// once the App Server is up and accepted turn/start (steer_verify.go).
	report := coldStartReporter(ctx)
	if !d.startDeferredContext(ctx, func(workCtx context.Context) {
		structuredJournal(sess.ID, core.JournalInfo, "starting agent")
		var sup *codexapp.Supervisor
		err := d.admitDeferredEffect(workCtx, sess.ID, func(admitCtx context.Context) error {
			var ensureErr error
			sup, ensureErr = d.ensureSupervisor(admitCtx, sess.ID)
			return ensureErr
		})
		if err != nil {
			// steerStartFailed writes the human journal + daemon log; also surface the
			// failure on the session's single structured event source so a subscriber
			// waiting on the first turn sees why it never came.
			structuredNotice(sess.ID, core.JournalError, fmt.Sprintf("start agent %s: %v", sess.ID, err))
			err = fmt.Errorf("start agent %s: %w", sess.ID, err)
			d.steerStartFailed(sess.ID, err)
			if report != nil {
				report(err)
			}
			return
		}
		d.triggerPoll()
		d.runStructuredPrompt(workCtx, sess.ID, sup, text, report)
	}) {
		return context.Canceled
	}
	return nil
}

// startForSteer performs the work an accepted `prompt` to a stopped agent
// deferred: bring the engine instance up, then type the text into it. It runs
// after the caller has been answered, so nothing it does can be reported by
// returning an error — every outcome is written to the session's journal
// instead, which reaches a subscribed orchestrator as a `notice` event on the
// same stream the agent's own output will arrive on (docs/
// remote-provider-sessions.md §4.6).
//
// ctx is the daemon's lifetime context, not the connection's: the client that
// sent the verb is gone the moment it reads the ack, and a start cancelled by
// its disconnect would leave the session exactly as stuck as the timeout this
// change exists to remove.
//
// After the start it waits (outside any admission) until the runtime takes the
// prompt, and reports that outcome through report: the waiting caller's result.
func (d *Daemon) startForSteer(ctx context.Context, id string, key engine.Key, payload []engine.InputStep, report func(error)) {
	started := func() {
		if d.steerStarted != nil {
			select {
			case d.steerStarted <- id:
			default:
			}
		}
	}
	journal(id, core.JournalInfo, "starting agent")
	var in engine.Instance
	var queued time.Time
	// Start exactly the steered session: a prompt to a workgroup id is a prompt to
	// its coordinator, not a "start every member" (which is what `start <root>`
	// means — see startEngineFor).
	err := d.admitDeferredEffect(ctx, id, func(admitCtx context.Context) error {
		// The prompt being typed below is this start's turn, and the prompt hook
		// makes it the coordinator's goal; a goal continuation on top of it
		// would be a second, competing submission.
		if err := d.startAgentWith(admitCtx, id, startIntent{}); err != nil {
			return err
		}
		var ok bool
		in, ok = d.engine.Lookup(key)
		if !ok || in == nil || !in.Alive() {
			return fmt.Errorf("agent %s did not come up", id)
		}
		queued = time.Now()
		// This is the one typed path that skips deliverTyped's composer check: the
		// runtime was started for this very prompt, so its composer holds no one's
		// draft (and has not been painted yet to read).
		//
		// The runtime is a TUI that has to boot before it will accept typed input,
		// so reserve a delay in the input FIFO instead of sleeping here. Queueing is
		// the exact bounded effect and occurs under final admission; the later delay
		// cannot redirect the bytes to a replacement runtime handle.
		d.deferInput(in, payload)
		return nil
	})
	if err != nil {
		err = fmt.Errorf("start agent %s: %w", id, err)
		d.steerStartFailed(id, err)
		started()
		if report != nil {
			report(err)
		}
		return
	}
	d.triggerPoll()
	started()
	if report == nil {
		return // nobody waits on the outcome: keep the old acknowledgement
	}
	if err := d.awaitPromptAck(ctx, id, in, queued, submitBy(queued, payload)); err != nil {
		d.steerStartFailed(id, err)
		report(err)
		return
	}
	journal(id, core.JournalInfo, "agent started and took the prompt")
	report(nil)
}

// admitDeferredEffect reacquires id's admission even when ctx was captured
// while the original request held a gate. A detached goroutine must never
// trust that inherited marker: the original handler releases the lock before
// this work runs. The effect starts or prompts only session id, so it takes
// that session's admission, not the exclusive gate. The callback is bounded to
// admission/queueing; callers wait for a model turn only after this returns.
func (d *Daemon) admitDeferredEffect(ctx context.Context, id string, effect func(context.Context) error) error {
	admitCtx, cancel := context.WithTimeout(ctx, steerEffectAdmissionTimeout)
	defer cancel()
	if d.steerAdmission != nil {
		if err := d.steerAdmission(admitCtx); err != nil {
			return err
		}
	}
	release := d.admitSessions(id, guardSubject(ctx))
	defer release()
	if err := revalidateDeferred(admitCtx); err != nil {
		return err
	}
	return effect(admitCtx)
}

// steerStartFailed reports a start that failed after the verb was already
// acknowledged. It goes to the session's journal — where the orchestrator that
// sent the verb is watching — and to the daemon log, where a local operator is.
// Neither is optional: the caller has been told "accepted" and would otherwise
// wait forever for a turn that is never coming.
func (d *Daemon) steerStartFailed(id string, err error) {
	log.Printf("steer: %v", err)
	journal(id, core.JournalError, err.Error())
}

// journal appends one line to a session's amux journal, logging a write that
// fails rather than propagating it: the journal is a progress report, and losing
// a line must never be worse than the condition it was reporting.
func journal(id, level, text string) {
	if err := core.AppendJournal(id, level, text); err != nil {
		log.Printf("steer: journal %s: %v", id, err)
	}
}

// structuredJournal reports a structured session's cold-start/failure progress to
// BOTH the human session journal and the session's single structured runtime-event
// log — so the notice reaches a subscriber tailing that one canonical source
// (runtimeRecord resolves a structured session to it alone) as well as the CLI
// journal. Use only for structured (App Server) sessions; a stray call would create
// an events file for a session that has none.
func structuredJournal(id, level, text string) {
	journal(id, level, text)
	structuredNotice(id, level, text)
}

// structuredNotice appends a notice to the session's structured event log only,
// for a site that already recorded the human journal + daemon log elsewhere.
// Best-effort, like journal.
func structuredNotice(id, level, text string) {
	if err := codexapp.AppendNotice(id, level, text); err != nil {
		log.Printf("steer: structured notice %s: %v", id, err)
	}
}

// steerTarget resolves a session id to the harness that knows how to drive it and
// the record naming its conversation — the two things every steering decision
// needs, read once so the store isn't opened twice per verb.
func (d *Daemon) steerTarget(agentID string) (agent.Harness, store.Session, error) {
	s, ok, err := lookupSession(agentID)
	if err != nil {
		return nil, store.Session{}, fmt.Errorf("read session %s: %w", agentID, err)
	}
	if !ok {
		return nil, store.Session{}, fmt.Errorf("no such session %s", agentID)
	}
	return agent.HarnessFor(s.Agent), s, nil
}

// checkPermissionRequest refuses a `permission` verb whose request_id does not
// name a prompt the runtime currently has open. Without it the decision races:
// if the turn moves on between the orchestrator seeing a prompt and its verb
// arriving, the allow/deny keystroke lands on a *different* prompt and is applied
// to an action nobody approved. Refusing is the only safe answer — the caller can
// re-read the runtime-events stream and decide again.
//
// The open set is replayed through the same readers that publish the stream
// (runtimeevents), so the daemon can only ever accept an id a consumer was
// actually told about.
//
// Every caller role must supply a request id. There is no "whatever prompt is
// open" compatibility mode because it cannot be bound to an observed request.
func checkPermissionRequest(h agent.Harness, s store.Session, requestID string) error {
	if requestID == "" {
		return fmt.Errorf("permission: request_id is required")
	}
	open := runtimeevents.OpenPermissions(permissionRecord(h, s))
	ids := make([]string, 0, len(open))
	for _, p := range open {
		if p.RequestID == requestID {
			return nil
		}
		ids = append(ids, p.RequestID)
	}
	if len(ids) == 0 {
		return fmt.Errorf("permission: no pending request %q (the runtime has no prompt open)", requestID)
	}
	return fmt.Errorf("permission: no pending request %q (the runtime is waiting on %s)",
		requestID, strings.Join(ids, ", "))
}

// permissionRecord names the on-disk records a session's permission prompts can
// be read from: the runtime transcript, plus amux's own journal for a runtime
// that resolves its prompts without recording them. It mirrors what the provider
// hands the runtime-events reader (daemon.runtimeRecord), so both see one story.
func permissionRecord(h agent.Harness, s store.Session) runtimeevents.Record {
	path, ok := h.RuntimeTranscriptPath(s)
	if !ok {
		return runtimeevents.Record{}
	}
	perms, _ := h.RuntimePermissionPath(s)
	return runtimeevents.Record{
		Runtime: agent.Canonical(s.Agent), Path: path, Permissions: perms,
	}
}

// lookupSession resolves a session id the way the rail and the pane resolver do
// (wsops.ResolveSession): the built-in console is a synthetic session (never a
// store row); a workgroup id resolves to its coordinator and a repo name to its
// home session — the built-in default sessions — and everything else is read
// from the store. Every daemon-side id → session lookup goes through here so a
// verb that reaches the daemon by id — steering from a remote rail included —
// sees the same inventory the daemon publishes.
func lookupSession(id string) (store.Session, bool, error) {
	s, found, err := wsops.ResolveSession(id)
	if err != nil || !found || s.IsRoot() || s.Archived {
		return s, found, err
	}
	db, err := store.OpenReadOnly()
	if err != nil {
		return s, false, err
	}
	defer db.Close()
	s, err = inheritParentArchive(s, db.GetSession)
	return s, found, err
}

// steerPayload turns a verb plus its fields into the byte writes that serve it,
// in order. The harness supplies paste framing and a delay before submission;
// separate immediate writes alone can coalesce into one TUI paste event.
func steerPayload(verb string, keys agent.Keys, fields map[string]string) ([]engine.InputStep, error) {
	switch verb {
	case core.SteerPrompt, core.SteerInterject:
		text := fields[core.SteerText]
		if text == "" {
			return nil, fmt.Errorf("%s: need %q", verb, core.SteerText)
		}
		if len(keys.TypedNewline) > 0 {
			return typedSteerText(verb, keys, text)
		}
		// An embedded paste delimiter would escape the text frame and become
		// keystrokes. Refuse it rather than silently changing the requested text.
		if len(keys.PasteEnd) > 0 && (strings.Contains(text, string(keys.PasteStart)) || strings.Contains(text, string(keys.PasteEnd))) {
			return nil, fmt.Errorf("%s: text contains a terminal paste delimiter", verb)
		}
		pasted := append(append(append([]byte(nil), keys.PasteStart...), []byte(text)...), keys.PasteEnd...)
		return []engine.InputStep{{Bytes: pasted}, {Bytes: keys.Submit, DelayBefore: keys.SubmitDelay}}, nil
	case core.SteerStop:
		return []engine.InputStep{{Bytes: keys.Interrupt}}, nil
	case core.SteerPermission:
		switch fields[core.SteerDecision] {
		case core.SteerAllow:
			return []engine.InputStep{{Bytes: keys.Allow}}, nil
		case core.SteerDeny:
			return []engine.InputStep{{Bytes: keys.Deny}}, nil
		default:
			// Never guess at a permission prompt: an unparseable decision is refused
			// rather than resolved in either direction.
			return nil, fmt.Errorf("permission: %q must be %q or %q, got %q",
				core.SteerDecision, core.SteerAllow, core.SteerDeny, fields[core.SteerDecision])
		}
	default:
		return nil, fmt.Errorf("unknown steer verb %q", verb)
	}
}

// typedSteerText types text into the composer as the user's own words (see
// agent.Keys.TypedNewline): newlines become the harness's newline key, tabs
// become spaces (a typed Tab is a composer key, not text), a leading composer
// trigger is neutralized with a space, and any other
// control character is refused, since typed it would be a keystroke rather than
// text. The pieces are spaced so the runtime reads them as typing, not a paste.
func typedSteerText(verb string, keys agent.Keys, text string) ([]engine.InputStep, error) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\t", "    ")
	if text != "" && strings.ContainsRune(keys.TypedTriggers, rune(text[0])) {
		// Typed first, "/" would run a slash command and "!" a shell command;
		// a leading space keeps the steer a prompt (see claudeKeys).
		text = " " + text
	}
	var typed []byte
	for _, r := range text {
		switch {
		case r == '\n':
			typed = append(typed, keys.TypedNewline...)
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
			return nil, fmt.Errorf("%s: text contains control character %U", verb, r)
		default:
			typed = utf8.AppendRune(typed, r)
		}
	}
	chunk := keys.TypeChunk
	if chunk <= 0 {
		chunk = len(typed)
	}
	var steps []engine.InputStep
	for start := 0; start < len(typed); {
		end := start + chunk
		if end > len(typed) {
			end = len(typed)
		}
		// Never split a UTF-8 sequence across pieces.
		for end < len(typed) && !utf8.RuneStart(typed[end]) {
			end++
		}
		step := engine.InputStep{Bytes: typed[start:end]}
		if start > 0 {
			step.DelayBefore = keys.TypeDelay
		}
		steps = append(steps, step)
		start = end
	}
	return append(steps, engine.InputStep{Bytes: keys.Submit, DelayBefore: keys.SubmitDelay}), nil
}

// deferInput reserves the startup wait in the same FIFO as subsequent input,
// so a second prompt cannot overtake the prompt that started the runtime.
func (d *Daemon) deferInput(in engine.Instance, payload []engine.InputStep) {
	d.holdUntilBooted(payload)
	in.InputSequence(payload)
}

// holdUntilBooted makes payload wait until its runtime has been running for the
// startup settle. The wait is measured from the runtime's own start, not from
// when the text was queued, so a prompt queued behind one already held does not
// wait a second settle, and one sent to a long-running agent does not wait.
func (d *Daemon) holdUntilBooted(payload []engine.InputStep) {
	if len(payload) == 0 {
		return
	}
	settle := d.steerSettle
	if settle == 0 {
		settle = steerStartSettle
	}
	payload[0].NotBeforeAge = settle
}

// steerHookGoal applies the host `goal` control to a Claude coordinator's goal
// file through the pinned session root, and reports whether the goal was
// resumed. Claude goals have no token accounting, so a token budget is refused
// rather than silently dropped.
func steerHookGoal(sess store.Session, fields map[string]string) (resume bool, err error) {
	if strings.TrimSpace(fields[core.SteerGoalBudget]) != "" {
		return false, fmt.Errorf("goal: %q is not supported on a %s coordinator (its goal is bounded by %d continuations, not tokens)",
			core.SteerGoalBudget, agent.HookGoalRuntime, claudegoal.MaxContinuations)
	}
	root, err := hostprep.OpenSession(sess.Dir)
	if err != nil {
		return false, fmt.Errorf("goal: open session %s: %w", sess.ID, err)
	}
	defer root.Close()
	b, err := root.ReadFile(claudegoal.StateRel)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("goal: read goal state: %w", err)
	}
	cur, err := claudegoal.Decode(b)
	if err != nil {
		return false, err
	}
	next, resume, err := claudegoal.Control(cur, fields[core.SteerGoalStatus], fields[core.SteerGoalObjective], time.Now())
	if err != nil {
		return false, err
	}
	if err := root.AtomicWrite(claudegoal.StateRel, claudegoal.Encode(next), 0o600); err != nil {
		return false, fmt.Errorf("goal: write goal state: %w", err)
	}
	return resume, nil
}
