package store

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
)

// Impact is the host's complete attestation for this revision. Grants only
// bound the repositories a manifest may name. They never select reviewers.
type Impact struct {
	Paths       []ChangedPath `json:"paths"`
	Obligations []Obligation  `json:"obligations,omitempty"`
	UseOnly     bool          `json:"useOnly"`
}

type ChangedPath struct {
	Repo     string `json:"repo"`
	Kind     string `json:"kind"`
	Path     string `json:"path"`
	Previous string `json:"previous,omitempty"`
}

// An obligation adds a service even when no owned file was edited.
type Obligation struct {
	Kind    string `json:"kind"`
	Group   string `json:"group"`
	Service string `json:"service"`
}

type PullRequest struct {
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	Head   string `json:"head"`
}

func matchRule(rules []Rule, repo, file string) (Rule, error) {
	if file == "" || file == "." || file == ".." || strings.HasPrefix(file, "../") || path.IsAbs(file) || path.Clean(file) != file || strings.ContainsAny(file, "\\\x00\r\n") {
		return Rule{}, errors.New("canonical repository-relative path required")
	}
	for i := len(rules) - 1; i >= 0; i-- {
		r := rules[i]
		if r.Repo != repo {
			continue
		}
		match, err := path.Match(r.Pattern, file)
		if err != nil {
			return Rule{}, err
		}
		if r.Pattern == "*" || match {
			return r, nil
		}
	}
	return Rule{}, fmt.Errorf("unresolved service boundary for %s/%s", repo, file)
}

// Resolve both sides before deduplicating. A use match can never cancel a
// change match. Rules for use deliberately have no owner binding.
func (m Impact) resolve(scope []string, rules []Rule) (map[Rule]bool, map[string]bool, error) {
	if len(m.Paths) == 0 {
		return nil, nil, errors.New("complete nonempty path manifest required")
	}
	changed := map[Rule]bool{}
	touched := map[string]bool{}
	for _, p := range m.Paths {
		if !slices.Contains(scope, p.Repo) {
			return nil, nil, errors.New("path outside project scope")
		}
		touched[p.Repo] = true
		files := []string{p.Path}
		switch p.Kind {
		case "rename":
			if p.Path == p.Previous {
				return nil, nil, errors.New("identical rename endpoints")
			}
			files = append(files, p.Previous)
		case "add", "edit", "delete":
			if p.Previous != "" {
				return nil, nil, errors.New("unexpected previous path")
			}
		default:
			return nil, nil, errors.New("invalid path operation")
		}
		for _, file := range files {
			r, err := matchRule(rules, p.Repo, file)
			if err != nil {
				return nil, nil, err
			}
			if r.Boundary != "use" {
				changed[r] = true
			}
		}
	}
	for _, o := range m.Obligations {
		if o.Kind != "creation" && o.Kind != "posture" {
			return nil, nil, errors.New("invalid operational obligation")
		}
		found := false
		for _, r := range rules {
			if r.Boundary != "use" && r.Group == o.Group && r.Service == o.Service {
				changed[r] = true
				found = true
			}
		}
		if !found {
			return nil, nil, errors.New("unknown operational service")
		}
	}
	if m.UseOnly != (len(changed) == 0) {
		return nil, nil, errors.New("useOnly declaration disagrees with resolved impact")
	}
	return changed, touched, nil
}

func affected(q querier, id string, v Lifecycle, m Impact) (map[Rule]string, map[string]bool, error) {
	_, _, repos, err := lifecycleSubject(q, id)
	if err != nil || !slices.Equal(repos, v.Repos) || len(repos) == 0 {
		return nil, nil, errors.New("project scope changed or inactive")
	}
	rules, tokens, err := registry(q)
	if err != nil {
		return nil, nil, err
	}
	changed, touched, err := m.resolve(repos, rules)
	if err != nil {
		return nil, nil, err
	}
	owners := map[Rule]string{}
	for i, r := range rules {
		if !changed[r] {
			continue
		}
		token, err := ownerToken(q, r, id)
		if err != nil || tokens[i] != token {
			return nil, nil, errors.New("inactive or replaced service owner")
		}
		owners[r] = token
	}
	return owners, touched, nil
}

func fullCommit(sha string) bool { return commitID.MatchString(sha) && strings.Trim(sha, "0") != "" }

// The proposal tier is attested by the host. It cannot change impact or
// exempt a changed boundary from PR review and handoff.
func (e Evidence) requiredActions() []string {
	if e.Impact.UseOnly {
		return nil
	}
	if e.Tier == "none" {
		return []string{"pr", "handoff"}
	}
	return []string{"spec", "pr", "handoff"}
}

func (e Evidence) validate(touched map[string]bool) error {
	switch e.Tier {
	case "none":
		if e.Stage == "spec" || e.Spec != "" {
			return errors.New("routine work cannot carry a proposal receipt")
		}
	case "one-page", "unified", "":
	// Omission never relaxes the proposal check for changed services.
	default:
		return errors.New("unknown proposal tier")
	}
	switch e.Stage {
	case "spec", "pr", "handoff":
	default:
		return errors.New("expected stage spec, pr or handoff")
	}
	if e.Impact.UseOnly {
		if e.Stage != "handoff" || e.Spec != "" || len(e.PRs) != 0 {
			return errors.New("use-only needs only final change evidence")
		}
	} else {
		if e.Tier != "none" && !fullCommit(e.Spec) {
			return errors.New("exact proposal commit required")
		}
		if e.Stage == "spec" {
			if len(e.PRs) > 0 {
				return errors.New("publish PRs at the pr stage")
			}
		} else {
			seen := map[string]bool{}
			unique := map[string]bool{}
			for _, pr := range e.PRs {
				key := fmt.Sprintf("%s#%d", pr.Repo, pr.Number)
				if !touched[pr.Repo] || pr.Number < 1 || !fullCommit(pr.Head) || unique[key] {
					return errors.New("invalid or duplicate PR head")
				}
				seen[pr.Repo] = true
				unique[key] = true
			}
			if len(seen) != len(touched) {
				return errors.New("exact PR heads required for touched repositories")
			}
		}
	}
	if e.Stage != "handoff" {
		if len(e.Changes) != 0 || len(e.Artifacts) != 0 {
			return errors.New("final commits belong to handoff")
		}
		return nil
	}
	if len(e.Changes) != len(touched) {
		return errors.New("exact touched repository set required")
	}
	for repo := range touched {
		if !fullCommit(e.Changes[repo]) {
			return errors.New("full change commit required")
		}
	}
	if e.Impact.UseOnly {
		return nil
	}
	if len(e.Artifacts) != len(touched) {
		return errors.New("exact artifact scope required")
	}
	for repo := range touched {
		if !fullCommit(e.Artifacts[repo]) {
			return errors.New("full artifact commit required")
		}
	}
	for _, ref := range []string{e.Attribution, e.Curated, e.FullLog, e.MergedDocs, e.Runbooks, e.Alerts, e.Dashboards, e.FollowUps} {
		if !validText(ref) {
			return errors.New("decision views and attribution, merged docs, runbooks, alerts, dashboards and transferred follow-ups required")
		}
	}
	return nil
}
