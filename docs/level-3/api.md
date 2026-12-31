# Level 3 API proposal

[Roadmap](README.md) · [Metrics](metrics.md) · [Privacy](privacy.md)

This is a logical v1 contract. Transport bindings require separate review.
Keep current Direct queue, session and event schemas unchanged.

## Local reads

`Summary(scope, selector?, startMs, endMs, comparison?)` serves CLI and
dashboard from the same bounded snapshot. Scope is agent, workgroup,
project, owner, reviewer, service, local tenant or domain. Resolve local
selectors against the authenticated tenant and current access to history.
Use an incarnation for an agent attempt and a stable `group_id` for an
explicitly linked workgroup history. A local `agent_type` filter selects
the built-in or custom role recorded at occurrence. The `service` scope
selects a local `service_id` for lifecycle and DORA measures owned by the
`owner` role. Selecting a scope never assigns an agent type.
Require read permission for the entire
requested scope. Return unavailable for missing producer evidence.
Forbid selectors on domain queries. Validate half-open UTC ranges against
retention. Only the previous equal period is available for comparison.

Example local result for a requested domain view during an outage follows.

```json
{
  "version": 1,
  "requestedScope": "domain",
  "effectiveScope": "local",
  "reason": "offline",
  "startMs": 1798761600000,
  "endMs": 1798848000000,
  "asOfMs": 1798848000000,
  "coverage": "complete",
  "comparison": null,
  "metrics": [
    {"name":"goal_completion","unit":"ratio","eligible":4,"completed":2,
     "open":2,"missing":0,"value":0.5}
  ]
}
```

Return sample count, eligible count, missing and censored counts where
applicable. Missing values and zero denominators return null with a reason.
Duration histograms use milliseconds with upper-exclusive boundaries at
60,000, 300,000, 1,800,000, 7,200,000 and 86,400,000 plus overflow.
Merge matching bins and recompute ratios from totals. Never average host
percentiles or rates. Report percentile intervals only. Do not compare
incompatible coverage. Invalid ranges, forbidden scope and unknown versions
are explicit errors. A fallback requires independent local authorization.

## Policy control plane

| Proposed operation | Authority and effect |
| --- | --- |
| `ReadPolicy` | Show applicable mode, effective grant, origin, start, expiry, TTLs and deletion status |
| `PreviewChange` | Return affected devices and scope, eligibility boundary and history loss without changing state |
| `SetDomainMode` | Domain admin confirms local, deny, allow individual or enable all |
| `SetParticipation` | Account holder confirms opt-in or rejoin under current policy |
| `Withdraw` | Account holder revokes everywhere, even from a different device |
| `SetRetention` | Authorized owner shortens or extends within tenant limits |
| `ClearLocal` | Authorized local owner confirms local purge |
| `DeletionStatus` | Authorized requester checks pending, failed or verified removal |

Use authenticated control sessions, role checks and compare-and-set policy
versions for grants and edits. Reject stale writes with current effective
state. Revocation is idempotent and takes priority over concurrent grants.
Require renewed confirmation after a conflict. Return pending until erasure
is verified. These operations carry no measurements. Account identity stays
in existing access controls and never becomes a metric dimension.

## Aggregate transport

Use a fixed schema negotiated by the authorized channel. The service opens
one collection round per complete UTC day for a domain. Bind the window and
policy to the channel. The only measurement body in the initial proposal
is an ordered array of nonnegative integer counts and fixed histogram bins.

```json
[20,15,[7,6,5,5,5,5]]
```

Positions are eligible goal starts, completions in that cohort and matched
decision wait counts in the six duration bins above. Restrict this daily
denominator to all eligible starts that day. Count completions by day end.
Derive longer comparisons from the same daily cohorts. Label this difference
from local window completion. Additional reviewed layouts can carry PR
outcome counts and cycle bins, CI episodes and recoveries, interruptions,
resume outcomes, stall durations and cost bands in one fixed currency.
Negotiate each independently so suppression of one layout does not expose
another. No runtime extension may add fields.

- No IDs of any kind, even hashes or pseudonyms. No free text, labels,
  timestamps, choices, answers, links, raw payloads, tracing tags or custom
  routing fields. Never serialize a local selector or type into a domain
  request. Keep measurement bodies out of logs and diagnostics.
- Reject wrong shapes, negative, fractional, overflowing or inconsistent
  counts and unapproved layouts. Proposed minimum is five independent
  contributors per disclosed cell, including inferable complements. Check
  locally before sending and again before publication. Suppress the whole
  round if independence or safety cannot be proved. Counts alone cannot
  prove distinct contributors. Require disjoint ownership at admission.
- Allow one response per authorized pool channel per round. Consume once,
  discard per-channel buffers after reduction and keep no contributor map.
  Abort ambiguous retries, missing participants or policy changes. Atomically
  replace a complete result, never increment on retry. Never reconstruct
  totals across hosts for entities without a single authoritative owner.
- Publish fixed periods only. Suppress small groups, overlapping slices and
  comparisons that permit differencing. If these controls or authenticated
  coordination are unavailable, remain local. Test malformed vectors,
  duplicate channels, stale grants and revocation racing publication.
