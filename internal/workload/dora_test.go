package workload

import (
	"reflect"
	"slices"
	"testing"
)

func TestDeliveryGraph(t *testing.T) {
	es := []Evidence{
		{Kind: ActiveWork, Log: 1, Change: 2, Service: 3, At: 10, End: 29},
		{Kind: Proposal, At: 10, Log: 1, Change: 2},
		{Kind: SpecCreated, At: 11, Log: 1, Change: 2, Revision: 3},
		{Kind: SpecApproved, At: 12, Log: 1, Change: 2, Revision: 3},
		{Kind: ChangeScope, At: 13, Log: 1, Change: 2, Service: 3, Parts: 2},
		{Kind: RequiredPR, At: 14, Log: 1, Change: 2, Service: 3, PR: 4},
		{Kind: RequiredPR, At: 15, Log: 1, Change: 2, Service: 3, PR: 5},
		{Kind: RevisionMerged, At: 16, PR: 4, Merge: 6},
		{Kind: RevisionMerged, At: 17, PR: 5, Merge: 7},
		{Kind: CommitIncluded, At: 13, Merge: 6, Commit: 8},
		{Kind: Applied, At: 18, Service: 3, Merge: 6, Apply: 9},
		{Kind: VerifiedProd, At: 20, Service: 3, Apply: 9, Deployment: 10},
		{Kind: Assignment, At: 1, End: 30, Service: 3, Group: 1, Revision: 1},
		{Kind: Assignment, At: 30, Service: 3, Group: 2, Revision: 2},
		{Kind: Applied, At: 28, Service: 3, Merge: 6, Apply: 11},
		{Kind: Applied, At: 28, Service: 3, Merge: 7, Apply: 11},
		{Kind: VerifiedProd, At: 30, Service: 3, Apply: 11, Deployment: 12},
		{Kind: ChangeScope, At: 13, Log: 1, Change: 2, Service: 4, Parts: 1},
		{Kind: RequiredPR, At: 14, Log: 1, Change: 2, Service: 4, PR: 4},
		{Kind: Applied, At: 20, Service: 4, Merge: 6, Apply: 9},
		{Kind: VerifiedProd, At: 24, Service: 4, Apply: 9, Deployment: 10},
	}
	for i, x := range [][4]int64{{3, 5, 10, 15}, {3, 5, 13, 18}, {4, 6, 16, 29}} {
		w := Evidence{Kind: Blocked, At: x[2], Log: 1, Change: 2, Service: x[0], Group: x[1], Wait: int64(i + 1)}
		es = append(es, w)
		w.Kind, w.At = Unblocked, x[3]
		es = append(es, w)
	}
	d := BuildDelivery(es, 1, 100, 7)
	s := d.Services[3]
	if s.Feature.N != 1 || *s.Feature.P50MS != 20 || s.Commit.N != 1 || *s.Commit.P50MS != 7 || s.Projects[0].Approvals != 1 || *s.Projects[0].Owner != 2 || s.Owners[1] != 1 || s.Owners[2] != 1 || *d.Services[4].Feature.P50MS != 14 {
		t.Fatalf("%+v", s)
	}
	f := d.Flow[0]
	if *f.BlockedMS != 14 || f.ByGroupMS[5] != 8 || f.ByGroupMS[6] != 8 || *f.BlockedShare != 0.7 || *f.Efficiency != 0.25 {
		t.Fatal(f)
	}
	slices.Reverse(es)
	if !reflect.DeepEqual(d, BuildDelivery(append(es, es...), 1, 100, 7)) {
		t.Fatal("replay changed results")
	}
}

func TestDeliveryCoverage(t *testing.T) {
	now := 10 * DayMS
	es := []Evidence{
		{Kind: VerifiedProd, Service: 1, Deployment: 1, Apply: 1, At: DayMS},
		{Kind: VerifiedProd, Service: 1, Deployment: 2, Apply: 2, At: 2 * DayMS},
		{Kind: VerifiedProd, Service: 1, Deployment: 3, Apply: 3, At: 9 * DayMS},
		{Kind: ReleaseCoverage, Service: 1, At: DayMS, End: 8 * DayMS},
		{Kind: ReleaseCoverage, Service: 1, At: 2 * DayMS, End: 8 * DayMS},
		{Kind: IncidentCoverage, Service: 1, At: DayMS, End: 8 * DayMS},
		{Kind: Remediation, Service: 1, Deployment: 1, Incident: 7, At: DayMS + 8},
		{Kind: Remediation, Service: 1, Deployment: 1, Incident: 8, At: DayMS + 10},
		{Kind: Impaired, Service: 1, Deployment: 1, Incident: 7, At: DayMS + 4},
		{Kind: Impaired, Service: 1, Deployment: 1, Incident: 8, At: DayMS + 6},
		{Kind: Restored, Service: 1, Incident: 7, Restore: 9, At: DayMS + 12},
		{Kind: ReleaseCoverage, Service: 2, At: DayMS, End: 8 * DayMS},
	}
	d := BuildDelivery(es, 1, now, 7)
	s := d.Services[1]
	if *s.PerWeek != 2 || s.Eligible != 1 || s.Failed != 1 || s.Immature != 1 || s.Uncovered != 1 || *s.FailureRate != 1 || *s.Recovery.P50MS != 8 || len(s.OngoingMS) != 1 || s.Unowned != 3 {
		t.Fatal(s)
	}
	if *d.Services[2].PerWeek != 0 || d.Services[2].FailureRate != nil {
		t.Fatal("covered zero")
	}
	if one := BuildDelivery(es, 1, now, 1).Services[1]; one.FailureRate != nil || one.Older != 2 || one.Uncovered != 1 {
		t.Fatal("follow-up")
	}
	s = BuildDelivery(es[:3], 1, now, 7).Services[1]
	if s.PerWeek != nil || s.FailureRate != nil || s.Commit.P50MS != nil || s.Feature.P50MS != nil {
		t.Fatal("missing evidence")
	}
}

func TestDeliveryHandoffAndGaps(t *testing.T) {
	es := []Evidence{
		{Kind: Assignment, At: 1, Service: 1, Group: 5, Revision: 1},
		{Kind: Assignment, At: 1, End: 10, Service: 1, Group: 5, Revision: 2},
		{Kind: Assignment, At: 10, Service: 1, Group: 6, Revision: 3},
		{Kind: Assignment, At: 20, Service: 1, Group: 7, Revision: 4},
		{Kind: VerifiedProd, At: 10, Service: 1, Deployment: 1, Apply: 1},
		{Kind: VerifiedProd, At: 20, Service: 1, Deployment: 2, Apply: 2},
		{Kind: Proposal, At: 1, Log: 2, Change: 3},
		{Kind: ChangeScope, At: 2, Log: 2, Change: 3, Service: 1, Parts: 1},
		{Kind: Published, At: 3, Log: 2, Change: 3, Service: 1, Group: 5, Revision: 1, Position: 1},
		{Kind: HandoffAccepted, At: 4, Log: 2, Change: 3, Service: 1, Group: 6, Revision: 1, Position: 2},
	}
	d := BuildDelivery(es, 1, 30, 7)
	s := d.Services[1]
	if *s.Rollouts[0].Owner != 6 || s.Rollouts[1].Owner != nil || len(s.Assignments) != 3 || len(s.Handoffs) != 2 || d.Flow[0].BlockedMS != nil || d.Flow[0].Efficiency != nil {
		t.Fatal(s, d.Flow)
	}
	es = append(es, Evidence{Kind: Blocked, At: 5, Log: 2, Change: 3, Service: 1, Group: 5, Wait: 1}, Evidence{Kind: Unblocked, At: 8, Log: 2, Change: 3, Service: 1, Group: 6, Wait: 2})
	f := BuildDelivery(es, 1, 30, 7).Flow[0]
	if f.Open != 1 || f.Unmatched != 1 || *f.BlockedMS != 25 {
		t.Fatal(f)
	}
}
