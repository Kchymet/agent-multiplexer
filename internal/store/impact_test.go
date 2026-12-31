package store

import (
	"slices"
	"strings"
	"testing"
)

func TestUseOnlyNoOwnerOrProposal(t *testing.T) {
	db := openTemp(t)
	for _, repo := range []string{"client", "unrelated"} {
		lifeOK(t, db.PutRepo(Repo{Name: repo}))
	}
	lifeOK(t, db.PutSession(Session{ID: "p", Agent: "codex", Scope: ScopeWork}))
	lifeOK(t, db.SetCoordinatorRepoGrants("p", []string{"client", "unrelated"}))
	lifeOK(t, db.Enroll("p", Project))
	lifeOK(t, db.ReplaceRegistry([]Rule{{Repo: "client", Boundary: "use", Pattern: "client/*"}}))
	e := Evidence{Stage: "handoff", Impact: Impact{Paths: []ChangedPath{{"client", "edit", "client/api.go", ""}}}, Changes: map[string]string{"client": strings.Repeat("1", 40)}}
	v := projectState(t, db)
	lifeReject(t, db.Publish("p", v.Revision, e))
	e.Impact.UseOnly = true
	lifeOK(t, db.Publish("p", v.Revision, e))
	v = projectState(t, db)
	if len(v.Affected) != 0 || len(v.Actions) != 0 {
		t.Fatal(v)
	}
	lifeOK(t, db.SetArchivedFlag("p", true, 2))
}

func TestImpactRouting(t *testing.T) {
	db, rules, e := lifecycleFixture(t)
	use := Rule{Boundary: "use", Repo: "api", Pattern: "client/*"}
	rules = append(rules, use)
	lifeOK(t, db.ReplaceRegistry(rules))
	initial := projectState(t, db)
	for _, tc := range []struct {
		name       string
		change     ChangedPath
		obligation string
		want       []string
	}{
		{"client", ChangedPath{"api", "edit", "client/api.go", ""}, "", nil},
		{"contract", ChangedPath{"api", "edit", "ops/api.yaml", ""}, "", []string{"infra/deploy"}},
		{"rename both", ChangedPath{"api", "rename", "ops/new", "src/old"}, "", []string{"app/web", "infra/deploy"}},
		{"leave provider", ChangedPath{"api", "rename", "client/new", "src/old"}, "", []string{"app/web"}},
		{"enter provider", ChangedPath{"api", "rename", "src/new", "client/old"}, "", []string{"app/web"}},
		{"new service duty", ChangedPath{"api", "add", "client/module", ""}, "creation", []string{"infra/deploy"}},
		{"additional posture", ChangedPath{"api", "delete", "src/probe", ""}, "posture", []string{"app/web", "infra/deploy"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := e
			in.Impact = Impact{Paths: []ChangedPath{tc.change}, UseOnly: len(tc.want) == 0}
			if tc.obligation != "" {
				in.Impact.Obligations = []Obligation{{tc.obligation, "infra", "deploy"}}
			}
			if in.Impact.UseOnly {
				in.Spec = ""
				in.PRs = nil
			}
			lifeOK(t, db.Publish("p", projectState(t, db).Revision, in))
			v := projectState(t, db)
			if !slices.Equal(v.Affected, tc.want) {
				t.Fatalf("affected %v, want %v", v.Affected, tc.want)
			}
			if len(tc.want) > 0 {
				in.Impact.UseOnly = true
				in.Spec = ""
				in.PRs = nil
				lifeReject(t, db.Publish("p", v.Revision, in))
			}
		})
	}
	lifeReject(t, db.Publish("p", initial.Revision, e))
	for _, invalid := range []ChangedPath{
		{"api", "rename", "src/new", ""}, {"api", "rename", "src/new", "unknown/file"}, {"api", "delete", "../escape", ""}, {"api", "unknown", "src/file", ""}, {"foreign", "edit", "ops/file", ""}, {"api", "edit", "src/new", "src/old"},
	} {
		e.Impact.Paths = []ChangedPath{invalid}
		lifeReject(t, db.Publish("p", projectState(t, db).Revision, e))
	}
	e.Impact = Impact{Paths: []ChangedPath{{"api", "add", "client/test", ""}}, Obligations: []Obligation{{"posture", "missing", "service"}}}
	lifeReject(t, db.Publish("p", projectState(t, db).Revision, e))
}

func TestServiceTopology(t *testing.T) {
	db, rules, _ := lifecycleFixture(t)
	rules[1].Topology = "platform"
	lifeOK(t, db.ReplaceRegistry(rules))
	stored, err := db.Registry()
	lifeOK(t, err)
	if stored[0].Topology != "flow-aligned" || stored[1].Topology != "platform" {
		t.Fatal(stored)
	}
	duplicate := rules[0]
	duplicate.Pattern = "extra/*"
	duplicate.Topology = "platform"
	lifeReject(t, db.ReplaceRegistry(append(rules, duplicate)))
	duplicate.Topology = "unknown"
	lifeReject(t, db.ReplaceRegistry([]Rule{duplicate}))
	duplicate.Topology = "flow-aligned"
	lifeOK(t, db.ReplaceRegistry(append(rules, duplicate)))
}

func TestIndependentActionRevisions(t *testing.T) {
	db, rules, final := lifecycleFixture(t)
	lifeOK(t, db.ReplaceRegistry(rules))
	final.Impact.Paths = final.Impact.Paths[:1]
	spec := Evidence{Stage: "spec", Spec: final.Spec, Impact: final.Impact}
	lifeOK(t, db.Publish("p", projectState(t, db).Revision, spec))
	proposal := projectState(t, db)
	vote := func(action, rev string) error { return db.AcceptHandoff("o", "p", "app", "web", action, rev) }
	lifeOK(t, vote("spec", proposal.Actions["spec"]))
	lifeReject(t, vote("pr", proposal.Actions["spec"]))
	lifeReject(t, db.SetArchivedFlag("p", true, 1))
	pr := spec
	pr.Stage = "pr"
	pr.PRs = slices.Clone(final.PRs)
	lifeOK(t, db.Publish("p", proposal.Revision, pr))
	review := projectState(t, db)
	if len(review.Approvals) != 1 || review.Actions["spec"] != proposal.Actions["spec"] {
		t.Fatal(review)
	}
	lifeOK(t, vote("pr", review.Actions["pr"]))
	lifeOK(t, db.Publish("p", review.Revision, final))
	v := projectState(t, db)
	if len(v.Approvals) != 2 {
		t.Fatal(v)
	}
	lifeOK(t, vote("handoff", v.Actions["handoff"]))
	final.PRs[0].Head = strings.Repeat("f", 40)
	lifeOK(t, db.Publish("p", v.Revision, final))
	fresh := projectState(t, db)
	if len(fresh.Approvals) != 1 {
		t.Fatal(fresh)
	}
	lifeReject(t, vote("handoff", v.Actions["handoff"]))
	lifeReject(t, vote("pr", v.Actions["pr"]))
	lifeReject(t, db.SetArchivedFlag("p", true, 1))
	lifeOK(t, vote("handoff", fresh.Actions["handoff"]))
	lifeOK(t, vote("pr", fresh.Actions["pr"]))
	lifeOK(t, db.SetArchivedFlag("p", true, 1))
}

func TestRoutineBoundaryReviewAndRetirement(t *testing.T) {
	db, rules, e := lifecycleFixture(t)
	lifeOK(t, db.ReplaceRegistry(rules))
	e.Impact.Paths = e.Impact.Paths[:1]
	publish := func() {
		t.Helper()
		lifeOK(t, db.Publish("p", projectState(t, db).Revision, e))
	}
	publish()
	proposal := projectState(t, db)
	vote := func(v Lifecycle, action string) error {
		return db.AcceptHandoff("o", "p", "app", "web", action, v.Actions[action])
	}
	for _, a := range []string{"spec", "pr", "handoff"} {
		lifeOK(t, vote(proposal, a))
	}
	e.Spec = ""
	for _, tier := range []string{"", "unknown", "one-page", "unified"} {
		e.Tier = tier
		lifeReject(t, db.Publish("p", proposal.Revision, e))
	}
	e.Tier = "none"
	bad := e
	bad.MergedDocs = ""
	lifeReject(t, db.Publish("p", proposal.Revision, bad))
	bad = e
	bad.PRs = nil
	lifeReject(t, db.Publish("p", proposal.Revision, bad))
	bad = e
	bad.Stage = "spec"
	lifeReject(t, db.Publish("p", proposal.Revision, bad))
	publish()
	routine := projectState(t, db)
	if len(routine.Actions) != 2 || routine.Actions["spec"] != "" || len(routine.Approvals) != 0 {
		t.Fatal(routine)
	}
	for _, a := range []string{"spec", "pr", "handoff"} {
		lifeReject(t, vote(proposal, a))
	}
	lifeReject(t, db.SetArchivedFlag("p", true, 1))
	lifeOK(t, vote(routine, "handoff"))
	lifeReject(t, db.SetArchivedFlag("p", true, 1))
	lifeOK(t, vote(routine, "pr"))
	e.Tier = "one-page"
	e.Spec = strings.Repeat("c", 40)
	publish()
	if len(projectState(t, db).Approvals) != 0 {
		t.Fatal("routine receipts survived tier upgrade")
	}
	lifeReject(t, db.SetArchivedFlag("p", true, 1))
	e.Tier = "none"
	e.Spec = ""
	publish()
	fresh := projectState(t, db)
	lifeReject(t, vote(routine, "pr"))
	lifeOK(t, vote(fresh, "pr"))
	lifeReject(t, db.SetArchivedFlag("p", true, 1))
	lifeOK(t, vote(fresh, "handoff"))
	lifeOK(t, db.SetArchivedFlag("p", true, 2))
}

func TestArchivedProjectPinsGrantsUntilDeletion(t *testing.T) {
	db := openTemp(t)
	lifeOK(t, db.PutRepo(Repo{Name: "api"}))
	lifeOK(t, db.PutSession(Session{ID: "p", Scope: ScopeWork, Agent: "codex"}))
	lifeOK(t, db.SetCoordinatorRepoGrants("p", []string{"api"}))
	lifeOK(t, db.Enroll("p", Project))
	archive := func() {
		lifeOK(t, db.OverrideRetirement("p", RetirementOverride{projectState(t, db).Revision, "fixture"}))
	}
	archive()
	lifeReject(t, db.DeleteRepo("api"))
	lifeOK(t, db.SetArchivedFlag("p", false, 0))
	lifeOK(t, db.CheckCoordinatorRepos("p", []string{"api"}))
	archive()
	lifeOK(t, db.DeleteSession("p"))
	lifeOK(t, db.DeleteRepo("api"))
}
