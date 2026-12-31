package store

import (
	"database/sql"
	"encoding/json"
	"errors"

	"amux/internal/items"
	"amux/internal/queue"
)

// Project decisions are retained even after answer delivery and project
// deletion. No session identities or private delivery payloads leave the host.
const decisionSchema = `
CREATE TABLE IF NOT EXISTS decision_scope (
 item TEXT PRIMARY KEY, project TEXT NOT NULL, source TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS project_decisions (
 seq INTEGER PRIMARY KEY AUTOINCREMENT, log_id TEXT NOT NULL,
 entry TEXT NOT NULL UNIQUE, record TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS decision_export ON project_decisions(log_id,seq);
`

// Bind on raise, before an escalation or reassignment can redirect delivery.
func bindDecision(q querier, it items.Item) error {
	if it.Kind != items.KindDecisionNeeded || it.Workgroup == "" {
		return nil
	}
	_, err := q.Exec(`INSERT INTO decision_scope(item,project,source)
 SELECT ?,p.incarnation,s.incarnation FROM sessions p JOIN lifecycle l ON l.token=p.incarnation
 JOIN sessions s ON s.id=? WHERE p.id=? AND (s.root_id=p.id OR s.id=p.id)
 AND l.kind='living-project' AND p.archived=0 AND s.archived=0`, it.ID, it.Source, it.Workgroup)
	return err
}

type DecisionRecord struct {
	ID        string          `json:"id"`
	Evidence  string          `json:"evidence"`
	Entry     string          `json:"entry"`
	Item      string          `json:"item"`
	Revision  int             `json:"revision"`
	Raised    int             `json:"raised"`
	Project   string          `json:"project"`
	Source    string          `json:"raisedBy"`
	Accepted  int64           `json:"acceptedAt"`
	Title     string          `json:"title"`
	Detail    string          `json:"detail"`
	Question  *items.Decision `json:"decision,omitempty"`
	Answer    string          `json:"answer"`
	Actor     string          `json:"actor"`
	Why       string          `json:"why"`
	Approvers []string        `json:"approvers"`
	PRs       []string        `json:"prs"`
	Links     []string        `json:"links"`
}

func appendDecision(q querier, a Answer, it items.Item) error {
	if a.Entry.Kind != queue.KindDecision || it.Workgroup == "" || a.Entry.Workgroup != it.Workgroup ||
		a.Entry.ID != queue.DecisionID(it) || a.GroupIdentity.ID != it.Workgroup {
		return nil
	}
	var log, project string
	err := q.QueryRow(`SELECT l.log_id,b.project FROM decision_scope b
 JOIN lifecycle l ON b.project=l.token JOIN sessions p ON p.incarnation=b.project
 JOIN sessions s ON s.incarnation=b.source
 WHERE b.item=? AND p.id=? AND b.project=? AND s.id=?
 AND (s.id=p.id OR s.root_id=p.id)`, it.ID, it.Workgroup, a.GroupIdentity.Incarnation, it.Source).Scan(&log, &project)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	record := DecisionRecord{ID: newIncarnation(), Evidence: "host-inbox:" + a.Entry.ID, Entry: a.Entry.ID, Item: it.ID, Revision: it.Revision, Raised: it.Raised, Project: it.Workgroup, Source: it.Source, Accepted: a.Accepted, Title: it.Title, Detail: it.Detail, Question: it.Decision, Answer: a.Text, Actor: "unknown (host inbox)", Why: "unrecorded", PRs: it.PRs, Links: it.Links}
	body, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if _, err = q.Exec("INSERT INTO project_decisions(log_id,entry,record) VALUES(?,?,?)", log, record.Entry, string(body)); err != nil {
		return err
	}
	// A changed log requires a new publication. Keep retired snapshots intact.
	if _, err = q.Exec("UPDATE lifecycle SET evidence='',revision=? WHERE token=? AND retired=0", newIncarnation(), project); err != nil {
		return err
	}
	_, err = q.Exec("DELETE FROM handoff_acceptances WHERE project=? AND EXISTS(SELECT 1 FROM lifecycle WHERE token=? AND retired=0)", project, project)
	return err
}

type DecisionPage struct {
	Next   int64           `json:"next"`
	Record json.RawMessage `json:"record,omitempty"`
}

// ExportDecision returns one immutable record in commit order. The log ID is
// independent of reusable session IDs. Only the host lifecycle verb calls this.
func (d *DB) ExportDecision(log string, after int64) (DecisionPage, error) {
	var p DecisionPage
	var raw string
	err := d.sql.QueryRow("SELECT seq,record FROM project_decisions WHERE log_id=? AND seq>? ORDER BY seq LIMIT 1", log, after).Scan(&p.Next, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	p.Record = json.RawMessage(raw)
	return p, err
}
