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
	agent := fs.String("agent", "", "session id")
	group := fs.String("workgroup", "", "root id")
	asJSON := fs.Bool("json", false, "structured output")
	if fs.Parse(args) != nil || fs.NArg() != 0 || *agent != "" && *group != "" {
		return errors.New("usage: amux metrics [--agent ID | --workgroup ID] [--json]")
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
	printMetrics(os.Stdout, report)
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
			fmt.Fprintf(out, "  PR #%d  pushes %s  observed head changes %s  CI failure episodes %s  recovered %s\n", p.Number, metricValue(p.Pushes), metricValue(p.ObservedHeadChanges), metricValue(p.CIFailures), metricValue(p.Recovered))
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
