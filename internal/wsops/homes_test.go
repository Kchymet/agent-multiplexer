package wsops

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"amux/internal/agent"
	"amux/internal/console"
	"amux/internal/core"
	"amux/internal/hostprep"
	"amux/internal/items"
	"amux/internal/overseer"
	"amux/internal/store"
)

// envOf returns the value of key in an AgentEnv slice.
func envOf(env []string, key string) string {
	for _, kv := range env {
		if strings.HasPrefix(kv, key+"=") {
			return strings.TrimPrefix(kv, key+"=")
		}
	}
	return ""
}

func TestResolveSessionConsole(t *testing.T) {
	isolateStore(t)
	if _, err := os.Stat(console.Dir()); !os.IsNotExist(err) {
		t.Fatalf("console fixture unexpectedly exists: %v", err)
	}
	s, ok, err := ResolveSession(console.ID)
	if err != nil || !ok {
		t.Fatalf("ResolveSession(console) = ok=%v err=%v", ok, err)
	}
	if s.Role() != store.RoleConsole || s.Dir != console.Dir() {
		t.Fatalf("console session = %+v, want role console in %s", s, console.Dir())
	}
	if _, err := os.Stat(console.Dir()); !os.IsNotExist(err) {
		t.Fatalf("console resolve mutated filesystem: %v", err)
	}
	if _, ok, _ := ResolveSession("nope"); ok {
		t.Fatal("an unknown id resolved")
	}
}

// Resolving a legacy workgroup must not relocate it, mint an identity, or touch
// the shared parent. Recovery is an explicit host-authorized lifecycle action.
func TestResolveSessionRefusesLegacyCoordinatorWithoutMutation(t *testing.T) {
	isolateStore(t)
	legacyDir := store.RootDir("wg1")
	memberDir := store.AgentDir("wg1", "moved-member")
	if err := os.MkdirAll(memberDir, 0o755); err != nil {
		t.Fatal(err)
	}
	canary := filepath.Join(legacyDir, "unknown-user-file")
	if err := os.WriteFile(canary, []byte("preserve"), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	original := store.Session{ID: "wg1", Name: "payments", Scope: store.ScopeWork, Mode: store.ModeTask, Dir: legacyDir, ClaudeID: "legacy-conversation", Created: 1}
	if err := db.PutSession(original); err != nil {
		t.Fatal(err)
	}
	db.Close()

	if _, ok, err := ResolveSession("wg1"); err == nil || ok || !strings.Contains(err.Error(), "host-authorized migration or recreation") {
		t.Fatalf("ResolveSession(wg1) = ok=%v err=%v, want explicit legacy refusal", ok, err)
	}
	db, _ = store.Open()
	defer db.Close()
	got, _, _ := db.GetSession("wg1")
	if got.Dir != original.Dir || got.ClaudeID != original.ClaudeID {
		t.Fatalf("read mutated legacy row: got %+v want %+v", got, original)
	}
	data, err := os.ReadFile(canary)
	if err != nil || string(data) != "preserve" {
		t.Fatalf("read changed legacy filesystem: data=%q err=%v", data, err)
	}
}

// A tracked repo predating home sessions is not mutated by a lookup. The
// explicit host lifecycle helper creates it and subsequent reads are stable.
func TestResolveSessionRequiresExplicitRepoHomeCreation(t *testing.T) {
	isolateStore(t)
	db, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.PutRepo(store.Repo{Name: "api", Source: "octo/api", GitDir: filepath.Join(t.TempDir(), "api.git")}); err != nil {
		t.Fatal(err)
	}
	db.Close()

	if _, ok, err := ResolveSession("api"); err == nil || ok || !strings.Contains(err.Error(), "host-authorized repo repair") {
		t.Fatalf("ResolveSession(api) = ok=%v err=%v, want explicit repair", ok, err)
	}
	s, err := EnsureRepoHome("api")
	if err != nil {
		t.Fatal(err)
	}
	if s.Role() != store.RoleRepo || s.ID != store.RepoHomeID("api") || s.Repo != "api" || s.Scope != store.ScopeRepo {
		t.Fatalf("repo home = %+v", s)
	}
	if s.Dir != store.RootDir("api") || s.ClaudeID == "" {
		t.Fatalf("repo home not materialized: %+v", s)
	}
	if _, err := os.Stat(s.Dir); err != nil {
		t.Fatalf("home dir not created: %v", err)
	}
	// It is a single startable session, and it renders as the repo row — never
	// as a workgroup with members.
	ids, err := AgentIDsUnder("api")
	if err != nil || len(ids) != 1 || ids[0] != "api" {
		t.Fatalf("AgentIDsUnder(api) = %v, %v; want [api]", ids, err)
	}
	// The home is idempotent across resolves and EnsureRepoHome.
	again, _ := EnsureRepoHome("api")
	if again.ClaudeID != s.ClaudeID {
		t.Fatalf("EnsureRepoHome re-minted the conversation: %q vs %q", again.ClaudeID, s.ClaudeID)
	}
	if _, err := EnsureRepoHome("nope"); err == nil {
		t.Fatal("EnsureRepoHome accepted an untracked repo")
	}
}

// A new workgroup IS its coordinator: the root row has a dedicated own sandbox
// and a pinned conversation from creation. `start <root>` still means the
// members; the coordinator is opened or prompted directly.
func TestCreateWorkspaceIsCoordinator(t *testing.T) {
	isolateStore(t)
	ctx := context.Background()
	rootID, err := CreateWorkspace(ctx, "payments", &AgentSpec{Agent: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	db, _ := store.Open()
	root, _, _ := db.GetSession(rootID)
	kids, _ := db.Children(rootID)
	db.Close()
	if root.Role() != store.RoleCoordinator {
		t.Fatalf("role = %q, want coordinator", root.Role())
	}
	if root.Dir != store.CoordinatorDir(rootID) || root.Agent == "" {
		t.Fatalf("root not a session: %+v", root)
	}
	// The default coordinator runs the goal runtime (which mints its own
	// conversation id on first run, hence no pinned ClaudeID here), while the
	// member keeps the harness the caller asked for.
	if root.Agent != agent.GoalRuntime || !agent.NativeGoals(root) {
		t.Fatalf("coordinator runtime = %q, want %q with native goals", root.Agent, agent.GoalRuntime)
	}
	if kids[0].Agent != "claude" {
		t.Fatalf("member runtime = %q, want claude", kids[0].Agent)
	}
	if filepath.Dir(root.Dir) != filepath.Dir(kids[0].Dir) || root.Dir == kids[0].Dir {
		t.Fatalf("coordinator %q and member %q must be sibling own roots", root.Dir, kids[0].Dir)
	}
	if _, err := os.Stat(root.Dir); err != nil {
		t.Fatalf("container dir missing: %v", err)
	}
	ids, err := AgentIDsUnder(rootID)
	if err != nil || len(ids) != 2 || ids[0] != rootID || ids[1] != kids[0].ID {
		t.Fatalf("AgentIDsUnder(root) = %v, %v; want the coordinator then its member", ids, err)
	}
	// Every pane of the coordinator runs in the container dir (it has no worktree,
	// whatever repos its members work on).
	if wd := AgentWorkdir(store.Session{ID: rootID, Scope: store.ScopeWork, Repo: "api", Dir: root.Dir}); wd != root.Dir {
		t.Fatalf("AgentWorkdir(coordinator) = %q, want %q", wd, root.Dir)
	}
	// Launching the coordinator regenerates its guide in the container dir and
	// runs it there, with the coordinator role exported.
	dir, env, _, err := AgentCommand(root)
	if err != nil {
		t.Fatal(err)
	}
	if dir != root.Dir {
		t.Fatalf("launch dir = %q, want %q", dir, root.Dir)
	}
	if envOf(env, "AMUX_ROLE") != store.RoleCoordinator || envOf(env, "AMUX_SCOPE") != store.ScopeWork {
		t.Fatalf("env = %v, want AMUX_ROLE=coordinator AMUX_SCOPE=work", env)
	}
	b, err := os.ReadFile(agent.HarnessFor(root.Agent).GuideFile(root.Dir))
	if err != nil {
		t.Fatal(err)
	}
	guide := string(b)
	for _, want := range []string{"coordinator", "payments", kids[0].ID, "amux add " + rootID, "outside this filesystem namespace"} {
		if !strings.Contains(guide, want) {
			t.Errorf("coordinator guide missing %q", want)
		}
	}
	for _, forbidden := range []string{kids[0].Dir, "sandbox `"} {
		if strings.Contains(guide, forbidden) {
			t.Errorf("coordinator guide exposes unavailable path/claim %q", forbidden)
		}
	}
	if strings.Contains(guide, "git merge --no-edit origin/HEAD") || strings.Contains(guide, "git merge --no-edit FETCH_HEAD") {
		t.Error("coordinator guide carries the member branch workflow")
	}
}

func TestGuidesByRole(t *testing.T) {
	t.Setenv("AMUX_GIT_TRUST_LOCAL_SOURCE", "1")
	isolateStore(t)
	ctx := context.Background()
	db, _ := store.Open()
	gitDir := bareRepoWithCommit(t)
	if err := db.PutRepo(store.Repo{Name: "api", Source: gitDir, GitDir: gitDir}); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err := EnsureRepoHome("api"); err != nil {
		t.Fatal(err)
	}
	// The spec's prompt is the workgroup's task: it belongs to the coordinator.
	rootID, err := CreateWorkspace(ctx, "payments", &AgentSpec{Agent: "claude", Prompt: "fix the idempotency bug"})
	if err != nil {
		t.Fatal(err)
	}
	repoGroup, err := CreateWorkspace(ctx, "repo work", &AgentSpec{Agent: "claude", Repos: []string{"api"}, Prompt: "review open PRs"})
	if err != nil {
		t.Fatal(err)
	}

	db, _ = store.Open()
	members, _ := db.Children(repoGroup)
	db.Close()
	oneOff := members[0]

	// Console: the whole inventory, and the operating vocabulary.
	c, _, _ := ResolveSession(console.ID)
	if err := console.Ensure(); err != nil {
		t.Fatal(err)
	}
	cr, err := hostprep.OpenSession(c.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeGuide(cr, c); err != nil {
		t.Fatal(err)
	}
	_ = cr.Close()
	b, _ := os.ReadFile(filepath.Join(c.Dir, "CLAUDE.md"))
	for _, want := range []string{"amux admin console", "payments", rootID, gitDir, oneOff.ID, "amux send overseer", "amux new", "amux add", "amux agent events",
		"amux doctor", "amux device ls", "amux top", "amux repo add", "overseer", "amux inbox ls"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("console guide missing %q", want)
		}
	}

	// Overseer: supervision vocabulary only — never an admin or host command.
	o, ok, _ := ResolveSession(overseer.ID)
	if !ok || o.Role() != store.RoleOverseer || o.Dir != overseer.Dir() {
		t.Fatalf("overseer resolves to %+v (ok=%v)", o, ok)
	}
	if err := overseer.Ensure(); err != nil {
		t.Fatal(err)
	}
	or, err := hostprep.OpenSession(o.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeGuide(or, o); err != nil {
		t.Fatal(err)
	}
	_ = or.Close()
	b, _ = os.ReadFile(filepath.Join(o.Dir, "CLAUDE.md"))
	for _, want := range []string{"amux overseer", "payments", rootID, "amux inbox ls", "amux agent items --inbox",
		"from_item=", "amux archive <workgroup>", "Never answer for the user", "admin console"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("overseer guide missing %q", want)
		}
	}
	for _, never := range []string{"amux device connect", "amux harness login", "amux do delete", "amux do move", "verb=permission", "amux do add-agent", "amux add ", "amux move "} {
		if strings.Contains(string(b), never) {
			t.Errorf("overseer guide advertises %q", never)
		}
	}

	// Repo home: management context and normal workgroup dispatch.
	home, _, _ := ResolveSession("api")
	hr, err := hostprep.OpenSession(home.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeGuide(hr, home); err != nil {
		t.Fatal(err)
	}
	_ = hr.Close()
	b, _ = os.ReadFile(filepath.Join(home.Dir, "CLAUDE.md"))
	for _, want := range []string{"home session", gitDir, "amux new \"…\" --repo api", "linked worktree"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("repo guide missing %q", want)
		}
	}
	if strings.Contains(string(b), oneOff.Dir) {
		t.Errorf("repo guide exposes unmounted one-off path %q", oneOff.Dir)
	}
	if strings.Contains(string(b), rootID) {
		t.Error("repo guide lists a workgroup agent that isn't on this repo")
	}

	// Env exports the role and scope for each.
	if got := envOf(AgentEnv(c), "AMUX_ROLE"); got != store.RoleConsole {
		t.Errorf("console AMUX_ROLE = %q", got)
	}
	if got := envOf(AgentEnv(c), "AMUX_SCOPE"); got != "global" {
		t.Errorf("console AMUX_SCOPE = %q", got)
	}
	if got := envOf(AgentEnv(home), "AMUX_ROLE"); got != store.RoleRepo {
		t.Errorf("repo home AMUX_ROLE = %q", got)
	}
	if got := envOf(AgentEnv(oneOff), "AMUX_ROLE"); got != "" {
		t.Errorf("agent AMUX_ROLE = %q, want empty", got)
	}
	if got := envOf(AgentEnv(oneOff), "AMUX_SCOPE"); got != store.ScopeWork {
		t.Errorf("repo agent AMUX_SCOPE = %q", got)
	}
}

// Deleting a workgroup removes the coordinator's own files but never an agent
// sandbox that still lives under the container (an agent moved out keeps its
// dir there — move is DB-only).
func TestDeleteWorkgroupKeepsMovedAgentDir(t *testing.T) {
	isolateStore(t)
	ctx := context.Background()
	rootID, err := CreateWorkspace(ctx, "old", &AgentSpec{Agent: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	db, _ := store.Open()
	root, _, _ := db.GetSession(rootID)
	kids, _ := db.Children(rootID)
	db.Close()
	agentDir := kids[0].Dir
	rr, err := hostprep.OpenSession(root.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeGuide(rr, root); err != nil { // the coordinator's own file in the container dir
		t.Fatal(err)
	}
	_ = rr.Close()
	guide := agent.HarnessFor(root.Agent).GuideFile(root.Dir)
	if _, err := os.Stat(guide); err != nil {
		t.Fatal(err)
	}
	if _, err := MoveAgent(ctx, kids[0].ID, ""); err != nil {
		t.Fatal(err)
	}
	// MoveAgent never drops the emptied workgroup; the user deletes it.
	if err := DeleteByID(ctx, rootID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(agentDir); err != nil {
		t.Fatalf("moved agent's sandbox was deleted with its old workgroup: %v", err)
	}
	if _, err := os.Stat(guide); err == nil {
		t.Fatal("coordinator guide survived the workgroup's deletion")
	}
	db, _ = store.Open()
	defer db.Close()
	if _, ok, _ := db.GetSession(rootID); ok {
		t.Fatal("root row survived")
	}
	// A repo home can't be deleted as a workgroup; it goes with its repo.
	if err := db.PutRepo(store.Repo{Name: "api", Source: "octo/api", GitDir: filepath.Join(t.TempDir(), "api.git")}); err != nil {
		t.Fatal(err)
	}
	db.Close()
	home, _, _ := ResolveSession("api")
	if err := DeleteByID(ctx, home.ID); err == nil {
		t.Fatal("deleted a repo home as if it were a workgroup")
	}
	if err := RemoveRepo("api"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(home.Dir); err == nil {
		t.Fatal("repo home dir survived untracking the repo")
	}
	if _, ok, _ := ResolveSession("api"); ok {
		t.Fatal("repo home resolved after its repo was untracked")
	}
}

func TestRemoveRepoRetiresHomeAtomically(t *testing.T) {
	isolateStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := store.Open()
	must(err)
	defer db.Close()
	repo := store.Repo{Name: "api", GitDir: filepath.Join(t.TempDir(), "api.git")}
	must(os.Mkdir(repo.GitDir, 0700))
	must(db.PutRepo(repo))
	home, err := EnsureRepoHome(repo.Name)
	must(err)
	files := []string{filepath.Join(home.Dir, "keep"), filepath.Join(repo.GitDir, "keep")}
	for _, file := range files {
		must(os.WriteFile(file, []byte("intact"), 0600))
	}
	stops := 0
	remove := func() error {
		_, err := Dispatch(context.Background(), core.Action{Action: core.ActionRmRepo, ID: repo.Name}, func(id string) {
			stops++
			if id != home.ID {
				t.Fatal(id)
			}
		})
		return err
	}
	refused := func(want string) {
		t.Helper()
		err := remove()
		if err == nil || !strings.Contains(err.Error(), want) || stops != 0 {
			t.Fatalf("want %q, err=%v stops=%d", want, err, stops)
		}
		if _, ok, err := db.GetSession(home.ID); err != nil || !ok {
			t.Fatal("lost home", err)
		}
		if _, ok, err := db.Repo(repo.Name); err != nil || !ok {
			t.Fatal("lost repo", err)
		}
		for _, file := range files {
			b, err := os.ReadFile(file)
			if err != nil || string(b) != "intact" {
				t.Fatal(file, err)
			}
		}
	}
	it, _, err := db.RaiseItem(home.ID, home.ID, items.GlobalInbox(), items.Raise{Kind: items.KindFYI, Title: "pending"}, 1)
	must(err)
	refused(it.ID)
	_, err = db.UpdateItem(it.ID, func(i *items.Item) error { i.State = items.StateAcknowledged; return nil })
	must(err)
	refused(it.ID)
	if err := RemoveRepo(repo.Name); err == nil || !strings.Contains(err.Error(), it.ID) {
		t.Fatal(err)
	}
	must(db.DisposeItem(it.ID, home.ID, 0, store.ItemDisposition{Withdraw: true}))
	raw, err := sql.Open("sqlite", core.DBPath())
	must(err)
	defer raw.Close()
	for _, table := range []string{"sessions", "repos"} {
		_, err = raw.Exec("CREATE TRIGGER reject BEFORE DELETE ON " + table + " BEGIN SELECT RAISE(ABORT,'injected'); END")
		must(err)
		refused("injected")
		_, err = raw.Exec("DROP TRIGGER reject")
		must(err)
	}
	// Failure staging the second directory must restore the first.
	broken := repo
	broken.GitDir = filepath.Join(files[1], "invalid")
	must(db.PutRepo(broken))
	refused("invalid")
	must(db.PutRepo(repo))
	must(remove())
	if stops != 1 {
		t.Fatal(stops)
	}
	if _, ok, err := db.GetSession(home.ID); err != nil || ok {
		t.Fatal(ok, err)
	}
	if _, ok, err := db.Repo(repo.Name); err != nil || ok {
		t.Fatal(ok, err)
	}
	for _, dir := range []string{repo.GitDir, home.Dir} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatal(dir, err)
		}
	}
}
