package main

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"amux/internal/prwatch"
	"amux/internal/workload"
	"github.com/charmbracelet/x/ansi"
)

func TestMetricsRestricted(t *testing.T) {
	old := sessionContextRestricted
	sessionContextRestricted = func() bool { return true }
	defer func() { sessionContextRestricted = old }()
	if err := cmdMetrics(nil); err == nil || err.Error() != "metrics requires the local host CLI" {
		t.Fatal(err)
	}
}

func TestMetricsCLISeparatesObservedPushesAndCost(t *testing.T) {
	rows := []workload.Row{
		{Agent: "a", Group: "g", Fact: workload.Fact{Kind: workload.Opened, Entity: 1, At: 1, Value: 42}},
		{Agent: "a", Group: "g", Fact: workload.Fact{Kind: workload.Push, Entity: 1, At: 2, Value: 77}},
		{Agent: "a", Group: "g", Fact: workload.Fact{Kind: workload.CostUSDMicros, At: 3, Value: 15}},
	}
	report := workload.Build(rows, 0, 10)
	var b strings.Builder
	printMetrics(&b, report)
	for _, want := range []string{"PR #42  pushes 1  observed head changes ?", "cost 15 microUSD", "partial observations"} {
		if !strings.Contains(b.String(), want) {
			t.Fatal(b.String())
		}
	}
	data, err := json.Marshal(report)
	if err != nil || !strings.Contains(string(data), `"CostUSDMicros":15`) || !strings.Contains(string(data), `"ObservedHeadChanges":null`) {
		t.Fatal(string(data), err)
	}
}

func TestMetricsDeliveryMissing(t *testing.T) {
	d := workload.BuildDelivery([]workload.Evidence{{Kind: workload.VerifiedProd, At: 10, Service: 1, Apply: 2, Deployment: 3}}, 1, 20, 7)
	var b strings.Builder
	printDelivery(&b, d)
	for _, want := range []string{"Service 1", "unowned 1", "missing apply lineage 1", "deployments/week ?", "failure fraction ?", "restore  n=0 p50 ?"} {
		if !strings.Contains(b.String(), want) {
			t.Fatal(b.String())
		}
	}
	data, err := json.Marshal(d)
	if err != nil || !strings.Contains(string(data), `"FailureRate":null`) {
		t.Fatal(string(data), err)
	}
}

func TestMetricsWindowDisclosure(t *testing.T) {
	d := workload.BuildDeliveryWithPolicy([]workload.Evidence{{Kind: workload.VerifiedProd, At: 10, Service: 1, Apply: 2, Deployment: 3}}, 1, 20, workload.WindowPolicy{DefaultDays: 9, WhatIfDays: 7})
	var b strings.Builder
	printDelivery(&b, d)
	for _, want := range []string{"9 day default", "What-if override 7 days", "7d cohort", "release coverage 0/604800000 ms", "1 immature"} {
		if !strings.Contains(b.String(), want) {
			t.Fatal(b.String())
		}
	}
}

func TestMetricsSummary(t *testing.T) {
	r := workload.Build(nil, 0, 1)
	for _, id := range strings.Split("abcdefghijklmn", "") {
		r.Workgroups[id] = workload.Summary{}
	}
	ms := int64(60000)
	r.Domain.RunningMS = &ms
	r.Domain.PRs = []*workload.PR{{State: "unknown"}, {State: "open"}}
	r.Workgroups["n"] = r.Domain
	names := map[string]string{"n": "PRIVATE\x1b[2J\n\t\u202e", "m": "LAST"}
	var b strings.Builder
	printMetricSummary(&b, r, names, false)
	s := b.String()
	for _, want := range []string{"1 open · 1 unknown", "… 2 more", "PRIVATE", "█", "1m0s", "Waiting on maintainer"} {
		if !strings.Contains(s, want) {
			t.Fatal(s)
		}
	}
	if strings.ContainsAny(s, "\x1b\t\u202e") || strings.Contains(s, "LAST") || strings.Contains(s, "[2J\n") {
		t.Fatal(s)
	}
	b.Reset()
	printMetricSummary(&b, r, names, true)
	if !strings.Contains(b.String(), "LAST") || strings.Contains(b.String(), "more") {
		t.Fatal(b.String())
	}
	data, err := json.Marshal(r)
	if err != nil || strings.Contains(string(data), "PRIVATE") || strings.Contains(string(data), `"State"`) {
		t.Fatal(string(data), err)
	}
}

func TestMetricsSummaryFreshnessAndLayout(t *testing.T) {
	const now = 1_000_000
	var rows []workload.Row
	for i := range 91 {
		at := int64(now - 600_000)
		if i >= 71 {
			at = now - 30_000
		}
		group := []string{"a00000", "b00000", "c00000"}[i%3]
		rows = append(rows, workload.Row{Group: group, Agent: group, Fact: workload.Fact{Kind: workload.PRLiveOpen, At: at, Entity: int64(i + 1), Value: int64(i + 1)}})
	}
	r := workload.Build(rows, 0, now)
	r.Domain.Outstanding, r.Domain.Resolved = 5, 9
	names := map[string]string{"a00000": "Gwynlith launch", "b00000": "配信チーム", "c00000": "Android 📱 and a long name"}
	var b strings.Builder
	printMetricSummary(&b, r, names, false)
	out := b.String()
	rest := out
	for _, want := range []string{"20 open · 71 unknown", "Running", "Idle", "Waiting on maintainer", "Inbox   5 outstanding asks · 9 resolved items (includes dismissals)", "Workgroups by PRs", "Gwynlith launch", "配信チーム", "Android 📱", "…"} {
		_, after, ok := strings.Cut(rest, want)
		if !ok {
			t.Fatalf("missing or misplaced %q in\n%s", want, out)
		}
		rest = after
	}
	col := -1
	for line := range strings.SplitSeq(out, "\n") {
		if ansi.StringWidth(line) > 80 {
			t.Fatalf("line exceeds 80 cells: %s", line)
		}
		if strings.HasPrefix(line, "ID ") {
			col = ansi.StringWidth(line[:strings.Index(line, "PRs")]) + 3
		}
		id, _, _ := strings.Cut(line, " ")
		if _, ok := names[id]; !ok {
			continue
		}
		count := strconv.Itoa(len(r.Workgroups[id].PRs))
		prefix, _, ok := strings.Cut(line, " "+count+" ")
		if !ok || ansi.StringWidth(prefix)+1+len(count) != col {
			t.Fatalf("misaligned PR count at column %d in\n%s", col, out)
		}
	}
}

func TestMetricsSummaryAtWatcherCadence(t *testing.T) {
	const start = 1_000_000
	poll := prwatch.DefaultInterval.Milliseconds()
	row := workload.Row{Group: "a", Agent: "a", Fact: workload.Fact{Kind: workload.PRLiveOpen, At: start, Entity: 1, Value: 17}}
	rows := []workload.Row{row}
	check := func(at int64, want string) {
		t.Helper()
		var b strings.Builder
		printMetricSummary(&b, workload.Build(rows, 0, at), nil, false)
		if !strings.Contains(b.String(), want) {
			t.Fatalf("at %d want %s in %s", at, want, b.String())
		}
	}
	check(start+poll, "1 open · 0 unknown")
	row.At += poll + 15_000
	check(row.At, "1 open · 0 unknown")
	rows = append(rows, row)
	check(row.At+2*poll, "1 open · 0 unknown")
	check(row.At+2*poll+1, "0 open · 1 unknown")
}
