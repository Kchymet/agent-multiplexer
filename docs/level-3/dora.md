# Local service delivery v1

Run on the host against one local registry.

```sh
amux metrics --dora
amux metrics --dora --follow-up-days 14 --json
```

The service is the unit of accountability. The owner-operator role maps
to Level 3 owner. JSON includes owner intervals, verified releases with
their accountable group and failure outcome, project contributions,
handoffs, incidents and flow by change. Numeric keys are local only.
A missing value is `?` or JSON null. Counts describe retained observations.
No service evidence yields an empty report.

## Sliding change failure rate

The global default is seven 24-hour days. In host config.json choose
whole days (1–365) keyed by the local numeric service and group IDs
shown in the report. Keep the local metrics retention setting.

```json
{
  "metrics": {
    "retentionDays": 60,
    "failureWindow": {
      "defaultDays": 7,
      "services": {"101": 14},
      "owners": {"22": 10}
    }
  }
}
```

Resolve W per deployment at read time. Explicit `--follow-up-days N`
is a what-if override for this report only, even when N is 7. Otherwise
service wins, then the accountable group at verified exposure, then the
global default. An unknown owner skips the group lookup. Ownership changes
preserve earlier attribution. Policy changes recompute retained history.

At cutoff T, consider verified releases in **(T − 2W, T − W]**. The
observation cohort slides continuously and spans one full window. With
W = 7 days, releases aged 7 to under 14 days qualify. Younger releases
are immature even when already impaired. Older releases age out. For a
release at t require complete incident coverage of **[t, t + W)**.
Count the deployment once if remediation was required in that interval,
regardless of how many incidents or updates were linked.

Divide failed by eligible deployments across the service, pooling counts
when historical owners have different windows. No eligible releases means
unknown. Each JSON rollout includes its window, source and cohort status.
The cohort breakdown shows service release-feed coverage in milliseconds
and excluded counts for each effective window. Partial release coverage
limits results to observed releases. Missing incident coverage excludes
the individual release. Retain at least twice the largest window plus
any needed history for complete coverage. Longer windows can exceed
available retention and produce partial or unavailable results.

## Producers and gaps

The existing PR watcher requests mergeCommit alongside headRefOid in its
normal reads. A merged observation with source time and both OIDs adds a
numeric revision-to-merge edge via the bounded project queue. The project
store fences agent and root incarnations. No new GitHub call, raw OID,
title or URL enters delivery storage. An unobserved merge, a dropped queue
entry or a deleted session can leave a gap. Push time cannot supply commit
time.

The remaining inputs require trusted local adapters. No registry history,
project log, pipeline, release or incident feed is bundled here. Harness
stage snapshots, promotion approval, CI and infra apply status cannot
prove production exposure or causality. Until adapters exist the watcher
alone produces no service DORA values. There is no manual import step,
remote endpoint, upload, workflow, probe or deployment action.

## Adapter contract

Call `(*store.DB).RecordEvidence([]workload.Evidence)` from a trusted host
worker outside daemon locks. Use immutable numeric projections from the
same tenant, Unix millisecond occurrence times in At and nonzero opaque
IDs. Use workload.Key with a fixed namespace and stable source identity
for nonnumeric IDs. Never hash descriptions or other content. The adapter
must authenticate sources, fence retired writers and resolve identities
before projection. Each batch of at most 1024 rows commits atomically.
Replay identical facts after a restart. Future, invalid and expired rows
reject the batch. The [local retention floor](local.md) applies to both
tables. A read exceeding 250,000 facts fails to avoid a truncated graph.
An expired edge needs fresh authoritative evidence to participate again.

Example from a local pipeline adapter with verified release evidence
(`w` imports `amux/internal/workload`). Each included merge has its own
Applied row. Release evidence may arrive separately or out of order.

```go
return db.RecordEvidence([]w.Evidence{
    {Kind: w.Applied, Service: service, Apply: apply, At: appliedAt,
        Merge: w.CommitID(repo, mergeSHA)},
    {Kind: w.VerifiedProd, Service: service, Apply: apply,
        Deployment: rollout, At: verifiedExposureAt},
})
```

| Producer | Required fields in addition to Kind and At |
| --- | --- |
| Registry | Assignment carries Service, Group, increasing Revision and exclusive End (0 open). Close an open span by reissuing the same start and group at a higher revision. Distinct overlapping owners leave attribution unknown. Owner at verified prod retains the release and its failure outcome through transfers. |
| Project log | Proposal carries Log (project incarnation) and stable Change. SpecCreated and optional SpecApproved also need Revision. Approval never resets the start. |
| Service scope | ChangeScope carries Log, Change, Service and Parts (final required PR revision count). RequiredPR repeats those IDs with PR from w.PRRevision(repo, number, headSHA). Emit only final required revisions. Conflicting counts suppress completion. |
| SCM | RevisionMerged carries PR and Merge from w.CommitID(repo, mergeSHA). CommitIncluded carries Merge and Commit from w.CommitID(repo, commitSHA) with At equal to committed time. Supply explicit squash lineage. |
| Delivery | Applied and VerifiedProd as above. Include every required merge present in the release. Use stable service deployment IDs across replicas and retries. Exclude staging, skipped and aborted releases. Verify actual production exposure even for unhealthy releases. A separately released rollback gets its own ID. |
| Incident | Remediation links Service, original Deployment and Incident when remediation becomes necessary. Impaired uses those keys at impact onset. Restored carries Service, Incident and Restore at verified restoration. Use a distinct incident ID per impairment episode. |
| Coverage | ReleaseCoverage and IncidentCoverage certify complete observation for Service over [At, End). Only attest closed periods including explicit zero periods. |
| Handoff | Published, HandoffAccepted and Retired carry Log, Change, Service, Group, Revision and log Position. These transitions alone imply no wait. |
| Changed boundary | Blocked and Unblocked carry Log, Change, Service, blocking Group and unique Wait. Consumption of a published interface is self-service. ActiveWork carries Log, Change, Service and exclusive End for measured active work only. |

## Reading the report

- Feature time runs from the earliest retained proposal or spec creation
  to the first verified service deployment including every required PR.
  Commit time runs from each included commit to first verified exposure
  per service. Show nearest-rank p50 and p90 in ms. A batch can complete
  many changes and one change can reach several services. Project counts
  are non-additive. Open ages indicate missing completion evidence.
- Frequency divides distinct covered releases by covered time in weeks.
  The sliding failure cohort above applies only to change failure rate.
- Recovery spans linked impairment to first verified restoration per
  service incident. Outstanding ages are separate. Agent activity cannot
  establish restoration.
- Flow clips explicit waits to the service change lifetime, unions overlaps
  per blocker and then across groups and services. Open waits run to the
  cutoff or delivery. Elapsed time ends at the last observed required
  service delivery or cutoff for incomplete work. Blocked share uses
  elapsed time. Efficiency requires measured active intervals and divides
  their union outside observed waits by elapsed time. Unobserved time is
  never counted as work. These are partial observations within retention.
