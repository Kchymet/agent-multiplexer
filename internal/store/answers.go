package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"amux/internal/items"
	"amux/internal/queue"
	hp "github.com/kchymet/agent-multiplexer/harnessproto"
)

// seq orders commits, even when the wall clock goes backwards. A fenced
// record cannot be claimed again, including after a crash during I/O.
const answersSchema = `
CREATE TABLE IF NOT EXISTS inbox_answers (
 seq INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT UNIQUE NOT NULL,
 target TEXT NOT NULL, state TEXT NOT NULL, due INTEGER NOT NULL,
 attempts INTEGER NOT NULL DEFAULT 0, accepted INTEGER NOT NULL,
 reason TEXT NOT NULL DEFAULT '', summary TEXT NOT NULL, payload TEXT NOT NULL,
 failure_item TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS inbox_due ON inbox_answers(state,due);
CREATE INDEX IF NOT EXISTS inbox_target ON inbox_answers(target,seq) WHERE state IN ('pending','fenced');
`

var ErrAnswered = errors.New("already answered")
var ErrDecisionGone = errors.New("decision no longer open")

type Answer struct {
	Entry          queue.Entry
	Target         string
	TargetCreated  int64
	TargetIdentity SessionIdentity
	GroupIdentity  SessionIdentity
	Generation     string
	Text           string
	Form           *hp.FormAnswer
	Decision       string
	Attempts       int
	Accepted       int64
	Fenced         bool
}

// SaveAnswer is the acceptance boundary. In particular a decision cannot
// disappear from the item list without its delivery being recoverable.
func (d *DB) SaveAnswer(a Answer, decision *items.Item, note string) error {
	e := a.Entry
	summary, err := json.Marshal(queue.Delivery{ID: e.ID, Kind: e.Kind, Title: e.Title, Session: e.Session, Workgroup: e.Workgroup})
	if err != nil {
		return err
	}
	payload, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return d.writeTx(func(q querier) error {
		r, err := q.Exec(`INSERT INTO inbox_answers(id,target,state,due,accepted,summary,payload)
 VALUES(?,?,'pending',?,?,?,?) ON CONFLICT(id) DO NOTHING`, e.ID, a.Target, a.Accepted, a.Accepted, string(summary), string(payload))
		if err != nil {
			return err
		}
		if n, err := r.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return ErrAnswered
		}
		projectAnswer(q, a)
		if e.Item == "" {
			return nil
		}
		it, found, err := scanItem(q.QueryRow("SELECT doc FROM items WHERE id=?", e.Item))
		if err != nil {
			return err
		}
		if !found || decision == nil || it.Kind != items.KindDecisionNeeded || !it.Active() || !items.IsGlobalInbox(it.Recipient) || it.Source != e.Session || it.Revision != decision.Revision || it.Raised != decision.Raised || it.Updated != decision.Updated {
			return ErrDecisionGone
		}
		if err := liveOwner(q, it.Source); err != nil {
			return ErrDecisionGone
		}
		if it.Workgroup != "" {
			if err := liveOwner(q, it.Workgroup); err != nil {
				return ErrDecisionGone
			}
		}
		if err := appendDecision(q, a, it); err != nil {
			return err
		}
		it.State, it.Closed, it.Updated, it.Unnotified = items.StateDone, a.Accepted, a.Accepted, false
		it.AddEvent(items.Event{At: a.Accepted, By: items.GlobalInbox(), Host: true, Action: items.EventDone, Note: note})
		return putItem(q, it)
	})
}

// AnswerPending includes deferred retries whose deadline has not arrived.
func (d *DB) AnswerPending(target string) (bool, error) {
	var pending bool
	err := d.sql.QueryRow("SELECT EXISTS(SELECT 1 FROM inbox_answers WHERE target=? AND state IN ('pending','fenced'))", target).Scan(&pending)
	return pending, err
}

// AnswerHeads includes interrupted writes. Only the daemon holding the
// singleton lock may process heads, and it excludes its in-flight targets.
func (d *DB) AnswerHeads(now int64) ([]Answer, error) {
	rows, err := d.sql.Query(`SELECT payload,attempts,state FROM inbox_answers a
 WHERE state IN ('pending','fenced') AND due<=? AND NOT EXISTS (
 SELECT 1 FROM inbox_answers b WHERE b.target=a.target AND b.seq<a.seq AND b.state IN ('pending','fenced'))
 ORDER BY seq LIMIT 32`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Answer
	for rows.Next() {
		var raw, state string
		var a Answer
		var attempts int
		if err := rows.Scan(&raw, &attempts, &state); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &a); err != nil {
			return nil, err
		}
		a.Attempts, a.Fenced = attempts, state == "fenced"
		out = append(out, a)
	}
	return out, rows.Err()
}

func (d *DB) FenceAnswer(a Answer) error {
	r, err := d.sql.Exec("UPDATE inbox_answers SET state='fenced' WHERE id=? AND state='pending' AND attempts=?", a.Entry.ID, a.Attempts)
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrAnswered
	}
	return nil
}

// SettleAnswer makes failure and its recovery item atomic. Never put the
// answer into an agent-visible item, log, or direct read grant.
func (d *DB) SettleAnswer(a Answer, retryAt int64, reason string, now int64) error {
	return d.writeTx(func(q querier) error {
		state, itemID := "delivered", ""
		switch {
		case retryAt != 0:
			state = "pending"
		case reason != "":
			state = "failed"
			var err error
			itemID, err = uniqueItemID(q)
			if err != nil {
				return err
			}
		}
		r, err := q.Exec(`UPDATE inbox_answers SET state=?,due=?,reason=?,attempts=attempts+1,failure_item=?,
 payload=CASE WHEN ?='delivered' THEN '' ELSE payload END WHERE id=? AND state='fenced' AND attempts=?`, state, retryAt, reason, itemID, state, a.Entry.ID, a.Attempts)
		if err != nil {
			return err
		}
		if n, err := r.RowsAffected(); err != nil {
			return err
		} else if n != 1 {
			return ErrAnswered
		}
		if itemID == "" {
			return nil
		}
		e := a.Entry
		it := items.Item{ID: itemID, Kind: items.KindOutstanding, Title: fmt.Sprintf("Couldn’t deliver your answer to %.120s (%s)", e.Title, e.ID),
			Detail: reason, Suggest: "Recover the saved answer on the host with amux inbox show " + e.ID,
			Source: e.Session, Workgroup: e.Workgroup, Recipient: items.GlobalInbox(), State: items.StateOpen,
			Created: now, Updated: now, Raised: 1, Unnotified: true, History: []items.Event{{At: now, Host: true, Action: items.EventRaised, To: items.GlobalInbox()}}}
		// The host owns recovery when the original destination has retired.
		for _, id := range []string{e.Session, e.Workgroup} {
			if id == "" {
				continue
			}
			if err := liveOwner(q, id); err != nil {
				if !errors.Is(err, errInactiveOwner) {
					return err
				}
				it.OriginalSource, it.Source, it.Workgroup = e.Session, items.GlobalInbox(), ""
				break
			}
		}
		return putItem(q, it)
	})
}

func (d *DB) Answered(id string) (bool, error) {
	var n int
	err := d.sql.QueryRow("SELECT 1 FROM inbox_answers WHERE id=?", id).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (d *DB) Deliveries(id string) ([]queue.Delivery, error) {
	rows, err := d.sql.Query(`SELECT summary,state,reason,CASE WHEN ?<>'' AND state='failed' THEN payload ELSE '' END
 FROM inbox_answers WHERE ?='' OR id=? OR failure_item=? ORDER BY seq DESC LIMIT 100`, id, id, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []queue.Delivery
	for rows.Next() {
		var summary, state, reason, raw string
		if err := rows.Scan(&summary, &state, &reason, &raw); err != nil {
			return nil, err
		}
		var v queue.Delivery
		if err := json.Unmarshal([]byte(summary), &v); err != nil {
			return nil, err
		}
		if state == "pending" || state == "fenced" {
			state = "delivering"
		}
		v.State, v.Reason = state, reason
		if raw != "" {
			var a Answer
			if err := json.Unmarshal([]byte(raw), &a); err != nil {
				return nil, err
			}
			v.Answer = a.Text
			if a.Form != nil {
				b, _ := json.Marshal(a.Form)
				v.Answer = string(b)
			}
			if a.Decision != "" {
				v.Answer = a.Decision
			}
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Retain failed payloads while their recovery item is actionable.
func (d *DB) PruneAnswers(now time.Time) error {
	_, err := d.sql.Exec(`DELETE FROM inbox_answers WHERE seq IN (SELECT seq FROM inbox_answers
 WHERE accepted<? AND state IN ('delivered','failed') AND NOT EXISTS
 (SELECT 1 FROM items WHERE id=failure_item AND state IN `+activeStates+`) LIMIT 256)`, now.Add(-30*24*time.Hour).UnixMilli())
	return err
}
