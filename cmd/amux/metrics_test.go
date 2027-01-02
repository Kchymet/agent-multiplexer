package main

import (
	"encoding/json"
	"strings"
	"testing"

	"amux/internal/workload"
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
