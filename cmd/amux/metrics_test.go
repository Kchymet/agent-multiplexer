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
