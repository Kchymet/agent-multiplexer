package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"time"

	"amux/internal/envcompat"
	"amux/internal/store"
	"amux/internal/workload"
)

// There is intentionally no daemon RPC, Direct endpoint or agent grant.
func cmdMetrics(args []string) error {
	if restrictedSessionClient(envcompat.Getenv) {
		return errors.New("metrics requires the local host CLI")
	}
	fs := flag.NewFlagSet("metrics", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dora := fs.Bool("dora", false, "local service delivery")
	days := fs.Int("follow-up-days", 7, "failure follow-up")
	all := fs.Bool("all", false, "show all workgroups")
	agent := fs.String("agent", "", "session id")
	group := fs.String("workgroup", "", "root id")
	asJSON := fs.Bool("json", false, "structured output")
	parseErr := fs.Parse(args)
	followUpSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "follow-up-days" {
			followUpSet = true
		}
	})
	if parseErr != nil || fs.NArg() != 0 || *agent != "" && *group != "" ||
		*all && (*agent != "" || *group != "" || *dora) ||
		*dora && (*agent != "" || *group != "") ||
		*days < 1 || *days > 365 || !*dora && followUpSet {
		return errors.New("usage: amux metrics [--all | --agent ID | --workgroup ID | --dora [--follow-up-days N]] [--json]")
	}
	now := time.Now()
	cut, err := workload.Cutoff(now)
	if err != nil {
		return err
	}
	db, err := store.OpenReadOnly()
	if err != nil {
		return errors.New("local metrics store unavailable")
	}
	defer db.Close()
	if *dora {
		es, err := db.DeliveryEvidence(cut, now.UnixMilli())
		if err != nil {
			return errors.New("local delivery evidence unavailable")
		}
		policy, err := workload.ReadWindowPolicy()
		if err != nil {
			return err
		}
		if followUpSet {
			policy.WhatIfDays = *days
		}
		report := workload.BuildDeliveryWithPolicy(es, cut, now.UnixMilli(), policy)
		if *asJSON {
			return json.NewEncoder(os.Stdout).Encode(report)
		}
		printDelivery(os.Stdout, report)
		return nil
	}
	rows, err := db.ScopedMetricFacts(cut, now.UnixMilli(), *agent, *group)
	if err != nil {
		return errors.New("local metrics unavailable")
	}
	if len(rows) == store.MetricReadLimit {
		cut = rows[0].At
	}
	if len(rows) == 0 && (*agent != "" || *group != "") {
		return errors.New("no retained observations for this scope")
	}
	report := workload.Build(rows, cut, now.UnixMilli())
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(report)
	}
	if *agent != "" || *group != "" {
		printMetrics(os.Stdout, report)
	} else {
		names, err := db.MetricRootNames()
		if err != nil {
			return errors.New("local metrics names unavailable")
		}
		printMetricSummary(os.Stdout, report, names, *all)
	}
	return nil
}

func metricValue[T int | float64 | int64](v *T) string {
	if v == nil {
		return "?"
	}
	if f, ok := any(*v).(float64); ok {
		return fmt.Sprintf("%.2f", f)
	}
	return fmt.Sprint(*v)
}

func printMetrics(out io.Writer, r workload.Report) {
	fmt.Fprintf(out, "Local project v%d · %s to %s · partial observations · ? unknown\n", r.Version, time.UnixMilli(r.FromMS).UTC().Format(time.RFC3339), time.UnixMilli(r.ThroughMS).UTC().Format(time.RFC3339))
	show := func(label string, s workload.Summary) {
		fmt.Fprintf(out, "%s  PRs opened %d merged %d abandoned %d\n", label, s.Opened, s.Merged, s.Abandoned)
		fmt.Fprintf(out, "  running %s ms  idle %s ms  maintainer wait %s ms  active agent minutes %s  tokens %s  cost %s microUSD\n", metricValue(s.RunningMS), metricValue(s.IdleMS), metricValue(s.BlockedOnMaintainerMS), metricValue(s.ActiveAgentMinutes), metricValue(s.Tokens), metricValue(s.Cost))
		if !s.RecoveryObserved {
			fmt.Fprintln(out, "  recovery ?")
		} else {
			fmt.Fprintf(out, "  interruptions %d  stalls %d  attempts %d  auto-resumes %d  exhausted %d\n", s.Interruptions, s.Stalls, s.Attempts, s.AutoResumes, s.Exhausted)
		}
		fmt.Fprintf(out, "  inbox %v  resolved %d in %s ms total  answered %d in %s ms total  outstanding %d  superseded %d\n", s.RaisedByKind, s.Resolved, metricValue(s.ResolutionMS), s.Accepted, metricValue(s.AnswerWaitMS), s.Outstanding, s.Superseded)
		for _, p := range s.PRs {
			fmt.Fprintf(out, "  PR #%d  pushes %s  observed head changes %s  CI failure episodes %s  recovered %s  state %s\n", p.Number, metricValue(p.Pushes), metricValue(p.ObservedHeadChanges), metricValue(p.CIFailures), metricValue(p.Recovered), p.State)
		}
	}
	show("Total", r.Domain)
	for _, id := range slices.Sorted(maps.Keys(r.Workgroups)) {
		show(fmt.Sprintf("Workgroup %q", id), r.Workgroups[id])
		for _, g := range r.Goals[id] {
			fmt.Fprintf(out, "  goal %s  first PR %s ms  first merge %s ms  active agent minutes %s  period tokens %s  native goal tokens %s  cost %s microUSD\n", time.UnixMilli(g.SetMS).UTC().Format(time.RFC3339), metricValue(g.FirstPRMS), metricValue(g.FirstMergeMS), metricValue(g.ActiveAgentMinutes), metricValue(g.Tokens), metricValue(g.NativeTokens), metricValue(g.Cost))
		}
	}
	for _, id := range slices.Sorted(maps.Keys(r.Agents)) {
		show(fmt.Sprintf("Agent %q", id), r.Agents[id])
	}
}

func printDelivery(out io.Writer, d workload.Delivery) {
	fmt.Fprintf(out, "Local owner/operator DORA v%d · %d day default rolling window · partial observations · ? unknown\n", d.Version, d.DefaultWindowDays)
	if d.WhatIfDays != 0 {
		fmt.Fprintf(out, "What-if override %d days for all releases\n", d.WhatIfDays)
	}
	if len(d.Services) == 0 {
		fmt.Fprintln(out, "No retained service evidence")
	}
	for _, id := range slices.Sorted(maps.Keys(d.Services)) {
		r := d.Services[id]
		fmt.Fprintf(out, "Service %d · verified releases %d · by owner %v · unowned %d · missing apply lineage %d\n", id, r.Releases, r.Owners, r.Unowned, r.MissingLineage)
		show := func(label string, x workload.Distribution) {
			fmt.Fprintf(out, "  %s  n=%d p50 %s ms p90 %s ms\n", label, x.N, metricValue(x.P50MS), metricValue(x.P90MS))
		}
		show("proposal/spec to production", r.Feature)
		show("commit to production", r.Commit)
		fmt.Fprintf(out, "  deployments/week %s (%d in %d ms covered) · failure fraction %s (%d/%d eligible, %d immature, %d uncovered, %d older)\n", metricValue(r.PerWeek), r.CoveredReleases, r.CoveredMS, metricValue(r.FailureRate), r.Failed, r.Eligible, r.Immature, r.Uncovered, r.Older)
		for _, days := range slices.Sorted(maps.Keys(r.Cohorts)) {
			c := r.Cohorts[days]
			fmt.Fprintf(out, "  %dd cohort (%s, %s] · release coverage %d/%d ms · failed %d/%d · immature %d uncovered %d older %d\n", days, time.UnixMilli(c.AfterMS).UTC().Format(time.RFC3339Nano), time.UnixMilli(c.ThroughMS).UTC().Format(time.RFC3339Nano), c.ReleaseCoverageMS, int64(days)*workload.DayMS, c.Failed, c.Eligible, c.Immature, c.Uncovered, c.Older)
		}
		show("restore", r.Recovery)
		fmt.Fprintf(out, "  ongoing impairment ages ms %v\n", r.OngoingMS)
		for _, c := range r.Projects {
			fmt.Fprintf(out, "  project %d change %d PRs %d/%d merged %d delivered %s owner %s open age %s ms\n", c.Log, c.Change, c.Linked, c.Required, c.Merged, metricValue(c.Delivered), metricValue(c.Owner), metricValue(c.OpenAgeMS))
		}
	}
	for _, f := range d.Flow {
		fmt.Fprintf(out, "Project %d change %d blocked %s ms share %s active efficiency %s by group %v open %d unmatched %d\n", f.Log, f.Change, metricValue(f.BlockedMS), metricValue(f.BlockedShare), metricValue(f.Efficiency), f.ByGroupMS, f.Open, f.Unmatched)
	}
}
