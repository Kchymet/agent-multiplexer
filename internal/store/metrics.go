package store

import (
	"slices"

	"amux/internal/items"
	"amux/internal/queue"
	w "amux/internal/workload"
)

// The store is the tenant boundary. Both incarnation joins are mandatory.
const metricsSchema = `
CREATE TABLE IF NOT EXISTS delivery_v1(at INTEGER NOT NULL, fact BLOB NOT NULL, PRIMARY KEY(at,fact)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS project_v1(
 agent TEXT NOT NULL, root TEXT NOT NULL, kind INTEGER NOT NULL,
 at INTEGER NOT NULL, entity INTEGER NOT NULL, value INTEGER NOT NULL,
 PRIMARY KEY(agent,root,kind,entity,at,value));
CREATE INDEX IF NOT EXISTS project_expiry ON project_v1(at);
CREATE TABLE IF NOT EXISTS project_floor(id INTEGER PRIMARY KEY, cutoff INTEGER NOT NULL);
INSERT OR IGNORE INTO project_floor VALUES(1,0);

CREATE TRIGGER IF NOT EXISTS project_move AFTER UPDATE OF root_id ON sessions
WHEN new.root_id<>old.root_id BEGIN
 UPDATE sessions SET metric_since=cast(unixepoch('subsec')*1000 AS INTEGER) WHERE id=new.id;
END;
`

// Suppress pre-transfer replay when assignment is ambiguous, even after a restart.
const metricStart = `max(s.created,r.created,s.metric_since)`
const metricJoin = ` FROM sessions s JOIN sessions r ON r.id=coalesce(nullif(s.root_id,''),s.id)
 AND r.root_id='' WHERE s.incarnation<>'' AND r.incarnation<>'' `

type MetricSession struct {
	Session
	AgentKey, RootKey string
}

func (d *DB) MetricSessions() ([]MetricSession, error) {
	rows, err := d.sql.Query(`SELECT s.id,s.root_id,` + metricStart + `,s.agent,s.mode,s.scope,s.repo,s.branch,s.dir,s.claude_id,s.archived,s.incarnation,r.incarnation` + metricJoin)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MetricSession
	for rows.Next() {
		var s MetricSession
		if err := rows.Scan(&s.ID, &s.RootID, &s.Created, &s.Agent, &s.Mode, &s.Scope, &s.Repo, &s.Branch, &s.Dir, &s.ClaudeID, &s.Archived, &s.AgentKey, &s.RootKey); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (d *DB) ExpireMetrics(cut int64) error {
	return d.writeTx(func(q querier) error {
		if _, err := q.Exec("UPDATE project_floor SET cutoff=max(cutoff,?) WHERE id=1", cut); err != nil {
			return err
		}
		if _, err := q.Exec("DELETE FROM delivery_v1 WHERE (at,fact) IN (SELECT at,fact FROM delivery_v1 WHERE at<(SELECT cutoff FROM project_floor WHERE id=1) ORDER BY at LIMIT 4096)"); err != nil {
			return err
		}
		_, err := q.Exec("DELETE FROM project_v1 WHERE rowid IN (SELECT rowid FROM project_v1 WHERE at<(SELECT cutoff FROM project_floor WHERE id=1) ORDER BY at LIMIT 4096)")
		return err
	})
}

func insertFact(q querier, s MetricSession, f w.Fact) error {
	if f.Kind.Definition().Family != w.Project || f.At < s.Created || f.At <= 0 {
		return nil
	}
	// One completion per generation. Repeated snapshots do not add usage.
	if f.Kind == w.GoalComplete || f.Kind == w.GoalTokens {
		var last int64
		if q.QueryRow("SELECT value FROM project_v1 WHERE agent=? AND root=? AND kind=? AND entity=? ORDER BY at DESC LIMIT 1", s.AgentKey, s.RootKey, f.Kind, f.Entity).Scan(&last) == nil && last == f.Value {
			return nil
		}
	}
	_, err := q.Exec(`INSERT OR IGNORE INTO project_v1 SELECT ?,?,?,?,?,? WHERE ?>=(SELECT cutoff FROM project_floor WHERE id=1)`, s.AgentKey, s.RootKey, f.Kind, f.At, f.Entity, f.Value, f.At)
	return err
}

func (d *DB) RecordMetrics(s MetricSession, facts []w.Fact) error {
	if len(facts) == 0 {
		return nil
	}
	return d.writeTx(func(q querier) error {
		if err := q.QueryRow("SELECT "+metricStart+metricJoin+" AND s.id=? AND s.incarnation=? AND r.incarnation=?", s.ID, s.AgentKey, s.RootKey).Scan(&s.Created); err != nil {
			return err
		}
		for _, f := range facts {
			if err := insertFact(q, s, f); err != nil {
				return err
			}
		}
		return nil
	})
}

func (d *DB) MetricFacts(cut, now int64) ([]w.Row, error) {
	return d.ScopedMetricFacts(cut, now, "", "")
}

const MetricReadLimit = 250000

func (d *DB) ScopedMetricFacts(cut, now int64, agent, group string) ([]w.Row, error) {
	rows, err := d.sql.Query(`SELECT s.id,r.id,p.kind,p.at,p.entity,p.value FROM project_v1 p
 JOIN sessions s ON s.incarnation=p.agent JOIN sessions r ON r.incarnation=p.root
 WHERE s.incarnation<>'' AND r.incarnation<>'' AND r.id=coalesce(nullif(s.root_id,''),s.id) AND r.root_id=''
 AND (?='' OR s.id=?) AND (?='' OR r.id=?)
 AND p.at>=s.metric_since AND p.at BETWEEN max(?,(SELECT cutoff FROM project_floor WHERE id=1)) AND ?
 ORDER BY p.at DESC,p.kind DESC,s.id DESC LIMIT ?`, agent, agent, group, group, cut, now, MetricReadLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []w.Row
	for rows.Next() {
		var f w.Row
		if err := rows.Scan(&f.Agent, &f.Group, &f.Kind, &f.At, &f.Entity, &f.Value); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	slices.Reverse(out)
	return out, rows.Err()
}

// The caller's transaction rolls back rejected decisions and their projections.
func project(q querier, id, group string, created int64, facts ...w.Fact) {
	var s MetricSession
	if q.QueryRow("SELECT s.incarnation,r.incarnation,"+metricStart+metricJoin+" AND s.id=? AND (?='' OR r.id=?)", id, group, group).Scan(&s.AgentKey, &s.RootKey, &s.Created) != nil || created < s.Created {
		return
	}
	if _, err := q.Exec("SAVEPOINT metric"); err != nil {
		return
	}
	for _, f := range facts {
		if insertFact(q, s, f) != nil {
			q.Exec("ROLLBACK TO metric")
			break
		}
	}
	q.Exec("RELEASE metric")
}

func projectAnswer(q querier, a Answer) {
	e := a.Entry
	if e.Kind != queue.KindDecision && e.Kind != queue.KindQuestion {
		return
	}
	k := w.Key(e.Kind, e.ID)
	fs := []w.Fact{{Kind: w.Accepted, At: a.Accepted, Entity: k}}
	if e.Kind == queue.KindQuestion && e.Created > 0 && e.Created <= a.Accepted {
		fs = append(fs, w.Fact{Kind: w.Ask, At: e.Created, Entity: k})
	}
	project(q, e.Session, e.Workgroup, a.Accepted, fs...)
}

func itemFacts(it items.Item) []w.Fact {
	var kind int64
	for i, k := range items.Kinds() {
		if it.Kind == k {
			kind = int64(i + 1)
		}
	}
	if kind == 0 {
		return nil
	}
	key := w.Key(it.ID)
	fs := []w.Fact{{Kind: w.Raised, At: it.Created, Entity: key, Value: kind}}
	if it.Closed >= it.Created && it.Closed > 0 {
		fs = append(fs, w.Fact{Kind: w.Resolved, At: it.Closed, Entity: key, Value: it.Closed - it.Created})
	}
	if it.Kind == items.KindDecisionNeeded && items.IsGlobalInbox(it.Recipient) {
		start := int64(0)
		for _, ev := range it.History {
			switch ev.Action {
			case items.EventRaised, items.EventUpdated, items.EventReopened, items.EventEscalated, items.EventCarriedOver:
				start = ev.At
			}
		}
		if start > 0 {
			id := w.Key(queue.KindDecision, queue.DecisionID(it))
			fs = append(fs, w.Fact{Kind: w.Ask, At: start, Entity: id, Value: key})
			if it.Closed > 0 {
				fs = append(fs, w.Fact{Kind: w.Withdrawn, At: it.Closed, Entity: id})
			}
		}
	}
	return fs
}

// MetricHistory selects only structured metadata from bounded operational rows.
// Do not unmarshal a full item, delivery payload, or session prompt here.
func (d *DB) MetricHistory(s MetricSession, cut int64) []w.Fact {
	var fs []w.Fact
	rows, err := d.sql.Query(`SELECT id,kind,recipient,workgroup,created,coalesce(json_extract(doc,'$.closed'),0),
 coalesce(json_extract(doc,'$.revision'),0),json_extract(doc,'$.raised'),
 (SELECT max(json_extract(value,'$.at')) FROM json_each(doc,'$.history')
 WHERE json_extract(value,'$.action') IN ('raised','updated','reopened','escalated','carried_over'))
 FROM items WHERE source=? AND created>=? AND updated>=? AND length(doc)<=131072 ORDER BY updated DESC LIMIT 256`, s.ID, s.Created, cut)
	if err == nil {
		for rows.Next() {
			var it items.Item
			var start int64
			if rows.Scan(&it.ID, &it.Kind, &it.Recipient, &it.Workgroup, &it.Created, &it.Closed, &it.Revision, &it.Raised, &start) != nil {
				continue
			}
			if it.Workgroup != "" && it.Workgroup != s.RootID && it.Workgroup != s.ID {
				continue
			}
			it.History = []items.Event{{At: start, Action: items.EventRaised}}
			fs = append(fs, itemFacts(it)...)
		}
		rows.Close()
	}
	rows, err = d.sql.Query(`SELECT id,json_extract(summary,'$.kind'),accepted,coalesce(json_extract(payload,'$.Entry.created'),0)
 FROM (SELECT id,summary,payload,seq,accepted FROM inbox_answers ORDER BY seq DESC LIMIT 2048) WHERE accepted>=? AND length(payload)<=262144 AND json_extract(summary,'$.session')=?
 ORDER BY seq DESC LIMIT 256`, max(s.Created, cut), s.ID)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var id, k string
			var at, start int64
			if rows.Scan(&id, &k, &at, &start) != nil || k != queue.KindDecision && k != queue.KindQuestion {
				continue
			}
			key := w.Key(k, id)
			fs = append(fs, w.Fact{Kind: w.Accepted, At: at, Entity: key})
			if k == queue.KindQuestion && start >= s.Created && start <= at {
				fs = append(fs, w.Fact{Kind: w.Ask, At: start, Entity: key})
			}
		}
	}
	return fs
}

// MetricRootNames is for the host text summary only. Keep names out of facts
// and versioned reports, and avoid loading session prompts.
func (d *DB) MetricRootNames() (map[string]string, error) {
	rows, err := d.sql.Query("SELECT id,name FROM sessions WHERE root_id=''")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		names[id] = name
	}
	return names, rows.Err()
}
