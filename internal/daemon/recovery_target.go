package daemon

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"

	"amux/internal/agent"
	"amux/internal/claudegoal"
	"amux/internal/codexapp"
	"amux/internal/continuation"
	"amux/internal/core"
	"amux/internal/engine"
	"amux/internal/prwatch"
	"amux/internal/runtimeevents"
	"amux/internal/store"
	hp "github.com/kchymet/agent-multiplexer/harnessproto"
)

type recoveryTarget struct {
	session                           store.Session
	identity, reason, thread, goalKey string
	live                              any
	e                                 recoveryEvidence
}

func reviewHold(row core.Session) bool {
	if row.SubState == hp.RollupWaitingMerge || row.SubState == hp.RollupWaitingReview {
		return true
	}
	if row.PRs != nil {
		for _, pr := range *row.PRs {
			if pr.State == "open" && !pr.Draft && pr.Checks != "fail" && pr.Mergeable != "conflicting" && pr.ReviewDecision != "changes_requested" {
				return true
			}
		}
	}
	return false
}

func (d *Daemon) recoveryCandidate(id string, restart bool) (recoveryTarget, string) {
	var none recoveryTarget
	row, found := d.find(id)
	if !found || row.Archived || reviewHold(row) {
		return none, ""
	}
	s, ok, err := lookupSession(id)
	if err != nil || !ok || s.Archived || s.RootID != row.RootID {
		return none, ""
	}
	if !d.recoveryEnabled(s) {
		return none, "auto-resume off"
	}
	goal := agent.GoalMode(s)
	if !goal && (s.Role() != store.RoleAgent || store.NormalizeMode(s.Mode) != store.ModeTask) {
		return none, ""
	}
	kind := agent.Canonical(s.Agent)
	if kind != "claude" && kind != "codex" {
		return none, ""
	}
	live, _ := d.currentRuntime(id)
	if !runtimeAlive(live) {
		live = nil
	}
	if !restart && live != nil && !d.structuredControl(s) && agent.HarnessFor(kind).RailState(s) == core.StateRunning {
		return none, ""
	}
	if d.answers != nil {
		if pending, err := d.answers.AnswerPending(id); err != nil || pending {
			return none, ""
		}
	}
	d.steerQueuedMu.Lock()
	queued := len(d.steerQueued[id]) > 0
	d.steerQueuedMu.Unlock()
	if queued || len(d.holds.heldFor(id)) > 0 || len(d.openUserInputsFor(id)) > 0 || d.questionOpen(agent.HarnessFor(kind), s) {
		return none, ""
	}
	if len(d.openPermissionsFor(id, s)) > 0 {
		return none, "permission in inbox"
	}
	c := recoveryTarget{session: s, live: live, thread: s.ClaudeID}
	rec := permissionRecord(agent.HarnessFor(kind), s)
	if d.structuredControl(s) {
		c.thread = codexapp.ResumeThread(id, s.ClaudeID)
		rec = runtimeevents.Record{Runtime: kind, Structured: true, Path: codexapp.EventLogPathFor(id)}
	}
	if c.thread == "" || rec.Path == "" {
		return none, ""
	}
	// Permissions have their own source, whose ordinals would shift as the
	// transcript grows. Check them separately, including unbound stale requests.
	if rec.Permissions != "" && len(runtimeevents.OpenPermissions(rec)) > 0 {
		return none, "permission in inbox"
	}
	rec.Permissions = ""
	page, err := runtimeevents.History(rec, 0, 256)
	if err != nil || page.Head == 0 {
		return none, ""
	}
	e := recoveryHistory(page, c.thread)
	if e.held {
		return none, ""
	}
	key := ""
	if agent.HookGoals(s) {
		g, err := readHookGoal(s)
		if err != nil || g.Status != claudegoal.StatusActive || !claudegoal.ContinueOnRestart(g) {
			return none, ""
		}
		key = fmt.Sprint(g.Created, g.Objective)
	} else if d.structuredControl(s) {
		if sup, ok := live.(*codexapp.Supervisor); ok {
			if sup.ThreadID() != c.thread {
				return none, ""
			}
			g, present, known := sup.ObservedGoal()
			if present || goal {
				pending := sup.PendingRecovery()
				if !known || !present || (g.Status != codexapp.GoalActive && !(g.Status == codexapp.GoalPaused && pending != "")) {
					return none, ""
				}
				key = sup.RestartWork().GoalKey
				if pending != "" && pending == key && e.reason == "" {
					e.reason = continuation.Restart
				}
				if key == "" {
					return none, ""
				}
			}
		} else {
			key = codexapp.ActiveGoalKey(id, c.thread)
			if goal && key == "" {
				return none, ""
			}
		}
	}
	c.goalKey = key
	c.identity = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s/%d/%s/%s/%s", s.RootID, s.Created, kind, c.thread, key))))
	c.e = e
	c.reason = e.reason
	// A stored initial assignment or an observed human turn plus evidence
	// that it was interrupted. Never treat an idle task row as an obligation.
	if live == nil && c.reason == "" && (e.running || key != "" || (page.HasMore && !e.ended && e.progress > 0)) {
		c.reason = continuation.Crash
	}
	if r, err := readRecovery(id); err == nil && r.Identity == c.identity && r.Interrupted == e.last && r.Reason == continuation.Restart && !r.Stopped {
		c.reason = r.Reason
	}
	if key == "" && strings.TrimSpace(s.Prompt) == "" && e.assignment == 0 && !restart && c.reason != continuation.Restart {
		return none, ""
	}
	if restart && (!e.ended || key != "") {
		c.reason = continuation.Restart
	}
	if c.reason == "" {
		return none, ""
	}
	return c, ""
}

type recoveryStarter struct {
	sup *codexapp.Supervisor
	key string
}

func (a recoveryStarter) BeginPrompt(ctx context.Context, text string) (func(context.Context) error, error) {
	return a.sup.BeginRecovery(ctx, text, a.key)
}

// Keep the durable fence up after an uncertain write, including a lost turn/start reply.
func (d *Daemon) resumeCandidate(ctx context.Context, c recoveryTarget, text string) prwatch.Delivery {
	s := c.session
	if c.live == nil {
		if !d.structuredControl(s) {
			if d.startAgentWith(ctx, s.ID, startIntent{recoveryPrompt: text, thread: c.thread}) != nil {
				return prwatch.Deferred
			}
			return prwatch.Delivered
		}
		sup, err := d.ensureSupervisor(ctx, s.ID)
		if err != nil {
			return prwatch.Deferred
		}
		if sup.ThreadID() != c.thread {
			return prwatch.Deferred
		}
		// A changed or newly paused goal is never a substitute for the
		// assignment we admitted. Recheck after the thread handshake.
		if _, present, known := sup.ObservedGoal(); !known || present != (c.goalKey != "") || sup.RestartWork().GoalKey != c.goalKey {
			return prwatch.Deferred
		}
		if ok, _ := sup.AtSafePoint(); !ok {
			return prwatch.Deferred
		}
		c.live = sup
	}
	if sup, ok := c.live.(*codexapp.Supervisor); ok {
		result, _ := d.beginStructuredPRWake(ctx, s.ID, recoveryStarter{sup, c.goalKey}, text)
		return result
	}
	in, ok := c.live.(engine.Instance)
	if !ok {
		return prwatch.Deferred
	}
	h := agent.HarnessFor(s.Agent)
	keys := h.Keys()
	payload, err := steerPayload(core.SteerPrompt, keys, map[string]string{core.SteerText: text})
	if err != nil {
		return prwatch.Deferred
	}
	wrote := false
	err = d.deliverTyped(ctx, typedRequest{harness: h, session: s, instance: in, keys: keys, payload: payload, text: text, automated: true, recovery: true, beforeInput: func() { wrote = true }})
	if err == nil {
		return prwatch.Delivered
	}
	if wrote {
		return prwatch.Indeterminate
	}
	return prwatch.Deferred
}
