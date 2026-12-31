package store

import "amux/internal/items"

// SyncUpdateNotice maintains a passive global inbox item. Unlike a session
// raise, this must never enqueue a wake or re-open a dismissed notice.
func (d *DB) SyncUpdateNotice(version, reason string, now int64) error {
	const source = "daemon:self-update"
	const title = "Daemon update blocked"
	return d.writeTx(func(q querier) error {
		it, found, err := scanItem(q.QueryRow("SELECT doc FROM items WHERE source=? ORDER BY created DESC LIMIT 1", source))
		if err != nil {
			return err
		}
		if version == "" {
			if !found || !it.Active() {
				return nil
			}
			it.State, it.Updated, it.Closed = items.StateDone, now, now
			it.AddEvent(items.Event{At: now, Action: items.EventDone, Host: true, Note: "No pending daemon update"})
			return putItem(q, it)
		}
		detail := "amux " + version + " — " + reason
		if found && it.Active() {
			if it.Detail == detail {
				return nil
			}
			it.Title, it.Detail, it.Updated = title+" "+version, detail, now
			it.AddEvent(items.Event{At: now, Action: items.EventUpdated, Host: true})
			return putItem(q, it)
		}
		if found && it.Title == title+" "+version {
			return nil
		}
		id, err := uniqueItemID(q)
		if err != nil {
			return err
		}
		it = items.Item{ID: id, Source: source, Recipient: items.GlobalInbox(), Kind: items.KindFollowUp, Title: title + " " + version, Detail: detail,
			Suggest: "Save work and close editor and terminal panes. When safe, run amux daemon restart on the host. This interrupts active agents.",
			Created: now, Updated: now, Raised: 1, State: items.StateOpen}
		it.AddEvent(items.Event{At: now, Action: items.EventRaised, Host: true, To: it.Recipient})
		return putItem(q, it)
	})
}
