package store

import (
	w "amux/internal/workload"
	"testing"
	"time"
)

func TestDeliveryEvidence(t *testing.T) {
	db, s := metricDB(t)
	now := time.Now().UnixMilli()
	pr := w.PRRevision("org/repo", 1, "head")
	merge := w.CommitID("org/repo", "merge")
	batch := []w.Evidence{
		{Kind: w.SpecCreated, At: now - 100, Log: 1, Change: 2, Revision: 3},
		{Kind: w.ChangeScope, At: now - 90, Log: 1, Change: 2, Service: 4, Parts: 1},
		{Kind: w.RequiredPR, At: now - 80, Log: 1, Change: 2, Service: 4, PR: pr},
		{Kind: w.Applied, At: now - 40, Service: 4, Merge: merge, Apply: 5},
		{Kind: w.VerifiedProd, At: now - 10, Service: 4, Apply: 5, Deployment: 6},
	}
	if err := db.RecordEvidence(append(batch, w.Evidence{Kind: w.VerifiedProd, At: now})); err == nil {
		t.Fatal("invalid batch")
	}
	read := func() []w.Evidence {
		es, err := db.DeliveryEvidence(1, now)
		if err != nil {
			t.Fatal(err)
		}
		return es
	}
	if len(read()) != 0 {
		t.Fatal("partial write")
	}
	for range 2 {
		if err := db.RecordEvidence(batch); err != nil {
			t.Fatal(err)
		}
	}
	if len(read()) != len(batch) || w.BuildDelivery(read(), 1, now, 7).Services[4].Feature.N != 0 {
		t.Fatal("missing merge")
	}
	if err := db.RecordMetrics(s, []w.Fact{{Kind: w.MergedRevision, At: now - 50, Entity: pr, Value: merge}}); err != nil {
		t.Fatal(err)
	}
	if n := w.BuildDelivery(read(), 1, now, 7).Services[4].Feature.P50MS; n == nil || *n != 90 {
		t.Fatal(n)
	}
	if err := db.ExpireMetrics(now); err != nil {
		t.Fatal(err)
	}
	if len(read()) != 0 || db.RecordEvidence(batch) == nil {
		t.Fatal("expiry floor")
	}
}
