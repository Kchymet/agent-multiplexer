# Living project and owner progress

**Local draft · [LC-progress-views](../lifecycle-decisions.md#lc-progress-views) · pending maintainer approval.**
CLI stack 383 goes first. Follow [#379](https://github.com/Kchymet/agent-multiplexer/pull/379)
and [Harness #309](https://github.com/Kchymet/harness/pull/309) on host CLI and native TUI,
then web, then Android. For this rollout, keep one stack ready at a time.
Arrange independent `b2d2c0` review before each maintainer merge.

Rollup decisions `it-e17ef146` and `it-17004446` are proposals awaiting approval.

## Rows and detail

Keep #379 ordering, archive rules and required coordinator type. Count visible
members under their root once. Each row opens the same read-only detail across
clients, with cutoff, coverage, daily history and contributing evidence in scope.

- **Projects** (`living-project`) show goal, publication stage, accepted/required
  handoffs or confirmed use-only, checklist counts, open PRs, CI and review.
  Detail groups deliverables by state and links evidence to changes and services.
  Completion never supplies an approval or handoff receipt.
- **Owners** (`owner-operator`) show each registry group/service pair once with
  DORA and open work. Detail shows releases, contributing projects, owner-led
  changes, incidents, handoffs and historical assignment intervals.
- **Both** show ready stacks and open decisions with oldest ages. Expand for
  counts and waits by workgroup and a deduplicated total over the same visible
  scope in one registry. Keep reviewer, ad hoc and archived placement intact.

### Open stacks

List **every open stack** in scope, including drafts and blocked stacks.
Show repo, stack number and layers bottom-up. For each layer show PR, base,
current head SHA, draft/ready/closed/merged state, CI and reviewer verdict.
Bind reviewer evidence to repo, PR, exact head and review round.

- **Approved** or **changes requested** requires a current reviewer verdict.
- **Pending** requires an assigned, active round awaiting a verdict.
- **Unknown** means missing or unverifiable evidence. Show **unassigned**
  only on confirmed absence of a round.
- **Superseded** labels an earlier head or replaced round alongside its SHA.
  Always show the current result separately, even when pending or unknown.

Keep GitHub review state separate. Mark a stack ready when its next unmerged
layer targets landing, is out of draft, green and mergeable. Show remaining
gates and whether the maintainer can act now.

### Project checklist

Use a versioned machine-readable checklist in a project document or equivalent
typed lifecycle evidence. Here is a synthetic Gwynlith launch.

```json
{"version":1,"project":"gwynlith-launch","revision":4,"items":[
  {"id":"landing","state":"done","evidence":"release-7"},
  {"id":"signup","state":"built_off","evidence":"flag-3"},
  {"id":"android","state":"in_progress","evidence":"change-2"},
  {"id":"campaign","state":"on_hold","evidence":"pause-1"},
  {"id":"dns","state":"blocked","evidence":"wait-5"},
  {"id":"tour","state":"not_started","evidence":"plan-4"}
]}
```

Show **1 of 6 done**, one built but switched off, one in progress, one on
hold, one blocked and one not started. Resolve the current authorized revision
by project log and stable item ID. Unknown version, conflicting IDs or stale
evidence means unknown affected progress. Never scrape prose or infer launch
from merge. Keep references local and outside metrics.

## Daily rollups and clocks

Reuse host [amux metrics --json](local.md) and [amux metrics --json --dora](dora.md).
These are partial reports. New breakdowns require typed history. Join locally
by authority, incarnation, [registry revision and change links](../lifecycle.md#service-productivity-and-local-l3-joins).
Never infer earlier states from today's snapshot.

For each workgroup and total, use half-open UTC days, clipping today at the
read cutoff. Count distinct repo/PR and native repo/stack IDs separately by
first open, merge and abandonment (closed unmerged) on the event day. Count
a stack merged when all layers merge, abandoned on confirmed terminal closure
with unmerged work. Preserve membership history through retargets. Count CI
failure episodes on first failure until pass, across pending, repeat failures
and head changes per local v1. At day end show open PRs by current verdict,
pending reviewer rounds, open decisions by kind and open stacks by readiness.

| Clock | Start and stop | Unit |
| --- | --- | --- |
| Decision by ask kind | Question creation or first observation, decision raise/reopen/escalation, through committed answer or earlier withdrawal, dismissal, confirmed disappearance, supersession or asking session archive | ask-hours |
| Qualified merge wait | Open, out of draft, required checks green and unmerged, including time awaiting review | PR-hours |
| Actionable maintainer queue | Qualified wait with landing base, correct stack order, mergeability, and all applicable policy gates satisfied, including any required current-head approval by the assigned reviewer. Only maintainer merge remains | PR-hours |
| CI | Required checks queued or running through terminal result, restarting on rerun | PR-hours |
| Review | Assigned reviewer round awaiting verdict through verdict, cancellation or supersession | PR-hours |
| Rework | Draft or active changes requested until both clear | PR-hours |

Show the intersection of qualified wait and pending review explicitly.
Unknown gates prevent a confirmed actionable label. Stop queue time as soon
as any prerequisite lapses.

Close PR clocks at merge or closure. Reopen from fresh evidence. A new head
ends prior intervals and invalidates green and verdicts. Re-evaluate each
condition on that head. Union simultaneous checks or rounds per PR per clock.
Clocks can overlap. For combined elapsed wait union across clocks per PR
before summing distinct PRs. Recompute totals from unique records across
groups. Concurrent PRs accrue separately.

Archived-session asks are stale. Stop at archive, exclude from open and
answered cohorts and require a fresh ask after restore. Preserve prior
answered revisions. Show open ages censored at cutoff separately from
completed durations. Only matched committed answers enter answered wait.

[Local reducer](../../internal/workload/report.go) v1 sums matched answer
durations in `AnswerWaitMS`. `BlockedOnMaintainerMS` unions all observed ask
intervals per agent (open to cutoff), sums across agents and subtracts the
union from running and idle samples. It can extend beyond sampled activity
and has no archive check in the reducer. Show running, idle and maintainer
wait in agent-hours. Recompute archive-aware unions from typed spans before
deducting from raw samples. Never add ask-hours or PR-hours to agent time.

For each scope show clipped daily sums including carry-in. Report sample
size, median, p90 and total full durations by completion cohort (CI attempts
ending, answers committed by kind, PRs merged). For merged PRs compare

- first open to merge,
- **raw green-to-merge**, elapsed from first required-check green on the
  merged head to merge, including drafts, review and later CI reruns,
- **qualified merge wait**, summed qualifying intervals across heads, and
- **actionable queue time**, summed only while the maintainer could merge.

Report coverage, gaps and excluded counts. Split intervals at gaps, exclude
incomplete durations from distributions and reserve zero for observed absence.

**Synthetic hour, 09:00–10:00 UTC.** A draft landing PR starts CI at 09:00,
goes green at 09:10, becomes ready and requests review at 09:20, clears its
last gate with approval at 09:40 and merges at 10:00. Raw green-to-merge
is 50 minutes. Of 40 qualified merge minutes, 20 overlap review and 20
are actionable. Rework (20), CI (10), review (20) and qualified wait (40)
cover 60 distinct PR-minutes. One continuously running
agent asks a question at 09:10 and raises a decision at 09:20. Answers at
09:30 and 09:40 respectively yield 40 ask-minutes, 30 maintainer-wait
agent-minutes and 30 running agent-minutes.

## Owner delivery

Use the last **30 complete UTC days** ending at today's 00:00 UTC. Per
service count distinct verified production deployments, proposal-to-production
lead for those deployments, failed/eligible deployments and incident-to-verified
restore for restorations in the window. Attribute releases at exposure using
historical assignments. Count each release once across contributing PRs.
Apply [DORA follow-up and coverage](dora.md) to each release in the 30-day
view, excluding immature and uncovered outcomes. Label v1's sliding failure
cohort separately in detail. Missing joins, emitters or denominators mean
unknown. Show coverage per metric.

## Access and deferred cloud questions

Metrics are host-only today. Typed metadata grants no access to underlying
evidence such as questions, answers, identities or receipts. For future
on-demand reads over an authenticated device/relay path, the authoritative
host checks current project, log and field permissions on every read and
page. Deny access if scope cannot be verified. Keep joins on the host and
results only in memory. Clear results on disconnect, revocation, account
change or backend switch. Refetch on reconnect. No additional permissions,
replication or cloud export.

**LOCAL ONLY** · Two OPEN items from archived workgroup `5eaa99`.
Re-raise only when cloud sharing is actually scheduled. Both are [proposals](privacy.md). Neither is approved or a current promise.

- **OPEN `it-fb562c32`** — Domain deny wins. Allow individual opt-in
  (default off) or whole-domain sharing. Show effective policy and revoke control.
- **OPEN `it-0de171bf`** — Proposed withdrawal notice would promise
  prompt deletion, removal of attributable cloud data and rollup rebuilds
  within 30 days, plus disclosure of backup expiry.
