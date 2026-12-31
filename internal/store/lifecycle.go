package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

const (
	Reviewer = "git-event-reviewer"
	Project  = "living-project"
	Operator = "owner-operator"
)

// Enrollment is opt-in, one per session incarnation. Keep the ordinary session
// scans, grant semantics and provider inventory independent of these records.
const lifecycleSchema = decisionSchema + `
CREATE TABLE IF NOT EXISTS lifecycle (
 token TEXT PRIMARY KEY, log_id TEXT NOT NULL UNIQUE, kind TEXT NOT NULL, repos TEXT NOT NULL,
 revision TEXT NOT NULL, evidence TEXT NOT NULL DEFAULT '', retired INTEGER NOT NULL DEFAULT 0,
 override_reason TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS service_rules (
 ordinal INTEGER PRIMARY KEY, repo TEXT NOT NULL, pattern TEXT NOT NULL,
 service TEXT NOT NULL, group_id TEXT NOT NULL, owner TEXT NOT NULL, token TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS handoff_versions (
 revision TEXT PRIMARY KEY, log_id TEXT NOT NULL, evidence TEXT NOT NULL, published_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS handoff_acceptances (
 project TEXT NOT NULL, revision TEXT NOT NULL, service TEXT NOT NULL, group_id TEXT NOT NULL,
 owner TEXT NOT NULL, token TEXT NOT NULL, accepted_at INTEGER NOT NULL,
 PRIMARY KEY(project,revision,service,group_id)
);
CREATE TABLE IF NOT EXISTS retirement_overrides (
 log_id TEXT NOT NULL, revision TEXT NOT NULL, reason TEXT NOT NULL, at INTEGER NOT NULL, PRIMARY KEY(log_id,revision)
);
CREATE INDEX IF NOT EXISTS handoff_owner ON handoff_acceptances(token);
CREATE TRIGGER IF NOT EXISTS owner_scope AFTER UPDATE OF root_id,repo ON sessions
 WHEN NEW.root_id<>OLD.root_id OR NEW.repo<>OLD.repo
 BEGIN
 DELETE FROM handoff_acceptances WHERE token=OLD.incarnation AND project IN (SELECT token FROM lifecycle WHERE retired=0);
 END;
CREATE TRIGGER IF NOT EXISTS project_scope BEFORE DELETE ON coordinator_repo_grants
 WHEN EXISTS (SELECT 1 FROM lifecycle l JOIN sessions s ON l.token=s.incarnation
 WHERE s.id=OLD.coordinator_id AND l.kind='living-project' AND s.archived=0)
 BEGIN SELECT RAISE(ABORT,'project grants are fixed'); END;
CREATE TRIGGER IF NOT EXISTS project_archive BEFORE UPDATE OF archived ON sessions
 WHEN NEW.archived=1 AND OLD.archived=0 AND EXISTS
 (SELECT 1 FROM lifecycle WHERE token=OLD.incarnation AND kind='living-project' AND retired=0)
 BEGIN SELECT RAISE(ABORT,'project requires retirement'); END;
CREATE TRIGGER IF NOT EXISTS lifecycle_restore AFTER UPDATE OF archived ON sessions
 WHEN NEW.archived<>OLD.archived
 BEGIN
 DELETE FROM handoff_acceptances WHERE token IN
 (SELECT incarnation FROM sessions WHERE id=OLD.id OR root_id=OLD.id) AND project IN
 (SELECT token FROM lifecycle WHERE retired=0);
 UPDATE lifecycle SET retired=0,revision=lower(hex(randomblob(16))),evidence='',override_reason=''
 WHERE token=OLD.incarnation AND NEW.archived=0;
 DELETE FROM handoff_acceptances WHERE project=OLD.incarnation AND NEW.archived=0;
 END;
CREATE TRIGGER IF NOT EXISTS lifecycle_delete AFTER DELETE ON sessions
 BEGIN
 DELETE FROM lifecycle WHERE token=OLD.incarnation;
 DELETE FROM handoff_acceptances WHERE project=OLD.incarnation;
 END;
`

type Rule struct {
	Repo    string `json:"repo"`
	Pattern string `json:"pattern"`
	Service string `json:"service"`
	Group   string `json:"group"`
	Owner   string `json:"owner"`
}

// Evidence records maintainer-attested, immutable artifact and change commits
// for the full scope. The daemon makes no network or deployment calls.
type Evidence struct {
	Attribution string            `json:"attribution"`
	Curated     string            `json:"curated"`
	FullLog     string            `json:"fullLog"`
	Through     int64             `json:"through"`
	Artifacts   map[string]string `json:"artifacts"`
	Changes     map[string]string `json:"changes"`
	MergedDocs  string            `json:"mergedDocs"`
	Runbooks    string            `json:"runbooks"`
	Alerts      string            `json:"alerts"`
	Dashboards  string            `json:"dashboards"`
	FollowUps   string            `json:"followUps"`
}

type Lifecycle struct {
	LogID     string    `json:"logId,omitempty"`
	Through   int64     `json:"through"`
	Kind      string    `json:"kind"`
	Repos     []string  `json:"repos"`
	Revision  string    `json:"revision"`
	Evidence  *Evidence `json:"evidence,omitempty"`
	Retired   bool      `json:"retired,omitempty"`
	Override  string    `json:"override,omitempty"`
	Approvals []string  `json:"approvals,omitempty"`
}

type RetirementOverride struct{ Revision, Reason string }

func lifecycle(q querier, id string) (Lifecycle, string, error) {
	var v Lifecycle
	var repos, token, body string
	err := q.QueryRow(`SELECT s.incarnation,l.log_id,(SELECT coalesce(max(seq),0) FROM project_decisions WHERE log_id=l.log_id),l.kind,l.repos,l.revision,l.evidence,l.retired,l.override_reason
 FROM sessions s JOIN lifecycle l ON s.incarnation=l.token WHERE s.id=?`, id).
		Scan(&token, &v.LogID, &v.Through, &v.Kind, &repos, &v.Revision, &body, &v.Retired, &v.Override)
	if errors.Is(err, sql.ErrNoRows) {
		return Lifecycle{}, "", nil
	}
	if err != nil {
		return v, "", err
	}
	v.Repos = SplitRepos(repos)
	if body != "" {
		err = json.Unmarshal([]byte(body), &v.Evidence)
	}
	return v, token, err
}

func (d *DB) Lifecycle(id string) (Lifecycle, error) {
	v, token, err := lifecycle(d.sql, id)
	if err != nil || v.Kind != Project {
		return v, err
	}
	rows, err := d.sql.Query(`SELECT group_id,service,owner FROM handoff_acceptances WHERE project=? AND revision=? ORDER BY group_id,service`, token, v.Revision)
	if err != nil {
		return v, err
	}
	defer rows.Close()
	for rows.Next() {
		var g, s, o string
		if err := rows.Scan(&g, &s, &o); err != nil {
			return v, err
		}
		v.Approvals = append(v.Approvals, g+"/"+s+"@"+o)
	}
	return v, rows.Err()
}

// lifecycleSubject returns an active session with its current effective repository set.
// Dynamic all-tracked grants are unsuitable for a fixed project boundary.
func lifecycleSubject(q querier, id string) (Session, string, []string, error) {
	var s Session
	var token string
	s.ID = id
	err := q.QueryRow(`SELECT root_id,scope,mode,repo,agent,incarnation FROM sessions WHERE id=? AND archived=0`, id).
		Scan(&s.RootID, &s.Scope, &s.Mode, &s.Repo, &s.Agent, &token)
	if err != nil {
		return s, "", nil, fmt.Errorf("active session required: %w", err)
	}
	root := s.RootID
	if root == "" {
		root = id
	}
	var all bool
	if err := q.QueryRow(`SELECT all_repos FROM coordinator_grant_state g JOIN sessions s ON g.coordinator_id=s.id
 WHERE s.id=? AND s.archived=0 AND g.initialized=1`, root).Scan(&all); err != nil {
		return s, "", nil, err
	}
	rows, err := q.Query(`SELECT name FROM repos WHERE ? OR name IN
 (SELECT repo FROM coordinator_repo_grants WHERE coordinator_id=?) ORDER BY name`, all, root)
	if err != nil {
		return s, "", nil, err
	}
	defer rows.Close()
	var repos []string
	for rows.Next() {
		var repo string
		if err := rows.Scan(&repo); err != nil {
			return s, "", nil, err
		}
		if s.IsRoot() || slices.Contains(SplitRepos(s.Repo), repo) {
			repos = append(repos, repo)
		}
	}
	if err := rows.Err(); err != nil {
		return s, "", nil, err
	}

	return s, token, repos, nil
}

func (d *DB) Enroll(id, kind string) error {
	return d.writeTx(func(q querier) error {
		s, token, repos, err := lifecycleSubject(q, id)
		if err != nil {
			return err
		}
		if (s.IsRoot() && s.Role() != RoleCoordinator) || (!s.IsRoot() && s.Role() != RoleAgent) {
			return errors.New("ordinary workgroup or member required")
		}
		switch kind {
		case Reviewer, Operator:
		case Project:
			var all bool
			if err := q.QueryRow("SELECT all_repos FROM coordinator_grant_state WHERE coordinator_id=?", id).Scan(&all); err != nil {
				return err
			}
			if all || !s.IsRoot() || len(repos) == 0 {
				return errors.New("project requires a workgroup with fixed nonempty grants")
			}
			rows, err := q.Query("SELECT repo FROM sessions WHERE root_id=?", id)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var r string
				if err := rows.Scan(&r); err != nil {
					return err
				}
				for _, name := range SplitRepos(r) {
					if !slices.Contains(repos, name) {
						return errors.New("member outside project scope")
					}
				}
			}
			if err := rows.Err(); err != nil {
				return err
			}
		default:
			return errors.New("unknown lifecycle type")
		}
		_, err = q.Exec("INSERT INTO lifecycle(log_id,token,kind,repos,revision) VALUES(?,?,?,?,?)", newIncarnation(), token, kind, JoinRepos(repos), newIncarnation())
		return err
	})
}

var serviceID = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}$`)
var commitID = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

func ownerToken(q querier, r Rule, project string) (string, error) {
	s, token, repos, err := lifecycleSubject(q, r.Owner)
	if err != nil {
		return "", err
	}
	v, _, err := lifecycle(q, r.Owner)
	if err != nil {
		return "", err
	}
	if v.Kind != Operator || project != "" && (s.ID == project || s.RootID == project) || !slices.Contains(repos, r.Repo) {
		return "", errors.New("independent enrolled owner with repository grant required")
	}
	return token, nil
}

// ReplaceRegistry pins each owner to the current incarnation. Replacing even
// identical rules requires a fresh publication and new acceptances (ABA safe).
func (d *DB) ReplaceRegistry(rules []Rule) error {
	if len(rules) == 0 || len(rules) > 256 {
		return errors.New("expected 1..256 service rules")
	}
	return d.writeTx(func(q querier) error {
		if _, err := q.Exec("DELETE FROM service_rules"); err != nil {
			return err
		}
		owners := map[[2]string]string{}
		for i, r := range rules {
			key := [2]string{r.Group, r.Service}
			if old := owners[key]; old != "" && old != r.Owner {
				return errors.New("conflicting service owner")
			}
			owners[key] = r.Owner
			if _, err := path.Match(r.Pattern, ""); err != nil || r.Pattern == "" || len(r.Pattern) > 256 || !serviceID.MatchString(r.Group) || !serviceID.MatchString(r.Service) {
				return errors.New("invalid group, service or path glob")
			}
			token, err := ownerToken(q, r, "")
			if err != nil {
				return err
			}
			if _, err = q.Exec("INSERT INTO service_rules VALUES(?,?,?,?,?,?,?)", i, r.Repo, r.Pattern, r.Service, r.Group, r.Owner, token); err != nil {
				return err
			}
		}
		_, err := q.Exec(`DELETE FROM handoff_acceptances WHERE project IN (SELECT token FROM lifecycle WHERE retired=0);
 UPDATE lifecycle SET revision=lower(hex(randomblob(16))),evidence='' WHERE retired=0 AND kind='living-project'`)
		return err
	})
}

func registry(q querier) ([]Rule, []string, error) {
	rows, err := q.Query("SELECT repo,pattern,service,group_id,owner,token FROM service_rules ORDER BY ordinal")
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var rules []Rule
	var tokens []string
	for rows.Next() {
		var r Rule
		var t string
		if err := rows.Scan(&r.Repo, &r.Pattern, &r.Service, &r.Group, &r.Owner, &t); err != nil {
			return nil, nil, err
		}
		rules = append(rules, r)
		tokens = append(tokens, t)
	}
	return rules, tokens, rows.Err()
}

func (d *DB) Registry() ([]Rule, error) { rules, _, err := registry(d.sql); return rules, err }

// affected intentionally includes every service in every granted repository.
// Patterns support routing, never a caller-supplied reduction of retirement scope.
func affected(q querier, id string, v Lifecycle) (map[Rule]string, error) {
	_, _, repos, err := lifecycleSubject(q, id)
	if err != nil || !slices.Equal(repos, v.Repos) || len(repos) == 0 {
		return nil, errors.New("project scope changed or inactive")
	}
	rules, tokens, err := registry(q)
	if err != nil {
		return nil, err
	}
	result := map[Rule]string{}
	for _, repo := range repos {
		found := false
		for i, r := range rules {
			if r.Repo != repo {
				continue
			}
			found = true
			token, err := ownerToken(q, r, id)
			if err != nil || tokens[i] != token {
				return nil, errors.New("inactive or replaced service owner")
			}
			result[r] = token
		}
		if !found {
			return nil, fmt.Errorf("no service rules for %s", repo)
		}
	}
	return result, nil
}

func validText(x string) bool { return strings.TrimSpace(x) != "" && len(x) <= 1024 }

func (d *DB) Publish(id, expected string, e Evidence) error {
	return d.writeTx(func(q querier) error {
		v, token, err := lifecycle(q, id)
		if err != nil {
			return err
		}
		if v.Kind != Project || v.Retired || v.Revision != expected {
			return errors.New("current active project revision required")
		}
		if _, err := affected(q, id, v); err != nil {
			return err
		}
		for _, refs := range []map[string]string{e.Artifacts, e.Changes} {
			if len(refs) != len(v.Repos) {
				return errors.New("exact project scope required")
			}
			for _, repo := range v.Repos {
				if !commitID.MatchString(refs[repo]) || strings.Trim(refs[repo], "0") == "" {
					return errors.New("full artifact and change commits required for each repository")
				}
			}
		}
		if e.Through != v.Through {
			return errors.New("decision log has changed")
		}
		for _, ref := range []string{e.Attribution, e.Curated, e.FullLog, e.MergedDocs, e.Runbooks, e.Alerts, e.Dashboards, e.FollowUps} {
			if !validText(ref) {
				return errors.New("decision views and attribution, merged docs, runbooks, alerts, dashboards and transferred follow-ups required")
			}
		}
		body, err := json.Marshal(e)
		if err != nil {
			return err
		}
		revision := fmt.Sprintf("%x", sha256.Sum256(append([]byte(newIncarnation()), body...)))
		if _, err = q.Exec("INSERT INTO handoff_versions VALUES(?,?,?,?)", revision, v.LogID, string(body), Now()); err != nil {
			return err
		}
		if _, err = q.Exec("DELETE FROM handoff_acceptances WHERE project=?", token); err != nil {
			return err
		}
		_, err = q.Exec("UPDATE lifecycle SET evidence=?,revision=? WHERE token=?", string(body), revision, token)
		return err
	})
}

// AcceptHandoff is called only with the authenticated session RPC subject.
// The sole action accepts BOTH artifacts and changes at this exact revision.
func (d *DB) AcceptHandoff(subjectID, project, group, service, revision string) error {
	return d.writeTx(func(q querier) error {
		v, token, err := lifecycle(q, project)
		if err != nil {
			return err
		}
		if v.Kind != Project || v.Retired || v.Evidence == nil || v.Evidence.Through != v.Through || revision != v.Revision {
			return errors.New("no such pending handoff")
		}
		rules, err := affected(q, project, v)
		if err != nil {
			return err
		}
		for r, owner := range rules {
			if r.Group == group && r.Service == service && r.Owner == subjectID {
				_, err = q.Exec(`INSERT OR IGNORE INTO handoff_acceptances VALUES(?,?,?,?,?,?,?)`, token, revision, service, group, subjectID, owner, Now())
				return err
			}
		}
		return errors.New("owner not assigned")
	})
}

func retireProject(q querier, id string, override *RetirementOverride) error {
	v, token, err := lifecycle(q, id)
	if err != nil {
		return err
	}
	if v.Kind != Project || v.Retired {
		if override != nil {
			return errors.New("active project required")
		}
		return nil
	}
	reason := ""
	if override != nil {
		if override.Revision != v.Revision || !validText(override.Reason) {
			return errors.New("override needs current project revision and reason")
		}
		reason = override.Reason
		if _, err := q.Exec("INSERT INTO retirement_overrides VALUES(?,?,?,?)", v.LogID, v.Revision, reason, Now()); err != nil {
			return err
		}
	} else {
		if v.Evidence == nil || v.Evidence.Through != v.Through {
			return errors.New("project handoff required")
		}
		rules, err := affected(q, id, v)
		if err != nil {
			return err
		}
		for r, owner := range rules {
			var ok bool
			err := q.QueryRow(`SELECT EXISTS(SELECT 1 FROM handoff_acceptances WHERE project=? AND revision=? AND service=? AND group_id=? AND owner=? AND token=?)`, token, v.Revision, r.Service, r.Group, r.Owner, owner).Scan(&ok)
			if err != nil {
				return err
			}
			if !ok {
				return errors.New("project requires all affected owners to accept artifacts and changes")
			}
		}
	}
	_, err = q.Exec("UPDATE lifecycle SET retired=1,override_reason=? WHERE token=?", reason, token)
	return err
}

func (d *DB) OverrideRetirement(id string, o RetirementOverride) error {
	return d.archiveWithPolicy(id, true, Now(), &o)
}

func (d *DB) LifecycleKind(id string) (string, error) {
	var kind string
	err := d.sql.QueryRow("SELECT kind FROM lifecycle JOIN sessions ON token=incarnation WHERE id=?", id).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return kind, err
}

// CheckProjectRepo runs before any removal of the repo's files or its home.
func (d *DB) CheckProjectRepo(name string) error {
	var used bool
	err := d.sql.QueryRow(`SELECT EXISTS(SELECT 1 FROM coordinator_repo_grants g JOIN sessions s ON s.id=g.coordinator_id
 JOIN lifecycle l ON l.token=s.incarnation WHERE l.kind='living-project' AND g.repo=?)`, name).Scan(&used)
	if err != nil {
		return err
	}
	if used {
		return errors.New("repository in fixed project scope")
	}
	return nil
}

// MatchService is advisory. A path cannot narrow the retirement check.
func (d *DB) MatchService(repo, file string) (Rule, error) {
	rules, err := d.Registry()
	if err != nil {
		return Rule{}, err
	}
	if file == "" || file == "." || file == ".." || strings.HasPrefix(file, "../") || path.IsAbs(file) || path.Clean(file) != file {
		return Rule{}, errors.New("repository-relative path required")
	}
	for i := len(rules) - 1; i >= 0; i-- {
		r := rules[i]
		match, err := path.Match(r.Pattern, file)
		if err != nil {
			return Rule{}, err
		}
		if r.Repo == repo && (r.Pattern == "*" || match) {
			return r, nil
		}
	}
	return Rule{}, errors.New("no matching service")
}

func (d *DB) Withdraw(id, expected string) error {
	return d.writeTx(func(q querier) error {
		v, token, err := lifecycle(q, id)
		if err != nil {
			return err
		}
		if v.Kind != Project || v.Retired || v.Revision != expected {
			return errors.New("current project revision required")
		}
		if _, err = q.Exec("DELETE FROM handoff_acceptances WHERE project=?", token); err != nil {
			return err
		}
		_, err = q.Exec("UPDATE lifecycle SET evidence='',revision=? WHERE token=?", newIncarnation(), token)
		return err
	})
}
