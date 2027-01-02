package daemon

import (
	"context"
	"testing"
	"time"

	"amux/internal/core"
	"amux/internal/engine"
	"amux/internal/items"
	"amux/internal/queue"
	"amux/internal/store"
)

// Once the new runtime is visible, the overseer can reopen an old item
// and answer delivery can fail. Neither belongs to the preflight batch.
func TestRecreationDisposesOnlyPreflightGenerations(t *testing.T) {
	d, eng := steerDaemon(t)
	ctx := context.Background()
	putCoordinator(t, "wg", "claude")
	putCoordinator(t, "dest", "claude")
	putCoordinator(t, "donor", "claude")
	db, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	raise := func(id, title string) items.Item {
		it, _, err := db.RaiseItem(id, id, items.GlobalInbox(), items.Raise{Kind: items.KindRisk, Title: title}, 1)
		if err != nil {
			t.Fatal(err)
		}
		return it
	}
	old := raise("wg", "old")
	reopened := raise("wg", "reopened")
	incoming := raise("donor", "same title")
	answer := store.Answer{Entry: queue.Entry{ID: "q-failed", Kind: queue.KindQuestion, Session: "wg", Workgroup: "wg"}, Target: "wg", Accepted: 1, Text: "test"}
	if err := db.SaveAnswer(answer, nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := db.FenceAnswer(answer); err != nil {
		t.Fatal(err)
	}
	original := eng.running("wg")
	results := make(chan core.Result, 2)
	eng.ensurePublished = func(in engine.Instance) {
		if in.Key().AgentID != "wg" {
			return
		}
		if in == original {
			t.Fatal("old runtime still running")
		}
		for _, verb := range []string{items.VerbDone, items.VerbReopen} {
			r := d.handle(ctx, core.Action{Action: core.ActionItemState, ID: items.GlobalInbox(), Fields: map[string]string{core.ItemIDField: reopened.ID, core.ItemStateField: verb}})
			if !r.OK {
				t.Fatal(r)
			}
		}
		if err := db.SettleAnswer(answer, 0, "failed", store.Now()); err != nil {
			t.Fatal(err)
		}

		// Both a normal raise and an incoming handoff must queue behind wg.
		go func() {
			results <- d.handle(ctx, core.Action{Action: core.ActionRaiseItem, ID: "wg", Fields: map[string]string{core.ItemKindField: items.KindRisk, core.ItemTitleField: "same title"}})
		}()
		go func() {
			results <- d.handle(ctx, core.Action{Action: actionSessionRecreate, ID: "donor", Fields: map[string]string{"handoff": "wg"}})
		}()
		deadline := time.Now().Add(5 * time.Second)
		for {
			d.sessionLocks.mu.Lock()
			lock := d.sessionLocks.locks["wg"]
			waiting := lock != nil && lock.refs == 3
			d.sessionLocks.mu.Unlock()
			if waiting {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("raise and handoff did not queue on wg")
			}
			time.Sleep(time.Millisecond)
		}
	}
	result := d.handle(ctx, core.Action{Action: actionSessionRecreate, ID: "wg", Fields: map[string]string{"handoff": "dest"}})
	if !result.OK {
		t.Fatal(result)
	}
	for range 2 {
		r := <-results
		if !r.OK {
			t.Fatal(r)
		}
	}
	rows, _, err := db.Items(store.ItemFilter{})
	if err != nil || len(rows) != 5 {
		t.Fatal(rows, err)
	}
	for _, it := range rows {
		want := "wg"
		if it.ID == old.ID {
			want = "dest"
		}
		if it.Source != want || !it.Active() {
			t.Fatal(it)
		}
	}
	again, created, err := db.RaiseItem("wg", "wg", items.GlobalInbox(), items.Raise{Kind: items.KindRisk, Title: " SAME TITLE!"}, store.Now())
	if err != nil || created || again.ID == incoming.ID || again.Raised != 2 {
		t.Fatal(again, created, err)
	}
}
