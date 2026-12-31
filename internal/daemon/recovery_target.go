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
	session                  store.Session
	identity, reason, thread string
	live                     any
	e                        recoveryEvidence
}

func reviewHold(row core.Session) bool {
	if row.SubState == hp.RollupWaitingMerge || row.SubState == hp.RollupWaitingReview {
		return true
	}
	if row.PRs != nil {
		for _, pr := range *row.PRs {
			if pr.State == "merged" || pr.State == "closed" || (pr.State == "open" && !pr.Draft && pr.Checks != "fail" && pr.Mergeable != "conflicting" && pr.ReviewDecision != "changes_requested") {
				return true
			}
		}
	}
	return false
}

// Codex can reactivate a native goal during thread/resume, before the first
// scheduler tick. Check durable holds on that path too. Called while the
// permission gate publishes a supervisor, so never try to bind a request.
func (d *Daemon) suppressNativeRecovery(s store.Session) bool {
	if !d.recoveryEnabled(s) {
		return true
	}
	thread := codexapp.ResumeThread(s.ID, s.ClaudeID)
	if thread == "" {
		return false
	}
	if row, ok := d.find(s.ID); ok && reviewHold(row) {
		return true
	}
	r, err := readRecovery(s.ID)
	if err != nil {
		return true
	}
	if d.answers != nil {
		if pending, err := d.answers.AnswerPending(s.ID); err != nil || pending {
			return true
		}
	}
	page, err := runtimeevents.History(runtimeevents.Record{Runtime: "codex", Structured: true, Path: codexapp.EventLogPathFor(s.ID)}, 0, 256)
	if err != nil {
		return r.Stopped
	}
	e := recoveryHistory(page, thread)
	return e.held || (r.Stopped && r.Identity == thread && e.assignment <= r.Assignment)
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
				if !known || !present || g.Status != codexapp.GoalActive {
					return none, ""
				}
				key = sup.RestartWork().GoalKey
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

// Return false only when no input could have reached a runtime. The durable
// fence stays up after an uncertain write, including a lost turn/start reply.
func (d *Daemon) resumeCandidate(ctx context.Context, c recoveryTarget, text string) bool {
	s := c.session
	if c.live == nil {
		if !d.structuredControl(s) {
			return d.startAgentWith(ctx, s.ID, startIntent{recoveryPrompt: text, thread: c.thread}) == nil
		}
		sup, err := d.ensureSupervisor(ctx, s.ID)
		if err != nil {
			return false
		}
		if sup.ThreadID() != c.thread {
			return true
		}
		// thread/resume and the native goal observer own this continuation.
		if _, present, _ := sup.ObservedGoal(); present || agent.NativeGoals(s) {
			return true
		}
		if ok, _ := sup.AtSafePoint(); !ok {
			return true
		}
		c.live = sup
	}
	if sup, ok := c.live.(*codexapp.Supervisor); ok {
		result, _ := d.beginStructuredPRWake(ctx, s.ID, sup, text)
		return result != prwatch.Deferred
	}
	in, ok := c.live.(engine.Instance)
	if !ok {
		return false
	}
	h := agent.HarnessFor(s.Agent)
	keys := h.Keys()
	payload, err := steerPayload(core.SteerPrompt, keys, map[string]string{core.SteerText: text})
	if err != nil {
		return false
	}
	wrote := false
	err = d.deliverTyped(ctx, typedRequest{harness: h, session: s, instance: in, keys: keys, payload: payload, text: text, automated: true, recovery: true, beforeInput: func() { wrote = true }})
	return err == nil || wrote
}
