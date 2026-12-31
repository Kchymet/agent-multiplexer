package wsops

import (
	"strings"
	"testing"

	"amux/internal/store"
)

func TestLifecycleGuides(t *testing.T) {
	s := store.Session{ID: "group", Scope: store.ScopeWork, Agent: "codex"}
	if coordinatorGuide(s) != coordinatorGuideWithTemplate(s, lifecycleGuide("")) {
		t.Fatal("legacy template changed")
	}
	for kind, terms := range map[string][]string{
		store.Project:  {"Curated decisions", "Complete decision log", "attribution", "reversals", "alerts AND dashboards", "artifacts", "changes"},
		store.Operator: {"accept-handoff", "withhold", "runbooks"},
		store.Reviewer: {"SHA", "review", "policy"},
	} {
		guide := coordinatorGuideWithTemplate(s, lifecycleGuide(kind))
		for _, term := range terms {
			if !strings.Contains(strings.ToLower(guide), strings.ToLower(term)) {
				t.Errorf("%s missing %q", kind, term)
			}
		}
		if strings.Contains(guide, completionSection(s)) {
			t.Fatal("ordinary completion advice retained")
		}
	}
}
