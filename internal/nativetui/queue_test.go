package nativetui

import (
	"encoding/json"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"amux/internal/core"
	"amux/internal/daemon"
	"amux/internal/items"
	"amux/internal/queue"
)

func press(m *model, s string) tea.Cmd {
	var msg tea.KeyMsg
	switch s {
	case "enter":
		msg = tea.KeyMsg{Type: tea.KeyEnter}
	default:
		msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
	}
	_, cmd := m.Update(msg)
	return cmd
}

// itemStates returns the item state changes a spy client received.
func itemStates(c *reconnectClient) [][3]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out [][3]string
	for _, a := range c.actions {
		if a.Action == core.ActionItemState {
			out = append(out, [3]string{a.ID, a.Fields[core.ItemIDField], a.Fields[core.ItemStateField]})
		}
	}
	c.actions = nil
	return out
}

// The non-decision global inbox items are listed below the questions,
// grouped by kind, and every one is selectable and actionable.
func TestQueuePanelInboxItems(t *testing.T) {
	m := resourcesModel()
	spy := &reconnectClient{}
	m.client = spy
	m.h = 60
	m.Update(queueFrame(t, testOverview()))
	press(m, "i")
	out := ansi.Strip(m.renderQueue())
	for _, want := range []string{"Global inbox · 2 items", "+1 decision above", "risk (1)", "fyi (1)", "Flaky CI", "Docs moved",
		"Old work/m3 [archived]", "acknowledged", "1 from archived workgroups", "X close them all"} {
		if !strings.Contains(out, want) {
			t.Errorf("panel missing %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "Rewrite billing?") > strings.Index(out, "Global inbox") {
		t.Error("the inbox section is not below the questions")
	}
	if strings.Count(out, "Rewrite billing?") != 1 {
		t.Error("the decision is listed twice")
	}
	if strings.Contains(m.renderQueue(), "\x1b[2J") {
		t.Error("an item title's control sequence passed through")
	}
	// Rows: 3 entries, then risk (it-3), then fyi (it-2).
	if m.qp.rows() != 5 {
		t.Fatalf("rows = %d, want 5", m.qp.rows())
	}
	for i := 0; i < 4; i++ {
		press(m, "j")
	}
	it, ok := m.qp.selectedItem()
	if !ok || it.ID != "it-00000002" {
		t.Fatalf("selected %+v, want the fyi", it)
	}
	out = ansi.Strip(m.renderQueue())
	for _, want := range []string{"line two", "…", "pr: r#7", "link: https://x.test/a", "Enter detail", "a ack", "x resolve", "d dismiss"} {
		if !strings.Contains(out, want) {
			t.Errorf("selected item missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "line four") {
		t.Error("collapsed detail shows everything")
	}
	press(m, "enter")
	if out := ansi.Strip(m.renderQueue()); !strings.Contains(out, "line four") {
		t.Errorf("Enter did not show the full detail:\n%s", out)
	}

	// The actions are host item state changes on the global inbox.
	for _, c := range []struct{ key, verb string }{{"a", items.VerbAck}, {"x", items.VerbDone}, {"d", items.VerbDismiss}} {
		runSends(press(m, c.key))
		got := itemStates(spy)
		if len(got) != 1 || got[0] != [3]string{items.GlobalInbox(), "it-00000002", c.verb} {
			t.Errorf("%s sent %v", c.key, got)
		}
	}
	// a on an acknowledged item sends nothing.
	press(m, "k")
	if it, _ := m.qp.selectedItem(); it.ID != "it-00000003" {
		t.Fatalf("selected %+v", it)
	}
	runSends(press(m, "a"))
	if got := itemStates(spy); len(got) != 0 {
		t.Errorf("ack of an acknowledged item sent %v", got)
	}

	// A refresh that adds a question above keeps the selection on the item.
	ov := testOverview()
	ov.Entries = append([]queue.Entry{{ID: "q-0", Kind: queue.KindGoalInput, Session: "wg9", Title: "new"}}, ov.Entries...)
	m.Update(queueFrame(t, ov))
	if it, ok := m.qp.selectedItem(); !ok || it.ID != "it-00000003" {
		t.Fatalf("selection moved to %+v after a refresh", it)
	}
}

// X asks before closing the archived workgroups' items; only y closes, and
// it closes exactly the items it named.
func TestQueuePanelBulkCloseNeedsConfirmation(t *testing.T) {
	m := resourcesModel()
	spy := &reconnectClient{}
	m.client = spy
	m.Update(queueFrame(t, testOverview()))
	press(m, "i")

	runSends(press(m, "X"))
	if m.qp.confirm == nil || len(itemStates(spy)) != 0 {
		t.Fatal("X acted without confirmation")
	}
	if out := ansi.Strip(m.renderQueue()); !strings.Contains(out, "Close 1 item(s) from archived workgroups (1 fyi)?") {
		t.Errorf("no confirmation prompt:\n%s", out)
	}
	runSends(press(m, "n"))
	if m.qp.confirm != nil || len(itemStates(spy)) != 0 || !m.qp.open {
		t.Fatal("a non-y key did not cancel cleanly")
	}

	press(m, "X")
	runSends(press(m, "y"))
	got := itemStates(spy)
	if len(got) != 1 || got[0] != [3]string{items.GlobalInbox(), "it-00000002", items.VerbDone} {
		t.Fatalf("confirmed bulk close sent %v", got)
	}

	// Nothing archived: X says so and asks nothing.
	ov := testOverview()
	for i := range ov.Items {
		ov.Items[i].OriginArchived = false
	}
	m.Update(queueFrame(t, ov))
	press(m, "X")
	if m.qp.confirm != nil || !strings.Contains(m.status, "no items from archived") {
		t.Fatalf("X with no backlog: confirm=%v status=%q", m.qp.confirm, m.status)
	}
}

// A decision is listed once, as a question, labelled from its inbox item
// (workgroup name, archived marker) and resolvable with x.
func TestQueuePanelDecisionFromArchivedWorkgroup(t *testing.T) {
	m := resourcesModel()
	spy := &reconnectClient{}
	m.client = spy
	ov := testOverview()
	ov.Items[0].Workgroup, ov.Items[0].WorkgroupTitle, ov.Items[0].OriginArchived = "wgA", "Old work", true
	ov.Inbox = queue.CountInbox(ov.Items)
	m.Update(queueFrame(t, ov))
	press(m, "i")
	press(m, "j")
	press(m, "j")
	if e, _ := m.qp.selectedEntry(); e.Kind != queue.KindDecision {
		t.Fatalf("selected %+v, want the decision", e)
	}
	out := ansi.Strip(m.renderQueue())
	if !strings.Contains(out, "Old work/wg1 [archived]") || !strings.Contains(out, "x resolve") || strings.Count(out, "Rewrite billing?") != 1 {
		t.Errorf("decision not enriched (or listed twice):\n%s", out)
	}
	runSends(press(m, "x"))
	if got := itemStates(spy); len(got) != 1 || got[0] != [3]string{items.GlobalInbox(), "it-00000001", items.VerbDone} {
		t.Fatalf("x on a decision sent %v", got)
	}
	// The bulk close includes it, as a decision_needed item.
	press(m, "X")
	if !strings.Contains(ansi.Strip(m.renderQueue()), "1 decision_needed, 1 fyi") {
		t.Errorf("bulk prompt:\n%s", ansi.Strip(m.renderQueue()))
	}
}

// Enter shows an item's whole detail, past any old 1000-rune cut.
func TestQueuePanelFullDetailShowsTail(t *testing.T) {
	m := resourcesModel()
	m.h = 200
	list := testInboxItems()[1:2]
	list[0].Detail = strings.Repeat("word ", 700) + "TAILMARK"
	m.Update(queueFrame(t, queue.Overview{Items: list, Inbox: queue.CountInbox(list)}))
	press(m, "i")
	if strings.Contains(ansi.Strip(strings.Join(m.queueLayout(m.mainWidth(), m.paneRows()).body, "\n")), "TAILMARK") {
		t.Fatal("collapsed detail shows the tail")
	}
	press(m, "enter")
	if !strings.Contains(ansi.Strip(strings.Join(m.queueLayout(m.mainWidth(), m.paneRows()).body, "\n")), "TAILMARK") {
		t.Fatal("full detail lost the tail")
	}
}

// With no question at all, the inbox items still show (the bug: a count
// with nothing listed).
func TestQueuePanelInboxWithoutQuestions(t *testing.T) {
	m := resourcesModel()
	list := testInboxItems()[1:]
	m.Update(queueFrame(t, queue.Overview{Items: list, Inbox: queue.CountInbox(list)}))
	if line := ansi.Strip(m.queueSummaryLine()); !strings.Contains(line, "2 inbox") || strings.Contains(line, "question") {
		t.Errorf("summary line = %q", line)
	}
	press(m, "i")
	out := ansi.Strip(m.renderQueue())
	if strings.Contains(out, "nothing is waiting on you") || !strings.Contains(out, "Flaky CI") || !strings.Contains(out, "Docs moved") {
		t.Errorf("inbox items hidden without questions:\n%s", out)
	}
}

func queueFrame(t *testing.T, ov queue.Overview) frameMsg {
	t.Helper()
	b, err := json.Marshal(ov)
	if err != nil {
		t.Fatal(err)
	}
	return frameMsg{daemon.Frame{Data: &core.Data{Type: core.FrameData, Query: core.QueryQueue, OK: true, Rows: b}}}
}

func testInboxItems() []queue.InboxItem {
	return []queue.InboxItem{
		queue.NewInboxItem(items.Item{ID: "it-00000001", Kind: items.KindDecisionNeeded, State: items.StateOpen, Title: "Rewrite billing?", Source: "wg1", Workgroup: "wg1"}, 0),
		{ID: "it-00000002", Kind: items.KindFYI, State: items.StateOpen, Title: "Docs moved\x1b[2J", Detail: "line one\nline two\nline three\nline four",
			Source: "m3", Workgroup: "wgA", WorkgroupTitle: "Old work", OriginArchived: true, Updated: 1, PRs: []string{"r#7"}, Links: []string{"https://x.test/a"}},
		{ID: "it-00000003", Kind: items.KindRisk, State: items.StateAcknowledged, Title: "Flaky CI", Source: "wg1", Workgroup: "wg1", Updated: 2},
	}
}

func testOverview() queue.Overview {
	list := testInboxItems()
	return queue.Overview{
		Items: list,
		Inbox: queue.CountInbox(list),
		Entries: []queue.Entry{
			{ID: "p-1", Kind: queue.KindPermission, Session: "m1", Workgroup: "wg1", Title: "permission: Bash", Body: "rm -rf build"},
			{ID: "q-1", Kind: queue.KindQuestion, Session: "m2", Workgroup: "wg1", Title: "Which DB?\x1b[2J",
				Questions: []queue.Question{{Question: "Which DB?", Options: []queue.Option{{Label: "sqlite"}, {Label: "pg", Description: "server"}}}}},
			{ID: "d-1", Kind: queue.KindDecision, Session: "wg1", Item: "it-00000001", Title: "Rewrite billing?", Suggest: "new workgroup"},
		},
		Counts:  queue.Counts{Total: 3},
		Summary: queue.Summary{NeedsYou: 1, Running: 2},
	}
}

func TestQueuePanel(t *testing.T) {
	m := resourcesModel()
	m.Update(queueFrame(t, testOverview()))
	if m.qp.ov == nil || len(m.qp.ov.Entries) != 3 {
		t.Fatalf("queue not applied: %+v", m.qp)
	}
	if line := ansi.Strip(m.queueSummaryLine()); !strings.Contains(line, "3 questions") || !strings.Contains(line, "2 inbox") {
		t.Errorf("summary line = %q", line)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("i")})
	if !m.qp.open {
		t.Fatal("i did not open the queue panel")
	}
	out := ansi.Strip(m.renderQueue())
	for _, want := range []string{"Questions for you", "1 need you", "permission", "rm -rf build", "allow", "Rewrite billing?"} {
		if !strings.Contains(out, want) {
			t.Errorf("panel missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(m.renderQueue(), "\x1b[2J") {
		t.Error("panel passed an agent's control sequence through")
	}

	// Move to the question: its options are listed; r opens a reply form
	// that carries the entry id.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	if e, _ := m.qp.selectedEntry(); e.ID != "q-1" {
		t.Fatalf("selected %q, want q-1", e.ID)
	}
	if out := ansi.Strip(m.renderQueue()); !strings.Contains(out, "2. pg") || !strings.Contains(out, "1-9") {
		t.Errorf("question options not shown:\n%s", out)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	if m.form == nil || m.form.action != core.ActionQueueAnswer {
		t.Fatalf("r opened %+v", m.form)
	}
	m.form.fields[0].value = "pg, please"
	if f := formFieldsForSubmit(m.form); f[core.QueueEntryField] != "q-1" || f[core.QueueTextField] != "pg, please" {
		t.Fatalf("reply fields = %v", f)
	}
	m.form = nil

	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.qp.open {
		t.Fatal("esc did not close the queue panel")
	}
}

func TestDecisionFormSelection(t *testing.T) {
	for _, click := range []bool{false, true} {
		m := resourcesModel()
		spy := &reconnectClient{}
		m.client = spy
		m.w, m.h = 140, 40
		e := queue.Entry{Kind: queue.KindDecision, ID: "d-bodrlnkrvk", Title: "Draft", Body: "Review the copy", PRs: []string{"org/site#12"}, Links: []string{"https://example.org"}, Decision: &items.Decision{Question: "Publish?", Options: []items.Option{{Label: "Yes", Description: "Deploy"}, {Label: "No"}}, Recommend: "No", FreeText: true}}
		m.Update(queueFrame(t, queue.Overview{ActionableDecisions: true, Entries: []queue.Entry{e}}))
		press(m, "i")
		if click {
			l := m.queueLayout(m.mainWidth(), m.paneRows())
			m.handleMouse(tea.MouseMsg{X: m.railWidth() + 2, Y: 1 + len(l.head), Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		} else {
			press(m, "enter")
		}
		if m.qf == nil || !m.qf.selected[0][1] || m.qf.cursor[0] != 1 {
			t.Fatalf("click=%v form=%+v", click, m.qf)
		}
		out := ansi.Strip(strings.Join(m.questionFormLines(100, 30), "\n"))
		for _, want := range []string{"Publish?", "No (recommended)", "Deploy", "org/site#12", "https://example.org", "Review the copy", "Other"} {
			if !strings.Contains(out, want) {
				t.Fatalf("missing %q: %s", want, out)
			}
		}
		if click {
			press(m, "o")
			typeText(m, "later")
		}
		press(m, "enter")
		if m.qf == nil || m.qf.tab != 1 {
			t.Fatal("selection must go to review")
		}
		if click && *m.qf.answer().Answers[0].Other != "later" {
			t.Fatal(m.qf.answer())
		}
		runSends(press(m, "enter"))
		want := "No"
		if click {
			want = "later"
		}
		spy.mu.Lock()
		var actions []core.Action
		for _, a := range spy.actions {
			if a.Action == core.ActionQueueAnswer {
				actions = append(actions, a)
			}
		}
		spy.mu.Unlock()
		if m.qf != nil || len(actions) != 1 || actions[0].Fields[core.QueueTextField] != want || actions[0].Fields[core.QueueEntryField] != e.ID {
			t.Fatalf("review sent %+v, want %q", actions, want)
		}
	}
}

func TestDecisionOpenTextAndLegacy(t *testing.T) {
	m := resourcesModel()
	e := queue.Entry{Kind: queue.KindDecision, ID: "d-bodrlnkrvk", Title: "Draft", PRs: []string{"org/site#12"}, Decision: &items.Decision{Question: "What needs edits?", FreeText: true}}
	m.Update(queueFrame(t, queue.Overview{ActionableDecisions: true, Entries: []queue.Entry{e}}))
	press(m, "i")
	press(m, "enter")
	if m.qf == nil || m.qf.edit != editOther {
		t.Fatal("missing free text editor")
	}
	out := ansi.Strip(strings.Join(m.questionFormLines(90, 30), "\n"))
	if !strings.Contains(out, "What needs edits?") || !strings.Contains(out, "https://github.com/org/site/pull/12") {
		t.Fatal(out)
	}
	m.qf = nil
	e.Decision = nil
	m.Update(queueFrame(t, queue.Overview{ActionableDecisions: true, Entries: []queue.Entry{e}}))
	press(m, "enter")
	if m.form == nil || m.form.extra[core.QueueEntryField] != e.ID {
		t.Fatal("legacy text reply missing")
	}
}

func TestDecisionOffKeepsLegacyInteraction(t *testing.T) {
	m := resourcesModel()
	m.w, m.h = 140, 40
	e := queue.Entry{ID: "d-bodrlnkrvk", Kind: queue.KindDecision, Title: "Draft", Decision: &items.Decision{Question: "Publish?", FreeText: true}}
	m.Update(queueFrame(t, queue.Overview{Entries: []queue.Entry{e}}))
	press(m, "i")
	l := m.queueLayout(m.mainWidth(), m.paneRows())
	m.handleMouse(tea.MouseMsg{X: m.railWidth() + 2, Y: 1 + len(l.head), Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if m.qf != nil || m.form != nil {
		t.Fatal("click opened a form by default")
	}
	press(m, "enter")
	if m.qf != nil || m.form == nil || m.form.extra[core.QueueEntryField] != e.ID {
		t.Fatal("expected original text reply")
	}
}
