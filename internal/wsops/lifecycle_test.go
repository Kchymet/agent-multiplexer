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
		store.Project:  {"Lightweight one-page template", "Unified URD/spec template", "flow runner", "skips only the spec receipt", "Curated decisions", "Complete decision log", "attribution", "reversals", "alerts AND dashboards", "artifacts", "changes"},
		store.Operator: {"accept-handoff", "withhold", "runbooks", "flow-aligned", "DORA", "own KB", "independent review"},
		store.Reviewer: {"SHA", "review", "policy"},
	} {
		guide := coordinatorGuideWithTemplate(s, lifecycleGuide(kind))
		for _, term := range terms {
			if !strings.Contains(strings.ToLower(guide), strings.ToLower(term)) {
				t.Errorf("%s missing %q", kind, term)
			}
		}
		if kind == store.Project && (strings.Count(guide, "Complete decision log") != 2 || strings.Count(guide, "Curated decisions") != 2) {
			t.Fatal("both templates must carry both decision views")
		}
		if strings.Contains(guide, completionSection(s)) {
			t.Fatal("ordinary completion advice retained")
		}
	}
}
