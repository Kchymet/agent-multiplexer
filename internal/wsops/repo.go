package wsops

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"amux/internal/agent"
	"amux/internal/cfghome"
	"amux/internal/core"
	"amux/internal/envcompat"
	"amux/internal/git"
	"amux/internal/store"
)

// AddRepoSource tracks a repository from a single source string — a GitHub
// owner/name, a git URL, or a local path — by preparing its authorized object
// pool, creating an empty compatibility inventory, and registering it. It is
// the non-interactive core shared by the CLI's `repo add <src>` and the native
// TUI's "Add repo" form
// (the fzf/gh owner browser stays in the CLI, which has a real TTY). Tracking an
// already-known repo is a no-op that returns the existing record.
func AddRepoSource(ctx context.Context, source string) (store.Repo, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return store.Repo{}, fmt.Errorf("no repo source given")
	}
	db, err := store.Open()
	if err != nil {
		return store.Repo{}, err
	}
	defer db.Close()

	name := git.NameFromSource(source)
	if name == "" {
		return store.Repo{}, fmt.Errorf("could not derive a repo name from %q", source)
	}
	if existing, ok, _ := db.Repo(name); ok {
		return existing, nil // already tracked
	}
	if err := os.MkdirAll(core.ReposDir(), 0o755); err != nil {
		return store.Repo{}, err
	}
	gitDir := filepath.Join(core.ReposDir(), name+".git")

	poolSource, err := authoritativeSource(source)
	if err != nil {
		return store.Repo{}, err
	}
	key := git.SourceKey(poolSource)
	if err := git.PrepareObjectPool(ctx, gitPoolDir(), key, poolSource, allowLocalGitSource()); err != nil {
		return store.Repo{}, fmt.Errorf("prepare Git object pool: %w", err)
	}
	if err := git.InitBareInventory(ctx, poolSource, gitDir); err != nil {
		return store.Repo{}, err
	}
	r := store.Repo{Name: name, Source: source, GitDir: gitDir}
	if err := db.PutRepo(r); err != nil {
		return store.Repo{}, err
	}
	// The repo's home session (store.RoleRepo) exists from the moment the repo is
	// tracked, so the rail's repo row is openable right away. Best-effort: a
	// failure here is logged and ResolveSession creates it on first open.
	if _, err := ensureRepoHome(db, name); err != nil {
		log.Printf("amux: creating repo %s's home session: %v", name, err)
	}
	return r, nil
}

// RemoveRepo untracks a repository: it refuses while any agent is assigned to
// it, then removes the legacy host cache and store record. Session worktree
// metadata is private, but its assignment still depends on this tracked source. It's the daemon-side core of the
// CLI's `repo rm`, so the CLI never opens the store to untrack a repo.
func RemoveRepo(name string) error {
	return removeRepo(name, nil)
}

func removeRepo(name string, stopEngine func(string)) error {
	db, err := store.Open()
	if err != nil {
		return err
	}
	defer db.Close()
	// Quarantine on the same filesystem. Never recursively delete a path
	// that a newly tracked repo could have reclaimed after commit.
	type move struct{ from, dir string }
	var staged []move
	stage := func(path string) error {
		if path == "" {
			return nil
		}
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			return nil
		} else if err != nil {
			return err
		}
		dir, err := os.MkdirTemp(filepath.Dir(path), ".amux-untrack-*")
		if err != nil {
			return err
		}
		if err := os.Rename(path, filepath.Join(dir, "data")); err != nil {
			return errors.Join(err, os.Remove(dir))
		}
		staged = append(staged, move{path, dir})
		return nil
	}
	var home store.Session
	err = db.DeleteRepoWithHome(name, func(r store.Repo, s store.Session) error {
		home = s
		if s.ID != "" && s.Dir != store.RootDir(s.ID) {
			return fmt.Errorf("unsupported repo home directory %q", s.Dir)
		}
		if err := stage(s.Dir); err != nil {
			return err
		}
		return stage(r.GitDir)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("no such repo %q\n  %s", name, trackedRepos(db))
	}
	if err != nil {
		for i := len(staged) - 1; i >= 0; i-- {
			m := staged[i]
			if undo := os.Rename(filepath.Join(m.dir, "data"), m.from); undo != nil {
				err = errors.Join(err, undo)
			} else {
				err = errors.Join(err, os.Remove(m.dir))
			}
		}
		return err
	}
	if home.ID != "" {
		if stopEngine != nil {
			stopEngine(home.ID)
		}
		if spec, ok := agent.HarnessFor(home.Agent).Config(home); ok {
			cfghome.Forget(spec)
		}
	}
	for _, m := range staged {
		if cleanup := os.RemoveAll(m.dir); cleanup != nil {
			err = errors.Join(err, fmt.Errorf("repo untracked, clean up %s: %w", m.dir, cleanup))
		}
	}
	return err
}

// trackedRepos renders the tracked-repo names for a "no such repo" error, so a
// typo answers with the list to pick from instead of sending the user off to run
// `amux repo ls`. With nothing tracked it says how to track the first one. Any
// read failure degrades to a bare pointer — the error being reported is the
// repo that isn't there, not our failure to enumerate.
func trackedRepos(db *store.DB) string {
	repos, err := db.Repos()
	if err != nil {
		return "see `amux repo ls` for the tracked repos"
	}
	if len(repos) == 0 {
		return "no repos are tracked yet — add one with `amux repo add <url|path|OWNER/REPO>`"
	}
	names := make([]string, 0, len(repos))
	for _, r := range repos {
		names = append(names, r.Name)
	}
	return "tracked repos: " + strings.Join(names, ", ")
}

// looksLikeGHRepo reports whether s is a bare "owner/name" GitHub slug (cloned
// via gh) rather than a URL or local path.
func looksLikeGHRepo(s string) bool {
	if strings.Contains(s, "://") || strings.Contains(s, "@") {
		return false
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, ".") || strings.HasPrefix(s, "~") {
		return false
	}
	if _, err := os.Stat(s); err == nil {
		return false
	}
	parts := strings.Split(s, "/")
	return len(parts) == 2 && parts[0] != "" && parts[1] != ""
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	return p
}

// checkoutSource returns the authoritative source used for the immutable object
// pool and a session's private Git origin. Bare GitHub slugs are expanded to
// HTTPS; the mutable legacy cache's config is never consulted.
func checkoutSource(source string) string {
	source = strings.TrimSpace(source)
	if looksLikeGHRepo(source) {
		return "https://github.com/" + source + ".git"
	}
	return expandHome(source)
}

// gitStagingDir is daemon-private and is not mounted into session panes. Git
// commands finish and the checkout is validated here before an atomic rename
// publishes it into a session-writable directory.
func gitStagingDir() string { return filepath.Join(core.StateDir(), "git-staging") }

func gitPoolDir() string { return filepath.Join(core.StateDir(), "git-pools", "v1") }

func allowLocalGitSource() bool { return envcompat.Getenv("AMUX_GIT_TRUST_LOCAL_SOURCE") == "1" }

// gitLayoutPath is a daemon-private authority record. Session-controlled .git
// contents never decide whether cleanup is for an independent or legacy layout.
func gitLayoutPath(agentID, repoName string) string {
	sum := sha256.Sum256([]byte(agentID + "\x00" + repoName))
	return filepath.Join(core.StateDir(), "git-layout", "v2", fmt.Sprintf("%x", sum[:])+".json")
}

func authoritativeSource(source string) (string, error) {
	source = checkoutSource(source)
	if strings.HasPrefix(strings.ToLower(source), "file:") {
		u, err := url.Parse(source)
		if err != nil || u.Opaque != "" || (u.Host != "" && !strings.EqualFold(u.Host, "localhost")) || !filepath.IsAbs(u.Path) {
			return "", fmt.Errorf("file Git source must be an absolute local URL: %q", source)
		}
		source = u.Path
	}
	if git.LooksLocal(source) {
		abs, err := filepath.Abs(source)
		if err != nil {
			return "", err
		}
		if canonical, err := filepath.EvalSymlinks(abs); err == nil {
			source = canonical
		} else {
			return "", fmt.Errorf("resolve local Git source %q: %w", source, err)
		}
		if underPath(source, core.ReposDir()) {
			return "", fmt.Errorf("legacy amux bare cache %q is not an eligible object-pool source; preserve the session and use its authoritative upstream", source)
		}
	}
	return source, nil
}

func checkoutRequest(repo store.Repo, agentID, path, branch, managedRoot string) (git.CheckoutRequest, error) {
	source, err := authoritativeSource(repo.Source)
	if err != nil {
		return git.CheckoutRequest{}, err
	}
	return git.CheckoutRequest{
		Source: source, Path: path, Branch: branch, RepoKey: git.SourceKey(source),
		PoolRoot: gitPoolDir(), StagingRoot: gitStagingDir(), ManagedRoot: managedRoot,
		LayoutPath: gitLayoutPath(agentID, repo.Name), AllowLocalSource: allowLocalGitSource(),
	}, nil
}

func underPath(path, root string) bool {
	pathAbs, pathErr := filepath.Abs(filepath.Clean(path))
	rootAbs, rootErr := filepath.Abs(filepath.Clean(root))
	if pathErr != nil || rootErr != nil {
		return false
	}
	if canonical, err := filepath.EvalSymlinks(rootAbs); err == nil {
		rootAbs = canonical
	}
	rel, err := filepath.Rel(rootAbs, pathAbs)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// AgentGitObjectMounts resolves only daemon-private v2 records. It never reads
// .git or an alternates file supplied by a session. Results retain each repo's
// oldest-to-tip order and are stable-sorted by repository name.
func AgentGitObjectMounts(s store.Session) ([]git.GitObjectMount, error) {
	if s.IsRoot() {
		return nil, nil
	}
	managedRoot, err := sessionStorageRoot(s.Dir)
	if err != nil {
		return nil, err
	}
	var mounts []git.GitObjectMount
	for _, repoName := range store.SplitRepos(s.Repo) {
		checkout := filepath.Join(s.Dir, repoName)
		resolved, err := git.ReadObjectMounts(gitLayoutPath(s.ID, repoName), checkout, managedRoot)
		if err != nil {
			return nil, fmt.Errorf("session %s repo %s: %w", s.ID, repoName, err)
		}
		mounts = append(mounts, resolved...)
	}
	return mounts, nil
}

// ValidateAgentGit checks every assigned repository against daemon-private
// layout authority without invoking Git in session-writable directories.
func ValidateAgentGit(s store.Session) error {
	if s.IsRoot() {
		return nil
	}
	managedRoot, err := sessionStorageRoot(s.Dir)
	if err != nil {
		return err
	}
	for _, repoName := range store.SplitRepos(s.Repo) {
		checkout := filepath.Join(s.Dir, repoName)
		if err := git.ValidateCheckoutLayout(gitLayoutPath(s.ID, repoName), checkout, managedRoot); err != nil {
			return fmt.Errorf("session %s repo %s launch refused: %w. Preserve its conversation and all dirty, staged, untracked, rebase, and submodule state; use an explicit stopped-session migration or recreate it", s.ID, repoName, err)
		}
	}
	return nil
}

// sessionStorageRoot identifies the amux-owned tree containing path. Legacy
// imported sessions remain under workspaces/; current sessions use sessions/.
// No path is moved or rewritten as a side effect of this lookup.
func sessionStorageRoot(path string) (string, error) {
	for _, root := range []string{core.SessionsDir(), core.WorkspacesDir()} {
		rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return root, nil
		}
	}
	return "", fmt.Errorf("session path %q is outside amux managed storage", path)
}

// PrivateGitKey derives the session-private common directory key for an
// assigned GitHub source without reading checkout pointers or Git config.
func PrivateGitKey(repo store.Repo) string {
	return git.SourceKey(checkoutSource(repo.Source))
}
