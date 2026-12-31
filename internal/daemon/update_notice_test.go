package daemon

import (
	"strings"
	"testing"
	"time"

	"amux/internal/items"
	"amux/internal/store"
)

func TestSelfUpdateBlockedInbox(t *testing.T) {
	for _, flag := range []string{"", "1"} {
		t.Run("enabled="+flag, func(t *testing.T) {
			t.Setenv("AMUX_UPDATE_BLOCKED_INBOX", flag)
			t.Setenv("GWYN_UPDATE_BLOCKED_INBOX", flag)
			f := newSelfUpdateFixture(t, "0.1.300")
			t.Setenv("XDG_DATA_HOME", t.TempDir())
			db, err := store.Open()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			f.d.answers = db
			f.publish("0.1.301", 2)
			f.live = 1
			now := time.Now()
			tick := func(minutes int) []items.Item {
				f.d.selfUpdateTick(t.Context(), now.Add(time.Duration(minutes)*time.Minute))
				rows, _, err := db.Items(store.ItemFilter{Recipient: items.GlobalInbox()})
				if err != nil {
					t.Fatal(err)
				}
				return rows
			}
			for i := 0; i < 30; i += 5 {
				if len(tick(i)) != 0 {
					t.Fatal("premature alert")
				}
			}
			rows := tick(30)
			if flag == "" {
				if len(rows) != 0 {
					t.Fatal("alert when disabled")
				}
				return
			}
			if len(rows) != 1 || !strings.Contains(rows[0].Detail, "1 running agent") || !strings.Contains(rows[0].Suggest, "amux daemon restart") || rows[0].Unnotified {
				t.Fatalf("notice: %+v", rows)
			}
			id := rows[0].ID
			if same := tick(35); len(same) != 1 || same[0].Updated != rows[0].Updated {
				t.Fatal("duplicate notice")
			}
			f.live = 2
			if changed := tick(40); len(changed) != 1 || changed[0].ID != id || !strings.Contains(changed[0].Detail, "2 running agent") || changed[0].Unnotified {
				t.Fatal("changed reason should silently refresh")
			}
			if f.restarted() {
				t.Fatal("notice triggered restart")
			}
			if _, err := db.UpdateItem(id, func(it *items.Item) error { it.State = items.StateDismissed; return nil }); err != nil {
				t.Fatal(err)
			}
			f.live = 3
			if dismissed := tick(45); len(dismissed) != 1 || dismissed[0].Active() {
				t.Fatal("reopened dismissed notice")
			}
			if err := db.SyncUpdateNotice("0.1.302", "blocked", now.Add(time.Hour).UnixMilli()); err != nil {
				t.Fatal(err)
			}
			f.d.setUpdatePending("", "")
			f.d.selfUpdate.blocked = false
			f.d.updateBlockerNotice(now.Add(2 * time.Hour))
			active, _, err := db.Items(store.ItemFilter{States: []string{items.StateOpen}})
			if err != nil || len(active) != 0 {
				t.Fatal("stale notice", err)
			}
		})
	}
}
