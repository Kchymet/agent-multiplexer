package store

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"amux/internal/items"
	"amux/internal/queue"
	w "amux/internal/workload"
)

func metricDB(t *testing.T) (*DB, MetricSession) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	db, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, s := range []Session{{ID: "g", Created: 1}, {ID: "a", RootID: "g", Created: 2, Prompt: "SECRET"}} {
		if err := putSessionRow(db.sql, s); err != nil {
			t.Fatal(err)
		}
	}
	ss, err := db.MetricSessions()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range ss {
		if s.ID == "a" {
			return db, s
		}
	}
	t.Fatal("agent missing")
	return nil, MetricSession{}
}

func TestMetricsDecisionCommitReplay(t *testing.T) {
	db, s := metricDB(t)
	raise := func(at int64) items.Item {
		it, _, err := db.RaiseItem("a", "g", items.GlobalInbox(), items.Raise{Title: "SECRET", Kind: items.KindDecisionNeeded}, at)
		if err != nil {
			t.Fatal(err)
		}
		return it
	}
	old := raise(1000)
	it := raise(20000)
	a := Answer{Entry: queue.Entry{ID: queue.DecisionID(it), Kind: queue.KindDecision, Session: "a", Workgroup: "g", Item: it.ID}, Target: "g", Accepted: 27000, Text: "SECRET"}
	if err := db.SaveAnswer(a, &old, ""); !errors.Is(err, ErrDecisionGone) {
		t.Fatal(err)
	}
	read := func() w.Report {
		rows, err := db.MetricFacts(0, 30000)
		if err != nil {
			t.Fatal(err)
		}
		return w.Build(rows, 0, 30000)
	}
	if r := read().Domain; r.Accepted != 0 || r.Outstanding != 1 || r.Superseded != 1 {
		t.Fatalf("rollback %+v", r)
	}
	if err := db.SaveAnswer(a, &it, "SECRET"); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveAnswer(a, &it, ""); !errors.Is(err, ErrAnswered) {
		t.Fatal(err)
	}
	before := read()
	for range 2 {
		if err := db.RecordMetrics(s, db.MetricHistory(s, 0)); err != nil {
			t.Fatal(err)
		}
	}
	r := read()
	if r.Domain.Observations != before.Domain.Observations {
		t.Fatal("backfill duplicated facts")
	}
	data, _ := json.Marshal(r)
	if strings.Contains(string(data), "SECRET") {
		t.Fatal("content leaked")
	}
	x := r.Agents["a"]
	if x.Accepted != 1 || x.Superseded != 1 || x.AnswerWaitMS == nil || *x.AnswerWaitMS != 7000 || x.Resolved != 1 || *x.ResolutionMS != 26000 || x.RaisedByKind[items.KindDecisionNeeded] != 1 {
		t.Fatalf("%s", data)
	}
	if _, err := db.sql.Exec("DELETE FROM project_v1"); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordMetrics(s, db.MetricHistory(s, 0)); err != nil {
		t.Fatal(err)
	}
	if x := read().Domain; x.Accepted != 1 || *x.AnswerWaitMS != 7000 {
		t.Fatalf("history %+v", x)
	}
}

func TestMetricsExpiryReuseAndIsolation(t *testing.T) {
	db, s := metricDB(t)
	facts := []w.Fact{{Kind: w.Tokens, At: 100, Value: 4}, {Kind: w.Tokens, At: 200, Entity: 1, Value: 8}}
	for range 2 {
		if err := db.RecordMetrics(s, facts); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.ExpireMetrics(200); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordMetrics(s, facts); err != nil {
		t.Fatal(err)
	}
	if rows, err := db.MetricFacts(0, 300); err != nil || len(rows) != 1 || rows[0].Value != 8 {
		t.Fatal(rows, err)
	}
	other, _ := metricDB(t)
	if err := other.RecordMetrics(s, facts); err == nil {
		t.Fatal("foreign tenant writer")
	}
	if _, err := db.sql.Exec("UPDATE sessions SET incarnation='other' WHERE id='g'"); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordMetrics(s, facts); err == nil {
		t.Fatal("retired writer")
	}
	if rows, err := db.MetricFacts(0, 300); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

func TestMetricsMoveAndQuestion(t *testing.T) {
	db, s := metricDB(t)
	a := Answer{Entry: queue.Entry{ID: "opaque", Kind: queue.KindQuestion, Session: "a", Workgroup: "g", Created: 200}, Target: "a", Accepted: 300}
	if err := db.SaveAnswer(a, nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordMetrics(s, db.MetricHistory(s, 0)); err != nil {
		t.Fatal(err)
	}
	rows, err := db.ScopedMetricFacts(0, 400, "a", "g")
	if err != nil || len(rows) != 2 || *w.Build(rows, 0, 400).Domain.AnswerWaitMS != 100 {
		t.Fatal(rows, err)
	}
	if err := putSessionRow(db.sql, Session{ID: "b"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.sql.Exec("UPDATE sessions SET root_id='b' WHERE id='a'"); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordMetrics(s, []w.Fact{{Kind: w.Running, At: 100, Value: 10}}); err == nil {
		t.Fatal("stale member")
	}
	ss, err := db.MetricSessions()
	if err != nil {
		t.Fatal(err)
	}
	for _, cur := range ss {
		if cur.ID == "a" && cur.Created < 400 {
			t.Fatal("missing transfer fence")
		}
	}
	if rows, err := db.ScopedMetricFacts(0, 400, "", "b"); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

func TestMetricsLegacyArchiveStopsWait(t *testing.T) {
	for _, id := range []string{"a", "g"} {
		db, _ := metricDB(t)
		it, _, err := db.RaiseItem("a", "g", items.GlobalInbox(), items.Raise{Kind: items.KindDecisionNeeded, Title: "choose"}, 1000)
		lifeOK(t, err)
		_, err = db.sql.Exec("UPDATE sessions SET archived=1,archived_at=3000 WHERE id=?", id)
		lifeOK(t, err)
		for _, now := range []int64{5000, 90000} {
			rows, err := db.MetricFacts(0, now)
			lifeOK(t, err)
			s := w.Build(rows, 0, now).Domain
			if s.Outstanding != 0 || s.BlockedOnMaintainerMS == nil || *s.BlockedOnMaintainerMS != 2000 {
				t.Fatal(s)
			}
		}
		lifeOK(t, db.CleanupOrphan(it.ID, "a", 0, ItemDisposition{Withdraw: true}))
		rows, err := db.MetricFacts(0, Now()+1)
		lifeOK(t, err)
		s := w.Build(rows, 0, Now()+1).Domain
		if s.Outstanding != 0 || s.BlockedOnMaintainerMS == nil || *s.BlockedOnMaintainerMS != 2000 {
			t.Fatal(s)
		}
	}
}

func TestMetricsArchiveBoundarySurvivesRestore(t *testing.T) {
	for _, id := range []string{"a", "g"} {
		t.Run(id, func(t *testing.T) {
			db, session := metricDB(t)
			ask := func(title string, at int64) {
				t.Helper()
				_, _, err := db.RaiseItem("a", "g", items.GlobalInbox(), items.Raise{Kind: items.KindDecisionNeeded, Title: title}, at)
				lifeOK(t, err)
			}
			archive := func(at int64) {
				t.Helper()
				// Legacy archives could leave active decisions behind.
				_, err := db.sql.Exec("UPDATE sessions SET archived=1,archived_at=? WHERE id=?", at, id)
				lifeOK(t, err)
			}
			check := func(now, ms int64, outstanding int) {
				t.Helper()
				ro, err := OpenReadOnly()
				lifeOK(t, err)
				defer ro.Close()
				rows, err := ro.ScopedMetricFacts(0, now, "a", "g")
				lifeOK(t, err)
				s := w.Build(rows, 0, now).Domain
				if int(s.Outstanding) != outstanding || s.BlockedOnMaintainerMS == nil || *s.BlockedOnMaintainerMS != ms {
					t.Fatalf("at %d want %dms and %d outstanding, got %+v, rows %+v", now, ms, outstanding, s, rows)
				}
			}
			ask("first", 1000)
			check(2000, 1000, 1)
			archive(3000)
			check(4000, 2000, 0)
			lifeOK(t, db.SetArchivedFlag(id, false, 0))
			check(5000, 2000, 0)
			// Replay old facts after restore, then start an independent live wait.
			_, err := db.sql.Exec("DELETE FROM project_v1")
			lifeOK(t, err)
			lifeOK(t, db.RecordMetrics(session, db.MetricHistory(session, 0)))
			check(5500, 2000, 0)
			ask("second", 6000)
			check(7000, 3000, 1)
			archive(9000)
			check(10000, 5000, 0)
			lifeOK(t, db.SetArchivedFlag(id, false, 0))
			check(12000, 5000, 0)
			ask("third", 13000)
			check(15000, 7000, 1)
		})
	}
}

func TestMetricsLegacyReadAndBoundaryExpiry(t *testing.T) {
	db, s := metricDB(t)
	lifeOK(t, db.RecordMetrics(s, []w.Fact{{Kind: w.Ask, At: 1000, Entity: 1}}))
	_, err := db.sql.Exec("DROP TRIGGER preserve_wait_boundary; DROP TABLE wait_boundary")
	lifeOK(t, err)
	lifeOK(t, db.SetArchivedFlag("g", true, 3000))
	ro, err := OpenReadOnly()
	lifeOK(t, err)
	defer ro.Close()
	rows, err := ro.MetricFacts(0, 5000)
	lifeOK(t, err)
	if len(rows) != 1 || rows[0].WaitEnd != 3000 {
		t.Fatal(rows)
	}
	// Upgrade while the parent is archived, then restore it.
	upgraded, err := Open()
	lifeOK(t, err)
	defer upgraded.Close()
	lifeOK(t, upgraded.SetArchivedFlag("g", false, 0))
	rows, err = ro.MetricFacts(0, 7000)
	lifeOK(t, err)
	if len(rows) != 1 || rows[0].WaitEnd != 3000 {
		t.Fatal(rows)
	}
	lifeOK(t, db.ExpireMetrics(4000))
	var n int
	lifeOK(t, db.sql.QueryRow("SELECT count(*) FROM wait_boundary").Scan(&n))
	if n != 0 {
		t.Fatal(n)
	}
}
