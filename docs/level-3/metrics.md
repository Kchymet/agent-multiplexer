# Level 3 measurement design

[Roadmap](README.md) · [API](api.md) · [Privacy](privacy.md)

[Local v1](local.md) is available now. The following target design extends
that release. Local v1 permits bounded metadata replay from pinned private
transcripts. The proposed cloud path has no access to these sources.

## Local producer contract

Proposed `internal/workload` registers typed adapters at build time. Each
registration declares version, allowed enums, unit, source clock, identity
and transition key, reset behavior, reducer, applicable scopes, histogram
edges, retention class and replay fixtures. New metrics start local only.
No arbitrary labels, runtime plug-ins or user-provided queries.

Within a tenant partition, capture occurrence and observation time in Unix
milliseconds, source sequence, agent and root incarnations at occurrence,
local entity and revision, event kind, outcome, optional numeric value and
quality (exact, observed, missing). Use [SessionIdentity](../../internal/store/identity.go)
for both session and root. Snapshot the owning goal generation when known.
Never copy prompts, objectives, answers, review text, URLs or raw events.
Keep correlation keys local. Membership changes never rewrite history.

Assign one producer per entity across the pool and fence old writers on
transfer. Emit outside global locks through a bounded nonblocking queue.
For durable transitions needing atomicity use a minimal same-transaction
projection with a savepoint. On projection failure preserve the primary
operation and mark coverage incomplete. Drain asynchronously. Commit the
unique transition key, reducer update and cursor together. Replays are
idempotent. Reorder by source sequence within a bounded window, flag late
gaps and clock regressions. Never infer missing events from transcript text.

## Typed local attribution

Snapshot the following proposed fields from authoritative assignments at
event time. Keep them in the tenant partition. None is an export dimension.

| Local field | Meaning and counting rule |
| --- | --- |
| `agent_type` | The three built-in roles are `project`, `owner` and `reviewer`. Custom agent definitions are also supported. Keep the harness and model separate. |
| `group_id` | Stable logical group across coordinator replacement, restarts and runtime changes. Only an explicit continuity record can carry it forward. Never recycle it. |
| `project_id`, `owner_id` | Project and accountable owner at the transition. An ownership change starts a new attribution interval. |
| `reviewer_id` | Explicit reviewer assignment for a review round. Keep separate from the change owner and author. |
| `service_id` | Local scope for the service whose lifecycle or deployment is observed. A project may touch several services. |

The `project` role tracks project outcomes, `owner` owns service lifecycle
and DORA measures, and `reviewer` tracks review outcomes. Custom definitions
can reuse registered measures through explicit local mappings. Keep unmapped
types in overall coverage without inferring a built-in role. Custom definitions
cannot extend the export schema.

Keep agent and root incarnations alongside the stable group. Use incarnations
to fence live writes, authorize access and distinguish attempts. Use the
stable group only to roll up explicitly linked history. A new runtime does
not create a second project or complete the old assignment. Never derive
identity from a display name, branch, GitHub login or prompt. Missing links
leave the observation in local coverage totals without guessing an owner.
Count an outcome once at its native scope even when several roles contributed.

## Project outcomes

Follow an explicitly started project through active, blocked, accepted,
cancelled or superseded states. Require a structured acceptance decision
from an authorized owner. A goal completion, merged PR or archived group
alone cannot establish acceptance. Record first acceptance and subsequent
reopens separately. For projects started in the window, show the fraction
in accepted state at cutoff over all starts, alongside open, reopened, cancelled
and superseded counts. Show time to first acceptance, blocked intervals,
linked PR rework and attributable cost coverage. Count a project spanning
groups once in the tenant total. Credit each transition to its then-owner
and show handoffs separately.

## Pull requests and CI

Consume [prwatch.Change](../../internal/prwatch/prwatch.go) before
[emitPRState](../../internal/daemon/prwatch.go) formats messages. Use
[SessionPR](../../harnessproto/session.go) and [GitHub times](../../internal/prwatch/gh.go).
[Stored state](../../internal/store/prs.go) is the last observation only.

- Count a repository and PR number once per scope. Assign a single owning
  member for additive totals. Track first observed draft, ready, review,
  changes requested, approval, conflict and terminal transitions separately.
  Count creation in its creation window. Report creation-to-merge and
  creation-to-close-without-merge in the terminal window using source times.
  A missing source time excludes the duration. Preserve reopen episodes.
- Start one observed rework episode on failure. Repeated failure and pending
  keep it open. Pass closes it. Count time to recovery for recovered episodes
  and show unresolved or terminated episodes separately. Empty checks never
  imply success. Polling can miss transitions. No commit, rerun or blame
  inference. Never add GitHub calls.

## Review quality

The watcher exposes latest reviews and requests. It cannot reconstruct every
assignment, finding or resolution. Require structured local events linking a
review request, reviewer, PR revision, submission and independent disposition.
Keep finding references local and discard the discussion itself.

- Count one requested round per reviewer and revision. Measure request to
  first submitted review, outstanding age and requested rounds completed by
  cutoff. Show cancelled, reassigned and superseded requests separately.
  Count repeat submissions once. Track time from a new request after changes
  to re-review. Report self-review separately from independent review.
- Deduplicate linked findings across rounds. Show independently confirmed
  findings over adjudicated findings, with rejected, duplicate, disputed
  and unassessed counts visible. Measure confirmation to verified fix,
  unresolved age and reopened fixes. Attribute shared findings once in
  group totals. A dismissal alone does not establish a false positive.
- For merged changes with a complete follow-up window (proposed 30 days),
  show changes with a confirmed linked escaped defect over eligible reviewed
  changes. Require explicit incident or defect attribution. Exclude immature
  cohorts and report linkage coverage. This is a change-level signal and
  cannot establish which reviewer could have caught the defect.

**Anti-gaming limits.** Comment volume, speed, approval rate and finding
counts reward noise, rubber-stamping or selective assignments in isolation.
Show denominators, unreviewed work, missing evidence and comparable risk
bands where independently classified. Never rank reviewers, set quotas,
combine signals into a score or use them to gate merges. Missing independent
adjudication yields unavailable quality measures, even with many comments.

## Goals and cost

Capture status changes at the [Claude state](../../internal/claudegoal/claudegoal.go)
and [Codex observer](../../internal/codexapp/goals.go) boundaries. Normalize
Claude seconds and validate native timestamp units. Introduce a local
generation on creation or replacement. Preserve it on pause and resume.
Unknown observation is neither clear nor completion.

For goals started in the selected period report distinct completed by period
end divided by distinct starts. Count the first explicit completion once.
Break out open, replaced and cleared outcomes. Report elapsed time from
creation to completion for completed goals. Sum observed active intervals
clipped to the window. Keep input, blocked, paused, budget and other waits
separate. End observation at a gap. Attribute member work only with an
explicit goal association.

Codex `GoalState` retains cumulative tokens but omits native
`TimeUsedSeconds`. Use monotone differences within a generation for window
usage. Missing baselines or resets yield unknown deltas.
[Claude](../../internal/runtimeevents/claude.go) reports combined usage and
[Codex](../../internal/runtimeevents/codex.go) can fall back from last to
total usage. Never sum these blindly or add them to native goal counters.
Report money only from attributed billing evidence in integer minor units
per currency, with coverage. No inferred price or cross-currency sum.

## Inbox and response time

The [decision picker](https://github.com/Kchymet/agent-multiplexer/pull/362)
builds on [save before delivery](https://github.com/Kchymet/agent-multiplexer/pull/361).
Apply the same rules across CLI, dashboard, Direct and web clients.

1. [Item](../../internal/items/items.go) `Created` and the raised event's
   `At` are creation times in Unix ms. History is capped at 32. Capture each
   [raise, refresh or reopen](../../internal/store/items.go) transactionally
   with original Source, optional Workgroup and goal at that instant.
   [DecisionID](../../internal/queue/inbox.go) changes on re-raise or reopen.
   Key a question locally by entry ID and kind. Track logical items separately.
2. [Accepted](../../internal/daemon/answer_delivery.go) is sampled before
   saving. Count a decision answer only when [SaveAnswer](../../internal/store/answers.go)
   commits the unique `inbox_answers.id` and atomic decision closure.
   Project acceptance in that transaction before pruning. Terminal rows
   older than 30 days may disappear. Active failure references are protected.
   Never attribute to the delivery target or count taps, generic done,
   retries, delivery or rollback as acceptance.
3. Measure revision raise to acceptance for matched pairs. Show outstanding
   age at cutoff, supersession, dismissal and unanswered closure separately.
   Other [queue kinds](../../internal/daemon/queue.go) need their own start
   evidence and outcome. No durable first view exists. Future time-to-view
   requires a first visible detail receipt per revision across all clients,
   deduplicated at the daemon. Listing or prefetching is insufficient.

## Interruption and recovery

[Recovery PR](https://github.com/Kchymet/agent-multiplexer/pull/365) supplies
[eligibility](../../internal/daemon/recovery_target.go),
[evidence](../../internal/daemon/recovery_evidence.go) and a
[scheduler](../../internal/daemon/recovery.go). Its mutable record and
journal messages cannot reconstruct a complete event history.

Emit typed interruption, saved attempt ordinal, deferred, unconfirmed,
delivered, verified progress and exhausted transitions. Key episodes by
assignment, goal generation and interruption sequence locally. Measure
interruption to first confirmed resume and to subsequent verified progress
separately. Record manual and automatic paths only with explicit evidence.
Keep a new assignment separate. Disabled recovery means unavailable automatic
coverage. Never change [the recovery policy](../recovery.md).

A proposed stall starts after a configurable interval without observed
progress during active work with continuous coverage. End once on progress
or censor on interruption, gap or stop. Exclude sleep, scheduled wake,
permission, input, review and merge waits and deliberate holds. No probing,
alerting or automated action follows.

## Acceptance cases

| Fixture | Required result |
| --- | --- |
| Two members observe one PR, fail/fail/pending/pass then replay | One workgroup PR and one recovered cycle |
| Goal active 5 min, paused 3, active 2, complete twice | One completion, 10 min elapsed, 7 active |
| Re-raise at 20 s, stale answer rejected, commit at 27 s, retry delivery | One superseded revision, one accepted, 7 s wait |
| Three saved attempts without progress and one escalation | One episode, three attempts, no verified recovery |
| Restart, reused session ID, missing goal, queue overflow | No cross-incarnation attribution, explicit gaps |
| Two pools observe a transfer mid-window | Fence former owner or suppress uncertain totals |
| Same group switches harness and owner, late event from retired writer | One project, two attribution intervals, stale write rejected |
| One owner manages two services | One owner role, two independent service histories |
| Custom definition without a mapping | Included in local coverage, no inferred role or new export field |
| Two reviewers on one revision, duplicate submission and shared finding | Two requested rounds, at most two first responses and one group finding |
| Approval without disposition, defect window still open | Quality and escape rate unavailable |
| One production rollout, three replicas, two linked incidents | One deployment and at most one failed deployment |

## Service lifecycle and DORA

For each `service_id`, attribute lifecycle and DORA events to the `owner`
responsible at occurrence. A handoff preserves the service history and starts
a new owner interval. Count each rollout once across that boundary.
Track registration, activation, ownership transfer, suspension, restoration
and retirement per service. Measure time to first activation, active periods
and observed interruptions separately from agent uptime. A runtime restart
is not a service outage. Require explicit service health evidence for impact.

Future read-only deployment and incident producers must identify the service,
environment, logical rollout, included changes and linked failure locally.
Define production and rollback policy before counting. Deduplicate replicas,
retries and repeated incident updates. Exclude staging and aborted rollouts
that never reached production. Count an independently released rollback as
a distinct rollout and link remediation to the original failure.

| Service measure | Definition |
| --- | --- |
| Deployment frequency | Distinct releases reaching production per covered period, including measured zero periods |
| Change lead time | Commit time to first production exposure per linked change and service |
| Change failure rate | Production releases requiring remediation divided by eligible production releases over a fixed, fully observed follow-up window |
| Failed deployment recovery time | Linked production impairment to verified restoration, with ongoing failures and their ages separate |

Report missing links, partial periods and observation windows. Never infer
deployment from merge or green CI, or restoration from an agent resume.
Exercise synthetic fixtures only. Metrics never start a service, probe,
workflow, deployment or rollback.
