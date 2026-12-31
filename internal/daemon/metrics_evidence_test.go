package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"amux/internal/claudegoal"
	"amux/internal/hostprep"
	"amux/internal/store"
	w "amux/internal/workload"
	"amux/internal/wsops"

	hp "github.com/kchymet/agent-multiplexer/harnessproto"
)

func TestMetricsPushEvidence(t *testing.T) {
	dir := t.TempDir()
	root, err := hostprep.OpenSession(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	p := hp.SessionPR{Number: 8, Repo: "local/repo", Branch: "amux/team/agent", State: "merged", CreatedAt: "2026-01-01T00:00:00Z", MergedAt: "2026-01-01T00:01:00Z"}
	now := time.Date(2026, 1, 1, 0, 2, 0, 0, time.UTC).UnixMilli()
	window := pushScope(p, now)
	key := wsops.PrivateGitKey(store.Repo{Source: p.Repo})
	path := filepath.Join(dir, ".amux", "git", key+".git", "logs", "refs", "remotes", "origin", p.Branch)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if fs := window.read(root, key); len(fs) != 0 {
		t.Fatal("missing reflog must be unknown")
	}
	entry := func(seconds int64, action string) string {
		return fmt.Sprintf("%s %s Private Name <SECRET> %d +0000\t%s\n", strings.Repeat("a", 40), strings.Repeat("b", 40), window.from/1000+seconds, action)
	}
	log := entry(-1, "update by push") + entry(5, "fetch origin") + entry(6, "update by push extra") + entry(10, "update by push") + entry(20, "update by push") + entry(61, "update by push")
	if err := os.WriteFile(path, []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	fs := window.read(root, key)
	if len(fs) != 2 {
		t.Fatal(fs)
	}
	rows := []w.Row{{Agent: "a", Group: "g", Fact: w.Fact{Kind: w.Opened, At: window.from, Entity: window.key, Value: 8}}}
	for _, f := range fs {
		for _, id := range []string{"a", "b"} {
			rows = append(rows, w.Row{Agent: id, Group: "g", Fact: f})
		}
	}
	r := w.Build(rows, 0, now)
	pr := r.Domain.PRs[0]
	if pr.Number != 8 || pr.Pushes == nil || *pr.Pushes != 2 || pr.ObservedHeadChanges != nil {
		t.Fatalf("%+v", pr)
	}
	data, _ := json.Marshal(r)
	if strings.Contains(string(data), "SECRET") || strings.Contains(string(data), p.Branch) || strings.Contains(string(data), p.Repo) {
		t.Fatal("reflog metadata leaked")
	}
	p.State = "open"
	if n := len(pushScope(p, window.from+15000).read(root, key)); n != 1 {
		t.Fatal("open PR replay crossed observation", n)
	}
	p.State = "closed"
	if pushScope(p, now).repo != "" {
		t.Fatal("missing close time")
	}
	if fs := window.facts(nil, store.MetricSession{Session: store.Session{RootID: "g", Branch: "unrelated"}}); len(fs) != 0 {
		t.Fatal(fs)
	}
	p.Branch = "amux/team/../../elsewhere"
	if pushScope(p, now).repo != "" {
		t.Fatal("unsafe branch")
	}
	if err := os.Rename(path, path+"-saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+"-saved", path); err != nil {
		t.Fatal(err)
	}
	if fs := window.read(root, key); len(fs) != 0 {
		t.Fatal("followed reflog symlink")
	}
}

func TestMetricsExplicitCostOnly(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "cost")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	line := func(id, extra string) {
		t.Helper()
		if _, err := fmt.Fprintf(f, `{"type":"assistant","timestamp":"2026-01-01T00:00:00Z","message":{"id":"%s","usage":{"output_tokens":200}},%s}`+"\n", id, extra); err != nil {
			t.Fatal(err)
		}
	}
	line("unsupported", `"total_cost_usd":10,"cost":2`)
	line("bad", `"costUSD":-1`)
	report := func() w.Report {
		rows := []w.Row{{Agent: "g", Group: "g", Fact: w.Fact{Kind: w.Goal, At: 1, Entity: 1}}}
		for _, f := range usageFacts(f, "claude", "thread", 1, 2e12) {
			rows = append(rows, w.Row{Agent: "a", Group: "g", Fact: f})
		}
		return w.Build(rows, 1, 2e12)
	}
	if report().Domain.Cost != nil {
		t.Fatal("inferred price")
	}
	line("free", `"costUSD":0`)
	if v := report().Domain.Cost; v == nil || *v != 0 {
		t.Fatal("explicit zero lost")
	}
	line("charged", `"costUSD":0.012345`)
	line("charged", `"costUSD":0.012345`)
	line("second", `"cost_usd":0.000001`)
	r := report()
	for _, v := range []*int64{r.Domain.Cost, r.Workgroups["g"].Cost, r.Agents["a"].Cost, r.Goals["g"][0].Cost} {
		if v == nil || *v != 12346 {
			t.Fatal("USD micros", v)
		}
	}
}

func TestMetricsGoalSetClock(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	created := at.Add(-time.Hour).UnixMilli()
	now := at.Add(time.Hour).UnixMilli()
	s := store.Session{ID: "g", Dir: t.TempDir(), Agent: "claude", Created: created}
	path := claudegoal.StatePath(s.Dir)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	d := new(Daemon)
	if got := d.goalFacts(s, now); len(got) != 0 {
		t.Fatal("goal invented from session")
	}
	state := claudegoal.OnPrompt(claudegoal.State{}, "PRIVATE", at)
	b, _ := json.Marshal(state)
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	fs := d.goalFacts(s, now)
	if len(fs) != 1 || fs[0].At != at.UnixMilli() {
		t.Fatal(fs)
	}
	for _, stamp := range []int64{0, created - 1, now + 1} {
		if facts := goalSnapshot(stamp, created, now, 10, false); len(facts) != 0 {
			t.Fatal(facts)
		}
	}
	native := goalSnapshot(at.UnixMilli(), created, now, 10, false)
	if len(native) != 2 || native[0].At != at.UnixMilli() || native[1].Entity != native[0].At {
		t.Fatal(native)
	}
	rows := []w.Row{{Agent: "g", Group: "g", Fact: fs[0]}, {Agent: "a", Group: "g", Fact: w.Fact{Kind: w.Opened, At: at.UnixMilli() + 7000, Entity: 1, Value: 2}}}
	if n := w.Build(rows, created, now).Goals["g"][0].FirstPRMS; n == nil || *n != 7000 {
		t.Fatal(n)
	}
}
