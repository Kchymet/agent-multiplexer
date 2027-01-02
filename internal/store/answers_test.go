package store

import (
	"errors"
	"testing"
	"time"

	"amux/internal/items"
	"amux/internal/queue"
)

func TestAnswerDecisionRollbackAndRetention(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	db, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now()
	if err := db.PutSession(Session{ID: "a", Agent: "claude"}); err != nil {
		t.Fatal(err)
	}
	it, _, err := db.RaiseItem("a", "", items.GlobalInbox(), items.Raise{Title: "choose", Kind: items.KindDecisionNeeded}, now.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	a := Answer{Entry: queue.Entry{ID: "d-test", Kind: queue.KindDecision, Session: "a", Item: it.ID}, Target: "a", Accepted: now.UnixMilli(), Text: "keep this"}
	stale := it
	stale.Raised++
	if err := db.SaveAnswer(a, &stale, ""); !errors.Is(err, ErrDecisionGone) {
		t.Fatal(err)
	}
	if found, err := db.Answered(a.Entry.ID); found || err != nil {
		t.Fatal("orphaned answer", err)
	}
	if err := db.SaveAnswer(a, &it, "answered"); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveAnswer(a, &it, "answered"); !errors.Is(err, ErrAnswered) {
		t.Fatal(err)
	}
	if err := db.FenceAnswer(a); err != nil {
		t.Fatal(err)
	}
	if err := db.SettleAnswer(a, 0, "cancelled", a.Accepted); err != nil {
		t.Fatal(err)
	}
	if err := db.SettleAnswer(a, 0, "cancelled", a.Accepted); !errors.Is(err, ErrAnswered) {
		t.Fatal(err)
	}
	later := now.Add(31 * 24 * time.Hour)
	if err := db.PruneAnswers(later); err != nil {
		t.Fatal(err)
	}
	list, _, err := db.Items(ItemFilter{States: []string{items.StateOpen}})
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	h, err := db.Deliveries(list[0].ID)
	if err != nil || len(h) != 1 || h[0].Answer != a.Text {
		t.Fatal(h, err)
	}
	if _, err := db.UpdateItem(list[0].ID, func(it *items.Item) error { it.State = items.StateDone; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := db.PruneAnswers(later); err != nil {
		t.Fatal(err)
	}
	if found, err := db.Answered(a.Entry.ID); found || err != nil {
		t.Fatal("expired answer retained", err)
	}
}
