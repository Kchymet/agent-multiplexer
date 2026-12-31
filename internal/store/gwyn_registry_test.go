package store

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

// Use the exact example a maintainer imports. Only the temporary database
// knows these repo names and identities. No checkout, credentials or runtime.
func TestGwynRegistryPilot(t *testing.T) {
	db := openTemp(t)
	raw, err := os.ReadFile("testdata/gwyn-services.json")
	lifeOK(t, err)
	var rules []Rule
	lifeOK(t, json.Unmarshal(raw, &rules))
	repos := []string{"harness", "harness-android", "agent-multiplexer"}
	for _, repo := range repos {
		lifeOK(t, db.PutRepo(Repo{Name: repo}))
	}
	const operator = "gwyn-operator"
	lifeReject(t, db.ReplaceRegistry(rules))
	if _, found, err := db.GetSession(operator); err != nil || found {
		t.Fatal("registry provisioned an owner", err)
	}
	for _, id := range []string{"p", operator} {
		lifeOK(t, db.PutSession(Session{ID: id, Agent: "codex", Scope: ScopeWork}))
		lifeOK(t, db.SetCoordinatorRepoGrants(id, repos))
	}
	lifeOK(t, db.Enroll(operator, Operator))
	lifeOK(t, db.Enroll("p", Project))
	lifeOK(t, db.ReplaceRegistry(rules))

	var impact Impact
	for _, tc := range []struct{ repo, file, service, boundary string }{
		{"harness", "backend/engine/provider/sessions.go", "gwyn-harness", "internal"},
		{"harness", "frontend/src/App.tsx", "gwyn-harness", "internal"},
		{"harness", "contract/contract.go", "gwyn-harness", "contract"},
		{"harness-android", "app/src/main/AndroidManifest.xml", "gwyn-android", "internal"},
		{"agent-multiplexer", "cmd/amux/main.go", "gwyn-cli", "internal"},
		{"agent-multiplexer", "harnessproto/session.go", "gwyn-cli", "contract"},
	} {
		r, err := db.MatchService(tc.repo, tc.file)
		lifeOK(t, err)
		if r.Owner != operator || r.Group != "gwyn" || r.Topology != "flow-aligned" || r.Service != tc.service || r.Boundary != tc.boundary {
			t.Fatalf("%s/%s routed to %+v", tc.repo, tc.file, r)
		}
		impact.Paths = append(impact.Paths, ChangedPath{Repo: tc.repo, Kind: "edit", Path: tc.file})
	}
	sha := strings.Repeat("a", 40)
	lifeOK(t, db.Publish("p", projectState(t, db).Revision, Evidence{Stage: "spec", Tier: "unified", Spec: sha, Impact: impact}))
	v := projectState(t, db)
	if !slices.Equal(v.Affected, []string{"gwyn/gwyn-android", "gwyn/gwyn-cli", "gwyn/gwyn-harness"}) {
		t.Fatal(v.Affected)
	}
	for _, service := range []string{"gwyn-harness", "gwyn-android", "gwyn-cli"} {
		lifeOK(t, db.AcceptHandoff(operator, "p", "gwyn", service, "spec", v.Actions["spec"]))
	}
	if got := len(projectState(t, db).Approvals); got != 3 {
		t.Fatalf("got %d service receipts", got)
	}
}
