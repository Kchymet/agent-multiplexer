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
