package workload

import (
	"slices"
	"time"

	"amux/internal/items"
	"amux/internal/prwatch"
)

type Report struct {
	Version            int
	FromMS, ThroughMS  int64
	Coverage           string
	Domain             Summary
	Workgroups, Agents map[string]Summary
	Goals              map[string][]GoalReport
}

// Like enrich.Registry, allow a second interval for poll and scheduling delay.
const openTTL = int64(2 * prwatch.DefaultInterval / time.Millisecond)

type PR struct {
	State                                      string `json:"-"` // preserve v1 JSON
	Number                                     int64
	Opened, Merged, Abandoned                  bool
	Pushes                                     *int
	ObservedHeadChanges, CIFailures, Recovered *int
}

type GoalReport struct {
	SetMS                                 int64
	ObservedCompletionMS                  *int64
	FirstPRMS, FirstMergeMS, NativeTokens *int64
	ActiveAgentMinutes                    *float64
	Tokens                                *int64
	Cost                                  *int64 `json:"CostUSDMicros"`
}

type Summary struct {
	Observations                                            int
	RecoveryObserved                                        bool
	RunningMS, IdleMS, BlockedOnMaintainerMS                *int64
	ActiveAgentMinutes                                      *float64
	Tokens                                                  *int64
	Cost                                                    *int64 `json:"CostUSDMicros"`
	Opened, Merged, Abandoned                               int
	PRs                                                     []*PR
	Interruptions, Attempts, AutoResumes, Exhausted, Stalls int
	RaisedByKind                                            map[string]int
	Resolved, Accepted, Outstanding, Superseded             int
	ResolutionMS, AnswerWaitMS                              *int64
}

func add[T int | int64 | float64](p **T, n T) {
	if *p == nil {
		*p = new(T)
	}
	**p += n
}

// Build consumes time-ordered facts. Scope-local PR sets prevent a second
// observing member from adding another outcome to the workgroup or tenant.
func Build(rows []Row, from, now int64) Report {
	r := Report{Version: Version, FromMS: from, ThroughMS: now, Coverage: "partial observations, null means unknown", Workgroups: map[string]Summary{}, Agents: map[string]Summary{}, Goals: map[string][]GoalReport{}}
	agents, groups := map[string][]Row{}, map[string][]Row{}
	for _, f := range rows {
		agents[f.Agent] = append(agents[f.Agent], f)
		groups[f.Group] = append(groups[f.Group], f)
	}
	r.Domain = reduce(rows, now)
	for id, a := range agents {
		r.Agents[id] = reduce(a, now)
	}
	for id, g := range groups {
		r.Workgroups[id] = reduce(g, now)
		var goals []GoalReport
		for _, f := range g {
			if f.Kind == Goal && f.Agent == id {
				goals = append(goals, GoalReport{SetMS: f.At})
			}
		}
		// These are workgroup observations during the goal's lifetime. Only
		// native goal snapshots explicitly attribute token usage to the goal.
		for i := range goals {
			goal := &goals[i]
			end := now
			if i+1 < len(goals) {
				end = goals[i+1].SetMS
			}
			n := 0
			for n < len(g) && (g[n].At < end || i+1 == len(goals) && g[n].At == end) {
				n++
			}
			period := g[:n]
			g = g[n:]
			start := 0
			for start < len(period) && period[start].At < goal.SetMS {
				start++
			}
			period = period[start:]
			for j, f := range period {
				if f.At > end {
					period = period[:j]
					break
				}
				switch f.Kind {
				case Opened:
					if goal.FirstPRMS == nil {
						add(&goal.FirstPRMS, f.At-goal.SetMS)
					}
				case Merged:
					if goal.FirstMergeMS == nil {
						add(&goal.FirstMergeMS, f.At-goal.SetMS)
					}
				case GoalComplete:
					if f.Entity == goal.SetMS && f.Agent == id && goal.ObservedCompletionMS == nil {
						add(&goal.ObservedCompletionMS, f.At-goal.SetMS)
						end = f.At
					}
				case GoalTokens:
					if f.Entity == goal.SetMS && f.Agent == id {
						goal.NativeTokens = new(int64)
						*goal.NativeTokens = f.Value
					}
				}
			}
			s := reduce(period, end)
			goal.ActiveAgentMinutes = s.ActiveAgentMinutes
			goal.Tokens = s.Tokens
			goal.Cost = s.Cost
		}
		if len(goals) > 0 {
			r.Goals[id] = goals
		}
	}
	return r
}

type interval struct{ start, end int64 }

type prState struct {
	live    Kind
	liveAt  int64
	liveTTL int64
	PR
	opened, merged, closed, failing bool
	head                            int64
}

func reduce(rows []Row, now int64) Summary {
	s := Summary{Observations: len(rows), RaisedByKind: map[string]int{}}
	prs := map[int64]*prState{}
	asks := map[int64]Row{}
	logical := map[int64]int64{}
	waits := map[string][]interval{}
	closeWait := func(id, at int64, accepted bool) {
		a, ok := asks[id]
		if !ok || at < a.At {
			return
		}
		delete(asks, id)
		waits[a.Agent] = append(waits[a.Agent], interval{a.At, at})
		if accepted {
			s.Accepted++
			add(&s.AnswerWaitMS, at-a.At)
		}
	}
	totals := map[int64]int64{}
	seen := map[[2]int64]bool{}
	kinds := items.Kinds()
	for _, f := range rows {
		k := [2]int64{int64(f.Kind), f.Entity}
		switch f.Kind {
		case RecoveryEnabled:
			s.RecoveryObserved = true
		case PRLiveOpenFor, PRLiveOpen, PRLiveClosed, PRLiveMerged, PRLiveUnknown, Push, PRSeen, Opened, Merged, Abandoned, Fail, Pass, Head:
			p := prs[f.Entity]
			if p == nil {
				p = &prState{}
				prs[f.Entity] = p
				s.PRs = append(s.PRs, &p.PR)
			}
			if f.Kind != Head && f.Kind != Push && f.Kind != PRLiveOpenFor {
				p.Number = f.Value
			}
			switch f.Kind {
			case PRLiveOpenFor, PRLiveOpen, PRLiveClosed, PRLiveMerged, PRLiveUnknown:
				kind, ttl := f.Kind, openTTL
				if kind == PRLiveOpenFor {
					kind, ttl = PRLiveOpen, f.Value
				}
				if p.liveAt == f.At && p.live != 0 && (p.live != kind || kind == PRLiveOpen && p.liveTTL != ttl) {
					p.live = PRLiveUnknown
				} else {
					p.live, p.liveTTL = kind, ttl
				}
				p.liveAt = f.At
			case Opened:
				p.opened = true
				p.Number = f.Value
			case Merged:
				p.merged = true
				p.Number = f.Value
			case Abandoned:
				p.closed = true
				if f.At >= p.liveAt {
					p.live = PRLiveClosed
					p.liveAt = f.At
				}
				p.Number = f.Value
			case Fail, Pass:
				add(&p.CIFailures, 0)
				add(&p.Recovered, 0)
				if f.Kind == Fail && !p.failing {
					add(&p.CIFailures, 1)
					p.failing = true
				}
				if f.Kind == Pass && p.failing {
					add(&p.Recovered, 1)
					p.failing = false
				}
			case Push:
				k[1] = f.Value
				if !seen[k] {
					add(&p.Pushes, 1)
				}
			case Head:
				if p.head != 0 {
					add(&p.ObservedHeadChanges, 0)
					if p.head != f.Value {
						add(&p.ObservedHeadChanges, 1)
					}
				}
				p.head = f.Value
			}
		case Ask:
			if seen[k] {
				continue
			}
			if f.Value != 0 {
				if prior := logical[f.Value]; prior != 0 && asks[prior].At != 0 {
					s.Superseded++
					closeWait(prior, f.At, false)
				}
				logical[f.Value] = f.Entity
			}
			asks[f.Entity] = f
		case Accepted, Withdrawn:
			closeWait(f.Entity, f.At, f.Kind == Accepted)
		case Raised:
			if !seen[k] && f.Value > 0 && f.Value <= int64(len(kinds)) {
				s.RaisedByKind[kinds[f.Value-1]]++
			}
		case Resolved:
			s.Resolved++
			add(&s.ResolutionMS, f.Value)
		case Cumulative:
			if prev, ok := totals[f.Entity]; ok && f.Value > prev {
				add(&s.Tokens, f.Value-prev)
			}
			totals[f.Entity] = max(totals[f.Entity], f.Value)
		case CostUSDMicros:
			if !seen[k] {
				add(&s.Cost, f.Value)
			}
		case Tokens:
			if !seen[k] {
				add(&s.Tokens, f.Value)
			}
		case Interrupted:
			s.RecoveryObserved = true
			if !seen[k] {
				s.Interruptions++
			}
		case Attempt:
			s.RecoveryObserved = true
			if !seen[k] {
				s.Attempts++
			}
		case Resumed:
			s.RecoveryObserved = true
			if !seen[k] {
				s.AutoResumes++
			}
		case Exhausted:
			s.RecoveryObserved = true
			if !seen[k] {
				s.Exhausted++
			}
		case Stall:
			if !seen[k] {
				s.Stalls++
			}
		}
		seen[k] = true
	}
	for _, p := range prs {
		p.State = "unknown"
		switch {
		case p.merged || p.live == PRLiveMerged:
			p.State = "merged"
		case p.live == PRLiveClosed:
			p.State = "closed"
		case p.live == PRLiveOpen && p.liveAt <= now && p.liveTTL > 0 && now-p.liveAt <= min(p.liveTTL, (2*prwatch.MaxBackoff).Milliseconds()):
			p.State = "open"
		}
		p.Opened, p.Merged, p.Abandoned = p.opened, p.merged, p.closed && !p.merged
		if p.opened {
			s.Opened++
		}
		if p.merged {
			s.Merged++
		} else if p.closed {
			s.Abandoned++
		}
	}
	s.Outstanding = len(asks)
	for id := range asks {
		closeWait(id, now, false)
	}
	// Union concurrent waits per agent before subtracting from activity.
	for id, a := range waits {
		slices.SortFunc(a, func(x, y interval) int { return int(x.start - y.start) })
		merged := a[:0]
		for _, v := range a {
			if n := len(merged); n > 0 && merged[n-1].end >= v.start {
				merged[n-1].end = max(merged[n-1].end, v.end)
			} else {
				merged = append(merged, v)
			}
		}
		waits[id] = merged
		for _, v := range merged {
			add(&s.BlockedOnMaintainerMS, v.end-v.start)
		}
	}
	for _, f := range rows {
		if f.Kind != Running && f.Kind != Idle {
			continue
		}
		if f.At >= now {
			continue
		}
		end := min(now, f.At+f.Value)
		ms := end - f.At
		a := waits[f.Agent]
		for len(a) > 0 && a[0].end <= f.At {
			a = a[1:]
		}
		waits[f.Agent] = a
		for _, v := range a {
			if v.start >= end {
				break
			}
			ms -= max(0, min(end, v.end)-max(f.At, v.start))
		}
		if f.Kind == Running {
			add(&s.RunningMS, ms)
			add(&s.ActiveAgentMinutes, float64(ms)/60000)
		} else {
			add(&s.IdleMS, ms)
		}
	}
	return s
}
