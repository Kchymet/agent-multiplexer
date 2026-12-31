package daemon

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"amux/internal/access"
	"amux/internal/amuxcfg"
	"amux/internal/core"
	"amux/internal/items"
	"amux/internal/queue"
	"amux/internal/store"
)

func answerFixture(t *testing.T) (*Daemon, core.Action) {
	t.Helper()
	rows := []core.Session{{ID: "m1", State: core.StateWaiting}}
	qs := map[string][]openQuestion{"m1": {{ToolUseID: "a", Questions: []queue.Question{{Question: "Which?", Options: []queue.Option{{Label: "A"}, {Label: "B"}}}}}}}
	d := fakeQueueDaemon(t, rows, nil, qs, nil, nil)
	id := d.queueOverview(nil).Entries[0].ID
	return d, core.Action{Action: core.ActionQueueAnswer, Fields: map[string]string{core.QueueEntryField: id, core.QueueTextField: "saved answer"}}
}

func TestAnswerRestartAndFence(t *testing.T) {
	for _, fenced := range []bool{false, true} {
		t.Run(map[bool]string{false: "pending", true: "interrupted"}[fenced], func(t *testing.T) {
			d, action := answerFixture(t)
			ctx := context.Background()
			if r := d.handle(ctx, action); !r.OK {
				t.Fatal(r)
			}
			heads, err := d.answers.AnswerHeads(time.Now().UnixMilli())
			if err != nil || len(heads) != 1 {
				t.Fatal(heads, err)
			}
			if fenced {
				if err := d.answers.FenceAnswer(heads[0]); err != nil {
					t.Fatal(err)
				}
			}
			d.answers.Close()
			db, err := store.Open()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			rec := &promptRecorder{}
			fresh := &Daemon{answers: db, queueSourcesFn: d.queueSourcesFn, queuePromptFn: rec.fn}
			if r := fresh.handle(ctx, action); r.Code != codeAnswered {
				t.Fatal(r)
			}
			if len(fresh.queueOverview(nil).Entries) != 0 {
				t.Fatal("answered question reappeared")
			}
			processHead(t, fresh)
			fresh.processAnswer(ctx, heads[0]) // stale claimant cannot write again
			h, err := db.Deliveries(heads[0].Entry.ID)
			if err != nil || len(h) != 1 {
				t.Fatal(h, err)
			}
			if !fenced {
				if len(rec.sent) != 1 || h[0].State != "delivered" || h[0].Answer != "" {
					t.Fatal(rec.sent, h)
				}
				return
			}
			list, err := readGlobalInbox()
			if err != nil || len(list) != 1 || !strings.Contains(list[0].Detail, "before resending") || len(rec.sent) != 0 || h[0].State != "failed" || h[0].Answer != "saved answer" {
				t.Fatal(list, err, rec.sent, h)
			}
		})
	}
}

func TestAnswerOrderAndRetry(t *testing.T) {
	d, act := answerFixture(t)
	if r := d.handle(context.Background(), act); !r.OK {
		t.Fatal(r)
	}
	db := d.answers
	now := time.Now()
	add := func(id, target string) {
		if err := db.SaveAnswer(store.Answer{Entry: queue.Entry{ID: id, Session: target}, Target: target, Accepted: now.UnixMilli()}, nil, ""); err != nil {
			t.Fatal(err)
		}
	}
	add("second", "m1")
	add("independent", "m2")
	heads, err := db.AnswerHeads(now.UnixMilli())
	if err != nil || len(heads) != 2 || heads[1].Target != "m2" {
		t.Fatal(heads, err)
	}
	release := d.admitSession("m1")
	d.processAnswer(context.Background(), heads[0])
	release()
	pending, err := db.AnswerHeads(now.UnixMilli())
	if err != nil || len(pending) != 1 || pending[0].Target != "m2" {
		t.Fatal(pending, err)
	}
	later, err := db.AnswerHeads(now.Add(time.Minute).UnixMilli())
	if err != nil || len(later) != 2 || later[0].Attempts != 1 {
		t.Fatal(later, err)
	}
	rec := &promptRecorder{}
	d.queuePromptFn = rec.fn
	d.processAnswer(context.Background(), later[0])
	pending, err = db.AnswerHeads(now.Add(time.Minute).UnixMilli())
	if err != nil || len(pending) != 2 || pending[0].Entry.ID != "second" || len(rec.sent) != 1 {
		t.Fatal(pending, err, rec.sent)
	}
}

func TestInboxAnswerCLIWhileAgentBlocked(t *testing.T) {
	if _, err := access.LoadSessionContext(); !errors.Is(err, os.ErrNotExist) {
		t.Skip("the host CLI refuses inbox writes inside an agent namespace")
	}
	bin := filepath.Join(t.TempDir(), "amux")
	if out, err := exec.Command("go", "build", "-buildvcs=false", "-o", bin, "../../cmd/amux").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	isolateControl(t)
	fixture, act := answerFixture(t)
	d := New("", nil, time.Hour)
	d.queueSourcesFn = fixture.queueSourcesFn
	entered := make(chan struct{})
	unblock := make(chan struct{})
	d.queuePromptFn = func(ctx context.Context, id, text string) core.Result {
		close(entered)
		select {
		case <-unblock:
		case <-ctx.Done():
		}
		return ok()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	defer func() { close(unblock); cancel(); awaitRunReleasesLock(t, done, 5*time.Second) }()
	for {
		if c, err := Dial(); err == nil {
			c.Close()
			break
		}
		if ctx.Err() != nil {
			t.Fatal("daemon did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	id := act.Fields[core.QueueEntryField]
	run := func(args ...string) string {
		cmd := exec.CommandContext(ctx, bin, append([]string{"inbox"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
		return string(out)
	}
	run("answer", id, "saved answer")
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("agent never received work")
	}
	if out := run("ls", "--json"); strings.Contains(out, id) {
		t.Fatal(out)
	}
	if out := run("show", id); !strings.Contains(out, "delivering") {
		t.Fatal(out)
	}
}

func TestAnswerEscalatedDecision(t *testing.T) {
	rows := []core.Session{{ID: "m1", RootID: "wg1"}, {ID: "wg1", Role: store.RoleCoordinator, IsRoot: true}}
	d := fakeQueueDaemon(t, rows, nil, nil, nil, nil)
	it, _, err := d.answers.RaiseItem("m1", "wg1", "wg1", items.Raise{Kind: items.KindDecisionNeeded, Title: "Choose"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	it, err = d.answers.UpdateItem(it.ID, func(i *items.Item) error {
		i.Recipient = items.GlobalInbox()
		i.AddEvent(items.Event{Action: items.EventEscalated, By: "wg1", To: i.Recipient})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	src := d.queueSources()
	src.inbox = readGlobalInbox
	d.queueSourcesFn = func() queueSources { return src }
	rec := &promptRecorder{}
	d.queuePromptFn = rec.fn
	act := core.Action{Action: core.ActionQueueAnswer, Fields: map[string]string{core.QueueEntryField: queue.DecisionID(it), core.QueueTextField: "yes"}}
	if r := d.handle(context.Background(), act); !r.OK {
		t.Fatal(r)
	}
	if ov := d.queueOverview(nil); len(ov.Items) != 0 || len(ov.Entries) != 0 {
		t.Fatal(ov)
	}
	processHead(t, d)
	if len(rec.sent) != 1 || !strings.HasPrefix(rec.sent[0], "wg1: ") {
		t.Fatal(rec.sent)
	}
}

func TestAnswerConcurrentAndBlocked(t *testing.T) {
	d, act := answerFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	d.queuePromptFn = func(context.Context, string, string) core.Result {
		close(entered)
		<-release
		return ok()
	}
	go func() { defer close(done); d.answerLoop(ctx) }()
	defer func() { close(release); cancel(); <-done }()
	results := make(chan core.Result, 8)
	for range cap(results) {
		go func() { results <- d.handle(ctx, act) }()
	}
	timeout := time.After(5 * time.Second)
	winners := 0
	for range cap(results) {
		select {
		case r := <-results:
			if r.OK {
				winners++
			} else if r.Code != codeAnswered {
				t.Fatal(r)
			}
		case <-timeout:
			t.Fatal("answer waited for consumer")
		}
	}
	if winners != 1 {
		t.Fatal(winners)
	}
	select {
	case <-entered:
	case <-timeout:
		t.Fatal("worker did not start")
	}
	ov := d.queueOverview(map[string]string{core.QueueAllField: "1"})
	if len(ov.Entries) != 0 || len(ov.Deliveries) != 1 || ov.Deliveries[0].State != "delivering" {
		t.Fatal(ov)
	}
}

func TestAnswerReusedSessionID(t *testing.T) {
	d, act := answerFixture(t)
	sess := store.Session{ID: "m1", Agent: "claude"}
	if err := d.answers.PutSession(sess); err != nil {
		t.Fatal(err)
	}
	if r := d.handle(context.Background(), act); !r.OK {
		t.Fatal(r)
	}
	if err := d.answers.DeleteSession(sess.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.answers.PutSession(sess); err != nil {
		t.Fatal(err)
	}
	rec := &promptRecorder{}
	d.queuePromptFn = rec.fn
	processHead(t, d)
	history, err := d.answers.Deliveries("")
	if err != nil || len(history) != 1 || history[0].State != "failed" || !strings.Contains(history[0].Reason, "replaced") || len(rec.sent) != 0 {
		t.Fatal(history, err, rec.sent)
	}
}

func TestAnswerHoldReleasedBeforeDelivery(t *testing.T) {
	d, _ := holdDaemon(t)
	res := startHold(d, "5")
	waitHeld(t, d)
	e := d.queueOverview(nil).Entries[0]
	if r := d.handle(context.Background(), core.Action{Action: core.ActionQueueAnswer, Fields: map[string]string{core.QueueEntryField: e.ID, core.QueueChoiceField: "Tabs\nDark"}}); !r.OK {
		t.Fatal(r)
	}
	d.releaseHold(e.Session, e.ToolUseID)
	<-res
	processHead(t, d)
	list, err := readGlobalInbox()
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	history, err := d.answers.Deliveries(list[0].ID)
	if err != nil || len(history) != 1 || history[0].State != "failed" || history[0].Answer == "" {
		t.Fatal(history, err)
	}
}

func TestDecisionRepeatRaiseRejectsStaleAnswer(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	on := true
	if err := amuxcfg.SetActionableDecisions(&on); err != nil {
		t.Fatal(err)
	}
	d := fakeQueueDaemon(t, []core.Session{{ID: "m1"}}, nil, nil, nil, nil)
	src := d.queueSources()
	src.inbox = readGlobalInbox
	d.queueSourcesFn = func() queueSources { return src }
	rec := &promptRecorder{}
	d.queuePromptFn = rec.fn
	raise := func(question string) queue.Entry {
		it, _, err := d.answers.RaiseItem("m1", "", items.GlobalInbox(), items.Raise{Kind: items.KindDecisionNeeded, Title: "Draft", Decision: &items.Decision{Question: question, FreeText: true}}, time.Now().UnixMilli())
		if err != nil {
			t.Fatal(err)
		}
		ov := d.queueOverview(nil)
		if !ov.ActionableDecisions || len(ov.Items) != 1 || len(ov.Entries) != 1 || ov.Items[0].Entry != ov.Entries[0].ID || ov.Entries[0].Decision.Question != question || ov.Items[0].ID != it.ID {
			t.Fatal(ov)
		}
		return ov.Entries[0]
	}
	old := raise("Publish?")
	fresh := raise("Revise?")
	fields := map[string]string{core.QueueTextField: "later", core.QueueEntryField: old.ID}
	act := core.Action{Action: core.ActionQueueAnswer, Fields: fields}
	if r := d.handle(context.Background(), act); r.OK {
		t.Fatal("stale form accepted")
	}
	// Roll back between viewing and submitting. Never invalidate an existing answer.
	if err := amuxcfg.SetActionableDecisions(nil); err != nil {
		t.Fatal(err)
	}
	if ov := d.queueOverview(nil); ov.ActionableDecisions || ov.Items[0].Decision.Question != "Revise?" {
		t.Fatal(ov)
	}
	fields[core.QueueEntryField] = fresh.ID
	if r := d.handle(context.Background(), act); !r.OK {
		t.Fatal(r)
	}
	it, ok, err := d.answers.Item(fresh.Item)
	if err != nil || !ok || it.Active() || !strings.Contains(it.History[len(it.History)-1].Note, "later") || len(rec.sent) != 0 {
		t.Fatal(it, err, rec.sent)
	}
	processHead(t, d)
	if len(rec.sent) != 1 || !strings.HasPrefix(rec.sent[0], "m1: ") || !strings.Contains(rec.sent[0], "Revise?") || !strings.Contains(rec.sent[0], "later") {
		t.Fatal(rec.sent)
	}
}
