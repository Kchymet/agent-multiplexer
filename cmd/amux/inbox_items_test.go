package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"amux/internal/items"
	"amux/internal/queue"
)

func inboxTestOverview() queue.Overview {
	list := []queue.InboxItem{
		queue.NewInboxItem(items.Item{ID: "it-0000000a", Kind: items.KindDecisionNeeded, State: items.StateOpen, Title: "Pick a DB", Source: "wg1", Workgroup: "wg1"}, 0),
		{ID: "it-0000000b", Kind: items.KindFYI, State: items.StateOpen, Title: "Docs moved", Source: "m1", Workgroup: "wgA", OriginArchived: true},
		{ID: "it-0000000c", Kind: items.KindFollowUp, State: items.StateAcknowledged, Title: "Add tests", Source: "wgA", Workgroup: "wgA", OriginArchived: true},
		{ID: "it-0000000d", Kind: items.KindRisk, State: items.StateOpen, Title: "Flaky CI", Source: "wg1", Workgroup: "wg1"},
	}
	return queue.Overview{Items: list, Inbox: queue.CountInbox(list),
		Entries: []queue.Entry{{ID: list[0].Entry, Kind: queue.KindDecision, Item: "it-0000000a", Session: "wg1", Title: "Pick a DB"}},
		Counts:  queue.Counts{Total: 1}}
}

func recordItemStates(t *testing.T) *[][2]string {
	t.Helper()
	var got [][2]string
	old := inboxItemState
	inboxItemState = func(id, verb, note string) error {
		got = append(got, [2]string{id, verb})
		return nil
	}
	t.Cleanup(func() { inboxItemState = old })
	return &got
}

func TestCloseArchivedNeedsConfirmation(t *testing.T) {
	o := inboxTestOverview()
	cases := []struct {
		name        string
		yes, dry    bool
		interactive bool
		input       string
		kinds       []string
		wantClosed  []string
		wantErr     bool
	}{
		{name: "declined", interactive: true, input: "n\n"},
		{name: "empty answer declines", interactive: true, input: "\n"},
		{name: "confirmed", interactive: true, input: "y\n", wantClosed: []string{"it-0000000c", "it-0000000b"}},
		{name: "not a terminal refuses", input: "y\n", wantErr: true},
		{name: "yes skips the question", yes: true, wantClosed: []string{"it-0000000c", "it-0000000b"}},
		{name: "dry run changes nothing", yes: true, dry: true},
		{name: "kind filter", yes: true, kinds: []string{items.KindFYI}, wantClosed: []string{"it-0000000b"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := recordItemStates(t)
			var w bytes.Buffer
			err := closeArchived(o, c.kinds, c.yes, c.dry, strings.NewReader(c.input), &w, c.interactive)
			if (err != nil) != c.wantErr {
				t.Fatalf("err = %v, want error %v\n%s", err, c.wantErr, w.String())
			}
			if len(*got) != len(c.wantClosed) {
				t.Fatalf("closed %v, want %v\n%s", *got, c.wantClosed, w.String())
			}
			for i, id := range c.wantClosed {
				if (*got)[i] != [2]string{id, items.VerbDone} {
					t.Errorf("close %d = %v, want %s done", i, (*got)[i], id)
				}
			}
			if !strings.Contains(w.String(), "from archived workgroups") {
				t.Errorf("nothing listed before acting:\n%s", w.String())
			}
			if strings.Contains(w.String(), "it-0000000d") || strings.Contains(w.String(), "it-0000000a") {
				t.Errorf("listed a live workgroup's item:\n%s", w.String())
			}
		})
	}
}

// inbox ls lists every counted item below the questions (decisions once, as
// questions); inbox items lists every kind with the same counts.
func TestInboxListingsShowEveryCountedItem(t *testing.T) {
	o := inboxTestOverview()
	var ls bytes.Buffer
	renderQueue(&ls, o)
	out := ls.String()
	for _, want := range []string{"global inbox: 3 open · 1 acknowledged", "Docs moved", "Add tests", "Flaky CI",
		"wgA/m1 [archived]", "[acknowledged]", "follow_up (1)", "risk (1)", "fyi (1)", "amux inbox close-archived"} {
		if !strings.Contains(out, want) {
			t.Errorf("inbox ls missing %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "Pick a DB") != 1 || strings.Contains(out, "decision_needed (") {
		t.Errorf("the decision is not listed exactly once, as a question:\n%s", out)
	}
	if strings.Index(out, "Pick a DB") > strings.Index(out, "follow_up (1)") {
		t.Errorf("items are not below the questions:\n%s", out)
	}

	var itemsOut bytes.Buffer
	renderInboxItems(&itemsOut, o, time.Now())
	for _, k := range items.Kinds() {
		if n := o.Inbox.ByKind[k]; n > 0 && !strings.Contains(itemsOut.String(), k+" (") {
			t.Errorf("inbox items missing the %s group:\n%s", k, itemsOut.String())
		}
	}
	if got := strings.Count(itemsOut.String(), "\n  it-"); got != o.Inbox.Total() {
		t.Errorf("inbox items listed %d, counted %d:\n%s", got, o.Inbox.Total(), itemsOut.String())
	}
}
