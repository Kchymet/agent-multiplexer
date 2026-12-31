package daemon

import (
	"errors"
	"io/fs"

	"amux/internal/agent"
	"amux/internal/claudegoal"
	"amux/internal/codexapp"
	"amux/internal/core"
	"amux/internal/engine"
	"amux/internal/hostprep"
	"amux/internal/panespec"
	"amux/internal/store"
)

// Embedding Key preserves the legacy live-agents journal's JSON shape. Older
// entries have no work intent and restore the conversation without submitting.
type restartRecord struct {
	engine.Key
	Runtime      string                `json:"runtime,omitempty"`
	Conversation string                `json:"conversation,omitempty"`
	ResumeWork   bool                  `json:"resumeWork,omitempty"`
	Codex        *codexapp.RestartWork `json:"codex,omitempty"`
}

func (d *Daemon) captureRestart(k engine.Key) restartRecord {
	r := restartRecord{Key: k}
	if k.Tab != panespec.TabAgent {
		return r
	}
	s, ok, err := lookupSession(k.AgentID)
	if err != nil || !ok || s.Archived {
		return r
	}
	r.Runtime, r.Conversation = agent.Canonical(s.Agent), s.ClaudeID
	if d.structuredControl(s) {
		if work, ok := d.codex.RestartSnapshot()[s.ID]; ok {
			r.Codex = &work
		}
		return r
	}
	// A waiting permission/question is not running work. Use the explicit hook
	// state rather than the coarser ActivityBusy (which includes waiting), or
	// inferred transcript freshness (which can outlive a deliberate pause).
	if h, ok := core.SessionHookState(s.ID, s.ClaudeID); ok {
		r.ResumeWork = h.State == core.StateRunning
	}
	return r
}

func (r restartRecord) apply(spec *panespec.LaunchSpec) *codexapp.RestartWork {
	s := spec.Session
	if r.Runtime != agent.Canonical(s.Agent) || r.Conversation != s.ClaudeID || s.Archived {
		return nil
	}
	spec.ResumeWork = r.ResumeWork
	return r.Codex
}

// startIntent is what a launch knows about the session's past: the restart
// journal record for it, if any, and whether an eligible goal may be resumed
// from its own durable record (resumeGoal). A `prompt` that cold-starts a
// stopped coordinator passes no goal resume: the prompt it carries is the turn,
// and the prompt hook makes it the goal.
type startIntent struct {
	recoveryPrompt, thread string
	record                 *restartRecord
	resumeGoal             bool
}

// restartIntent restores the conversation immediately. For workgroups the
// scheduler owns submission, including legacy journals. Codex keeps native
// ownership of its matching goal, so never also send a task continuation.
func (d *Daemon) restartIntent(intent startIntent, spec *panespec.LaunchSpec) *codexapp.RestartWork {
	s := spec.Session
	if s.Archived || !d.recoveryEnabled(s) {
		return nil
	}
	if intent.recoveryPrompt != "" {
		spec.ResumeWork = true
		spec.ResumePrompt = intent.recoveryPrompt
		return nil
	}
	var work *codexapp.RestartWork
	if intent.record != nil {
		work = intent.record.apply(spec)
	}
	if s.Role() != store.RoleAgent && s.Role() != store.RoleCoordinator {
		return work
	}
	spec.ResumeWork = false
	if intent.resumeGoal {
		d.stageRestart(s, intent.record)
	}
	if work != nil && work.GoalKey != "" {
		return work
	}
	return nil
}

// readHookGoal reads a Claude coordinator's goal file through its pinned
// session root. A missing file is no goal.
func readHookGoal(sess store.Session) (claudegoal.State, error) {
	root, err := hostprep.OpenSession(sess.Dir)
	if err != nil {
		return claudegoal.State{}, err
	}
	defer root.Close()
	b, err := root.ReadFile(claudegoal.StateRel)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return claudegoal.State{}, err
	}
	return claudegoal.Decode(b)
}
