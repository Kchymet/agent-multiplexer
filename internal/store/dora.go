package store

import (
	"encoding/json"
	"errors"
	"time"

	w "amux/internal/workload"
)

// RecordEvidence is for trusted in-process adapters only. A batch is atomic.
// Immutable facts replay safely, including after daemon restarts.
func (d *DB) RecordEvidence(batch []w.Evidence) error {
	if len(batch) > 1024 {
		return errors.New("oversized evidence batch")
	}
	now := time.Now()
	cut, err := w.Cutoff(now)
	if err != nil {
		return err
	}
	for _, e := range batch {
		if !e.Valid(now.UnixMilli()) || e.At < cut {
			return errors.New("invalid or expired evidence")
		}
	}
	return d.writeTx(func(q querier) error {
		var floor int64
		if err := q.QueryRow("SELECT cutoff FROM project_floor WHERE id=1").Scan(&floor); err != nil {
			return err
		}
		for _, e := range batch {
			if e.At < floor {
				return errors.New("expired evidence")
			}
			data, err := json.Marshal(e)
			if err != nil {
				return err
			}
			if _, err = q.Exec("INSERT OR IGNORE INTO delivery_v1(at,fact) VALUES(?,?)", e.At, data); err != nil {
				return err
			}
		}
		return nil
	})
}

// DeliveryEvidence refuses truncated graphs. A missing edge can change
// the first exposure, the responsible owner or the failure denominator.
func (d *DB) DeliveryEvidence(cut, now int64) ([]w.Evidence, error) {
	rows, err := d.sql.Query(`SELECT at,fact,0,0 FROM delivery_v1
 WHERE at BETWEEN max(?,(SELECT cutoff FROM project_floor WHERE id=1)) AND ?
 UNION ALL
 SELECT p.at,NULL,p.entity,p.value FROM project_v1 p
 JOIN sessions s ON s.incarnation=p.agent JOIN sessions r ON r.incarnation=p.root
 WHERE p.kind=? AND s.incarnation<>'' AND r.incarnation<>'' AND r.id=coalesce(nullif(s.root_id,''),s.id) AND r.root_id=''
 AND p.at>=s.metric_since AND p.at BETWEEN max(?,(SELECT cutoff FROM project_floor WHERE id=1)) AND ?
 LIMIT ?`, cut, now, w.MergedRevision, cut, now, MetricReadLimit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []w.Evidence
	for rows.Next() {
		if len(out) == MetricReadLimit {
			return nil, errors.New("delivery evidence limit exceeded")
		}
		var e w.Evidence
		var data []byte
		if err := rows.Scan(&e.At, &data, &e.PR, &e.Merge); err != nil {
			return nil, err
		}
		e.Kind = w.RevisionMerged
		if data != nil {
			if err := json.Unmarshal(data, &e); err != nil {
				return nil, err
			}
		}
		if !e.Valid(now) {
			return nil, errors.New("invalid delivery evidence")
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
