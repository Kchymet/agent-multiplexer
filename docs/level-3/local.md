# Local project metrics v1

Collection is on by default for every registered agent in this daemon or
pool store, including archived history where evidence remains. Run these
commands on the host.

```sh
amux metrics
amux metrics --all
amux metrics --workgroup 5eaa99
amux metrics --agent 000eea --json
```

The default summary shows totals and up to 12 workgroups by distinct observed
PR count. Use `--all` for every row, or `--workgroup` and `--agent` individually
for detail. Names appear only in the host text summary. JSON keeps the full
v1 report. Open requires an explicit [watcher read](../pr-watch.md#polling)
within twice the polling interval, inclusive (six minutes by default).
Unchanged successful reads renew freshness. Cached and failed reads do
not. A separate unknown count covers stale or missing state. Historical
opened, merged and abandoned events can fall in different periods.
Bars compare observed agent time. Wait measures time waiting on the maintainer.
Outstanding asks are pending questions and global decision requests.
Resolved items count closures across item kinds, including dismissals.
A closure need not represent an answer. Filters narrow the entire report,
including the total. A standalone
session is its own root. The domain is exactly one SQLite registry. Hosts,
pools and external providers are never combined. A session client cannot
read metrics, even for its own group. There is no metrics RPC, dashboard,
Direct binding, upload, network destination or cloud switch.

The host config.json accepts an optional section.

```json
{"metrics":{"retentionDays":30}}
```

Choose 1 through 365 whole days. The default is 30. Invalid settings block
reads and stop the sampler. The small transactional inbox projection remains
part of local item persistence. Reads apply the rolling cutoff immediately.
The daemon advances a durable expiry floor on startup and every 30 seconds,
deleting up to 4096 expired rows per pass. Increasing retention cannot
reimport facts below that floor. Existing operational records retain their
own lifetime. Metrics share the registry's access controls and backups.

See [owner and service delivery](dora.md) for `amux metrics --dora` and the local evidence API.

## Reading the numbers

Every report is partial. Counts mean events observed, including zero
observations. A question mark or JSON null means no value can be computed.
Reads use the latest 250,000 matching facts. Unix timestamps and durations
are milliseconds unless the field specifies minutes. Samples, queue drops,
offline periods, rotated files, missing timestamps, deleted sessions and
moves can leave gaps. Both current agent and root incarnations must match.
Moving a member hides old attribution and fences replay before the move.

* Workgroup goal periods begin at the coordinator's observed creation time.
  The next goal or first observed completion ends the period. First PR and
  first merge are elapsed times to GitHub timestamps in that period.
  Group usage during a period is temporal context. Native Codex goal tokens
  are a separate cumulative snapshot and never added to transcript usage.
  The source is Claude goal Created (seconds) or native Codex createdAt
  (seconds or milliseconds). Missing, pre-session and future goal times
  leave the goal unavailable. Short-lived goals between polls may be missed.
* PRs deduplicate by repository and number at each scope. Only numbers are
  displayed, so different repositories can show the same number. Closed
  without merge counts as abandoned. Failure opens one episode until a
  passing rollup, across pending and repeated failures. The existing watcher
  also requests the head object ID in the same response. Head changes count
  observed transitions between consecutive samples. Polls may miss changes
  and the initial head is a baseline.
* Pushes count distinct local `update by push` transitions in the assigned
  repository's private origin tracking reflog for the owned PR branch.
  The window starts at PR creation and ends at merge, close or the last
  open observation. This excludes the usual initial push before PR creation.
  Git may omit or expire the log, and another machine's pushes are invisible.
  The log is session-writable, so this is partial local evidence only.
  Without matching records the count is unknown. Head changes contribute
  nothing to it.
* Running and idle use adjacent 30-second workspace samples, skipping gaps
  over 45 seconds and supervision-only activity. Overlapping maintainer
  waits count once per agent and are deducted from activity. Agent minutes
  sum running time across members, including the coordinator.
* Inbox counts use logical items by kind. Resolution time sums creation to
  closure. A global decision starts at its current raise, reopen or escalation.
  A question starts at creation when available, otherwise first observation.
  Only committed answers count, attributed to the asking agent. Dismissal,
  disappearance and supersession end waits without acceptance. Answer wait
  sums matched revision durations. Open waits accrue through the cutoff.
* Recovery uses the existing optional scheduler. A saved episode counts one
  interruption. A retry without observed progress counts one stall per
  episode. Attempts, delivered automatic resumes and exhaustions are
  separate. Delivery does not establish progress. RecoveryObserved indicates
  whether the scheduler was observed for any part of a scope. Disabled
  recovery supplies no evidence. No recovery setting changes.
* Claude message IDs deduplicate input, output and cache usage. Codex uses
  increases over the observed cumulative high water mark per thread. The
  first snapshot is a baseline. CostUSDMicros sums explicit USD amounts,
  rounded to millionths per observation. Claude assistant records require
  a message ID and costUSD, cost_usd or message.usage.cost_usd. Codex
  last_token_usage.cost_usd requires a cumulative token count to identify
  repeats. Missing amounts, cumulative session totals and unlabelled prices
  supply no evidence. No token prices are inferred. Zero requires explicit
  evidence. Period costs can have incomplete coverage.

## Local implementation

The daemon consumes numeric facts through a bounded 1024-entry queue and
periodic sampling. The item and saved-answer transactions project through
savepoints. Replay uses the same unique facts and reducer keys. Background
replay visits one session per 250 ms, repeating no sooner than five minutes.
It uses up to 256 items and 256 answers per session, retained PR state and
typed journal records. Private Claude and Codex transcript discovery checks
at most 512 entries under the session root. Journal and transcript readers
each examine at most the last MiB, 4096 complete lines and 64 KiB per line.
Reflogs have the same per-file limits, with up to 16 PRs per replay pass
and 32 assigned repository names checked per PR. Reads use pinned,
no-follow file access. The collector never invokes Git or reads checkout
pointers or Git config.
Only structured metadata is decoded. No prompt, title, URL, answer, code,
command, raw event, identity token or file path is printed in the report.
The facts table contains the two local incarnation keys and integer fields.

The append-only Kind values, Definition and Family in
[internal/workload](../../internal/workload/facts.go) define version 1.
Add new evidence under a typed family with its own reducer and tests.
Owner and reviewer are reserved. The broader [design](metrics.md) describes
future measures and acceptance criteria. Cloud requires a separate release
and policy review.
