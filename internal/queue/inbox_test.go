package queue

import (
	"testing"

	"amux/internal/items"
)

func TestInboxCountsEqualListedPerKind(t *testing.T) {
	var list []InboxItem
	n := 0
	for i, k := range items.Kinds() {
		for j := 0; j <= i; j++ { // a different count per kind
			state := items.StateOpen
			if j%2 == 1 {
				state = items.StateAcknowledged
			}
			n++
			list = append(list, NewInboxItem(items.Item{ID: "it-" + string(rune('a'+n)), Kind: k, State: state, Title: k, Updated: int64(n)}, 0))
		}
	}
	list[0].OriginArchived = true
	c := CountInbox(list)
	if c.Total() != len(list) {
		t.Fatalf("total %d, listed %d", c.Total(), len(list))
	}
	groups := InboxGroups(list, false)
	if len(groups) != len(items.Kinds()) {
		t.Fatalf("groups = %+v", groups)
	}
	for i, g := range groups {
		if g.Kind != items.Kinds()[i] {
			t.Errorf("group %d is %s, want %s (kind order)", i, g.Kind, items.Kinds()[i])
		}
		if c.ByKind[g.Kind] != len(g.Items) {
			t.Errorf("%s: counted %d, listed %d", g.Kind, c.ByKind[g.Kind], len(g.Items))
		}
		for j := 1; j < len(g.Items); j++ {
			if g.Items[j-1].Updated < g.Items[j].Updated {
				t.Errorf("%s not newest first: %+v", g.Kind, g.Items)
			}
		}
	}
	if c.Acknowledged == 0 || c.Open+c.Acknowledged != len(list) || c.ArchivedOrigin != 1 {
		t.Errorf("counts = %+v", c)
	}
	// The TUI's section leaves decisions out (they are questions), and lists
	// every other counted item.
	rest := Flatten(InboxGroups(list, true))
	if len(rest) != c.Total()-c.ByKind[items.KindDecisionNeeded] {
		t.Errorf("non-decision rows %d, want %d", len(rest), c.Total()-c.ByKind[items.KindDecisionNeeded])
	}
	for _, it := range rest {
		if it.Kind == items.KindDecisionNeeded {
			t.Errorf("decision in the non-decision section: %+v", it)
		}
	}
}

func TestArchivedBacklogAndLabels(t *testing.T) {
	list := []InboxItem{
		{ID: "it-1", Kind: items.KindFYI, State: items.StateOpen, Source: "m1", Workgroup: "wg", WorkgroupTitle: "Billing", OriginArchived: true},
		{ID: "it-2", Kind: items.KindRisk, State: items.StateAcknowledged, Source: "wg", Workgroup: "wg", OriginArchived: true},
		{ID: "it-3", Kind: items.KindFollowUp, State: items.StateOpen, Source: "solo", OriginGone: true},
		{ID: "it-4", Kind: items.KindFollowUp, State: items.StateOpen, Source: "m9", Workgroup: "live"},
	}
	if got := ArchivedBacklog(list); len(got) != 3 {
		t.Fatalf("backlog = %+v", got)
	}
	if got := ArchivedBacklog(list, items.KindRisk); len(got) != 1 || got[0].ID != "it-2" {
		t.Fatalf("risk backlog = %+v", got)
	}
	if got := list[0].From(); got != "Billing/m1 [archived]" {
		t.Errorf("member label = %q", got)
	}
	if got := list[1].From(); got != "wg [archived]" { // coordinator-raised: its own workgroup
		t.Errorf("coordinator label = %q", got)
	}
	if got := list[2].From(); got != "solo [gone]" {
		t.Errorf("gone label = %q", got)
	}
	if got := KindSummary(ArchivedBacklog(list)); got != "1 follow_up, 1 risk, 1 fyi" {
		t.Errorf("summary = %q", got)
	}
	if NewInboxItem(items.Item{ID: "it-00000001", Kind: items.KindDecisionNeeded}, 0).Entry != EntryID(KindDecision, "it-00000001") {
		t.Error("a decision item does not name its question entry")
	}
}
