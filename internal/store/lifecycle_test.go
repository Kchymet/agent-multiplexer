package store

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"amux/internal/items"
	"amux/internal/queue"
)

func lifeOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func lifeReject(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("unexpected success")
	}
}
func projectState(t *testing.T, d *DB) Lifecycle {
	t.Helper()
	v, err := d.Lifecycle("p")
	lifeOK(t, err)
	return v
}
func lifecycleFixture(t *testing.T) (*DB, []Rule, Evidence) {
	t.Helper()
	d := openTemp(t)
	lifeOK(t, d.PutRepo(Repo{Name: "api"}))
	for _, id := range []string{"p", "o", "other"} {
		lifeOK(t, d.PutSession(Session{ID: id, Scope: ScopeWork, Agent: "claude"}))
		lifeOK(t, d.SetCoordinatorRepoGrants(id, []string{"api"}))
	}
	lifeOK(t, d.PutSession(Session{ID: "member", RootID: "p", Repo: "api"}))
	lifeOK(t, d.Enroll("member", Reviewer))
	lifeOK(t, d.Enroll("p", Project))
	lifeOK(t, d.Enroll("o", Operator))
	lifeOK(t, d.Enroll("other", Operator))
	rules := []Rule{{Boundary: "internal", Repo: "api", Pattern: "src/*", Service: "web", Group: "app", Owner: "o"}, {Boundary: "contract", Repo: "api", Pattern: "ops/*", Service: "deploy", Group: "infra", Owner: "other"}}
	e := Evidence{Stage: "handoff", Impact: Impact{Paths: []ChangedPath{{"api", "edit", "src/file", ""}, {"api", "edit", "ops/file", ""}}}, Spec: strings.Repeat("c", 40), PRs: []PullRequest{{"api", 1, strings.Repeat("d", 40)}}, Artifacts: map[string]string{"api": strings.Repeat("a", 40)}, Changes: map[string]string{"api": strings.Repeat("b", 40)}, MergedDocs: "docs", Runbooks: "ops", Alerts: "alert", Dashboards: "board", FollowUps: "tickets", Attribution: "sources", Curated: "decisions", FullLog: "log"}
	return d, rules, e
}

func TestProjectLifecycleRoundTrip(t *testing.T) {
	d, rules, e := lifecycleFixture(t)
	lifeReject(t, d.Enroll("p", Reviewer))
	lifeReject(t, d.SetCoordinatorRepoGrantsAllTracked("p"))
	lifeReject(t, d.DeleteRepo("api"))
	lifeReject(t, d.DeleteSession("p"))
	lifeReject(t, d.SetArchivedFlag("p", true, 1))
	lifeReject(t, d.Publish("p", projectState(t, d).Revision, e))
	lifeOK(t, d.ReplaceRegistry(rules))
	v := projectState(t, d)
	bad := e
	bad.Alerts = ""
	lifeReject(t, d.Publish("p", v.Revision, bad))
	bad = e
	bad.Changes = map[string]string{"api": "bad"}
	lifeReject(t, d.Publish("p", v.Revision, bad))
	lifeOK(t, d.Publish("p", v.Revision, e))
	lifeReject(t, d.Publish("p", v.Revision, e))
	v = projectState(t, d)
	lifeReject(t, d.AcceptHandoff("other", "p", "app", "web", "handoff", v.Actions["handoff"]))
	lifeOK(t, d.AcceptHandoff("o", "p", "app", "web", "handoff", v.Actions["handoff"]))
	lifeOK(t, d.AcceptHandoff("o", "p", "app", "web", "handoff", v.Actions["handoff"]))
	lifeReject(t, d.SetArchivedFlag("p", true, 1))
	lifeOK(t, d.AcceptHandoff("other", "p", "infra", "deploy", "handoff", v.Actions["handoff"]))
	lifeOK(t, d.Publish("p", v.Revision, e))
	lifeReject(t, d.AcceptHandoff("o", "p", "app", "web", "handoff", v.Actions["handoff"]))
	lifeReject(t, d.SetArchivedFlag("p", true, 1))
	v = projectState(t, d)
	lifeOK(t, d.AcceptHandoff("o", "p", "app", "web", "handoff", v.Actions["handoff"]))
	lifeOK(t, d.AcceptHandoff("other", "p", "infra", "deploy", "handoff", v.Actions["handoff"]))
	for _, action := range []string{"spec", "pr"} {
		lifeOK(t, d.AcceptHandoff("o", "p", "app", "web", action, v.Actions[action]))
		lifeOK(t, d.AcceptHandoff("other", "p", "infra", "deploy", action, v.Actions[action]))
	}
	db, err := Open()
	lifeOK(t, err)
	defer db.Close()
	if got := projectState(t, db); got.Kind != Project || len(got.Approvals) != 6 || got.Revision != v.Revision {
		t.Fatal(got)
	}
	lifeOK(t, db.SetArchivedFlag("p", true, 2))
	lifeOK(t, db.SetArchivedFlag("p", false, 0))
	lifeReject(t, db.SetArchivedFlag("p", true, 3))
	lifeReject(t, db.OverrideRetirement("p", RetirementOverride{v.Revision, "old"}))
	v = projectState(t, db)
	lifeReject(t, db.OverrideRetirement("p", RetirementOverride{v.Revision, " "}))
	lifeOK(t, db.OverrideRetirement("p", RetirementOverride{v.Revision, "incident 17"}))
	if got := projectState(t, db); !got.Retired || got.Override != "incident 17" {
		t.Fatal(got)
	}
}
func TestProjectOwnerRevalidation(t *testing.T) {
	d, rules, e := lifecycleFixture(t)
	e.Impact.Paths = e.Impact.Paths[:1]
	lifeOK(t, d.ReplaceRegistry(rules[:1]))
	lifeOK(t, d.Publish("p", projectState(t, d).Revision, e))
	v := projectState(t, d)
	for _, action := range []string{"spec", "pr", "handoff"} {
		lifeOK(t, d.AcceptHandoff("o", "p", "app", "web", action, v.Actions[action]))
	}
	lifeOK(t, d.SetArchivedFlag("o", true, 1))
	lifeReject(t, d.SetArchivedFlag("p", true, 1))
	lifeOK(t, d.SetArchivedFlag("o", false, 0))
	if len(projectState(t, d).Approvals) != 0 {
		t.Fatal("owner approval survived archive")
	}
	lifeReject(t, d.SetArchivedFlag("p", true, 1))
	lifeOK(t, d.AcceptHandoff("o", "p", "app", "web", "handoff", v.Actions["handoff"]))
	lifeOK(t, d.DeleteSession("o"))
	lifeOK(t, d.PutSession(Session{ID: "o", Scope: ScopeWork}))
	lifeOK(t, d.SetCoordinatorRepoGrants("o", []string{"api"}))
	lifeOK(t, d.Enroll("o", Operator))
	lifeReject(t, d.AcceptHandoff("o", "p", "app", "web", "handoff", v.Actions["handoff"]))
	lifeReject(t, d.SetArchivedFlag("p", true, 1))
	lifeOK(t, d.ReplaceRegistry(rules[:1]))
	lifeReject(t, d.AcceptHandoff("o", "p", "app", "web", "handoff", v.Actions["handoff"]))
}

func TestProjectDecisionLog(t *testing.T) {
	d, rules, e := lifecycleFixture(t)
	lifeOK(t, d.ReplaceRegistry(rules))
	lifeOK(t, d.Publish("p", projectState(t, d).Revision, e))
	v := projectState(t, d)
	ids, err := d.SessionIdentities([]string{"p"})
	lifeOK(t, err)
	it, _, err := d.RaiseItem("p", "p", items.GlobalInbox(), items.Raise{Title: "choose", Kind: items.KindDecisionNeeded, Decision: &items.Decision{Question: "which?", Options: []items.Option{{Label: "A"}, {Label: "B"}}}}, 100)
	lifeOK(t, err)
	a := Answer{Entry: queue.Entry{ID: queue.DecisionID(it), Item: it.ID, Session: "p", Workgroup: "p", Kind: queue.KindDecision}, GroupIdentity: ids["p"], Target: "p", Accepted: 101, Text: "A"}
	lifeOK(t, d.SaveAnswer(a, &it, ""))
	if err := d.SaveAnswer(a, &it, ""); !errors.Is(err, ErrAnswered) {
		t.Fatal(err)
	}
	lifeOK(t, d.FenceAnswer(a))
	lifeOK(t, d.SettleAnswer(a, 0, "", 102))
	next := projectState(t, d)
	if next.Revision == v.Revision || next.Evidence != nil || next.Through == 0 {
		t.Fatal(next)
	}
	lifeReject(t, d.Publish("p", next.Revision, e))
	page, err := d.ExportDecision(v.LogID, 0)
	lifeOK(t, err)
	var record DecisionRecord
	lifeOK(t, json.Unmarshal(page.Record, &record))
	if len(record.ID) != 32 || record.Entry != a.Entry.ID || record.Answer != "A" || record.Actor != "unknown (host inbox)" || len(record.Question.Options) != 2 || page.Next != next.Through {
		t.Fatal(record)
	}
	for _, q := range []struct {
		log    string
		cursor int64
	}{{v.LogID, page.Next}, {"foreign", 0}} {
		p, err := d.ExportDecision(q.log, q.cursor)
		lifeOK(t, err)
		if p.Record != nil {
			t.Fatal("duplicate or crossed scope")
		}
	}
	lifeOK(t, d.OverrideRetirement("p", RetirementOverride{next.Revision, "test"}))
	lifeOK(t, d.DeleteSession("p"))
	again, err := d.ExportDecision(v.LogID, 0)
	lifeOK(t, err)
	if string(page.Record) != string(again.Record) {
		t.Fatal("lost immutable decision")
	}
}

func TestProjectRulesAndConcurrentPublication(t *testing.T) {
	d, rules, e := lifecycleFixture(t)
	rules[0].Pattern = "*"
	lifeOK(t, d.ReplaceRegistry(rules))
	for name, want := range map[string]string{"ops/file": "deploy", "something/else": "web"} {
		r, err := d.MatchService("api", name)
		lifeOK(t, err)
		if r.Service != want {
			t.Fatal(r)
		}
	}
	_, err := d.MatchService("api", "../outside")
	lifeReject(t, err)
	lifeReject(t, d.ReplaceRegistry(append(rules, Rule{Boundary: "internal", Repo: "api", Pattern: "*", Service: "web", Group: "app", Owner: "other"})))
	initial := projectState(t, d)
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- d.Publish("p", initial.Revision, e) }()
	}
	a, b := <-results, <-results
	if (a == nil) == (b == nil) {
		t.Fatal(a, b)
	}
	v := projectState(t, d)
	lifeOK(t, d.AcceptHandoff("o", "p", "app", "web", "handoff", v.Actions["handoff"]))
	lifeOK(t, d.SetCoordinatorRepoGrants("o", nil))
	if len(projectState(t, d).Approvals) != 0 {
		t.Fatal("owner approval survived grant revocation")
	}
	lifeReject(t, d.AcceptHandoff("o", "p", "app", "web", "handoff", v.Actions["handoff"]))
	lifeOK(t, d.SetCoordinatorRepoGrants("o", []string{"api"}))
	lifeOK(t, d.AcceptHandoff("other", "p", "infra", "deploy", "handoff", v.Actions["handoff"]))
	lifeReject(t, d.SetArchivedFlag("p", true, 123))
	lifeOK(t, d.Withdraw("p", v.Revision))
	lifeReject(t, d.AcceptHandoff("other", "p", "infra", "deploy", "handoff", v.Actions["handoff"]))
	lifeReject(t, d.Publish("p", v.Revision, e))
}

func TestProjectDecisionRejectsForeignBindingAndReplays(t *testing.T) {
	d, _, _ := lifecycleFixture(t)
	v := projectState(t, d)
	ids, err := d.SessionIdentities([]string{"p", "other"})
	lifeOK(t, err)
	for _, id := range []string{"other", "p"} {
		it, _, err := d.RaiseItem("member", "p", items.GlobalInbox(), items.Raise{Title: "choose " + id, Kind: items.KindDecisionNeeded}, 100)
		lifeOK(t, err)
		a := Answer{Entry: queue.Entry{ID: queue.DecisionID(it), Item: it.ID, Session: "member", Workgroup: "p", Kind: queue.KindDecision}, GroupIdentity: ids[id], Target: "p", Accepted: 101, Text: "approval"}
		lifeOK(t, d.SaveAnswer(a, &it, ""))
		got := projectState(t, d)
		if (id == "other") != (got.Through == 0) || len(got.Approvals) > 0 {
			t.Fatal(got)
		}
		if id == "p" {
			it, err = d.UpdateItem(it.ID, func(item *items.Item) error { item.State = items.StateOpen; item.Revision++; return nil })
			lifeOK(t, err)
			a.Entry.ID = queue.DecisionID(it)
			a.Text = "reversal"
			lifeOK(t, d.SaveAnswer(a, &it, ""))
			if projectState(t, d).Through <= got.Through {
				t.Fatal("missing reopened decision")
			}
		}
	}
	first, err := d.ExportDecision(v.LogID, 0)
	lifeOK(t, err)
	second, err := d.ExportDecision(v.LogID, first.Next)
	lifeOK(t, err)
	if !strings.Contains(string(second.Record), "reversal") || strings.Contains(string(first.Record), "reversal") {
		t.Fatal("history rewritten")
	}
}

func TestProjectLegacyAndUnboundedScope(t *testing.T) {
	d := openTemp(t)
	lifeOK(t, d.PutSession(Session{ID: "p", Scope: ScopeWork, Agent: "codex"}))
	lifeOK(t, d.SetCoordinatorRepoGrantsAllTracked("p"))
	lifeReject(t, d.Enroll("p", Project))
	lifeReject(t, d.Enroll("p", "typo"))
	if v := projectState(t, d); v.Kind != "" {
		t.Fatal(v)
	}
	lifeOK(t, d.SetArchivedFlag("p", true, 1))
}

// Schema 3 exists on both sides of the additive metrics migration (#368).
// Reopen each shape and exercise both sets of features on the same sessions.
func TestLifecycleMigrationWithMetrics(t *testing.T) {
	for _, withMetrics := range []bool{false, true} {
		t.Run(map[bool]string{false: "pre-metrics", true: "existing-metrics"}[withMetrics], func(t *testing.T) {
			d := openTemp(t)
			lifeOK(t, d.PutSession(Session{ID: "p", Agent: "codex", Scope: ScopeWork}))
			lifeOK(t, d.PutSession(Session{ID: "a", RootID: "p"}))
			exec := func(query string) { t.Helper(); _, err := d.sql.Exec(query); lifeOK(t, err) }
			exec(`DROP TRIGGER owner_scope; DROP TRIGGER project_scope; DROP TRIGGER project_archive;
 DROP TRIGGER lifecycle_restore; DROP TRIGGER lifecycle_delete;
 DROP TABLE lifecycle; DROP TABLE project_decisions; DROP TABLE decision_scope;
 DROP TABLE service_registry; DROP TABLE service_rules; DROP TABLE handoff_versions;
 DROP TABLE handoff_acceptances; DROP TABLE retirement_overrides; PRAGMA user_version=3;`)
			if withMetrics {
				exec("UPDATE project_floor SET cutoff=123")
				exec("UPDATE sessions SET metric_since=42 WHERE id='a'")
			} else {
				exec("DROP TRIGGER project_move; DROP TABLE project_floor; DROP TABLE project_v1; ALTER TABLE sessions DROP COLUMN metric_since")
			}
			db, err := Open()
			lifeOK(t, err)
			defer db.Close()
			version, err := db.SchemaVersion()
			lifeOK(t, err)
			if version != CurrentSchemaVersion || projectState(t, db).Kind != "" {
				t.Fatal("migration changed enrollment or schema")
			}
			var floor, since int64
			lifeOK(t, db.sql.QueryRow("SELECT cutoff,metric_since FROM project_floor,sessions WHERE sessions.id='a'").Scan(&floor, &since))
			if withMetrics && (floor != 123 || since != 42) {
				t.Fatal("lost metric state", floor, since)
			}
			lifeOK(t, db.PutRepo(Repo{Name: "api"}))
			lifeOK(t, db.SetCoordinatorRepoGrants("p", []string{"api"}))
			lifeOK(t, db.Enroll("p", Project))
			lifeReject(t, db.SetArchivedFlag("p", true, 1))
			if _, err := db.MetricSessions(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
