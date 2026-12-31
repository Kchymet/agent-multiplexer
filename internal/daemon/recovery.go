package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"amux/internal/access"
	"amux/internal/agent"
	"amux/internal/amuxcfg"
	"amux/internal/codexapp"
	"amux/internal/continuation"
	"amux/internal/core"
	"amux/internal/envcompat"
	"amux/internal/items"
	"amux/internal/runtimeevents"
	"amux/internal/store"
	hp "github.com/kchymet/agent-multiplexer/harnessproto"
)

// Import pre-upgrade running evidence before the old live journal rotates.
// An idle or completed task must not be revived merely because it was hosted.
func (d *Daemon) stageRestart(s store.Session, rec *restartRecord) {
	if agent.NativeGoals(s) {
		return
	}
	if !agent.GoalMode(s) && (rec == nil || rec.Runtime != agent.Canonical(s.Agent) || rec.Conversation != s.ClaudeID || (!rec.ResumeWork && (rec.Codex == nil || !rec.Codex.Continue))) {
		return
	}
	c, _ := d.recoveryCandidate(s.ID, true)
	if c.identity == "" || c.reason != continuation.Restart || (rec != nil && rec.Codex != nil && rec.Codex.ThreadID != c.thread) {
		return
	}
	r, err := readRecovery(s.ID)
	if err != nil || (r.Stopped && r.Identity == c.thread && c.e.assignment <= r.Assignment) {
		return
	}
	if r.Identity == c.identity && c.e.assignment <= r.Assignment && c.e.progress <= r.Progress {
		if r.Sent && c.e.last <= r.Last {
			return
		}
	} else {
		r = recoveryRecord{Identity: c.identity, Assignment: c.e.assignment, Progress: c.e.progress}
	}
	if r.Escalated {
		return
	}
	r.Reason = c.reason
	r.Interrupted = c.e.last
	if err := r.save(s.ID); err != nil {
		journal(s.ID, core.JournalError, "could not save interrupted turn")
	}
}

func (d *Daemon) recordRecoveryStop(id string) error {
	s, ok, err := lookupSession(id)
	if err != nil || !ok {
		return err
	}
	// A new human assignment supersedes this explicit hold.
	rec := permissionRecord(agent.HarnessFor(s.Agent), s)
	thread := s.ClaudeID
	if d.structuredControl(s) {
		thread = codexapp.ResumeThread(id, s.ClaudeID)
		rec = runtimeevents.Record{Runtime: "codex", Structured: true, Path: codexapp.EventLogPathFor(id)}
	}
	rec.Permissions = ""
	page, _ := runtimeevents.History(rec, 0, 256)
	return (recoveryRecord{Stopped: true, Assignment: page.Head, Identity: thread}).save(id)
}

// One host-owned record per session. No prompts, objectives or tool arguments.
// Session admission serializes mutations, including a concurrent manual stop.
type recoveryRecord struct {
	Identity                                string
	Assignment, Progress, Last, Interrupted int64
	Attempts                                int
	Due                                     time.Time
	Reason                                  string
	Stopped, Sent, Escalated                bool
}

type recoveryPolicy struct {
	Enabled *bool    `json:"enabled"`
	Exclude []string `json:"exclude"`
}

type recoveryScheduler struct {
	policy recoveryPolicy
	status sync.Map // session -> display string
}

func newRecoveryScheduler() *recoveryScheduler {
	r := new(recoveryScheduler)
	top, err := amuxcfg.Read()
	if raw, ok := top["recovery"]; ok && err == nil {
		err = json.Unmarshal(raw, &r.policy)
	}
	if err != nil {
		off := false
		r.policy.Enabled = &off
	}
	return r
}

func (d *Daemon) recoveryEnabled(s store.Session) bool {
	if d.recovery == nil {
		return true
	}
	p := d.recovery.policy
	restore := envcompat.Getenv("AMUX_RESTORE")
	return restore != "0" && restore != "false" && (p.Enabled == nil || *p.Enabled) &&
		!slices.Contains(p.Exclude, s.ID) && !slices.Contains(p.Exclude, s.RootID) &&
		(!agent.GoalMode(s) || d.goalAutoResume)
}

func recoveryPath(id string) string {
	return filepath.Join(core.StateDir(), "recovery", fmt.Sprintf("%x.json", sha256.Sum256([]byte(id))))
}

func readRecovery(id string) (recoveryRecord, error) {
	var r recoveryRecord
	b, err := os.ReadFile(recoveryPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	err = json.Unmarshal(b, &r)
	if r.Attempts < 0 || r.Attempts > 3 {
		return r, errors.New("invalid attempt count")
	}
	return r, err
}

func (r recoveryRecord) save(id string) error {
	path := recoveryPath(id)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err = os.WriteFile(path+".tmp", b, 0600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// Only reclaim old records for deleted sessions. A missing rail row on a
// partial poll or an archived session must never reset the retry counter.
func (d *Daemon) reclaimRecovery() {
	if d.answers == nil {
		return
	}
	dir := filepath.Dir(recoveryPath(""))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	rows, err := d.answers.SessionHeads()
	if err != nil {
		return
	}
	keep := map[string]bool{}
	for _, s := range rows {
		keep[filepath.Base(recoveryPath(s.ID))] = true
	}
	d.recovery.status.Range(func(k, v any) bool {
		if !keep[filepath.Base(recoveryPath(k.(string)))] {
			d.recovery.status.Delete(k)
		}
		return true
	})
	for _, entry := range entries {
		name := entry.Name()
		if keep[name] || entry.IsDir() || (filepath.Ext(name) != ".json" && filepath.Ext(name) != ".tmp") {
			continue
		}
		if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) > 24*time.Hour {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

func (d *Daemon) recoveryLoop(ctx context.Context) {
	if d.recovery == nil {
		return
	}
	var nextCleanup time.Time
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		if time.Now().After(nextCleanup) {
			d.reclaimRecovery()
			nextCleanup = time.Now().Add(time.Hour)
		}
		d.mu.RLock()
		rows := slices.Clone(d.sessions)
		d.mu.RUnlock()
		jobs := make(chan hp.Session)
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() {
				for row := range jobs {
					if ctx.Err() != nil {
						return
					}
					d.recoveryTick(ctx, row.ID, time.Now())
				}
			})
		}
	loop:
		for _, row := range rows {
			if row.Source != "workspace" || row.Section != core.SectionWorkgroups || row.Archived {
				continue
			}
			select {
			case jobs <- row:
			case <-ctx.Done():
				break loop
			}
		}
		close(jobs)
		wg.Wait()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// A stopped session is absent from self-update’s hosted set. Serialize
// cold recovery with its final safe-point check as well.
const coldRecoveryAdmission = "\x00recovery-start"

// Harness auto-review is authoritative. An approval left open afterwards
// needs an explicit one-shot host grant for this exact runtime occurrence.
// Never infer permission from command text, mode, or transcript content.
func (d *Daemon) recoverPermission(ctx context.Context, id string) {
	top, err := amuxcfg.Read()
	if err != nil {
		return
	}
	var policy struct {
		Grants []struct {
			Session    string `json:"session"`
			Generation string `json:"runtime_generation"`
			Request    string `json:"request_id"`
		} `json:"allow_once"`
	}
	if json.Unmarshal(top["recovery"], &policy) != nil {
		return
	}
	release := d.admitSession(id)
	defer release()
	for _, g := range policy.Grants {
		if g.Session != id || g.Generation == "" || g.Request == "" {
			continue
		}

		s, ok, err := lookupSession(id)
		if err != nil || !ok || s.Archived || !d.recoveryEnabled(s) || d.selfUpdate.restart.Load() || ctx.Err() != nil {
			return
		}
		// PTY observations cannot prove which selector owns the next key.
		if !d.structuredControl(s) || d.codex == nil {
			return
		}
		sup, ok := d.codex.Get(id)
		if !ok || checkStructuredPermissionRequest(sup, g.Request) != nil {
			continue
		}
		if res := d.acceptPermission(ctx, core.Action{ID: id, Fields: map[string]string{
			core.SteerRequestID: g.Request, access.RuntimeGenerationField: g.Generation, core.SteerDecision: core.SteerAllow,
		}}); res.OK {
			journal(id, core.JournalInfo, "saved one-shot host authorization for pending permission")
		}
		return
	}
}

func (d *Daemon) recoveryTick(ctx context.Context, id string, now time.Time) {
	// Do expensive history work before admission. A due action re-reads its
	// evidence and all holds under the same gate as manual sends and updates.
	c, why := d.recoveryCandidate(id, false)
	if why == "permission in inbox" {
		d.recoverPermission(ctx, id)
	}
	if why != "" || c.identity == "" {
		d.recovery.status.Store(id, why)
		return
	}
	keys := []string{id, c.session.RootID}
	if c.live == nil {
		keys = append(keys, coldRecoveryAdmission)
	}
	release := d.admitSessions(keys...)
	defer release()
	if ctx.Err() != nil || d.selfUpdate.restart.Load() {
		return
	}
	current, why := d.recoveryCandidate(id, false)
	if why != "" || current.identity != c.identity || current.e != c.e || current.live != c.live {
		return
	}
	c = current
	r, err := readRecovery(id)
	if err != nil {
		d.recovery.status.Store(id, "recovery state unreadable")
		return
	}
	e := c.e
	if r.Stopped && r.Identity == c.thread && e.assignment <= r.Assignment {
		d.recovery.status.Store(id, "recovery paused")
		return
	}
	if r.Identity != c.identity || e.assignment > r.Assignment || (!r.Stopped && e.progress > r.Progress) {
		r = recoveryRecord{Identity: c.identity, Assignment: e.assignment, Progress: e.progress}
	}
	if r.Stopped {
		d.recovery.status.Store(id, "recovery paused")
		return
	}
	if r.Escalated {
		d.recovery.status.Store(id, "recovery needs attention")
		return
	}
	if r.Due.IsZero() {
		jitter := sha256.Sum256([]byte(id))
		r.Due = now.Add(time.Duration(30+int(jitter[0])%31) * time.Second)
		r.Reason = c.reason
		if err = r.save(id); err != nil {
			return
		}
	}
	if now.Before(r.Due) {
		d.recovery.status.Store(id, fmt.Sprintf("recovery %d/3 · %s · next %s", r.Attempts, r.Reason, r.Due.Format("15:04:05")))
		return
	}
	// A successful or ambiguous submission may still be in flight. Never
	// replay it against the same turn, even after losing the daemon.
	if r.Attempts >= 3 || (r.Sent && e.last <= r.Last) {
		d.escalateRecovery(c.session, r)
		return
	}
	if c.live != nil {
		if safe, _ := d.sessionAtSafePoint(id); !safe {
			return
		}
	} else if ok, _ := d.harnessResumable(id); !ok {
		return
	}
	r.Attempts++
	r.Reason = c.reason
	r.Last = e.last
	r.Sent = true
	r.Due = now.Add([]time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute}[r.Attempts-1])
	if err = r.save(id); err != nil {
		return
	}
	d.noteSteer(id)
	journal(id, core.JournalInfo, fmt.Sprintf("auto-resume attempt %d/3 (%s)", r.Attempts, r.Reason))
	d.recovery.status.Store(id, fmt.Sprintf("resuming %d/3 · %s", r.Attempts, r.Reason))
	if !d.resumeCandidate(ctx, c, continuation.Prompt(r.Reason)) {
		r.Sent = false
		if err = r.save(id); err != nil {
			return
		}
		journal(id, core.JournalError, "auto-resume deferred before delivery")
	}
}

func (d *Daemon) escalateRecovery(s store.Session, r recoveryRecord) {
	if d.answers == nil {
		return
	}
	group := s.RootID
	if group == "" {
		group = s.ID
	}
	_, _, err := d.answers.RaiseItem(s.ID, group, items.GlobalInbox(), items.Raise{
		Kind: items.KindRisk, Title: "Automatic recovery stopped for " + s.ID,
		Detail: fmt.Sprintf("No verified progress after %d attempt(s) (%s). Check the existing conversation before sending another prompt.", r.Attempts, r.Reason),
	}, time.Now().UnixMilli())
	if err != nil {
		return
	}
	r.Escalated = true
	if r.save(s.ID) == nil {
		journal(s.ID, core.JournalError, "automatic recovery stopped · check inbox")
		d.recovery.status.Store(s.ID, "recovery needs attention")
	}
}
