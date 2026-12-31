package workload

import (
	"strings"
	"time"
)

func PRRevision(repo string, number int, head string) int64 {
	return Key(strings.ToLower(repo), number, head)
}
func CommitID(repo, oid string) int64 { return Key(strings.ToLower(repo), oid) }

// EvidenceKind values are persisted. Append only.
type EvidenceKind uint8

const (
	Proposal EvidenceKind = iota + 1
	SpecCreated
	SpecApproved
	RequiredPR
	RevisionMerged
	CommitIncluded
	Applied
	VerifiedProd
	Assignment
	Remediation
	Impaired
	Restored
	ReleaseCoverage
	IncidentCoverage
	Blocked
	Unblocked
	Published
	HandoffAccepted
	Retired
	ChangeScope
	ActiveWork
)

// Evidence is a trusted local adapter projection. All IDs are opaque,
// tenant-local numeric keys. Zero means absent. Times are Unix milliseconds.
// See docs/level-3/dora.md for the per-kind contract.
type Evidence struct {
	Kind                                                          EvidenceKind
	At, End                                                       int64
	Log, Change, Service, Group, Revision, Position               int64
	PR, Merge, Commit, Apply, Deployment, Incident, Restore, Wait int64
	Parts                                                         int64
}

func (e Evidence) Valid(now int64) bool {
	if e.At <= 0 || e.At > now {
		return false
	}
	project := e.Log != 0 && e.Change != 0
	service := e.Service != 0
	switch e.Kind {
	case Proposal:
		return project
	case SpecCreated, SpecApproved:
		return project && e.Revision != 0
	case ChangeScope:
		return project && service && e.Parts > 0
	case RequiredPR:
		return project && service && e.PR != 0
	case RevisionMerged:
		return e.PR != 0 && e.Merge != 0
	case CommitIncluded:
		return e.Commit != 0 && e.Merge != 0
	case Applied:
		return service && e.Apply != 0 && e.Merge != 0
	case VerifiedProd:
		return service && e.Deployment != 0 && e.Apply != 0
	case Assignment:
		return service && e.Group != 0 && e.Revision > 0 && (e.End == 0 || e.End > e.At)
	case Remediation, Impaired:
		return service && e.Deployment != 0 && e.Incident != 0
	case Restored:
		return service && e.Incident != 0 && e.Restore != 0
	case ActiveWork:
		return project && service && e.End > e.At && e.End <= now
	case ReleaseCoverage, IncidentCoverage:
		return service && e.End > e.At && e.End <= now
	case Blocked, Unblocked:
		return project && service && e.Group != 0 && e.Wait != 0
	case Published, HandoffAccepted, Retired:
		return project && service && e.Group != 0 && e.Revision != 0 && e.Position > 0
	}
	return false
}

const DayMS = int64(24 * time.Hour / time.Millisecond)
