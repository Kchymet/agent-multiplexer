package store

import (
	"errors"
	"fmt"
	"strings"

	"amux/internal/items"
	"amux/internal/queue"
	w "amux/internal/workload"
)

type OpenItemsError struct{ List []string }

func (e *OpenItemsError) Error() string {
	return "active inbox items:\n  " + strings.Join(e.List, "\n  ") + "\nresolve or dismiss with a reason (amux agent items dismiss <item> --note <reason>), or have the host use --handoff <id> or --withdraw"
}

// ItemDisposition is explicit host intent. The zero value refuses active items.
type ItemDisposition struct {
	Handoff  string
	Withdraw bool
}

// Archived members can still have a live coordinator. Include those local
// requests in the host cleanup view as well as escalated and global items.
const orphanSQL = `(items.source NOT IN ('console','overseer') AND (
 NOT EXISTS (SELECT 1 FROM sessions s LEFT JOIN sessions parent ON parent.id=s.root_id
 WHERE s.id=items.source AND s.archived=0 AND (s.root_id='' OR parent.archived=0))
 OR (items.workgroup<>'' AND NOT EXISTS(SELECT 1 FROM sessions g WHERE g.id=items.workgroup AND g.archived=0))))`

func requireOrphan(q querier, id string) error {
	var orphan bool
	if err := q.QueryRow("SELECT "+orphanSQL+" FROM items WHERE id=?", id).Scan(&orphan); err != nil {
		return err
	}
	if !orphan {
		return errors.New("item has a live owner, refresh before retrying")
	}
	return nil
}

var errInactiveOwner = errors.New("item owner archived or missing")

func liveOwner(q querier, id string) error {
	if id == "console" || items.IsGlobalInbox(id) {
		return nil
	}
	var live bool
	err := q.QueryRow(`SELECT EXISTS(SELECT 1 FROM sessions s LEFT JOIN sessions p ON p.id=s.root_id
 WHERE s.id=? AND s.archived=0 AND (s.root_id='' OR p.archived=0))`, id).Scan(&live)
	if err != nil {
		return err
	}
	if !live {
		return fmt.Errorf("%w: %q", errInactiveOwner, id)
	}
	return nil
}

func (p ItemDisposition) validate(q querier, id string) error {
	if p.Handoff == "" {
		return nil
	}
	if p.Withdraw || p.Handoff == id {
		return errors.New("choose either --withdraw or --handoff to a different live workgroup")
	}
	s, ok, err := getSession(q, p.Handoff)
	if err != nil {
		return err
	}
	if !ok || s.Archived || s.Role() != RoleCoordinator {
		return fmt.Errorf("handoff requires a live workgroup, got %q", p.Handoff)
	}
	return nil
}

// Include both current members and items still attributed to the retiring
// workgroup after a member moved. Recreation replaces only one runtime.
func (p ItemDisposition) apply(q querier, id string) error {
	now := Now()
	return p.visit(q, id, true, func(it items.Item) error { return p.move(q, it, now) })
}

func (p ItemDisposition) visit(q querier, id string, tree bool, fn func(items.Item) error) error {
	if id == "" {
		return errors.New("missing item owner")
	}
	if err := p.validate(q, id); err != nil {
		return err
	}
	query := `SELECT id FROM items WHERE state IN ` + activeStates + ` AND (source=?`
	args := []any{id}
	if tree {
		query += ` OR workgroup=? OR source IN (SELECT id FROM sessions WHERE root_id=?)`
		args = append(args, id, id)
	}
	rows, err := q.Query(query+") ORDER BY id", args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return err
		}
		ids = append(ids, key)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var blockers []string
	for _, key := range ids {
		it, ok, err := scanItem(q.QueryRow("SELECT doc FROM items WHERE id=?", key))
		if err != nil {
			return err
		}
		if !ok {
			return ErrItemNotFound
		}
		if it.Source == p.Handoff && p.Handoff != "" {
			return errors.New("choose a different live workgroup")
		}
		if !p.Withdraw && p.Handoff == "" {
			blockers = append(blockers, fmt.Sprintf("%s [%s, %s] %q", it.ID, it.Source, it.Kind, it.Title))
		} else if fn != nil {
			if err := fn(it); err != nil {
				return err
			}
		}
	}
	if len(blockers) > 0 {
		return &OpenItemsError{blockers}
	}
	return nil
}

func (p ItemDisposition) move(q querier, it items.Item, now int64) error {
	ev := items.Event{At: now, By: items.GlobalInbox(), Host: true, From: it.Source}
	if p.Withdraw {
		it.State, it.Closed, it.Unnotified = items.StateDismissed, now, false
		ev.Action, ev.Note = items.EventDismissed, "no longer needed (explicit host withdrawal)"
	} else {
		if p.Handoff == "" || p.Handoff == it.Source {
			return errors.New("choose a different live workgroup")
		}
		if it.Kind == items.KindDecisionNeeded {
			project(q, it.Source, it.Workgroup, now, w.Fact{Kind: w.Withdrawn, At: now, Entity: w.Key(queue.KindDecision, queue.DecisionID(it))})
			if _, err := q.Exec("DELETE FROM decision_scope WHERE item=?", it.ID); err != nil {
				return err
			}
		}
		if it.OriginalSource == "" {
			it.OriginalSource = it.Source
		}
		ev.Action, ev.To = items.EventHandoff, p.Handoff
		it.Source, it.Workgroup, it.Recipient = p.Handoff, p.Handoff, items.GlobalInbox()
		it.State, it.Unnotified = items.StateOpen, true
		it.Revision++
		if err := bindDecision(q, it); err != nil {
			return err
		}
	}
	it.Updated = now
	it.AddEvent(ev)
	return putItem(q, it)
}

// CheckItems runs before destructive work. The write path repeats the check.
func (d *DB) CheckItems(id string, p ItemDisposition) error {
	return d.writeTx(func(q querier) error { return p.visit(q, id, true, nil) })
}

// PrepareRecreation captures only the active generations the host authorized.
// Admission holds raises and incoming transfers, but a recipient may reopen
// an item or a delivery failure may create one during launch. Both belong to
// the replacement. Never hold a database transaction across runtime I/O.
func (d *DB) PrepareRecreation(id string, p ItemDisposition) (func() error, error) {
	type generation struct {
		key              string
		revision, raised int
	}
	var batch []generation
	err := d.writeTx(func(q querier) error {
		return p.visit(q, id, false, func(it items.Item) error {
			batch = append(batch, generation{it.ID, it.Revision, it.Raised})
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	return func() error {
		if len(batch) == 0 {
			return nil
		}
		return d.writeTx(func(q querier) error {
			if err := p.validate(q, id); err != nil {
				return err
			}
			now := Now()
			for _, g := range batch {
				it, found, err := scanItem(q.QueryRow("SELECT doc FROM items WHERE id=?", g.key))
				if err != nil {
					return err
				}
				if !found || !it.Active() || it.Source != id || it.Revision != g.revision || it.Raised != g.raised {
					continue
				}
				if err := p.move(q, it, now); err != nil {
					return err
				}
			}
			return nil
		})
	}, nil
}

// DisposeItem supports mixed dispositions and legacy orphan cleanup.
// The expected source and revision fence stale cleanup requests.
func (d *DB) DisposeItem(id, source string, revision int, p ItemDisposition) error {
	return d.disposeItem(id, source, revision, p, false)
}
func (d *DB) CleanupOrphan(id, source string, revision int, p ItemDisposition) error {
	return d.disposeItem(id, source, revision, p, true)
}
func (d *DB) disposeItem(id, source string, revision int, p ItemDisposition, orphanOnly bool) error {
	return d.writeTx(func(q querier) error {
		it, ok, err := scanItem(q.QueryRow("SELECT doc FROM items WHERE id=?", id))
		if err != nil {
			return err
		}
		if !ok || !it.Active() || it.Source != source || it.Revision != revision {
			return errors.New("item changed, refresh before retrying")
		}
		if orphanOnly {
			if err := requireOrphan(q, id); err != nil {
				return err
			}
		}
		if err := p.validate(q, source); err != nil {
			return err
		}
		return p.move(q, it, Now())
	})
}
