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

// The listing shows links and points at the full view; inbox show <item>
// prints the whole detail (past 1000 runes), suggestion and references,
// active or closed, from the same model.
func TestInboxItemFullDetailAndLinks(t *testing.T) {
	long := strings.Repeat("word ", 300) + "\nsecond paragraph\x1b[2J " + strings.Repeat("more ", 150) + "TAILMARK"
	it := queue.InboxItem{ID: "it-0000000e", Kind: items.KindRisk, State: items.StateOpen, Title: "Long one", Source: "m1", Workgroup: "wgA",
		OriginArchived: true, Detail: long, Suggest: "do the thing", PRs: []string{"r#9"}, Links: []string{"https://x.test/a", "https://x.test/b"}}
	if len([]rune(long)) <= 1000 {
		t.Fatal("fixture too short")
	}
	o := queue.Overview{Items: []queue.InboxItem{it}, Inbox: queue.CountInbox([]queue.InboxItem{it}),
		Closed: []queue.InboxItem{{ID: "it-0000000f", Kind: items.KindFYI, State: items.StateDone, Title: "Old note", Source: "m2"}}}

	var list bytes.Buffer
	renderInboxItems(&list, o, time.Now())
	for _, want := range []string{"link: https://x.test/a", "link: https://x.test/b", "pr: r#9", "amux inbox show it-0000000e"} {
		if !strings.Contains(list.String(), want) {
			t.Errorf("listing missing %q:\n%s", want, list.String())
		}
	}
	if strings.Contains(list.String(), "TAILMARK") {
		t.Error("the listing is not a summary")
	}

	got, ok := findInboxItem(o, "it-0000000e")
	if !ok {
		t.Fatal("item not found")
	}
	var full bytes.Buffer
	renderInboxItemFull(&full, got, time.Now())
	for _, want := range []string{"TAILMARK", "second paragraph", "suggested:", "do the thing", "pr: r#9", "link: https://x.test/b",
		"wgA/m1 [archived]", "amux inbox ack|resolve|dismiss it-0000000e"} {
		if !strings.Contains(full.String(), want) {
			t.Errorf("full view missing %q:\n%s", want, full.String())
		}
	}
	if strings.Contains(full.String(), "\x1b") {
		t.Error("the full view passed a control sequence through")
	}
	if _, ok := findInboxItem(o, "it-0000000f"); !ok {
		t.Error("a closed item is not found by show")
	}
	if !isItemID("it-0000000e") || isItemID("q-abcdefghij") || isItemID("d-abcdefghij") {
		t.Error("show would route a question entry to the item view (or the reverse)")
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

func TestDecisionPromptAndIDs(t *testing.T) {
	d := &items.Decision{Question: "Publish?", Options: []items.Option{{Label: "Yes", Description: "Deploy"}, {Label: "No"}}, Recommend: "No", FreeText: true}
	it := queue.NewInboxItem(items.Item{Kind: items.KindDecisionNeeded, ID: "it-12345678", State: items.StateOpen, Title: "Draft", Decision: d, Raised: 2, Detail: "Context", Links: []string{"https://example.org"}}, 0)
	if it.Entry == queue.EntryID(queue.KindDecision, it.ID) {
		t.Fatal("stale entry")
	}
	for _, id := range []string{it.ID, it.Entry} {
		o := queue.Overview{Items: []queue.InboxItem{it}}
		if _, err := openDecision(o, id); err == nil || interactiveDecision(o) {
			t.Fatal("default enabled interactive decision")
		}
		o.ActionableDecisions = true
		got, err := openDecision(o, id)
		if err != nil || got.Entry != it.Entry {
			t.Fatal(id, got)
		}
	}
	var b strings.Builder
	renderInboxItemFull(&b, it, time.Now())
	s := b.String()
	if !strings.Contains(s, "Publish?") || strings.Index(s, "Publish?") > strings.Index(s, "Context") || !strings.Contains(s, "No (recommended)") || !strings.Contains(s, "https://example.org") {
		t.Fatal(s)
	}
	for in, want := range map[string]string{"1": "Yes", "": "No", "hold until June": "hold until June"} {
		got, err := decisionPrompt(strings.NewReader(in+"\n"), &b, d)
		if err != nil || got != want {
			t.Fatal(got, err)
		}
	}
}

func TestOrphanListingSuggestsBothActions(t *testing.T) {
	o := inboxTestOverview()
	o.Items[1].Orphaned = true
	o.Items[1].Suggest = "ask the new team"
	var buf bytes.Buffer
	renderOrphans(&buf, o)
	for _, want := range []string{"[orphaned]", "ask the new team", "--handoff <id>", "--withdraw", "1 orphaned"} {
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("missing %s in %s", want, buf.String())
		}
	}
	if strings.Contains(buf.String(), "Pick a DB") {
		t.Fatal("live item in cleanup")
	}
}

func TestOrphanDecisionListingAndPrompt(t *testing.T) {
	o := inboxTestOverview()
	o.ActionableDecisions = true
	live := o.Items[0]
	o.Items = o.Items[:1]
	for _, it := range []items.Item{
		{ID: "it-00000011", Title: "Local ask", Source: "m", Workgroup: "g", Recipient: "g", State: items.StateAcknowledged},
		{ID: "it-00000012", Title: "Global ask", Source: "old", Recipient: items.GlobalInbox(), State: items.StateOpen},
	} {
		it.Kind = items.KindDecisionNeeded
		it.Orphaned = true
		v := queue.NewInboxItem(it, 0)
		if v.Entry != "" {
			t.Errorf("orphan entry %s", v.Entry)
		}
		o.Items = append(o.Items, v)
		for _, id := range []string{it.ID, queue.DecisionID(it)} {
			if _, err := openDecision(o, id); err == nil {
				t.Errorf("prompt allowed for %s", id)
			}
		}
		// Older daemons may still supply an entry for an orphan.
		v.Entry = queue.DecisionID(it)
		for _, id := range []string{v.ID, v.Entry} {
			if _, err := openDecision(queue.Overview{ActionableDecisions: true, Items: []queue.InboxItem{v}}, id); err == nil || !strings.Contains(err.Error(), "amux inbox orphans") {
				t.Errorf("%s: %v", id, err)
			}
		}
	}
	o.Inbox = queue.CountInbox(o.Items)
	var b bytes.Buffer
	renderQueue(&b, o)
	out := b.String()
	for _, s := range []string{"1 pending question(s)", live.Title, "Local ask", "Global ask", "[acknowledged]", "decision_needed (2)", "2 orphaned: amux inbox orphans", "amux inbox answer " + live.Entry} {
		if strings.Count(out, s) != 1 {
			t.Errorf("expected %q once in %s", s, out)
		}
	}
	if strings.Count(out, "amux inbox answer ") != 1 || strings.Count(out, "[orphaned]") != 2 {
		t.Error(out)
	}
	for _, id := range []string{live.ID, live.Entry} {
		if got, err := openDecision(o, id); err != nil || got.Entry != live.Entry {
			t.Errorf("live %s: %+v %v", id, got, err)
		}
	}
}
