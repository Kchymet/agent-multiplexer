package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"amux/internal/core"
	"amux/internal/sessionrpc"
	"amux/internal/store"
)

func TestLifecycleHostAndOwnerRPC(t *testing.T) {
	d, r, ps, instances := archiveGroupFixture(t)
	ctx := context.Background()
	db, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.PutRepo(store.Repo{Name: "api"}))
	for _, id := range []string{"root", "foreign"} {
		must(db.SetCoordinatorRepoGrants(id, []string{"api"}))
	}
	host := func(id, op string, f map[string]string) core.Result {
		t.Helper()
		f["op"] = op
		return d.lifecycleAction(ctx, core.Action{Action: LifecycleAction, ID: id, Fields: f})
	}
	if host("root", "enroll", map[string]string{"type": store.Project}).OK {
		t.Fatal("retention without consent")
	}
	for id, kind := range map[string]string{"root": store.Project, "foreign": store.Operator, "member": store.Reviewer} {
		res := host(id, "enroll", map[string]string{"type": kind, "retain": "yes"})
		if !res.OK {
			t.Fatal(res)
		}
	}
	if res := host("", "registry", map[string]string{"json": `[{"boundary":"internal","repo":"api","pattern":"*","group":"app","service":"web","owner":"foreign"}]`}); !res.OK {
		t.Fatal(res)
	}
	read := func() store.Lifecycle {
		res := host("root", "show", map[string]string{})
		var v store.Lifecycle
		must(json.Unmarshal(res.Lifecycle, &v))
		return v
	}
	v := read()
	sha := strings.Repeat("a", 40)
	e := store.Evidence{Stage: "handoff", Impact: store.Impact{Paths: []store.ChangedPath{{Repo: "api", Kind: "edit", Path: "file"}}}, Spec: sha, PRs: []store.PullRequest{{Repo: "api", Number: 1, Head: sha}}, Artifacts: map[string]string{"api": sha}, Changes: map[string]string{"api": sha}, MergedDocs: "docs", Runbooks: "run", Alerts: "alerts", Dashboards: "graphs", FollowUps: "tickets", Curated: "summary", FullLog: "log", Attribution: "actor"}
	raw, err := json.Marshal(e)
	must(err)
	if res := host("root", "publish", map[string]string{"revision": v.Revision, "json": string(raw)}); !res.OK {
		t.Fatal(res)
	}
	v = read()
	if v.Kind != store.Project || v.Evidence.Changes["api"] != sha {
		t.Fatal(v)
	}
	self := groupArchiveRequest(ps["root"])
	result, err := r.dispatch(ctx, self)
	if err != nil || result.Status == sessionrpc.StatusOK || result.Receipt != nil {
		t.Fatalf("self bypass: %+v %v", result, err)
	}
	for _, verb := range []string{core.ActionArchive, core.ActionSetArchived, core.ActionDelete, core.ActionKill} {
		res := d.handle(ctx, core.Action{Action: verb, ID: "root", Fields: map[string]string{"archived": "true", "force": "true"}})
		if res.OK || !instances["root"].Alive() || !instances["member"].Alive() {
			t.Fatalf("denial changed runtime: %s %+v", verb, res)
		}
	}
	req := groupArchiveRequest(ps["foreign"])
	req.Call.Verb = core.ActionHandoff
	req.Call.Fields = map[string]string{"project": "root", "group": "app", "service": "web", "action": "spec", "revision": v.Actions["spec"]}
	forged := req
	forged.Principal = ps["member"]
	result, err = r.dispatch(ctx, forged)
	if err != nil || result.Status == sessionrpc.StatusOK {
		t.Fatal("forged approval", result, err)
	}
	if res := d.handle(ctx, core.Action{Action: core.ActionHandoff, ID: "foreign", Fields: req.Call.Fields}); res.OK {
		t.Fatal("host impersonated owner")
	}
	req.Call.Verb = LifecycleAction
	if err := r.authorize(ctx, req.Principal, req.Call); err == nil {
		t.Fatal("restricted lifecycle management")
	}
	req.Call.Verb = core.ActionHandoff
	for _, action := range []string{"spec", "pr", "handoff"} {
		req.Call.Fields["action"] = action
		req.Call.Fields["revision"] = v.Actions[action]
		result, err = r.dispatch(ctx, req)
		if err != nil || result.Status != sessionrpc.StatusOK {
			t.Fatal(result, err)
		}
	}
	result, err = r.dispatch(ctx, self)
	if err != nil || result.Status != sessionrpc.StatusOK || result.Receipt == nil {
		t.Fatal(result, err)
	}
	if !read().Retired {
		t.Fatal("not retired")
	}
}

func TestLifecycleAuthenticatedHostRoundTrip(t *testing.T) {
	h := NewLiveHostForTest(t)
	db, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.PutRepo(store.Repo{Name: "demo"}); err != nil {
		t.Fatal(err)
	}
	call := func(a core.Action) core.Result {
		t.Helper()
		c, err := h.Dial(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if err := c.Send(a); err != nil {
			t.Fatal(err)
		}
		for {
			f, err := c.Next()
			if err != nil {
				t.Fatal(err)
			}
			if f.Result != nil {
				return *f.Result
			}
		}
	}
	for _, kind := range []string{store.Project, store.Operator, store.Reviewer} {
		id := "test-" + kind
		if err := db.PutSession(store.Session{ID: id, Scope: store.ScopeWork, Agent: "codex"}); err != nil {
			t.Fatal(err)
		}
		if err := db.SetCoordinatorRepoGrants(id, []string{"demo"}); err != nil {
			t.Fatal(err)
		}
		got := call(core.Action{Action: LifecycleAction, ID: id, Fields: map[string]string{"op": "enroll", "type": kind, "retain": "yes"}})
		if !got.OK {
			t.Fatal(got)
		}
		seen := call(core.Action{Action: LifecycleAction, ID: id, Fields: map[string]string{"op": "show"}})
		var v store.Lifecycle
		if !seen.OK || json.Unmarshal(seen.Lifecycle, &v) != nil || v.Kind != kind || v.Revision == "" || h.Running(id) {
			t.Fatal(seen, v)
		}
		if kind == store.Project {
			if res := call(core.Action{Action: core.ActionSetArchived, ID: id, Fields: map[string]string{"archived": "true", "force": "true"}}); res.OK {
				t.Fatal("remote archive bypass")
			}
			if res := call(core.Action{Action: LifecycleAction, ID: id, Fields: map[string]string{"op": "override", "revision": v.Revision, "reason": "test exception"}}); !res.OK {
				t.Fatal(res)
			}
		}
	}
}
