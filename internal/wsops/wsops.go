// Package wsops holds session lifecycle operations shared by the daemon (rail
// actions) and the CLI. A workgroup (root) is a pure container: it checks out
// nothing itself; its agents (subs) each work on a subset of the tracked repos,
// one isolated linked worktree per repo under the agent's own directory.
package wsops

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"amux/internal/agent"
	"amux/internal/cfghome"
	"amux/internal/claudegoal"
	"amux/internal/core"
	"amux/internal/envcompat"
	"amux/internal/git"
	"amux/internal/hostprep"
	"amux/internal/skills"
	"amux/internal/store"
)

// openPreparationRoot is a test seam for deterministic pathname-replacement
// races. Production always uses hostprep.OpenSession.
var openPreparationRoot = hostprep.OpenSession

// AgentSpec describes an agent to create under a workgroup.
type AgentSpec struct {
	Repos  []string // the tracked repos this agent works on, one worktree each
	Agent  string   // defaults to "claude"
	Model  string   // optional model override
	Mode   string   // task | interactive (defaults to task)
	Prompt string   // initial prompt
}

// CreateWorkspace creates a workgroup (root): a container of agents that checks
// out nothing itself and holds no repos of its own (a repo is an attribute of
// an agent, via its worktrees), but which IS a session — the workgroup's
// coordinator (store.RoleCoordinator), sandboxed to a dedicated own directory
// beside member sandboxes, with a conversation pinned now so it resumes
// durably. The coordinator runs on the default goal runtime (see Coordinator).
// When defaultAgent is non-nil it also creates one agent from that spec (its
// repos, model and mode are honored; it starts idle for the coordinator to
// steer). Pass nil to create an empty workgroup. Returns the workgroup id.
func CreateWorkspace(ctx context.Context, name string, defaultAgent *AgentSpec) (string, error) {
	// A spec's prompt is the workgroup's task, so it stays with the coordinator
	// (createWorkspace starts the member idle) rather than being dropped.
	task := ""
	if defaultAgent != nil {
		task = defaultAgent.Prompt
	}
	var grants *[]string
	if defaultAgent != nil {
		grants = &defaultAgent.Repos
	}
	id, _, err := createWorkspace(ctx, name, Coordinator{}, task, defaultAgent, grants)
	return id, err
}

// Coordinator selects a workgroup coordinator's runtime. Zero means the
// default: agent.GoalRuntime with that harness's own default model, which is
// the native goal runtime — every task the workgroup receives becomes the
// coordinator's thread goal, continued by the runtime itself until verified
// complete. An explicit Kind is honored as given. A Claude coordinator runs in
// goal mode too, by default, through amux's goal hooks (agent.HookGoals); any
// other harness is an ordinary interactive session and creation says so on its
// rail notice rather than claiming goal mode. Model applies only to the coordinator (a worker's model
// is never forwarded to a different harness).
type Coordinator struct {
	Kind  string
	Model string
}

// The action-field spellings for Coordinator (new-workgroup, create-workspace).
const (
	FieldCoordinator      = "coordinator"
	FieldCoordinatorModel = "coordinator_model"
)

func coordinatorOf(fields map[string]string) Coordinator {
	return Coordinator{Kind: strings.TrimSpace(fields[FieldCoordinator]), Model: strings.TrimSpace(fields[FieldCoordinatorModel])}
}

// createWorkspace is the action-path variant of CreateWorkspace: the remote
// caller chooses the coordinator runtime (coord), the workgroup's initial
// prompt — which is the coordinator's task, never duplicated into a member —
// and its repository grants.
// CoordinatorKind resolves a requested coordinator harness to the kind that
// will actually be launched: the default goal runtime when none was asked for.
// Every caller that must know what a creation will run — the daemon, and a
// remote provider validating its pool's capabilities — asks here rather than
// re-deriving the default.
func CoordinatorKind(requested string) string {
	if strings.TrimSpace(requested) == "" {
		return agent.GoalRuntime
	}
	return agent.Canonical(requested)
}

// The returned identity is the new root's (store.CreateSession); it is set
// whenever the root row was inserted, even if a later step failed.
func createWorkspace(ctx context.Context, name string, coord Coordinator, prompt string, defaultAgent *AgentSpec, selectedGrants *[]string) (string, store.Identity, error) {
	kind := CoordinatorKind(coord.Kind)
	if !agent.Known(kind) {
		return "", store.Identity{}, fmt.Errorf("unknown coordinator kind %q\n  known kinds: %s", kind, strings.Join(agent.Kinds(), ", "))
	}
	db, err := store.Open()
	if err != nil {
		return "", store.Identity{}, err
	}
	defer db.Close()

	if defaultAgent != nil && !agent.Known(defaultAgent.Agent) {
		return "", store.Identity{}, fmt.Errorf("unknown agent kind %q", defaultAgent.Agent)
	}
	if selectedGrants != nil {
		for _, repo := range *selectedGrants {
			if _, ok, err := db.Repo(repo); err != nil {
				return "", store.Identity{}, err
			} else if !ok {
				return "", store.Identity{}, fmt.Errorf("unknown repo %q", repo)
			}
		}
	}

	rootID, release, err := reserveID(db)
	if err != nil {
		return "", store.Identity{}, err
	}
	defer release()
	kind = agent.Canonical(kind)
	root := store.Session{
		ID: rootID, RootID: "", Name: strings.TrimSpace(name), Scope: store.ScopeWork,
		Agent: kind, Model: agent.CanonicalModel(kind, coord.Model), Mode: store.ModeInteractive, Prompt: strings.TrimSpace(prompt),
		Dir: store.CoordinatorDir(rootID), ClaudeID: agent.HarnessFor(kind).NewSessionID(),
		Created: store.Now(),
	}
	if agent.GoalMode(root) {
		// A goal session is autonomous: it runs its task to verified completion.
		root.Mode = store.ModeTask
	}
	if err := os.MkdirAll(root.Dir, 0o755); err != nil {
		return "", store.Identity{}, err
	}
	// A plain INSERT: a new workgroup never overwrites an existing row.
	ident, err := db.CreateSession(root, "")
	if err != nil {
		return "", store.Identity{}, err
	}
	// A workgroup that names repositories is limited to exactly those (that is
	// what "a single-repo workgroup" means). One that names none — however it
	// was created: the CLI, the TUI, or a remote client such as the web
	// dashboard, which always sends the field, possibly empty — may assign any
	// repository tracked on this host, live. Only the authenticated host
	// narrows that afterwards (coordinator-set-repos).
	if selectedGrants == nil || len(*selectedGrants) == 0 {
		if err := db.SetCoordinatorRepoGrantsAllTracked(rootID); err != nil {
			return rootID, ident, err
		}
	} else if err := db.SetCoordinatorRepoGrants(rootID, *selectedGrants); err != nil {
		return rootID, ident, err
	}
	if defaultAgent != nil {
		// The task belongs to the coordinator; a first member starts idle and is
		// dispatched by it, so the same work is never run twice. It joins the
		// exact root just created.
		spec := *defaultAgent
		spec.Prompt = ""
		if _, _, err := addAgent(ctx, db, rootID, spec, ident.Incarnation); err != nil {
			return rootID, ident, err
		}
	}
	return rootID, ident, nil
}

// actionNewRepoAgentLegacy is the retired verb that used to create a hidden
// single-member wrapper around a one-off agent on a repo. It is no longer part
// of core.ControlActions — amux is workgroups-only — and ApplyResult answers it
// with the replacement so an old script fails loudly instead of quietly.
const actionNewRepoAgentLegacy = "new-repo-agent"

// AddAgent adds an agent (sub-session) to a workgroup.
func AddAgent(ctx context.Context, rootID string, spec AgentSpec) (store.Session, error) {
	db, err := store.Open()
	if err != nil {
		return store.Session{}, err
	}
	defer db.Close()
	root, ok, _ := db.GetSession(rootID)
	if !ok || !root.IsRoot() {
		return store.Session{}, fmt.Errorf("no such workgroup %q\n  `amux ls` lists them", rootID)
	}
	s, _, err := addAgent(ctx, db, rootID, spec, "")
	return s, err
}

// addAgent prepares and records one member. With expectRoot set the member
// joins only that incarnation of rootID: it is checked before any preparation
// and again atomically with the insert (store.CreateSession). A refusal after
// preparation removes exactly what this call prepared.
func addAgent(ctx context.Context, db *store.DB, rootID string, spec AgentSpec, expectRoot string) (store.Session, store.Identity, error) {
	// Reject unknown harness kinds before anything is persisted: no action can
	// edit a session's kind after creation, so a typo'd --agent would otherwise
	// mint a session that errors on every launch and can only be deleted.
	if !agent.Known(spec.Agent) {
		return store.Session{}, store.Identity{}, fmt.Errorf("unknown agent kind %q\n  known kinds: %s", spec.Agent, strings.Join(agent.Kinds(), ", "))
	}
	root, ok, err := db.GetSession(rootID)
	if err != nil {
		return store.Session{}, store.Identity{}, err
	}
	if !ok || !root.IsRoot() {
		return store.Session{}, store.Identity{}, fmt.Errorf("no such workgroup %q", rootID)
	}
	if expectRoot != "" {
		// The early check: refuse before preparing anything. CreateSession
		// checks again atomically with the insert.
		if err := checkRootIdentity(db, rootID, expectRoot); err != nil {
			return store.Session{}, store.Identity{}, err
		}
	}
	if err := db.CheckCoordinatorRepos(rootID, spec.Repos); err != nil {
		return store.Session{}, store.Identity{}, err
	}
	agentID, dir, release, err := reserveAgentDir(db, rootID)
	if err != nil {
		return store.Session{}, store.Identity{}, err
	}
	defer release()
	// The branch scheme lives in one place (core.BranchFor); everything else — the
	// worktree, the agent guide, the doctor reconciliation — derives it from there.
	branch := core.BranchFor(rootID, agentID)
	// Repos are chosen from tracked ones (the fuzzy picker), but be defensive: a
	// stale or mistyped name shouldn't abort the whole create — skip it with a
	// warning and carry on with the repos that do resolve. An agent with zero
	// repos is valid (it runs in its own sandbox dir; see AgentWorkdir).
	var repos []string
	for _, repoName := range spec.Repos {
		repo, ok, err := db.Repo(repoName)
		if err != nil || !ok {
			log.Printf("amux: skipping unknown repo %q while creating agent under %s", repoName, rootID)
			continue
		}
		req, err := checkoutRequest(repo, agentID, filepath.Join(dir, repoName), branch, core.SessionsDir())
		if err != nil {
			return store.Session{}, store.Identity{}, err
		}
		if err := git.AddCheckout(ctx, req); err != nil {
			return store.Session{}, store.Identity{}, err
		}
		repos = append(repos, repoName)
	}
	kind := agent.Canonical(spec.Agent)
	// A harness that accepts a pre-minted conversation id (Claude) gets one pinned
	// now for durable resume across restarts. One that mints its own uuid on first
	// run (Codex) returns "" and adopts the real id afterward — see PlanLaunch.
	claudeID := agent.HarnessFor(kind).NewSessionID()
	a := store.Session{
		ID: agentID, RootID: rootID,
		Agent: kind, Model: agent.CanonicalModel(kind, spec.Model),
		Mode: store.NormalizeMode(spec.Mode),
		Repo: store.JoinRepos(repos), Branch: branch, Dir: dir,
		ClaudeID: claudeID, Prompt: spec.Prompt, Created: store.Now(),
	}
	// Write the guide from the session record so it's correct immediately; every
	// launch rewrites it from the current record (see AgentCommand).
	if err := optionalPreparation("prepare agent guide", writeAgentGuide(a)); err != nil {
		return store.Session{}, store.Identity{}, err
	}
	// Seed the agent's private harness config from the user's (the template) now,
	// so what the agent starts with is what the user had at creation — not
	// whatever the template holds by the time it first launches.
	if err := ensureConfigHome(a); err != nil {
		return store.Session{}, store.Identity{}, err
	}
	beforeInsert(a)
	ident, err := db.CreateSession(a, expectRoot)
	if err != nil {
		if errors.Is(err, store.ErrRootChanged) || errors.Is(err, store.ErrSessionExists) {
			// A late refusal: nothing was recorded, so remove what this call
			// prepared for the session that will never exist. The id is still
			// reserved here; records keyed by it alone are removed only if no
			// row has it (another writer that does not reserve could own them).
			owned, removeTree := preparedOwnership(db, a)
			if cleanupErr := removePreparedAgent(ctx, db, a, owned, removeTree); cleanupErr != nil {
				err = errors.Join(err, fmt.Errorf("clean up prepared agent %s: %w", a.ID, cleanupErr))
			}
		}
		return store.Session{}, store.Identity{}, err
	}
	return a, ident, nil
}

// newAgentID allocates a candidate member id; a test seam for deterministic
// id collisions.
var newAgentID = func(db *store.DB) string { return db.NewID() }

// reserveAgentDir reserves a member id (reserveID) and creates its agent
// directory with an exclusive mkdir: only a directory this call atomically
// created is ever removed by a late refusal, and an occupied path (leftover
// files) is never adopted — the id is released and another one tried.
func reserveAgentDir(db *store.DB, rootID string) (string, string, func(), error) {
	if err := os.MkdirAll(store.RootDir(rootID), 0o755); err != nil {
		return "", "", nil, err
	}
	for range maxReserveAttempts {
		id, release, err := reserveID(db)
		if err != nil {
			return "", "", nil, err
		}
		dir := store.AgentDir(rootID, id)
		switch err := os.Mkdir(dir, 0o755); {
		case err == nil:
			return id, dir, release, nil
		case errors.Is(err, os.ErrExist):
			release()
			continue
		default:
			release()
			return "", "", nil, err
		}
	}
	return "", "", nil, fmt.Errorf("could not reserve an agent directory under workgroup %q", rootID)
}

// beforeInsert is a test seam that runs after an agent is fully prepared and
// immediately before its row is inserted.
var beforeInsert = func(store.Session) {}

// checkRootIdentity refuses unless rootID is an existing root whose
// incarnation is exactly expect.
func checkRootIdentity(db *store.DB, rootID, expect string) error {
	ids, err := db.SessionIdentities([]string{rootID})
	if err != nil {
		return err
	}
	cur, ok := ids[rootID]
	if !ok || cur.RootID != "" || cur.Incarnation == "" || cur.Incarnation != expect {
		return store.ErrRootChanged
	}
	return nil
}

// removePreparedAgent undoes addAgent's preparation of a, which was never
// recorded. The agent directory (with the checkouts and their private common
// Git directories inside it, and the config home) was created exclusively by
// this call and is always removed. The records keyed by the id alone — each
// checkout's layout record and the config seed manifest — are removed only
// when owned: the caller still holds the id's reservation and no row has the
// id. Otherwise they are left in place, and RemoveCheckout (which follows a
// layout record) is not used, so nothing another session owns is touched.
func removePreparedAgent(ctx context.Context, db *store.DB, a store.Session, owned, removeTree bool) error {
	managedRoot, err := sessionStorageRoot(a.Dir)
	if err != nil {
		return err
	}
	var errs []error
	if owned {
		for _, repoName := range store.SplitRepos(a.Repo) {
			repo, ok, repoErr := db.Repo(repoName)
			if repoErr != nil || !ok {
				errs = append(errs, fmt.Errorf("repository %q: %v", repoName, repoErr))
				continue
			}
			wt := filepath.Join(a.Dir, repoName)
			if err := git.RemoveCheckout(ctx, repo.GitDir, wt, a.Branch, managedRoot,
				gitStagingDir(), gitLayoutPath(a.ID, repoName)); err != nil {
				errs = append(errs, fmt.Errorf("remove repo %q: %w", repoName, err))
			}
		}
		if spec, ok := agent.HarnessFor(a.Agent).Config(a); ok {
			cfghome.Forget(spec)
		}
	}
	if removeTree {
		if err := git.RemoveManagedTree(a.Dir, managedRoot, gitStagingDir()); err != nil {
			errs = append(errs, fmt.Errorf("remove agent directory: %w", err))
		}
	}
	return errors.Join(errs...)
}

// preparedOwnership decides what a refused creation of a may remove, from
// the row (if any) that now has its id. The caller still holds the id's
// reservation.
//   - No row: everything prepared is this call's (owned, and the tree).
//   - A row whose Dir is exactly a.Dir: a writer that does not reserve ids (an
//     older binary's add-agent, whose MkdirAll adopts an existing directory)
//     now owns the directory; nothing is removed.
//   - A row elsewhere: only this call's exclusively created tree is removed;
//     the id-keyed records may be that row's.
//   - The row cannot be read: nothing is removed.
func preparedOwnership(db *store.DB, a store.Session) (owned, removeTree bool) {
	row, found, err := db.GetSession(a.ID)
	switch {
	case err != nil:
		return false, false
	case !found:
		return true, true
	case filepath.Clean(row.Dir) == filepath.Clean(a.Dir):
		return false, false
	default:
		return false, true
	}
}

// ensureConfigHome seeds the agent's private harness configuration — a copy of
// the user's own config dir, placed under the agent's dir and pointed at via the
// harness's config env (see agent.Harness.Config) — if it isn't there yet. It is
// idempotent, so it runs at creation and again at every launch: an agent created
// before config homes were private gets one on its next launch, and an agent's
// own edits to its copy are never touched. Unsafe destination aliases are
// returned: launch must never fall through from a compromised private path to a
// host-side write. Ordinary seeding failures retain the existing logged
// best-effort behavior.
func ensureConfigHome(s store.Session) error {
	root, err := openPreparationRoot(s.Dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return ensureConfigHomeRooted(root, s)
}

func ensureConfigHomeRooted(root *hostprep.Root, s store.Session) error {
	spec, ok := agent.HarnessFor(s.Agent).Config(s)
	if !ok {
		return nil
	}
	fresh, err := cfghome.SeedRooted(root, spec)
	if err != nil {
		return optionalPreparation(fmt.Sprintf("seeding %s config for agent %s", spec.Kind, s.ID), err)
	}
	if fresh {
		log.Printf("amux: seeded agent %s's private %s config from %s", s.ID, spec.Kind, spec.Template)
	}
	// Do not run host-side Git against a legacy session-writable checkout here;
	// explicit migration owns any needed exclusions and dirty-state handling.
	return nil
}

func optionalPreparation(action string, err error) error {
	if err == nil {
		return nil
	}
	if hostprep.IsUnsafe(err) {
		return fmt.Errorf("%s: %w", action, err)
	}
	log.Printf("amux: %s: %v", action, err)
	return nil
}

// AgentIDsUnder returns the agent ids to run for id: for a workgroup root, its
// coordinator (the root session itself) and every non-archived member; for
// anything else, id itself. It lets a caller
// start the process(es) for a freshly-created session — root or agent — the same
// way the TUI starts an agent when it's opened.
func AgentIDsUnder(id string) ([]string, error) {
	// The console and a repo home are single sessions (the console has no store
	// row; a home is a root with no members), so each resolves to itself: `start`
	// and a `prompt` to a stopped one both come through here. A workgroup root
	// resolves to its coordinator plus its live members — "start the workgroup"
	// brings all of it up — while a `prompt` starts exactly the steered session
	// (daemon.startForSteer), never depending on its siblings.
	s, ok, err := ResolveSession(id)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("no such workgroup or agent %q\n  `amux ls` lists them", id)
	}
	if !s.IsRoot() || s.Role() == store.RoleConsole || s.Role() == store.RoleRepo {
		return []string{s.ID}, nil
	}
	db, err := store.Open()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	kids, err := db.Children(id)
	if err != nil {
		return nil, err
	}
	if s.Archived {
		return nil, fmt.Errorf("workgroup %q is archived; restore it before starting it", id)
	}
	ids := make([]string, 0, len(kids)+1)
	// A workgroup root IS its coordinator session: "start the workgroup" starts
	// the coordinator first, then its live members. (A hidden single-member repo
	// root has no session of its own and resolves to its members only.)
	if s.Role() == store.RoleCoordinator {
		ids = append(ids, s.ID)
	}
	var skipped []string
	for _, k := range kids {
		// An archived member has no runtime to start; refusing it would make
		// the whole root (coordinator included) unstartable once any member
		// finished — `amux do start <root>` failed with "session … is archived".
		if k.Archived {
			skipped = append(skipped, k.ID)
			continue
		}
		ids = append(ids, k.ID)
	}
	if len(skipped) > 0 {
		log.Printf("amux: start %s: skipping archived member(s) %s", id, strings.Join(skipped, ", "))
	}
	return ids, nil
}

// SetAgentRepos changes an agent's repo scope to exactly want: it adds a worktree
// for each newly-scoped tracked repo and removes the worktree of each dropped one,
// then records the new set. Untracked names in want are skipped with a warning
// (never fatal). This is how a repo is pulled into (or out of) an existing agent's
// scope after it's created — repos are a dynamic attribute of the agent.
func SetAgentRepos(ctx context.Context, agentID string, want []string) error {
	db, err := store.Open()
	if err != nil {
		return err
	}
	defer db.Close()
	a, ok, err := db.GetSession(agentID)
	if err != nil || !ok {
		return fmt.Errorf("no such agent %q", agentID)
	}
	if a.IsRoot() {
		return fmt.Errorf("%q is a workgroup, not an agent", agentID)
	}
	if err := db.CheckCoordinatorRepos(a.RootID, want); err != nil {
		return err
	}
	var managedRoot string
	storageRoot := func() (string, error) {
		if managedRoot != "" {
			return managedRoot, nil
		}
		root, err := sessionStorageRoot(a.Dir)
		if err == nil {
			managedRoot = root
		}
		return root, err
	}

	cur := map[string]bool{}
	for _, r := range store.SplitRepos(a.Repo) {
		cur[r] = true
	}
	wantSet := map[string]bool{}
	var final []string
	for _, r := range want {
		if wantSet[r] {
			continue
		}
		wantSet[r] = true
		repo, ok, _ := db.Repo(r)
		if !ok {
			log.Printf("amux: skipping unknown repo %q while re-scoping agent %s", r, agentID)
			continue
		}
		if !cur[r] {
			managedRoot, err := storageRoot()
			if err != nil {
				return err
			}
			req, err := checkoutRequest(repo, a.ID, filepath.Join(a.Dir, r), a.Branch, managedRoot)
			if err != nil {
				return err
			}
			if err := git.AddCheckout(ctx, req); err != nil {
				return err
			}
		}
		final = append(final, r)
	}
	// Remove worktrees for repos no longer in scope.
	for r := range cur {
		if wantSet[r] {
			continue
		}
		repo, ok, repoErr := db.Repo(r)
		if repoErr != nil {
			return repoErr
		}
		if !ok {
			return fmt.Errorf("cannot remove repo %q from agent %s: tracked repository record is missing", r, agentID)
		}
		managedRoot, err := storageRoot()
		if err != nil {
			return err
		}
		wt := filepath.Join(a.Dir, r)
		if err := git.RemoveCheckout(ctx, repo.GitDir, wt, agentBranch(ctx, a, wt), managedRoot,
			gitStagingDir(), gitLayoutPath(a.ID, r)); err != nil {
			return fmt.Errorf("remove repo %q from agent %s: %w", r, agentID, err)
		}
	}
	// Field-scoped write: only the repo column changes here.
	return db.SetRepoScope(a.ID, store.JoinRepos(final))
}

// MoveAgent re-parents an agent into another workgroup and returns the id of a
// workgroup it created for the purpose ("" when it moved into an existing one).
// With an empty targetRootID it creates a new workgroup of the agent's own,
// granted exactly the agent's repos. An existing target must be a workgroup
// (never a repo home) whose repository ceiling covers the agent's repos — a move
// is never itself a grant. Only the agent's root_id changes — its worktree dir
// and branch are left where they are (they embed the old root id but are read
// from the stored values, so they keep working; physically moving git worktrees
// is avoided). The workgroup left behind always stays, members or none: it is
// its coordinator's session, possibly running, and the user deletes it
// deliberately.
func MoveAgent(ctx context.Context, agentID, targetRootID string) (string, error) {
	db, err := store.Open()
	if err != nil {
		return "", err
	}
	defer db.Close()
	a, ok, err := db.GetSession(agentID)
	if err != nil || !ok {
		return "", fmt.Errorf("no such agent %q", agentID)
	}
	if a.IsRoot() {
		return "", fmt.Errorf("%q is a workgroup, not an agent", agentID)
	}
	oldRoot := a.RootID
	for _, root := range []string{oldRoot, targetRootID} {
		if v, err := db.Lifecycle(root); err != nil {
			return "", err
		} else if v.Kind == store.Project {
			return "", fmt.Errorf("cannot move members across project scope")
		}
	}
	source, found, err := db.GetSession(oldRoot)
	if err != nil {
		return "", err
	}
	if found && source.Archived {
		return "", fmt.Errorf("restore workgroup %q before moving member %q", oldRoot, agentID)
	}

	created := ""
	if strings.TrimSpace(targetRootID) == "" {
		repos := store.SplitRepos(a.Repo)
		newRoot, _, err := createWorkspace(ctx, defaultStr(a.Name, a.Repo), Coordinator{}, "", nil, &repos)
		if err != nil {
			return "", err
		}
		if len(repos) == 0 {
			// A move grants exactly the member's assigned repos: for a repo-less
			// member that is none, not the all-tracked creation default.
			if err := db.SetCoordinatorRepoGrants(newRoot, nil); err != nil {
				return "", err
			}
		}
		targetRootID, created = newRoot, newRoot
	} else {
		target, ok, _ := db.GetSession(targetRootID)
		if !ok || !target.IsRoot() {
			return "", fmt.Errorf("no such workgroup %q\n  `amux ls` lists them", targetRootID)
		}
		if target.Role() == store.RoleRepo {
			return "", fmt.Errorf("%q is repo %s's home session, not a workgroup; move into a workgroup granted that repo, or omit the target to make a new one", targetRootID, target.Repo)
		}
	}
	if targetRootID == oldRoot {
		return "", nil
	}

	if err := db.CheckCoordinatorRepos(targetRootID, store.SplitRepos(a.Repo)); err != nil {
		return created, err
	}
	// Field-scoped write: only the parent (root_id) changes when re-parenting.
	if err := db.SetRootID(a.ID, targetRootID); err != nil {
		return created, err
	}
	return created, nil
}

// AgentCommand resolves everything needed to run an agent: its working dir, the
// extra environment (KEY=VALUE) to set, and the argv. It decides resume vs
// continue vs fresh the same way regardless of how the caller runs it — the
// daemon's engine execs this in a PTY-backed process the native TUI attaches to.
//
// The Claude agent always launches in the agent's own root dir (s.Dir) — where
// amux installs its .claude config and writes CLAUDE.md — so Claude loads them
// (settings.local.json is read only from the launch dir, never a parent). This
// holds even for a single-repo agent, whose repo is a worktree subdir under the
// root; only the editor and terminal panes drop into that subdir (see
// AgentWorkdir). Resuming a legacy conversation is the one exception: the launch
// dir moves to wherever its transcript already lives (see resumeCwds).
// ResumeWork is the host's restart intent for one launch: whether to continue
// interrupted work in an existing conversation, and with which continuation
// (empty Prompt means the harness default, agent.ResumeWorkPrompt).
type ResumeWork struct {
	Work   bool
	Prompt string
}

func AgentCommand(s store.Session, resume ...ResumeWork) (dir string, env, argv []string, err error) {
	dir = s.Dir
	if _, err := os.Stat(dir); err != nil {
		return "", nil, nil, fmt.Errorf("agent dir missing: %s", dir)
	}

	// Regenerate the guide from the current session record (and, for a container
	// session, the live inventory) before each launch, so its branch, repo list,
	// and roster reflect the latest state — an LLM agent that reloads its guide
	// never obeys stale instructions.
	root, err := openPreparationRoot(s.Dir)
	if err != nil {
		return "", nil, nil, fmt.Errorf("open agent preparation root: %w", err)
	}
	defer root.Close()
	if err := optionalPreparation("prepare agent guide", writeGuide(root, s)); err != nil {
		return "", nil, nil, err
	}

	h := agent.HarnessFor(s.Agent)
	prompt := strings.TrimSpace(s.Prompt)
	// The agent's private harness config must exist before anything below reads
	// or writes it (gap-fill, resume detection, trust all live in that home).
	if err := ensureConfigHomeRooted(root, s); err != nil {
		return "", nil, nil, err
	}
	// Before deciding resume-vs-fresh, gap-fill the harness transcript from amux's
	// captured backup: a mid-turn kill can leave the harness's own copy missing
	// even though we hooked a backup, so restore it into the primary resume cwd
	// where resume detection looks, turning what would be a fresh start back into a
	// resume. Missing/stale captured data is still a harmless no-op. An unsafe
	// private destination must refuse launch; ordinary restore failures retain the
	// existing best-effort policy because resume safety does not rely on output.
	if s.ClaudeID != "" {
		if restored, err := h.RestoreTranscript(root, s, dir); err != nil {
			if err := optionalPreparation("restore agent transcript", err); err != nil {
				return "", nil, nil, err
			}
		} else if restored {
			log.Printf("amux: gap-filled transcript for %s from captured backup", s.ClaudeID)
		}
	}
	// The kind-specific resume-vs-continue-vs-fresh decision, which may relocate the
	// launch dir to wherever a transcript already lives. resumeCwds lists the cwds a
	// transcript for this agent could live under (amux's workdir convention has
	// shifted over time), preferred-first.
	var rw ResumeWork
	if len(resume) > 0 {
		rw = resume[0]
	}
	plan, err := h.PlanLaunch(agent.LaunchRequest{Root: root, Session: s, Dir: dir, Prompt: prompt, ResumeCwds: resumeCwds(s), ResumeWork: rw.Work, ResumePrompt: rw.Prompt})
	if err != nil {
		return "", nil, nil, fmt.Errorf("plan agent launch: %w", err)
	}
	dir = plan.Dir

	// Pre-launch filesystem side effects the harness needs in its launch dir
	// (trusting the folder, installing amux's hooks). Ordinary failures remain
	// best-effort; destination containment/alias failures refuse launch.
	if err := optionalPreparation("prepare "+h.Kind()+" launch", h.PrepareLaunch(root, s, dir)); err != nil {
		return "", nil, nil, err
	}

	// Install amux's built-in skill library (the PR playbook, etc.) so it tracks
	// the running binary. Where it goes is the harness's call — Claude reads
	// .claude/skills, others .agents/skills. Ordinary failures just mean the agent
	// lacks the skills; unsafe destination failures refuse launch. The launch dir
	// is normally the agent's own root dir. Do not query or write session-controlled
	// Git metadata here; legacy cleanup is an explicit migration concern.
	skillsDir := h.SkillsDir(dir)
	if err := optionalPreparation("prepare agent skills", skills.InstallRooted(root, skillsDir)); err != nil {
		return "", nil, nil, err
	}
	argv, err = h.Argv(s.Model, plan.Extra...)
	if err != nil {
		return "", nil, nil, err
	}
	return dir, AgentEnv(s), argv, nil
}

// AgentEnv is the extra environment (KEY=VALUE) every pane of an agent gets —
// the exported amux intent (see the README's philosophy table), plus the
// harness's config env (CLAUDE_CONFIG_DIR / CODEX_HOME) pointing at the agent's
// private config copy, so the agent pane and a `claude`/`codex` run from the
// terminal tab both use it. It is separate from AgentCommand so the editor and
// terminal panes can be resolved without running the agent-launch side effects
// (resume decisions, trust, hook installs).
func AgentEnv(s store.Session) []string {
	env := []string{
		"AMUX_WORKGROUP=" + s.ID,
		"AMUX_WORKSPACE=" + s.ID, // back-compat alias for AMUX_WORKGROUP
		"AMUX_ROOT=" + s.RootID,
		"AMUX_SCOPE=" + ScopeOf(s),
		// The session's role: empty for an ordinary agent; console | overseer
		// | coordinator | repo for the built-in default sessions (store.Role*).
		"AMUX_ROLE=" + s.Role(),
		"AMUX_MODE=" + store.NormalizeMode(s.Mode),
		"AMUX_AGENT=" + agent.Canonical(s.Agent),
		// The harness session id, so a harness with no hook stream (unlike Claude,
		// which gets its id from the hook payload on stdin) can still self-report via
		// `amux agent status`, which falls back to $AMUX_SESSION_ID. Empty until a
		// self-minting harness (Codex) has adopted its id — matching what's pinned.
		"AMUX_SESSION_ID=" + s.ClaudeID,
	}
	if agent.HookGoals(s) {
		// A Claude coordinator's goal-mode state (internal/claudegoal), read and
		// moved by its `amux agent goal` hooks and commands.
		env = append(env, claudegoal.EnvFile+"="+claudegoal.StatePath(s.Dir))
	}
	if spec, ok := agent.HarnessFor(s.Agent).Config(s); ok {
		env = append(env, spec.EnvEntries()...)
	}
	if agent.HarnessFor(s.Agent).Kind() == "claude" {
		// amux owns the harness update lifecycle (internal/harnessbin): Claude
		// Code must not replace itself under a running session, and a sandboxed
		// pane cannot write the user's own install anyway.
		env = append(env, "DISABLE_AUTOUPDATER=1")
	}
	return envcompat.Merge(env)
}

// AgentWorkdir is the directory the editor and terminal panes run in. An agent
// dir holds one git-worktree subdir per assigned repo, so with a single repo we
// drop the human straight into that worktree (one level deeper) instead of a
// wrapper dir whose only content is that one subdir. With several (or zero) repos
// there's no single worktree to pick, so we stay at the agent dir, which holds
// them all side by side.
//
// The Claude agent pane is the exception: it always launches in the agent's own
// root dir (s.Dir), where amux installs its .claude config and CLAUDE.md, so Claude
// loads them (settings.local.json is read only from the launch dir). See
// AgentCommand.
func AgentWorkdir(s store.Session) string {
	// A container session (console, coordinator, repo home) has no worktree: its
	// Repo names the repo it is the home of (or, for a root, the union its members
	// work on), not a checkout under its dir.
	if s.IsContainerSession() {
		return s.Dir
	}
	if repos := store.SplitRepos(s.Repo); len(repos) == 1 {
		return filepath.Join(s.Dir, repos[0])
	}
	return s.Dir
}

// AcceptedLaunchCwds lists the store-authoritative working directories a Claude
// transcript for this agent could live under. It is also the complete source
// search boundary for daemon-owned capture: callers must not add a reported cwd,
// UUID-selected directory, or user-home fallback.
func AcceptedLaunchCwds(s store.Session) []string {
	cwds := []string{s.Dir}
	if wd := AgentWorkdir(s); wd != s.Dir {
		cwds = append(cwds, wd)
	}
	return cwds
}

func resumeCwds(s store.Session) []string { return AcceptedLaunchCwds(s) }

// agentScope returns the scope ("work"|"repo") of an agent's workgroup root, or
// "" if it can't be resolved (best-effort, for the AMUX_SCOPE hint).
func agentScope(rootID string) string {
	db, err := store.Open()
	if err != nil {
		return ""
	}
	defer db.Close()
	if root, ok, _ := db.GetSession(rootID); ok {
		return root.Scope
	}
	return ""
}

// DeleteByID deletes a session. The console and the overseer can't be deleted (it's built in); a
// workgroup removes all its agents; an agent removes just itself. The daemon
// stops any live engine instance before calling this (see killEngineFor).
func DeleteByID(ctx context.Context, id string) error {
	return deleteWithItems(ctx, id, store.ItemDisposition{})
}
func deleteWithItems(ctx context.Context, id string, p store.ItemDisposition) error {
	if IsSyntheticID(id) {
		return nil
	}
	db, err := store.Open()
	if err != nil {
		return err
	}
	defer db.Close()
	s, ok, err := db.GetSession(id)
	if err != nil || !ok {
		return fmt.Errorf("no such workgroup or agent %q\n  `amux ls` lists them", id)
	}
	if s.IsRoot() {
		if v, err := db.Lifecycle(id); err != nil {
			return err
		} else if v.Kind == store.Project && !v.Retired {
			return fmt.Errorf("archive project before deleting it")
		}
		if s.Role() == store.RoleRepo {
			return fmt.Errorf("%q is repo %s's home session; it goes with the repo (amux repo rm %s)", id, s.Repo, s.Repo)
		}
		// Validate before touching members. A legacy coordinator shares its parent
		// with member and unknown files; partial deletion would silently destroy
		// exactly the state that explicit host recovery must preserve.
		if err := validateContainerHome(s, store.CoordinatorDir(s.ID), "workgroup coordinator"); err != nil {
			return fmt.Errorf("refusing to delete legacy workgroup: %w", err)
		}
		agents, err := db.Children(id)
		if err != nil {
			return err
		}
		if err := db.CheckItems(id, p); err != nil {
			return err
		}
		var removed []string
		for _, a := range agents {
			removed = append(removed, a.ID)
			if err := removeAgent(ctx, db, a); err != nil {
				return err
			}
		}
		// Remove exactly the dedicated coordinator own directory. A re-parented
		// agent can still physically live under this root's parent (move is DB-only),
		// so the parent is never scanned or recursively removed.
		if err := removeContainerFiles(db, s); err != nil {
			return err
		}
		return db.DeleteWithItems(id, removed, p)
	}
	if err := db.CheckItems(id, p); err != nil {
		return err
	}
	if err := removeAgent(ctx, db, s); err != nil {
		return err
	}
	return db.DeleteWithItems(id, nil, p)
}

func removeAgent(ctx context.Context, db *store.DB, a store.Session) error {
	managedRoot, err := sessionStorageRoot(a.Dir)
	if err != nil {
		return err
	}
	for _, repoName := range store.SplitRepos(a.Repo) {
		repo, ok, repoErr := db.Repo(repoName)
		if repoErr != nil {
			return repoErr
		}
		if !ok {
			return fmt.Errorf("cannot remove agent %s: tracked repository %q is missing", a.ID, repoName)
		}
		wt := filepath.Join(a.Dir, repoName)
		if err := git.RemoveCheckout(ctx, repo.GitDir, wt, agentBranch(ctx, a, wt), managedRoot,
			gitStagingDir(), gitLayoutPath(a.ID, repoName)); err != nil {
			return fmt.Errorf("remove repo %q for agent %s: %w", repoName, a.ID, err)
		}
	}
	// The private config home goes with the dir; drop its seed manifest too.
	if spec, ok := agent.HarnessFor(a.Agent).Config(a); ok {
		cfghome.Forget(spec)
	}
	if err := git.RemoveManagedTree(a.Dir, managedRoot, gitStagingDir()); err != nil {
		return fmt.Errorf("remove agent directory %s: %w", a.ID, err)
	}
	return nil
}

// agentBranch is the branch to delete along with agent a's worktree at wt, or ""
// for none. The stored branch is authoritative. A session imported from the
// legacy workspaces/ layout has none (importLegacy never set one), which used to
// make removal skip the branch delete entirely and leave amux/<root> behind in
// every repo — exactly the "branch with no agent" leftovers doctor then reports.
// So with a blank record, ask the worktree what it has checked out, and if the
// worktree is already gone fall back to the legacy scheme. A derived name is only
// trusted if it's amux-owned: a worktree someone switched onto main is never a
// reason to delete main.
func agentBranch(ctx context.Context, a store.Session, wt string) string {
	if a.Branch != "" {
		return a.Branch
	}
	// Do not ask Git: wt is writable by the session and its config can name
	// external helpers. Blank Branch is the legacy import shape, whose branch
	// naming convention is deterministic.
	b := core.LegacyBranchFor(a.RootID)
	if !strings.HasPrefix(b, core.BranchPrefix) {
		return ""
	}
	return b
}

// Apply executes a control action against the session model — the shared
// dispatch used by the daemon, the multiplexer server, and any client driver, so
// they can't drift. Transport concerns (subscribe/refresh) are no-ops here.
func Apply(ctx context.Context, a core.Action) error {
	_, err := ApplyResult(ctx, a)
	return err
}

// Dispatch is THE control-action path: it stops the target's running process(es)
// via stopEngine when the verb's descriptor calls for it, then applies the store
// mutation, returning any created session id. The daemon passes its engine-kill,
// the mux server its pane-teardown, a backend-less driver passes nil — so all
// three run every verb through one place and can't drift. (The archive vs
// set-archived engine-stop split that motivated this lived in exactly that gap.)
// stopEngine runs before ApplyResult so it can read the still-present snapshot —
// e.g. a root delete cascades to children that ApplyResult is about to remove.
//
// Archive (set-archived=true) and delete first pass the open pull-request guard
// (GuardOpenPRs) — before stopEngine, so a refused archive leaves the agent
// running. ApplyResult alone is the raw store mutation and is not guarded.
func Dispatch(ctx context.Context, a core.Action, stopEngine func(id string)) (string, error) {
	if err := GuardOpenPRs(ctx, a); err != nil {
		return "", err
	}
	// Commit retirement policy and item ownership before stopping the runtime.
	switch a.Action {
	case core.ActionRmRepo:
		return "", removeRepo(a.ID, stopEngine)
	case core.ActionSetArchived, core.ActionArchive:
		if a.Action == core.ActionArchive || a.Fields["archived"] == "true" {
			result, err := ApplyResult(ctx, a)
			if err == nil && stopEngine != nil {
				stopEngine(a.ID)
			}
			return result, err
		}
	case core.ActionDelete, core.ActionKill:
		db, err := store.Open()
		if err != nil {
			return "", err
		}
		defer db.Close()
		v, err := db.Lifecycle(a.ID)
		if err != nil {
			return "", err
		}
		if v.Kind == store.Project && !v.Retired {
			return "", fmt.Errorf("archive project before deleting it")
		}
		if err := db.CheckItems(a.ID, Disposition(a.Fields)); err != nil {
			return "", err
		}
	}
	if stopEngine != nil && core.DescriptorFor(a.Action).StopsEngine {
		stopEngine(a.ID)
	}
	return ApplyResult(ctx, a)
}

// ApplyResult is Apply plus the id of any session the action created: the new
// agent for add-agent, or the workgroup root for new-workgroup (and for a move
// that made a new workgroup).
// It lets a caller switch to (and thereby actually start) the agent it just
// created instead of leaving it initialized-but-not-running. The id is "" for
// actions that create nothing.
func ApplyResult(ctx context.Context, a core.Action) (string, error) {
	switch a.Action {
	case "", core.ActionRefresh, core.ActionSubscribe:
		return "", nil
	case core.ActionDelete, core.ActionKill:
		return "", deleteWithItems(ctx, a.ID, Disposition(a.Fields))
	case core.ActionMove:
		return MoveAgent(ctx, a.ID, a.Target)
	case core.ActionArchive:
		return "", ToggleArchived(ctx, a.ID)
	case core.ActionSetArchived:
		// Explicit archive/unarchive (the CLI's `archive`/`unarchive`), vs the
		// TUI's one-key "archive" toggle above.
		return "", setArchived(ctx, a.ID, a.Fields["archived"] == "true", Disposition(a.Fields))
	case core.ActionRename:
		return "", Rename(a.ID, a.Fields["name"])
	case core.ActionRmRepo:
		return "", RemoveRepo(a.ID)
	case core.ActionAgentSetRepos:
		// Re-scope an existing agent to exactly the given repos (fuzzy-picked),
		// adding/removing worktrees to match. This is the "pull a repo into scope"
		// action.
		return "", SetAgentRepos(ctx, a.ID, store.SplitRepos(a.Fields["repos"]))
	case core.ActionCoordinatorSetRepos:
		db, err := store.Open()
		if err != nil {
			return "", err
		}
		defer db.Close()
		if a.Fields["all"] == "1" {
			if len(store.SplitRepos(a.Fields["repos"])) != 0 {
				return "", fmt.Errorf("coordinator-set-repos: all=1 takes no repos")
			}
			return "", db.SetCoordinatorRepoGrantsAllTracked(a.ID)
		}
		return "", db.SetCoordinatorRepoGrants(a.ID, store.SplitRepos(a.Fields["repos"]))
	case actionNewRepoAgentLegacy:
		// Nothing is created: a one-off agent on a repo no longer exists. The
		// caller is told how the same work is started now.
		repo := defaultStr(a.ID, "<repo>")
		return "", fmt.Errorf("%q was removed: amux is workgroups-only — create a workgroup limited to the repo instead\n  amux new \"…\" --repo %s   (or: amux do new-workgroup -f repos=%s -f prompt=\"…\")",
			actionNewRepoAgentLegacy, repo, repo)
	case core.ActionAddAgent:
		ident, err := applyAddAgent(ctx, a, "")
		return ident.ID, err
	case core.ActionAddRepo:
		_, err := AddRepoSource(ctx, a.Fields["source"])
		return "", err
	case core.ActionNewWorkgroup, core.ActionCreateWorkspace:
		id, _, err := applyNewWorkgroup(ctx, a)
		return id, err
	case core.ActionHandoff, core.ActionRaiseItem, core.ActionItemState, core.ActionEscalateItem, core.ActionQueueAnswer, core.ActionQueueDismiss, core.ActionQueueRelease:
		// Item and queue verbs touch only the item store and live runtimes; daemon.handle serves them
		// (internal/daemon/items.go) before any workspace dispatch.
		return "", fmt.Errorf("%s is served by the amux daemon", a.Action)
	}
	// A verb that reaches here is one no dispatch path claims. The CLI screens
	// these before they leave the machine, so this is the answer for anything
	// else on the socket — teach the vocabulary rather than just rejecting it.
	return "", fmt.Errorf("unknown action %q\n  valid actions: %s",
		a.Action, strings.Join(core.ControlActions(), ", "))
}

// ApplyIdentity runs one creation verb (add-agent, new-workgroup,
// create-workspace) like ApplyResult and returns the created session's
// identity (store.Identity) instead of its bare id. With expectRoot set, an
// add-agent creates the member only under exactly that incarnation of its
// workgroup root, checked before preparation and again atomically with the
// insert; any other verb, or a root creation, with expectRoot is refused.
// expectRoot can only refuse a creation, never redirect or widen one.
//
// It is the host-only creation path: only the daemon's authenticated host
// socket reaches it, on an explicit opt-in (see daemon.Client.DispatchIdentity).
func ApplyIdentity(ctx context.Context, a core.Action, expectRoot string) (store.Identity, error) {
	switch a.Action {
	case core.ActionAddAgent:
		return applyAddAgent(ctx, a, expectRoot)
	case core.ActionNewWorkgroup, core.ActionCreateWorkspace:
		if expectRoot != "" {
			return store.Identity{}, store.ErrRootChanged
		}
		_, ident, err := applyNewWorkgroup(ctx, a)
		if err != nil {
			return store.Identity{}, err
		}
		return ident, nil
	}
	return store.Identity{}, fmt.Errorf("%q does not create a session; creation identity applies only to creation verbs", a.Action)
}

// DispatchIdentity is Dispatch for ApplyIdentity: the same open pull-request
// guard and engine stop, then the creation, returning its identity.
func DispatchIdentity(ctx context.Context, a core.Action, expectRoot string, stopEngine func(id string)) (store.Identity, error) {
	if err := GuardOpenPRs(ctx, a); err != nil {
		return store.Identity{}, err
	}
	if stopEngine != nil && core.DescriptorFor(a.Action).StopsEngine {
		stopEngine(a.ID)
	}
	return ApplyIdentity(ctx, a, expectRoot)
}

// applyAddAgent is add-agent from its action fields. Repos come straight from
// the fuzzy picker; zero is allowed (repo-less agent). A workgroup no longer
// carries repos of its own to fall back to.
func applyAddAgent(ctx context.Context, a core.Action, expectRoot string) (store.Identity, error) {
	db, err := store.Open()
	if err != nil {
		return store.Identity{}, err
	}
	defer db.Close()
	root, ok, err := db.GetSession(a.ID)
	if err != nil {
		// A read failure is not a replaced root.
		return store.Identity{}, err
	}
	if !ok || !root.IsRoot() {
		if expectRoot != "" {
			return store.Identity{}, store.ErrRootChanged
		}
		return store.Identity{}, fmt.Errorf("no such workgroup %q\n  `amux ls` lists them", a.ID)
	}
	_, ident, err := addAgent(ctx, db, a.ID, AgentSpec{
		Agent:  agentOf(a.Fields),
		Repos:  store.SplitRepos(a.Fields["repos"]),
		Prompt: a.Fields["prompt"], Mode: a.Fields["mode"], Model: a.Fields["model"],
	}, expectRoot)
	return ident, err
}

// applyNewWorkgroup is new-workgroup and create-workspace from their action
// fields. The returned id is the root's even when a later step failed (as
// ApplyResult always reported it); the identity is the root's.
func applyNewWorkgroup(ctx context.Context, a core.Action) (string, store.Identity, error) {
	repos := store.SplitRepos(a.Fields["repos"])
	var grants *[]string
	if _, explicit := a.Fields["repos"]; explicit {
		grants = &repos
	}
	var def *AgentSpec
	if a.Action == core.ActionNewWorkgroup {
		prompt := baselinePrompt(a.Fields["prompt"], a.Fields["linear"])
		// The workgroup root is its coordinator session: the prompt is its task
		// (its goal, on the default runtime) and `coordinator`/`coordinator_model`
		// select its runtime. `agent`/`model`/`mode` describe the first member
		// agent, which repositories explicitly request; a prompt by itself must
		// not create one, and the member never receives the coordinator's task.
		if len(repos) > 0 {
			def = &AgentSpec{Agent: agentOf(a.Fields), Repos: repos, Mode: a.Fields["mode"], Model: a.Fields["model"]}
		}
		return createWorkspace(ctx, a.Fields["name"], coordinatorOf(a.Fields), prompt, def, grants)
	}
	// The CLI's `workgroup create`/`new`: create a workgroup, optionally seeding
	// one default agent (Fields["defaultAgent"]=="1") scoped to the given repos
	// with an explicit mode/model. The prompt is the coordinator's task, exactly
	// as for new-workgroup. When the interactive flow configures its own agents
	// it passes defaultAgent="" and follows up with add-agent.
	if a.Fields["defaultAgent"] == "1" {
		def = &AgentSpec{
			Agent: agentOf(a.Fields), Repos: repos,
			Mode: a.Fields["mode"], Model: a.Fields["model"],
		}
	}
	return createWorkspace(ctx, a.Fields["name"], coordinatorOf(a.Fields), a.Fields["prompt"], def, grants)
}

// baselinePrompt weaves a Linear issue link and a description into one prompt for
// a new workgroup's first agent. MVP: the issue URL is handed to the agent in its
// prompt (no Linear API sync yet).
func baselinePrompt(description, linear string) string {
	var parts []string
	if linear = strings.TrimSpace(linear); linear != "" {
		parts = append(parts, "Linear issue to work on: "+linear)
	}
	if d := strings.TrimSpace(description); d != "" {
		parts = append(parts, d)
	}
	return strings.Join(parts, "\n\n")
}

// SetArchived marks an agent (or workgroup) done/archived, or restores it. An
// archived session drops off the active rail but stays in the store; the daemon
// stops its runtime. Members inherit their coordinator's archived state at runtime,
// preserving their own flags so group restoration revives only eligible members.
func SetArchived(ctx context.Context, id string, archived bool) error {
	return setArchived(ctx, id, archived, store.ItemDisposition{})
}

func Disposition(fields map[string]string) store.ItemDisposition {
	return store.ItemDisposition{Handoff: fields["handoff"], Withdraw: fields["withdraw"] == "true"}
}
func setArchived(ctx context.Context, id string, archived bool, p store.ItemDisposition) error {
	db, err := store.Open()
	if err != nil {
		return err
	}
	defer db.Close()
	s, ok, err := db.GetSession(id)
	if err != nil || !ok {
		return fmt.Errorf("no such workgroup or agent %q\n  `amux ls` lists them", id)
	}
	if !archived && !s.IsRoot() {
		parent, found, err := db.GetSession(s.RootID)
		if err != nil {
			return err
		}
		if found && parent.Archived {
			return fmt.Errorf("restore workgroup %q before restoring member %q", parent.ID, id)
		}
	}
	// Stamp the archive time so the rail can order the ARCHIVED section by when
	// agents were archived. Only stamp on a false→true transition; re-archiving
	// an already-archived session leaves its original time intact. Clear on
	// restore so a later re-archive gets a fresh timestamp.
	archivedAt := s.ArchivedAt
	switch {
	case archived && !s.Archived:
		archivedAt = store.Now()
	case !archived:
		archivedAt = 0
	}
	// Field-scoped write: only the archived flag + timestamp, so a launch adopting a
	// codex id (or a concurrent rename) isn't reverted by a full-row upsert.
	if archived {
		return db.ArchiveWithItems(id, archivedAt, p)
	}
	return db.SetArchivedFlag(id, archived, archivedAt)
}

// ToggleArchived flips a session's archived flag (the native TUI's one-key mark).
func ToggleArchived(ctx context.Context, id string) error {
	db, err := store.Open()
	if err != nil {
		return err
	}
	defer db.Close()
	s, ok, err := db.GetSession(id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("no such workgroup or agent %q", id)
	}
	if !s.IsRoot() {
		parent, found, err := db.GetSession(s.RootID)
		if err != nil {
			return err
		}
		// The rail and archive search show inherited archive state. Toggling
		// a fenced member must not turn a restore attempt into completion.
		if found && parent.Archived {
			return fmt.Errorf("restore workgroup %q before restoring member %q", parent.ID, id)
		}
	}
	return SetArchived(ctx, id, !s.Archived)
}

// Rename sets a session's display name.
func Rename(id, name string) error {
	db, err := store.Open()
	if err != nil {
		return err
	}
	defer db.Close()
	if _, ok, err := db.GetSession(id); err != nil || !ok {
		return fmt.Errorf("no such workgroup or agent %q\n  `amux ls` lists them", id)
	}
	// Field-scoped write: only the name column, so a rename can't clobber a
	// concurrent claude-id adoption or archive of the same row.
	return db.SetName(id, strings.TrimSpace(name))
}

// agentOf resolves an action's requested harness from its fields, canonicalizing
// an absent field to the default kind — older clients (and actions that predate
// the harness selector) send no "agent", and their agents must stay the default.
func agentOf(fields map[string]string) string {
	return agent.Canonical(fields["agent"])
}

func defaultStr(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}
