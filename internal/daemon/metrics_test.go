package daemon

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"amux/internal/enrich"
	"amux/internal/prwatch"
	"amux/internal/store"
	w "amux/internal/workload"
)

func TestMetricsUsage(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "usage")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	row := `{"type":"assistant","timestamp":"2026-01-01T00:00:00Z","message":{"id":"opaque","content":"SECRET","usage":{"input_tokens":7,"output_tokens":4}}}`
	if _, err = f.WriteString(strings.Repeat("x", 1<<20) + "\n" + row + "\n" + row + "\n" + row); err != nil {
		t.Fatal(err)
	}
	fs := usageFacts(f, "claude", "thread", 1, 2e12)
	if len(fs) != 2 {
		t.Fatal(fs)
	}
	var rows []w.Row
	for _, f := range fs {
		rows = append(rows, w.Row{Agent: "a", Group: "g", Fact: f})
	}
	if n := w.Build(rows, 1, 2e12).Domain.Tokens; n == nil || *n != 11 {
		t.Fatal(n)
	}
}

func TestMetricsRecovery(t *testing.T) {
	d := &Daemon{metrics: make(chan metricEvent, 16)}
	d.metricInventory.Store(&map[string]store.MetricSession{"a": {}})
	r := recoveryRecord{Identity: "opaque", Assignment: 5, Progress: 9}
	now := time.Now()
	d.metricRecovery("a", r, "episode", now)
	for i := 1; i <= 3; i++ {
		r.Attempts = i
		d.metricRecovery("a", r, "attempt", now)
	}
	d.metricRecovery("a", r, "exhausted", now)
	var rows []w.Row
	for len(d.metrics) > 0 {
		rows = append(rows, w.Row{Agent: "a", Group: "g", Fact: (<-d.metrics).facts[0]})
	}
	s := w.Build(rows, 0, now.UnixMilli()).Domain
	if s.Interruptions != 1 || s.Attempts != 3 || s.Stalls != 1 || s.AutoResumes != 0 || s.Exhausted != 1 {
		t.Fatalf("%+v", s)
	}
}

func TestMetricsCodexBaseline(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "rollout")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, n := range []string{"100", "130", "130"} {
		if _, err := f.WriteString(`{"timestamp":"2026-01-01T00:00:00Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":` + n + `},"last_token_usage":{"total_tokens":30,"cost_usd":0.02}}}}` + "\n"); err != nil {
			t.Fatal(err)
		}
	}
	fs := usageFacts(f, "codex", "thread", 1, 2e12)
	var rows []w.Row
	for _, f := range fs {
		rows = append(rows, w.Row{Agent: "a", Group: "g", Fact: f})
	}
	if c := w.Build(rows, 1, 2e12).Domain.Cost; c == nil || *c != 40000 {
		t.Fatal("repeated last usage")
	}
	if n := w.Build(rows, 1, 2e12).Domain.Tokens; n == nil || *n != 30 {
		t.Fatal(n)
	}
}

func TestMetricsWatcherLocalOnly(t *testing.T) {
	var calls int
	d := &Daemon{metrics: make(chan metricEvent, 4)}
	d.metricInventory.Store(&map[string]store.MetricSession{"a": {Session: store.Session{ID: "a", RootID: "g"}}})
	src := prwatch.NewSource(prwatch.SourceConfig{Observe: d.observePR, Now: func() time.Time { return time.UnixMilli(2e12) }, Run: func(context.Context, ...string) ([]byte, error) {
		calls++
		if calls == 2 {
			return []byte("[]"), nil
		}
		if calls == 3 {
			return []byte(`{"number":17,"state":"MERGED","headRefName":"amux/g/a","mergedAt":"2026-01-02T00:00:00Z","headRefOid":"private-head","mergeCommit":{"oid":"private-merge"}}`), nil
		}
		return []byte(`[{"number":17,"state":"OPEN","headRefName":"amux/g/a","title":"SECRET","headRefOid":"private-head","createdAt":"2026-01-01T00:00:00Z"}]`), nil
	}})
	scope := enrich.Scope{Sessions: []enrich.ScopeSession{{ID: "a", Workgroup: "g", Branch: "amux/g/a", Repos: []string{"private/repo"}}}}
	obs, err := src.Poll(context.Background(), scope, nil)
	if err != nil || calls != 1 || len(d.metrics) != 1 {
		t.Fatal(err, calls, len(d.metrics))
	}
	data, _ := json.Marshal(obs)
	if strings.Contains(string(data), "private-head") {
		t.Fatal("head leaked into enrichment")
	}
	var rows []w.Row
	for _, f := range (<-d.metrics).facts {
		rows = append(rows, w.Row{Agent: "a", Group: "g", Fact: f})
	}
	report := w.Build(rows, 0, 2e12+2*prwatch.DefaultInterval.Milliseconds()+1)
	if current := w.Build(rows, 0, 2e12).Domain.PRs[0].State; current != "open" || report.Domain.PRs[0].State != "unknown" {
		t.Fatal(current, report.Domain.PRs[0].State)
	}
	data, _ = json.Marshal(report)
	if report.Domain.Opened != 1 || strings.Contains(string(data), "private") || strings.Contains(string(data), "SECRET") {
		t.Fatalf("%s", data)
	}

	obs, err = src.Poll(context.Background(), scope, obs.Sessions)
	if err != nil || calls != 3 || len(d.metrics) != 1 {
		t.Fatal(err, calls, len(d.metrics))
	}
	data, _ = json.Marshal(obs)
	if strings.Contains(string(data), "private-merge") {
		t.Fatal("merge leaked into enrichment")
	}
	for _, f := range (<-d.metrics).facts {
		if f.Kind == w.MergedRevision && f.Entity == w.PRRevision("private/repo", 17, "private-head") && f.Value == w.CommitID("private/repo", "private-merge") {
			return
		}
	}
	t.Fatal("missing merged revision")
}

func TestMetricsWatcherRefreshAndFailures(t *testing.T) {
	for _, interval := range []time.Duration{prwatch.DefaultInterval, 45 * time.Second, 5 * time.Minute} {
		t.Run(interval.String(), func(t *testing.T) {
			d := &Daemon{metrics: make(chan metricEvent, 8)}
			d.metricInventory.Store(&map[string]store.MetricSession{"a": {Session: store.Session{ID: "a", RootID: "g"}}})
			now := time.UnixMilli(2e12)
			mode := "ok"
			src := prwatch.NewSource(prwatch.SourceConfig{Interval: interval, Observe: d.observePR, Now: func() time.Time { return now }, Run: func(_ context.Context, args ...string) ([]byte, error) {
				if mode == "list failure" || mode == "view failure" && strings.Contains(strings.Join(args, " "), "pr view") {
					return nil, os.ErrDeadlineExceeded
				}
				if mode == "view failure" {
					return []byte("[]"), nil
				}
				return []byte(`[{"number":17,"state":"OPEN","headRefName":"amux/g/a"}]`), nil
			}})
			scope := enrich.Scope{Sessions: []enrich.ScopeSession{{ID: "a", Workgroup: "g", Branch: "amux/g/a", Repos: []string{"owner/repo"}}}}
			var prev map[string][]enrich.Entry
			var rows []w.Row
			poll := func() {
				obs, err := src.Poll(context.Background(), scope, prev)
				if (err != nil) != (mode == "list failure") {
					t.Fatal(mode, err)
				}
				prev = obs.Sessions
				if mode != "ok" {
					if len(d.metrics) != 0 || len(prev["a"]) != 1 || !prev["a"][0].Stale {
						t.Fatal(mode, prev, len(d.metrics))
					}
					return
				}
				if len(d.metrics) != 1 {
					t.Fatal("missing refresh")
				}
				for _, f := range (<-d.metrics).facts {
					rows = append(rows, w.Row{Agent: "a", Group: "g", Fact: f})
				}
			}
			check := func(want string) {
				p := w.Build(rows, 0, now.UnixMilli()).Domain.PRs[0]
				if p.Number != 17 || p.State != want {
					t.Fatalf("%s at %v: %+v, want %s", mode, now, p, want)
				}
			}
			poll()
			now = now.Add(interval + 10*time.Second)
			check("open")
			poll() // same PR, unchanged checks
			now = now.Add(interval)
			mode = "list failure"
			poll()
			check("open")
			now = now.Add(interval)
			mode = "view failure"
			poll()
			check("open")
			now = now.Add(time.Millisecond)
			check("unknown")
		})
	}
}
