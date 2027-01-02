package daemon

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"amux/internal/agent"
	"amux/internal/claudegoal"
	"amux/internal/core"
	"amux/internal/items"
	"amux/internal/queue"
	"amux/internal/store"
	"github.com/kchymet/agent-multiplexer/harnessproto"
)

func TestClaudeOpenQuestionsIn(t *testing.T) {
	dir := t.TempDir()
	write := func(lines ...string) string {
		p := filepath.Join(dir, "t.jsonl")
		if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	const (
		prompt   = `{"type":"user","message":{"role":"user","content":"pick one"}}`
		ask      = `{"type":"assistant","message":{"id":"m1","role":"assistant","content":[{"type":"tool_use","id":"tu1","name":"AskUserQuestion","input":{"questions":[{"header":"Pick","question":"Which?","options":[{"label":"A","description":"first"},{"label":"B"}]}]}}],"stop_reason":"tool_use"}}`
		answered = `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu1","content":"User answered: A"}]}}`
		next     = `{"type":"user","message":{"role":"user","content":"never mind"}}`
	)
	open := claudeOpenQuestionsIn(write(prompt, ask))
	if len(open) != 1 || open[0].ToolUseID != "tu1" || len(open[0].Questions) != 1 ||
		open[0].Questions[0].Header != "Pick" || len(open[0].Questions[0].Options) != 2 {
		t.Fatalf("open questions = %+v", open)
	}
	if got := claudeOpenQuestionsIn(write(prompt, ask, answered)); len(got) != 0 {
		t.Fatalf("answered question still open: %+v", got)
	}
	if got := claudeOpenQuestionsIn(write(prompt, ask, next)); len(got) != 0 {
		t.Fatalf("superseded question still open: %+v", got)
	}
}

// fakeQueueDaemon is a daemon whose queue reads canned sources.
func fakeQueueDaemon(t *testing.T, rows []core.Session, perms map[string][]queuePermission, qs map[string][]openQuestion,
	goals map[string]claudegoal.State, inbox []items.Item) *Daemon {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	db, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if err := db.PutSession(store.Session{ID: r.ID, RootID: r.RootID, Agent: "claude"}); err != nil {
			t.Fatal(err)
		}
	}
	d := &Daemon{answers: db, answerWake: make(chan struct{}, 1)}
	t.Cleanup(func() { d.answers.Close() })
	d.queueSourcesFn = func() queueSources {
		return queueSources{
			rows: func() []core.Session { return rows },
			lookup: func(id string) (store.Session, bool, error) {
				for _, r := range rows {
					if r.ID == id {
						s := store.Session{ID: id, Agent: harnessproto.RuntimeClaude, Dir: "/x/" + id, RootID: r.RootID}
						if r.Role == store.RoleCoordinator {
							s.RootID, s.Scope = "", store.ScopeWork
						}
						return s, true, nil
					}
				}
				return store.Session{}, false, nil
			},
			questions: func(_ agent.Harness, s store.Session) []openQuestion { return qs[s.ID] },
			perms:     func(id string, _ store.Session) []queuePermission { return perms[id] },
			goal:      func(s store.Session) (claudegoal.State, error) { return goals[s.ID], nil },
			inbox:     func() ([]items.Item, error) { return inbox, nil },
		}
	}
	return d
}

func TestQueueDerivation(t *testing.T) {
	rows := []core.Session{
		{ID: "wg1", Title: "Billing", IsRoot: true, Role: store.RoleCoordinator, State: core.StateWaiting,
			Supervision: &harnessproto.Supervision{Goal: claudegoal.StatusInput, NeedsYou: []string{"coordinator", "m1"}}},
		{ID: "m1", Title: "api work", RootID: "wg1", State: core.StateWaiting},
		{ID: "m2", RootID: "wg1", State: core.StateRunning},
		{ID: "wg2", IsRoot: true, Role: store.RoleCoordinator, State: core.StateWaiting,
			Supervision: &harnessproto.Supervision{Goal: claudegoal.StatusInput}},
		{ID: "gone", RootID: "wg1", State: core.StateWaiting, Archived: true, Section: core.SectionArchived},
	}
	question := openQuestion{ToolUseID: "tu1", Questions: []queue.Question{{Question: "Which DB?", Options: []queue.Option{{Label: "sqlite"}, {Label: "pg"}}}}}
	d := fakeQueueDaemon(t, rows,
		map[string][]queuePermission{"m1": {{RequestID: "r1", Generation: "g7", Tool: "Bash", Action: "rm -rf build"}}},
		map[string][]openQuestion{"m1": {question}, "wg2": {{ToolUseID: "tu9", Questions: []queue.Question{{Question: "Archive this workgroup?"}}}}, "gone": {question}},
		map[string]claudegoal.State{"wg1": {Status: claudegoal.StatusInput, Note: "Which region?", Updated: 5}, "wg2": {Status: claudegoal.StatusInput, Note: "Archive this workgroup?"}},
		[]items.Item{
			{ID: "it-1", Kind: items.KindDecisionNeeded, Title: "Rewrite billing?", Source: "wg1", Workgroup: "wg1", State: items.StateOpen, Suggest: "new workgroup"},
			{ID: "it-2", Kind: items.KindRisk, Title: "Flaky CI", State: items.StateAcknowledged},
		})
	ov := d.queueOverview(nil)
	kinds := map[string]int{}
	for _, e := range ov.Entries {
		kinds[e.Kind]++
		if e.Session == "gone" {
			t.Errorf("archived session in the queue: %+v", e)
		}
	}
	// m1: a permission and a question; wg1: its goal ask; wg2: its question
	// only (its goal ask for the same thing collapses into it); one decision.
	if kinds[queue.KindPermission] != 1 || kinds[queue.KindQuestion] != 2 || kinds[queue.KindGoalInput] != 1 || kinds[queue.KindDecision] != 1 {
		t.Fatalf("entry kinds = %v (%+v)", kinds, ov.Entries)
	}
	if ov.Entries[0].Kind != queue.KindPermission || ov.Entries[0].RuntimeGeneration != "g7" || ov.Entries[0].Workgroup != "wg1" {
		t.Errorf("first entry = %+v, want m1's bound permission", ov.Entries[0])
	}
	if ov.Counts.Total != 5 || ov.Inbox.Open != 1 || ov.Inbox.Acknowledged != 1 {
		t.Errorf("counts = %+v inbox = %+v", ov.Counts, ov.Inbox)
	}
	if ov.Summary.NeedsYou != 2 {
		t.Errorf("summary = %+v", ov.Summary)
	}
	// Ids are stable across reads.
	again := d.queueOverview(nil)
	for i := range ov.Entries {
		if again.Entries[i].ID != ov.Entries[i].ID {
			t.Fatalf("entry ids changed between reads: %s vs %s", ov.Entries[i].ID, again.Entries[i].ID)
		}
	}
}

// Every counted global inbox item is listed, per kind and acknowledged ones
// included. Only live decisions are question entries. The
// origin labels come from the rail, then the store, else "gone".
func TestQueueListsEveryCountedInboxItem(t *testing.T) {
	rows := []core.Session{
		{ID: "wg1", Title: "Billing", IsRoot: true, Role: store.RoleCoordinator},
		{ID: "wgA", Title: "Old", IsRoot: true, Role: store.RoleCoordinator, Archived: true, Section: core.SectionArchived},
	}
	var inbox []items.Item
	n := 0
	for i, k := range items.Kinds() {
		for j := 0; j <= i; j++ {
			n++
			st := items.StateOpen
			if j%2 == 1 {
				st = items.StateAcknowledged
			}
			wg := []string{"wg1", "wgA", "wgS", "wgGone"}[n%4]
			inbox = append(inbox, items.Item{ID: fmt.Sprintf("it-%08x", n), Kind: k, Title: k, Source: wg, Workgroup: wg, State: st, Updated: int64(n)})
		}
	}
	// The host read carries a maximal detail whole.
	long := strings.Repeat("x", items.MaxDetailRunes-4) + "TAIL"
	inbox[0].Detail = long
	// A coordinator-raised item outside the rail, read from the store.
	d := fakeQueueDaemon(t, rows, nil, nil, nil, inbox)
	base := d.queueSourcesFn
	var asked []string
	d.queueSourcesFn = func() queueSources {
		s := base()
		s.origins = func(ids []string) (map[string]store.Session, error) {
			asked = append(asked, ids...)
			return map[string]store.Session{"wgS": {ID: "wgS", Name: "Stored", Archived: true}}, nil
		}
		return s
	}
	ov := d.queueOverview(nil)
	if ov.Inbox.Total() != len(inbox) || len(ov.Items) != len(inbox) {
		t.Fatalf("counted %d, listed %d, stored %d", ov.Inbox.Total(), len(ov.Items), len(inbox))
	}
	if ov.Inbox.Acknowledged == 0 {
		t.Fatal("no acknowledged items counted")
	}
	if got := queue.ItemByID(ov.Items)[inbox[0].ID]; got.Detail != long || got.DetailOmitted {
		t.Fatalf("host detail cut to %d runes (omitted=%v)", len([]rune(got.Detail)), got.DetailOmitted)
	}
	liveDecisions := 0
	listed := map[string]int{}
	for _, it := range ov.Items {
		listed[it.Kind]++
		if it.Kind == items.KindDecisionNeeded {
			if it.Workgroup == "wg1" {
				liveDecisions++
			} else if it.Entry != "" {
				t.Errorf("inactive origin has entry: %+v", it)
			}
		}
		switch it.Workgroup {
		case "wg1":
			if it.Archived() || it.WorkgroupTitle != "Billing" {
				t.Errorf("live origin = %+v", it)
			}
		case "wgA":
			if !it.OriginArchived {
				t.Errorf("archived rail origin = %+v", it)
			}
		case "wgS":
			if !it.OriginArchived || it.WorkgroupTitle != "Stored" {
				t.Errorf("store origin = %+v", it)
			}
		case "wgGone":
			if !it.OriginGone {
				t.Errorf("deleted origin = %+v", it)
			}
		}
	}
	for _, k := range items.Kinds() {
		if ov.Inbox.ByKind[k] != listed[k] || listed[k] == 0 {
			t.Errorf("%s: counted %d, listed %d", k, ov.Inbox.ByKind[k], listed[k])
		}
	}
	if len(asked) != 2 {
		t.Errorf("origins read for %v, want only the two not on the rail", asked)
	}
	decisions := 0
	for _, e := range ov.Entries {
		if e.Kind == queue.KindDecision {
			decisions++
		}
	}
	if decisions != liveDecisions || ov.Counts.Total != decisions {
		t.Errorf("decision entries %d, counted %d, queue total %d", decisions, liveDecisions, ov.Counts.Total)
	}
}

// A bounded (session RPC) read sheds detail, then items, and says so.
func TestBoundedOverviewFlagsTruncatedInboxItems(t *testing.T) {
	var ov queue.Overview
	for i := 0; i < 400; i++ {
		ov.Items = append(ov.Items, queue.InboxItem{ID: fmt.Sprintf("it-%08x", i), Kind: items.KindFYI, State: items.StateOpen,
			Title: strings.Repeat("t", 200), Detail: strings.Repeat("d", 1000)})
	}
	ov.Inbox = queue.CountInbox(ov.Items)
	b := boundedOverview(ov)
	if !b.ItemsTruncated || len(b.Items) == 0 || len(b.Items) >= 400 || b.Inbox.Total() != 400 {
		t.Fatalf("truncated=%v listed=%d counted=%d", b.ItemsTruncated, len(b.Items), b.Inbox.Total())
	}
	notes := strings.Join(b.Errors, "\n")
	if !strings.Contains(notes, "inbox items truncated") || !strings.Contains(notes, "omitted to fit") {
		t.Fatalf("no truncation notes: %v", b.Errors)
	}
	for _, it := range b.Items {
		if it.Detail != "" || !it.DetailOmitted {
			t.Fatalf("bounded item = %+v, want its detail dropped and marked", it)
		}
	}
	// The first item has no detail to drop; the later ones do: the read still
	// says details were omitted, and only those items are marked.
	var mixed queue.Overview
	mixed.Items = append(mixed.Items, queue.InboxItem{ID: "it-00000000", Kind: items.KindRisk, State: items.StateOpen, Title: "bare"})
	for i := 1; i < 40; i++ {
		mixed.Items = append(mixed.Items, queue.InboxItem{ID: fmt.Sprintf("it-%08x", i), Kind: items.KindFYI, State: items.StateOpen,
			Title: "t", Detail: strings.Repeat("d", 3000)})
	}
	mixed.Inbox = queue.CountInbox(mixed.Items)
	mb := boundedOverview(mixed)
	if mb.ItemsTruncated || len(mb.Items) != 40 {
		t.Fatalf("dropping details should have been enough: truncated=%v listed=%d", mb.ItemsTruncated, len(mb.Items))
	}
	if !strings.Contains(strings.Join(mb.Errors, "\n"), "details of 39 inbox item(s) omitted") {
		t.Fatalf("no omission note with a bare first item: %v", mb.Errors)
	}
	if mb.Items[0].DetailOmitted || !mb.Items[1].DetailOmitted {
		t.Fatalf("omission marks: first=%v second=%v", mb.Items[0].DetailOmitted, mb.Items[1].DetailOmitted)
	}

	small := ov
	small.Items = ov.Items[:3]
	small.Inbox = queue.CountInbox(small.Items)
	if s := boundedOverview(small); s.ItemsTruncated || len(s.Items) != 3 || s.Items[0].Detail == "" {
		t.Fatalf("a small read was changed: %+v", s)
	}
}

func TestQueueDismissAndStaleAnswers(t *testing.T) {
	rows := []core.Session{{ID: "m1", RootID: "wg1", State: core.StateWaiting}}
	qs := map[string][]openQuestion{"m1": {{ToolUseID: "tu1", Questions: []queue.Question{{Question: "Which?", Options: []queue.Option{{Label: "A"}}}}}}}
	d := fakeQueueDaemon(t, rows, nil, qs, nil, nil)
	ov := d.queueOverview(nil)
	if len(ov.Entries) != 1 {
		t.Fatalf("entries = %+v", ov.Entries)
	}
	id := ov.Entries[0].ID
	ctx := context.Background()

	// A choice that is not an option is refused before anything is delivered.
	res := d.handle(ctx, core.Action{Action: core.ActionQueueAnswer, Fields: map[string]string{core.QueueEntryField: id, core.QueueChoiceField: "Z"}})
	if res.OK {
		t.Fatal("an unknown choice was accepted")
	}

	// Dismissing hides a live question until it changes; --all still lists it.
	if res := d.handle(ctx, core.Action{Action: core.ActionQueueDismiss, Fields: map[string]string{core.QueueEntryField: id}}); !res.OK {
		t.Fatalf("dismiss = %+v", res)
	}
	if ov := d.queueOverview(nil); len(ov.Entries) != 0 {
		t.Fatalf("dismissed entry still listed: %+v", ov.Entries)
	}
	if ov := d.queueOverview(map[string]string{core.QueueAllField: "1"}); len(ov.Entries) != 1 || !ov.Entries[0].Dismissed {
		t.Fatalf("--all = %+v", ov.Entries)
	}

	// The question goes away (answered elsewhere): an answer is asker_gone…
	delete(qs, "m1")
	res = d.handle(ctx, core.Action{Action: core.ActionQueueAnswer, Fields: map[string]string{core.QueueEntryField: id, core.QueueChoiceField: "A"}})
	if res.OK || res.Code != codeAskerGone {
		t.Fatalf("stale answer = %+v, want %s", res, codeAskerGone)
	}
	// …unless amux itself just delivered an answer to it.
	d.queue.markAnswered(id, time.Now())
	res = d.handle(ctx, core.Action{Action: core.ActionQueueAnswer, Fields: map[string]string{core.QueueEntryField: id, core.QueueTextField: "x"}})
	if res.OK || res.Code != codeAnswered {
		t.Fatalf("second answer = %+v, want %s", res, codeAnswered)
	}
	if res := d.handle(ctx, core.Action{Action: core.ActionQueueAnswer, Fields: map[string]string{}}); res.OK {
		t.Fatal("an answer without an entry was accepted")
	}
}

func TestQueuePermissionNeedsDecisionAndGeneration(t *testing.T) {
	rows := []core.Session{{ID: "m1", RootID: "wg1", State: core.StateWaiting}}
	perms := map[string][]queuePermission{"m1": {{RequestID: "r1"}}} // no live runtime to bind
	d := fakeQueueDaemon(t, rows, perms, nil, nil, nil)
	id := d.queueOverview(nil).Entries[0].ID
	ctx := context.Background()
	if res := d.handle(ctx, core.Action{Action: core.ActionQueueAnswer, Fields: map[string]string{core.QueueEntryField: id, core.QueueTextField: "yes"}}); res.OK {
		t.Fatal("a permission answered without allow/deny")
	}
	res := d.handle(ctx, core.Action{Action: core.ActionQueueAnswer, Fields: map[string]string{core.QueueEntryField: id, core.SteerDecision: core.SteerAllow}})
	if res.OK || res.Code != codeAskerGone {
		t.Fatalf("unbound permission answer = %+v, want %s", res, codeAskerGone)
	}
}

func TestOverseerGoalUpdate(t *testing.T) {
	cases := []struct {
		prev, cur string
		wake      bool
	}{
		{"", claudegoal.StatusInput, false}, // first sight: a baseline
		{claudegoal.StatusActive, claudegoal.StatusInput, true},
		{claudegoal.StatusActive, claudegoal.StatusBlocked, true},
		{claudegoal.StatusWaiting, claudegoal.StatusComplete, true},
		{claudegoal.StatusInput, claudegoal.StatusInput, false},
		{claudegoal.StatusInput, claudegoal.StatusActive, false},
	}
	for _, c := range cases {
		what, wake := overseerGoalUpdate(c.prev, c.cur, "note")
		if wake != c.wake {
			t.Errorf("%s -> %s: wake=%v (%q), want %v", c.prev, c.cur, wake, what, c.wake)
		}
	}
}

func TestHostAcknowledgedResolver(t *testing.T) {
	acked := items.Item{ID: "it-00000001", State: items.StateAcknowledged, History: []items.Event{{Action: items.EventAcknowledged, Host: true}}}
	bySession := items.Item{ID: "it-00000002", State: items.StateAcknowledged, History: []items.Event{{Action: items.EventAcknowledged, By: "overseer"}}}
	r := &daemonAccessResolver{itemLookup: func(id string) (items.Item, bool, error) {
		switch id {
		case acked.ID:
			return acked, true, nil
		case bySession.ID:
			return bySession, true, nil
		}
		return items.Item{}, false, nil
	}}
	for id, want := range map[string]bool{acked.ID: true, bySession.ID: false, "it-00000003": false, "../etc": false} {
		got, err := r.HostAcknowledged(context.Background(), id)
		if err != nil || got != want {
			t.Errorf("HostAcknowledged(%q) = %v, %v; want %v", id, got, err, want)
		}
	}
}

func processHead(t *testing.T, d *Daemon) {
	t.Helper()
	heads, err := d.answers.AnswerHeads(time.Now().UnixMilli())
	if err != nil || len(heads) != 1 {
		t.Fatalf("heads %v err %v", heads, err)
	}
	d.processAnswer(context.Background(), heads[0])
}

func TestOrphanDecisionQueue(t *testing.T) {
	rows := []core.Session{{ID: "g"}, {ID: "m", RootID: "g"}, {ID: "old"}}
	d := fakeQueueDaemon(t, rows, nil, nil, nil, nil)
	src := d.queueSources()
	src.inbox = readGlobalInbox
	d.queueSourcesFn = func() queueSources { return src }
	raise := func(source, group, recipient string) items.Item {
		t.Helper()
		it, _, err := d.answers.RaiseItem(source, group, recipient, items.Raise{Kind: items.KindDecisionNeeded, Title: source}, 1)
		if err != nil {
			t.Fatal(err)
		}
		return it
	}
	local := raise("m", "g", "g")
	global := raise("old", "old", items.GlobalInbox())
	live := raise("g", "g", items.GlobalInbox())
	if _, err := d.answers.UpdateItem(local.ID, func(i *items.Item) error { i.State = items.StateAcknowledged; return nil }); err != nil {
		t.Fatal(err)
	}
	// Simulate legacy archives behind a still-live rail snapshot.
	raw, err := sql.Open("sqlite", core.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec("UPDATE sessions SET archived=1, archived_at=2 WHERE id IN ('m','old')"); err != nil {
		t.Fatal(err)
	}
	o := d.queueOverview(nil)
	if o.Inbox.Total() != 3 || o.Inbox.ArchivedOrigin != 2 || o.Counts.Total != 1 || len(o.Entries) != 1 || o.Entries[0].ID != queue.DecisionID(live) {
		t.Errorf("overview = %+v", o)
	}
	byID := queue.ItemByID(o.Items)
	if byID[live.ID].Entry != queue.DecisionID(live) {
		t.Error("lost live entry")
	}
	for _, it := range []items.Item{local, global} {
		v := byID[it.ID]
		if !v.Orphaned || v.Entry != "" {
			t.Errorf("orphan = %+v", v)
		}
		for _, id := range []string{it.ID, queue.DecisionID(it)} {
			a := core.Action{Action: core.ActionQueueAnswer, Fields: map[string]string{core.QueueEntryField: id, core.QueueTextField: "stale"}}
			if r := d.handleQueueAction(context.Background(), a); r.Code != codeAskerGone {
				t.Errorf("%s: %+v", id, r)
			}
		}
		if ds, err := d.answers.Deliveries(queue.DecisionID(it)); err != nil || len(ds) != 0 {
			t.Errorf("deliveries %v, %v", ds, err)
		}
	}
	byID = queue.ItemByID(d.queueOverview(nil).Items)
	if byID[local.ID].State != items.StateAcknowledged || byID[global.ID].State != items.StateOpen {
		t.Fatal(byID)
	}
	id := queue.DecisionID(live)
	a := core.Action{Action: core.ActionQueueAnswer, Fields: map[string]string{core.QueueEntryField: id, core.QueueTextField: "yes"}}
	if r := d.handleQueueAction(context.Background(), a); !r.OK {
		t.Fatal(r)
	}
	if ds, err := d.answers.Deliveries(id); err != nil || len(ds) != 1 || ds[0].Session != live.Source {
		t.Fatalf("live delivery %v, %v", ds, err)
	}
}
