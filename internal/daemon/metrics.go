package daemon

import (
	"context"
	"strings"
	"time"

	"amux/internal/agent"
	"amux/internal/core"
	"amux/internal/enrich"
	"amux/internal/prwatch"
	"amux/internal/queue"
	"amux/internal/store"
	w "amux/internal/workload"

	hp "github.com/kchymet/agent-multiplexer/harnessproto"
)

type metricEvent struct {
	s     store.MetricSession
	facts []w.Fact
	push  pushWindow
}

func (d *Daemon) measure(id, root string, fs ...w.Fact) {
	d.enqueueMetrics(id, root, metricEvent{facts: fs})
}

func (d *Daemon) enqueueMetrics(id, root string, e metricEvent) {
	inventory := d.metricInventory.Load()
	if inventory == nil {
		return
	}
	s, ok := (*inventory)[id]
	if !ok || root != "" && root != s.RootID && root != s.ID {
		return
	}
	e.s = s
	select {
	case d.metrics <- e:
	default:
	} // partial by contract
}

func (d *Daemon) metricQuestion(id, entry string, at int64, open bool) {
	k := w.Withdrawn
	if open {
		k = w.Ask
	}
	if at <= 0 {
		at = store.Now()
	}
	d.measure(id, "", w.Fact{Kind: k, Entity: w.Key(queue.KindQuestion, entry), At: at})
}

func (d *Daemon) metricRecovery(id string, r recoveryRecord, event string, now time.Time) {
	episode := w.Key(id, r.Identity, r.Assignment, r.Progress)
	f := w.Fact{At: now.UnixMilli(), Entity: episode}
	switch event {
	case "episode":
		f.Kind = w.Interrupted
	case "attempt":
		f.Kind = w.Attempt
		f.Entity = w.Key(episode, r.Attempts)
		if r.Attempts > 1 {
			d.measure(id, "", w.Fact{Kind: w.Stall, Entity: episode, At: f.At})
		}
	case "resume":
		f.Kind = w.Resumed
		f.Entity = w.Key(episode, r.Attempts)
	case "exhausted":
		f.Kind = w.Exhausted
	default:
		return
	}
	d.measure(id, "", f)
}

func (d *Daemon) observePR(m enrich.ScopeSession, p hp.SessionPR, rev prwatch.Revision, t time.Time, interval time.Duration) {
	fs := prFacts(p, rev.Head, t.UnixMilli())
	// History replay calls prFacts alone. Only watcher reads refresh state.
	if len(fs) > 0 {
		state := fs[0] // same key, number and observation time as PRSeen
		state.Kind = w.PRLiveUnknown
		switch p.State {
		case "open":
			state.Kind = w.PRLiveOpen
			if interval != prwatch.DefaultInterval {
				// Keep PRSeen for the number. Record the effective cadence at
				// observation time, independent of later CLI settings or backoff.
				fs = append(fs, fs[0])
				state.Kind = w.PRLiveOpenFor
				state.Value = (2 * min(interval, prwatch.MaxBackoff)).Milliseconds()
			}
		case "closed":
			state.Kind = w.PRLiveClosed
		case "merged":
			state.Kind = w.PRLiveMerged
		}
		fs[0] = state
	}
	for _, f := range fs {
		if f.Kind == w.Merged && rev.Head != "" && rev.Merge != "" {
			fs = append(fs, w.Fact{Kind: w.MergedRevision, At: f.At, Entity: w.PRRevision(p.Repo, p.Number, rev.Head), Value: w.CommitID(p.Repo, rev.Merge)})
		}
	}
	d.enqueueMetrics(m.ID, m.Workgroup, metricEvent{facts: fs, push: pushScope(p, t.UnixMilli())})
}

func prFacts(p hp.SessionPR, head string, at int64) []w.Fact {
	if p.Repo == "" || p.Number <= 0 {
		return nil
	}
	key := w.Key(strings.ToLower(p.Repo), p.Number)
	fs := []w.Fact{{Kind: w.PRSeen, Entity: key, At: at, Value: int64(p.Number)}}
	stamp := func(k w.Kind, str string) {
		if t, err := time.Parse(time.RFC3339, str); err == nil && t.UnixMilli() <= at {
			fs = append(fs, w.Fact{Kind: k, Entity: key, At: t.UnixMilli(), Value: int64(p.Number)})
		}
	}
	stamp(w.Opened, p.CreatedAt)
	switch p.State {
	case "merged":
		stamp(w.Merged, p.MergedAt)
	case "closed":
		stamp(w.Abandoned, p.ClosedAt)
	}
	switch p.Checks {
	case "fail":
		fs = append(fs, w.Fact{Kind: w.Fail, At: at, Entity: key, Value: int64(p.Number)})
	case "pass":
		fs = append(fs, w.Fact{Kind: w.Pass, At: at, Entity: key, Value: int64(p.Number)})
	}
	if head != "" {
		fs = append(fs, w.Fact{Kind: w.Head, At: at, Entity: key, Value: w.Key(head)})
	}
	return fs
}

type sample struct {
	at    int64
	state w.Kind
}

func (d *Daemon) metricsLoop(ctx context.Context) {
	db := d.answers
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	prev := map[string]sample{}
	var backlog []store.MetricSession
	var nextHistory time.Time
	var cut int64
	refresh := func() {
		now := time.Now()
		var err error
		cut, err = w.Cutoff(now)
		if err != nil || db.ExpireMetrics(cut) != nil {
			d.metricInventory.Store(nil)
			return
		}
		sessions, err := db.MetricSessions()
		if err != nil {
			d.metricInventory.Store(nil)
			return
		}
		byID := map[string]store.MetricSession{}
		for _, s := range sessions {
			byID[s.ID] = s
		}
		d.metricInventory.Store(&byID)
		if len(backlog) == 0 && now.After(nextHistory) {
			backlog = sessions
			nextHistory = now.Add(5 * time.Minute)
		}
		d.mu.RLock()
		rows := append([]core.Session(nil), d.sessions...)
		d.mu.RUnlock()
		next := map[string]sample{}
		at := now.UnixMilli()
		for _, row := range rows {
			s, ok := byID[row.ID]
			if !ok || s.Archived || row.Source != "workspace" || row.Archived || row.RootID != s.RootID {
				continue
			}
			var state w.Kind
			if row.SubState == "" {
				switch row.State {
				case core.StateReady:
					state = w.Idle
				case core.StateRunning:
					state = w.Running
				}
			}
			key := s.AgentKey + s.RootKey
			var fs []w.Fact
			if d.recoveryEnabled(s.Session) && (prev[key].at == 0 || prev[key].at/3600000 != at/3600000) {
				fs = append(fs, w.Fact{Kind: w.RecoveryEnabled, At: at})
			}
			if last := prev[key]; last.state != 0 && state != 0 && at > last.at && at-last.at <= 45000 {
				fs = append(fs, w.Fact{Kind: last.state, At: last.at, Value: at - last.at})
			}
			next[key] = sample{at, state}
			if s.Role() == store.RoleCoordinator {
				fs = append(fs, d.goalFacts(s.Session, at)...)
			}
			if ctx.Err() != nil {
				return
			}
			_ = db.RecordMetrics(s, fs)
		}
		prev = next
	}
	write := func(s store.MetricSession, fs []w.Fact) {
		for len(fs) > 0 && ctx.Err() == nil {
			n := min(64, len(fs))
			if db.RecordMetrics(s, fs[:n]) != nil {
				return
			}
			fs = fs[n:]
		}
	}
	refresh()
	replay := time.NewTicker(250 * time.Millisecond)
	defer replay.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			refresh()
		case e := <-d.metrics:
			if inventory := d.metricInventory.Load(); inventory != nil {
				current := (*inventory)[e.s.ID]
				if current.AgentKey == e.s.AgentKey && current.RootKey == e.s.RootKey {
					write(current, append(e.facts, e.push.facts(db, current)...))
				}
			}
		case <-replay.C:
			if len(backlog) == 0 || d.metricInventory.Load() == nil {
				continue
			}
			queued := backlog[0]
			backlog = backlog[1:]
			s := (*d.metricInventory.Load())[queued.ID]
			if s.AgentKey == queued.AgentKey && s.RootKey == queued.RootKey {
				write(s, d.metricHistory(ctx, db, s, cut))
			}
		}
	}
}

func (d *Daemon) goalFacts(s store.Session, at int64) []w.Fact {
	var start int64
	tokens := int64(-1)
	complete := false
	switch {
	case agent.HookGoals(s):
		start, complete = metricHookGoal(s)
	case agent.NativeGoals(s) && d.codex != nil:
		if sup, ok := d.codex.Get(s.ID); ok {
			if g, ok, known := sup.ObservedGoal(); ok && known {
				start = g.CreatedAt
				tokens = g.TokensUsed
				complete = g.Status == "complete"
			}
		}
	}
	return goalSnapshot(start, s.Created, at, tokens, complete)
}

// Do not synthesize a goal from the session clock, even within one second.
func goalSnapshot(start, created, at, tokens int64, complete bool) []w.Fact {
	if start > 0 && start < 1e11 {
		start *= 1000
	}
	if start < created || start < 1e12 || start > at {
		return nil
	}

	fs := []w.Fact{{Kind: w.Goal, At: start, Entity: start}}
	if complete {
		fs = append(fs, w.Fact{Kind: w.GoalComplete, At: at, Entity: start})
	}
	if tokens >= 0 {
		fs = append(fs, w.Fact{Kind: w.GoalTokens, At: at, Entity: start, Value: tokens})
	}
	return fs
}
