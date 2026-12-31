package workload

import (
	"cmp"
	"maps"
	"slices"
)

type Distribution struct {
	N            int
	P50MS, P90MS *int64
}

func distribution(xs []int64) Distribution {
	n := len(xs)
	if n == 0 {
		return Distribution{}
	}
	slices.Sort(xs)
	return Distribution{n, &xs[(n-1)/2], &xs[(9*n-1)/10]}
}

type Delivery struct {
	Version, DefaultWindowDays, WhatIfDays int
	FromMS, ThroughMS                      int64
	Services                               map[int64]*ServiceReport
	Flow                                   []Flow
}

type ServiceReport struct {
	Assignments    []AssignmentSpan
	Handoffs       []Handoff
	Incidents      []Episode
	MissingLineage int
	Older          int
	Cohorts        map[int]*FailureCohort

	Feature, Commit, Recovery                                                 Distribution
	Releases, CoveredReleases, Eligible, Failed, Immature, Uncovered, Unowned int
	CoveredMS                                                                 int64
	PerWeek, FailureRate                                                      *float64
	OngoingMS                                                                 []int64
	Projects                                                                  []Contribution
	Rollouts                                                                  []Rollout
	Owners                                                                    map[int64]int // verified release count per accountable group
}

type AssignmentSpan struct{ At, End, Revision, Group int64 }
type Handoff struct {
	ProjectChange
	Kind                          EvidenceKind
	At, Group, Revision, Position int64
}
type Episode struct {
	Incident, Impact                      int64
	RestoredAt, ImpactOwner, RestoreOwner *int64
}

type Rollout struct {
	Deployment, At             int64
	WindowDays                 int
	WindowSource, CohortStatus string
	Owner                      *int64
	Failed                     *bool
}

type Contribution struct {
	Deployment *int64
	Merged     int
	ProjectChange
	Required, Linked                   int
	Start, Delivered, Owner, OpenAgeMS *int64
	Approvals                          int
}

type ProjectChange struct{ Log, Change int64 }

func project(e Evidence) ProjectChange { return ProjectChange{e.Log, e.Change} }

func union(xs []interval) []interval {
	slices.SortFunc(xs, func(a, b interval) int { return cmp.Compare(a.start, b.start) })
	var out []interval
	for _, x := range xs {
		if x.end <= x.start {
			continue
		}
		if n := len(out); n > 0 && out[n-1].end >= x.start {
			out[n-1].end = max(out[n-1].end, x.end)
		} else {
			out = append(out, x)
		}
	}
	return out
}

func duration(xs []interval) int64 {
	var total int64
	for _, x := range union(xs) {
		total += x.end - x.start
	}
	return total
}

func covered(xs []interval, start, end int64) bool {
	i, _ := slices.BinarySearchFunc(xs, start, func(x interval, t int64) int { return cmp.Compare(x.start, t) })
	if i < len(xs) && xs[i].start == start {
		return xs[i].end >= end
	}
	return i > 0 && xs[i-1].end >= end
}

func earliest[K comparable](m map[K]int64, k K, at int64) {
	if m[k] == 0 || at < m[k] {
		m[k] = at
	}
}

type graph struct {
	starts    map[ProjectChange]int64
	specs     map[[3]int64]int64
	approvals map[[3]int64]int64
	merges    map[int64]Evidence
	commits   map[int64][]Evidence
}

// BuildDelivery consumes validated, retained facts from a single store.
// No inference from the order in which different adapters ran.
func BuildDelivery(events []Evidence, from, now int64, days int) Delivery {
	return BuildDeliveryWithPolicy(events, from, now, WindowPolicy{DefaultDays: days})
}

func BuildDeliveryWithPolicy(events []Evidence, from, now int64, policy WindowPolicy) Delivery {
	d := Delivery{Version: 1, FromMS: from, ThroughMS: now, DefaultWindowDays: policy.DefaultDays, WhatIfDays: policy.WhatIfDays, Services: map[int64]*ServiceReport{}}
	g := graph{map[ProjectChange]int64{}, map[[3]int64]int64{}, map[[3]int64]int64{}, map[int64]Evidence{}, map[int64][]Evidence{}}
	services := map[int64][]Evidence{}
	seen := map[Evidence]bool{}
	for _, e := range events {
		if seen[e] {
			continue
		}
		seen[e] = true
		if e.At < from || !e.Valid(now) {
			continue
		}
		rev := [3]int64{e.Log, e.Change, e.Revision}
		switch e.Kind {
		case SpecCreated:
			earliest(g.specs, rev, e.At)
			fallthrough
		case Proposal:
			earliest(g.starts, project(e), e.At)
		case SpecApproved:
			earliest(g.approvals, rev, e.At)
		case RevisionMerged:
			if old, ok := g.merges[e.PR]; ok && old != e {
				g.merges[e.PR] = Evidence{}
			} else {
				g.merges[e.PR] = e
			}
		case CommitIncluded:
			g.commits[e.Merge] = append(g.commits[e.Merge], e)
		default:
			services[e.Service] = append(services[e.Service], e)
		}
	}
	approvalCount := map[ProjectChange]int{}
	for rev, at := range g.approvals {
		if g.specs[rev] > 0 && g.specs[rev] <= at {
			approvalCount[ProjectChange{rev[0], rev[1]}]++
		}
	}
	flows := map[ProjectChange]*flowState{}
	for id, es := range services {
		d.Services[id] = g.service(es, now, policy, flows, approvalCount)
	}
	for _, k := range ordered(flows) {
		d.Flow = append(d.Flow, flows[k].report(k))
	}
	return d
}

func ordered[V any](m map[ProjectChange]V) []ProjectChange {
	return slices.SortedFunc(maps.Keys(m), func(a, b ProjectChange) int {
		if a.Log != b.Log {
			return cmp.Compare(a.Log, b.Log)
		}
		return cmp.Compare(a.Change, b.Change)
	})
}

type changeScope struct {
	parts int64
	prs   map[int64]bool
}

func (g graph) service(es []Evidence, now int64, policy WindowPolicy, flows map[ProjectChange]*flowState, approvalCount map[ProjectChange]int) *ServiceReport {
	r := &ServiceReport{Cohorts: map[int]*FailureCohort{}, Owners: map[int64]int{}}
	var releases, incidents []interval
	assignmentByStart := map[[2]int64]Evidence{}
	prod := map[int64]Evidence{}
	applied := map[int64]map[int64]int64{}
	scopes := map[ProjectChange]*changeScope{}
	failures := map[int64][]int64{}
	impacts := map[int64][]Evidence{}
	restores := map[int64][]int64{}
	waits := map[ProjectChange]map[waitKey]interval{}
	active := map[ProjectChange][]interval{}
	for _, e := range es {
		switch e.Kind {
		case Assignment:
			key := [2]int64{e.At, e.Group}
			old := assignmentByStart[key]
			if e.Revision > old.Revision || e.Revision == old.Revision && e.End > old.End {
				assignmentByStart[key] = e
			}
		case Published, HandoffAccepted, Retired:
			r.Handoffs = append(r.Handoffs, Handoff{project(e), e.Kind, e.At, e.Group, e.Revision, e.Position})
		case ReleaseCoverage:
			releases = append(releases, interval{e.At, e.End})
		case IncidentCoverage:
			incidents = append(incidents, interval{e.At, e.End})
		case VerifiedProd:
			if old, ok := prod[e.Deployment]; !ok || old.At > e.At || old.At == e.At && old.Apply > e.Apply {
				prod[e.Deployment] = e
			}
		case Applied:
			if applied[e.Apply] == nil {
				applied[e.Apply] = map[int64]int64{}
			}
			earliest(applied[e.Apply], e.Merge, e.At)
		case RequiredPR, ChangeScope:
			k := project(e)
			if scopes[k] == nil {
				scopes[k] = &changeScope{prs: map[int64]bool{}}
			}
			s := scopes[k]
			if e.Kind == RequiredPR {
				s.prs[e.PR] = true
			} else if s.parts != 0 && s.parts != e.Parts {
				s.parts = -1
			} else {
				s.parts = e.Parts
			}
		case Remediation:
			failures[e.Deployment] = append(failures[e.Deployment], e.At)
		case Impaired:
			impacts[e.Deployment] = append(impacts[e.Deployment], e)
		case Restored:
			restores[e.Incident] = append(restores[e.Incident], e.At)
		case Blocked, Unblocked:
			k := project(e)
			if waits[k] == nil {
				waits[k] = map[waitKey]interval{}
			}
			observeWait(waits[k], e)
		case ActiveWork:
			k := project(e)
			active[k] = append(active[k], interval{e.At, e.End})
		}
	}
	assignments := slices.SortedFunc(maps.Values(assignmentByStart), func(a, b Evidence) int {
		if a.At != b.At {
			return cmp.Compare(a.At, b.At)
		}
		return cmp.Compare(a.Group, b.Group)
	})
	for _, a := range assignments {
		r.Assignments = append(r.Assignments, AssignmentSpan{a.At, a.End, a.Revision, a.Group})
	}
	slices.SortFunc(r.Handoffs, func(a, b Handoff) int {
		if a.Log != b.Log {
			return cmp.Compare(a.Log, b.Log)
		}
		return cmp.Compare(a.Position, b.Position)
	})
	releases, incidents = union(releases), union(incidents)
	r.CoveredMS = duration(releases)
	var features, commits []int64
	// Merge -> verified deployments with an explicit apply edge.
	byMerge := map[int64][]Evidence{}
	first := map[int64]int64{}
	commitTime := map[int64]int64{}
	onset := map[int64]int64{}
	owners := map[int64]*int64{}
	for _, id := range slices.Sorted(maps.Keys(prod)) {
		e := prod[id]
		t := e.At
		owners[id] = r.release(e, now, policy, assignments, releases, incidents, failures[id])
		for _, impact := range impacts[id] {
			if impact.At >= t {
				earliest(onset, impact.Incident, impact.At)
			}
		}
		linked := false
		for merge, at := range applied[e.Apply] {
			if at > t {
				continue
			}
			linked = true
			byMerge[merge] = append(byMerge[merge], e)
			for _, c := range g.commits[merge] {
				if c.At <= at {
					earliest(first, c.Commit, t)
					earliest(commitTime, c.Commit, c.At)
				}
			}
		}
		if !linked {
			r.MissingLineage++
		}
	}
	if r.CoveredMS > 0 {
		v := float64(r.CoveredReleases) * float64(7*DayMS) / float64(r.CoveredMS)
		r.PerWeek = &v
	}
	if r.Eligible > 0 {
		v := float64(r.Failed) / float64(r.Eligible)
		r.FailureRate = &v
	}
	for id, t := range first {
		commits = append(commits, t-commitTime[id])
	}
	r.reduceIncidents(onset, restores, assignments, now)
	for _, k := range ordered(scopes) {
		s := scopes[k]
		c := Contribution{ProjectChange: k, Required: int(s.parts), Linked: len(s.prs)}
		start := g.starts[k]
		if start != 0 {
			c.Start = &start
		}
		c.Approvals = approvalCount[k]
		counts := map[int64]int{}
		for pr := range s.prs {
			m := g.merges[pr]
			if m.Merge != 0 {
				c.Merged++
			}
			for _, e := range byMerge[m.Merge] {
				if m.At <= applied[e.Apply][m.Merge] && m.At >= start {
					counts[e.Deployment]++
				}
			}
		}
		end := now
		for _, id := range slices.Sorted(maps.Keys(counts)) {
			if counts[id] != len(s.prs) || int64(len(s.prs)) != s.parts {
				continue
			}
			t := prod[id].At
			if c.Delivered == nil || t < end {
				c.Delivered = &t
				c.Deployment = &id
				c.Owner = owners[id]
				end = t
			}
		}
		if start > 0 {
			if c.Delivered != nil {
				features = append(features, end-start)
			} else {
				age := now - start
				c.OpenAgeMS = &age
			}
			if flows[k] == nil {
				flows[k] = &flowState{}
			}
			flows[k].add(waits[k], active[k], start, end)
		}
		r.Projects = append(r.Projects, c)
	}
	r.Feature, r.Commit = distribution(features), distribution(commits)
	return r
}

func ownerAt(assignments []Evidence, t int64) *int64 {
	var group *int64
	for _, e := range assignments {
		if e.At <= t && (e.End == 0 || t < e.End) {
			if group != nil && *group != e.Group {
				return nil
			}
			group = &e.Group
		}
	}
	return group
}

func (r *ServiceReport) reduceIncidents(onset map[int64]int64, restores map[int64][]int64, assignments []Evidence, now int64) {
	var recovery []int64
	for _, id := range slices.Sorted(maps.Keys(onset)) {
		start := onset[id]
		episode := Episode{Incident: id, Impact: start, ImpactOwner: ownerAt(assignments, start)}
		end := int64(0)
		for _, at := range restores[id] {
			if at >= start && (end == 0 || at < end) {
				end = at
			}
		}
		if end != 0 {
			episode.RestoredAt = &end
			episode.RestoreOwner = ownerAt(assignments, end)
			recovery = append(recovery, end-start)
		} else {
			r.OngoingMS = append(r.OngoingMS, now-start)
		}
		r.Incidents = append(r.Incidents, episode)
	}
	slices.Sort(r.OngoingMS)

	r.Recovery = distribution(recovery)
}

func (r *ServiceReport) release(e Evidence, now int64, policy WindowPolicy, assignments []Evidence, releases, incidents []interval, failures []int64) *int64 {
	t := e.At
	row := Rollout{Deployment: e.Deployment, At: t, Owner: ownerAt(assignments, t)}
	row.WindowDays, row.WindowSource = policy.resolve(e.Service, row.Owner)
	cohort := r.cohort(row.WindowDays, now, releases)
	follow := int64(row.WindowDays) * DayMS

	if row.Owner == nil {
		r.Unowned++
	} else {
		r.Owners[*row.Owner]++
	}
	r.Releases++
	if covered(releases, t, t+1) {
		r.CoveredReleases++
	}
	switch {
	case t > cohort.ThroughMS:
		row.CohortStatus = "immature"
		cohort.Immature++
		r.Immature++
	case t <= cohort.AfterMS:
		row.CohortStatus = "older"
		cohort.Older++
		r.Older++
	case !covered(incidents, t, t+follow):
		row.CohortStatus = "uncovered"
		cohort.Uncovered++
		r.Uncovered++
	default:
		row.CohortStatus = "eligible"
		cohort.Eligible++
		r.Eligible++
		failed := false
		for _, at := range failures {
			if at >= t && at < t+follow {
				failed = true
				break
			}
		}
		if failed {
			cohort.Failed++
			r.Failed++
		}
		row.Failed = &failed
	}
	r.Rollouts = append(r.Rollouts, row)

	return row.Owner
}
