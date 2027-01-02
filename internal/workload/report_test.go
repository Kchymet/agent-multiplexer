package workload

import (
	"encoding/json"
	"testing"
	"time"

	"amux/internal/amuxcfg"
)

func TestMetricsGroup(t *testing.T) {
	var rows []Row
	emit := func(id string, k Kind, at, key, v int64) {
		rows = append(rows, Row{Agent: id, Group: "g", Fact: Fact{k, at, key, v}})
	}
	emit("g", Goal, 1000, 1000, 0)
	emit("a", Running, 1000, 0, 60000)
	emit("a", Opened, 2000, 1, 42)
	emit("b", Opened, 2000, 1, 42)
	emit("a", Head, 2100, 1, 4)
	emit("a", Head, 2200, 1, 4)
	emit("a", Head, 2300, 1, 5)
	emit("a", Fail, 2400, 1, 42)
	emit("b", Fail, 2500, 1, 42)
	emit("a", Pass, 2600, 1, 42)
	emit("a", Ask, 3000, 2, 0)
	emit("a", Ask, 4000, 3, 0)
	emit("a", Accepted, 5000, 2, 0)
	emit("a", Withdrawn, 6000, 3, 0)
	emit("b", Merged, 7000, 1, 42)
	emit("g", GoalTokens, 8000, 1000, 100)
	emit("g", GoalTokens, 9000, 1000, 150)
	emit("a", Cumulative, 10000, 1, 12)
	emit("a", Cumulative, 11000, 1, 50)
	emit("a", Cumulative, 12000, 1, 50)
	r := Build(rows, 0, 61000)
	s := r.Workgroups["g"]
	if s.Opened != 1 || s.Merged != 1 || len(s.PRs) != 1 || *s.PRs[0].CIFailures != 1 || *s.PRs[0].Recovered != 1 || *s.PRs[0].ObservedHeadChanges != 1 || s.PRs[0].Pushes != nil {
		t.Fatalf("%+v", s)
	}
	if *s.BlockedOnMaintainerMS != 3000 || *s.RunningMS != 57000 || *s.Tokens != 38 || s.Cost != nil || s.IdleMS != nil {
		t.Fatalf("%+v", s)
	}
	g := r.Goals["g"][0]
	if *g.FirstPRMS != 1000 || *g.FirstMergeMS != 6000 || *g.NativeTokens != 150 || *g.ActiveAgentMinutes != 0.95 {
		t.Fatalf("%+v", g)
	}
}

func TestMetricsRetention(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	now := time.Now()
	if cut, err := Cutoff(now); err != nil || cut != now.Add(-30*24*time.Hour).UnixMilli() {
		t.Fatal(cut, err)
	}
	for _, days := range []int{0, 1, 365, 366} {
		raw, _ := json.Marshal(map[string]int{"retentionDays": days})
		if err := amuxcfg.Write(map[string]json.RawMessage{"metrics": raw}); err != nil {
			t.Fatal(err)
		}
		cut, err := Cutoff(now)
		if days == 0 || days == 366 {
			if err == nil {
				t.Fatal("accepted invalid retention")
			}
		} else if err != nil || cut != now.Add(-time.Duration(days)*24*time.Hour).UnixMilli() {
			t.Fatal(cut, err)
		}
	}
}
