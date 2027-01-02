package store

import (
	"errors"
	"testing"

	"amux/internal/items"
	"amux/internal/queue"
)

func TestRepeatedHandoffAndStaleAnswers(t *testing.T) {
	db := openTemp(t)
	for _, id := range []string{"b", "c"} {
		lifeOK(t, db.PutSession(Session{ID: id, Agent: "claude"}))
	}
	r := items.Raise{Kind: items.KindDecisionNeeded, Title: "ship?"}
	first, _ := raiseOK(t, db, "member", "a", items.GlobalInbox(), r, 100)
	other, _ := raiseOK(t, db, "a", "a", items.GlobalInbox(), items.Raise{Kind: items.KindRisk, Title: "risk"}, 100)
	for _, p := range []ItemDisposition{{Handoff: "member"}, {Handoff: "unknown"}, {Handoff: "a"}, {Handoff: "c", Withdraw: true}} {
		lifeReject(t, db.ArchiveWithItems("a", 101, p))
	}
	lifeOK(t, db.DisposeItem(other.ID, "a", 0, ItemDisposition{Withdraw: true}))
	lifeOK(t, db.ArchiveWithItems("a", 102, ItemDisposition{Handoff: "b"}))
	lifeReject(t, db.DisposeItem(first.ID, "member", 0, ItemDisposition{Withdraw: true}))
	lifeReject(t, db.ArchiveWithItems("b", 103, ItemDisposition{Handoff: "a"}))
	lifeOK(t, db.ArchiveWithItems("b", 104, ItemDisposition{Handoff: "c"}))
	current, _, err := db.Item(first.ID)
	lifeOK(t, err)
	if current.OriginalSource != "member" || current.Source != "c" || current.Workgroup != "c" || current.Revision != 2 || len(current.History) != 3 || current.History[2].From != "b" {
		t.Fatal(current)
	}
	if closed, _, _ := db.Item(other.ID); closed.Active() || closed.History[1].Note == "" {
		t.Fatal(closed)
	}
	_, created := raiseOK(t, db, "c", "c", items.GlobalInbox(), r, 105)
	if !created {
		t.Fatal("handoff absorbed unrelated raise")
	}
	answer := func(it items.Item) error {
		return db.SaveAnswer(Answer{Entry: queue.Entry{ID: queue.DecisionID(it), Kind: queue.KindDecision, Session: it.Source, Workgroup: it.Workgroup, Item: it.ID}, Target: it.Source, Accepted: Now(), Text: "yes"}, &it, "answered")
	}
	if err := answer(first); !errors.Is(err, ErrDecisionGone) {
		t.Fatal(err)
	}
	lifeOK(t, answer(current))
}

func TestFailedRetirementPreservesItems(t *testing.T) {
	db, _, _ := lifecycleFixture(t)
	it, _ := raiseOK(t, db, "member", "p", "p", items.Raise{Kind: items.KindRisk, Title: "still needed"}, 1)
	lifeReject(t, db.ArchiveWithItems("p", 2, ItemDisposition{Withdraw: true}))
	if got, _, _ := db.Item(it.ID); !got.Active() || len(got.History) != 1 {
		t.Fatal(got)
	}
	// A failure after disposition must roll back item and member deletion.
	_, err := db.sql.Exec("CREATE TRIGGER reject_delete BEFORE DELETE ON sessions BEGIN SELECT RAISE(ABORT,'injected'); END")
	lifeOK(t, err)
	lifeReject(t, db.DeleteWithItems("member", nil, ItemDisposition{Withdraw: true}))
	if got, _, _ := db.Item(it.ID); !got.Active() || len(got.History) != 1 {
		t.Fatal(got)
	}
}

func TestArchiveRaceWithRaiseAndReopen(t *testing.T) {
	db := openTemp(t)
	r := items.Raise{Kind: items.KindRisk, Title: "late"}
	it, _ := raiseOK(t, db, "m", "g", "g", r, 1)
	lifeOK(t, db.DisposeItem(it.ID, "m", 0, ItemDisposition{Withdraw: true}))
	start := make(chan struct{})
	done := make(chan error, 2)
	go func() { <-start; _, _, err := db.RaiseItem("m", "g", "g", r, 2); done <- err }()
	reopen := func() error {
		_, err := db.UpdateItem(it.ID, func(i *items.Item) error { i.State = items.StateOpen; return nil })
		return err
	}
	go func() { <-start; done <- reopen() }()
	close(start)
	lifeOK(t, db.ArchiveWithItems("g", 3, ItemDisposition{Withdraw: true}))
	<-done
	<-done
	lifeReject(t, reopen())
	_, _, err := db.RaiseItem("m", "g", "g", r, 4)
	lifeReject(t, err)
	left, _, err := db.Items(ItemFilter{States: []string{items.StateOpen, items.StateAcknowledged}})
	if err != nil || len(left) != 0 {
		t.Fatal(left, err)
	}
}

func TestDeleteRepoRaceWithRaise(t *testing.T) {
	db := openTemp(t)
	lifeOK(t, db.PutRepo(Repo{Name: "api"}))
	lifeOK(t, db.PutSession(Session{ID: "api", Scope: ScopeRepo, Repo: "api", Agent: "claude"}))
	raised := make(chan error, 1)
	go func() {
		_, _, err := db.RaiseItem("api", "api", items.GlobalInbox(), items.Raise{Kind: items.KindDecisionNeeded, Title: "late"}, 1)
		raised <- err
	}()
	removeErr := db.DeleteRepo("api")
	raiseErr := <-raised
	var blocked *OpenItemsError
	if !(removeErr == nil && errors.Is(raiseErr, errInactiveOwner) || errors.As(removeErr, &blocked) && raiseErr == nil) {
		t.Fatalf("remove=%v raise=%v", removeErr, raiseErr)
	}
	_, home, err := db.GetSession("api")
	lifeOK(t, err)
	_, repo, err := db.Repo("api")
	lifeOK(t, err)
	if home != repo || home != (raiseErr == nil) {
		t.Fatal(home, repo, raiseErr)
	}
}

func TestLegacyOrphansWithLiveRecipientAndCleanupRace(t *testing.T) {
	db := openTemp(t)
	it, _ := raiseOK(t, db, "m", "g", "g", items.Raise{Kind: items.KindFYI, Title: "legacy"}, 1)
	_, err := db.UpdateItem(it.ID, func(i *items.Item) error { i.State = items.StateAcknowledged; return nil })
	lifeOK(t, err)
	filter := ItemFilter{Recipient: items.GlobalInbox(), IncludeOrphans: true, States: []string{items.StateAcknowledged, items.StateOpen}}
	list := func() []items.Item { rows, _, err := db.Items(filter); lifeOK(t, err); return rows }
	if got := list(); len(got) != 0 {
		t.Fatal(got)
	}
	_, err = db.sql.Exec("UPDATE sessions SET archived=1 WHERE id='m'")
	lifeOK(t, err)
	if got := list(); len(got) != 1 || !got[0].Orphaned || got[0].ID != it.ID {
		t.Fatal(got)
	}
	lifeOK(t, db.SetArchivedFlag("m", false, 0))
	lifeReject(t, db.CleanupOrphan(it.ID, "m", 0, ItemDisposition{Withdraw: true}))
	_, err = db.sql.Exec("DELETE FROM sessions WHERE id='m'")
	lifeOK(t, err)
	lifeOK(t, db.CleanupOrphan(it.ID, "m", 0, ItemDisposition{Handoff: "g"}))
	if got := list(); len(got) != 1 || got[0].Orphaned || got[0].Source != "g" {
		t.Fatal(got)
	}
	_, err = db.UpdateItem(it.ID, func(i *items.Item) error {
		i.State = items.StateDone
		i.AddEvent(items.Event{Note: queue.BulkCloseNote})
		return nil
	})
	lifeReject(t, err)
}
