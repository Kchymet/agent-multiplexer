# Level 3 UX proposal

[Roadmap](README.md) · [API](api.md) · [Privacy](privacy.md)

See [local v1](local.md) for the shipping CLI. The dashboard and extended options below are proposals.

## Investigate a slow workgroup

Open **Metrics** on a dashboard row for the last seven days. A member opens
its own detail. A coordinator offers **This agent** and **Workgroup**. Show
the tenant and local host or pool boundary, period, last observation, gaps
and retention. Check access before revealing totals.

```text
amux metrics --agent <session> --days 7
amux metrics --workgroup <root> --days 7 --json
amux metrics --scope project --id <local-project> --days 30
amux metrics --scope reviewer --id <local-reviewer> --days 30
amux metrics --scope service --id <local-service> --days 30
amux metrics --scope local --days 30
amux metrics --scope domain --days 7 --compare previous
```

For example, four started goals with two completions show **2 of 4 complete**,
one paused and one active. Separate elapsed from active time. Expand a goal
for attributable usage and cost coverage. Show “Cost unavailable” without
billing evidence. Alongside PR cycle time, show observed CI failures,
recoveries and still-red episodes. Separate questions awaiting answers from
accepted answers awaiting delivery. Show interruptions, attempts and verified
progress side by side. Durations overlap and must never be added together.

Resolve a selected root to its stable group. Mark runtime and owner changes
on the local timeline and allow inspection of individual attempts. Filter by
declared agent type. In **Project**, show owner handoffs and acceptance
separately from completed goals. In **Review**, pair response time with
outstanding requests, independently verified fixes and evidence gaps.
Explain why escaped defects belong to changes. Offer no reviewer leaderboard.
In **Owner**, select a service to inspect lifecycle, deployment and
restoration timelines. List services in the scope picker. The agent type
filter offers project, owner, reviewer and configured custom definitions.
Drop all local selectors before switching to the domain view.

Expose sample size, missing observations and the [definition](metrics.md).
Render zero only for a measured zero. Distinguish partial windows, stale
data and suppressed results. Refresh asynchronously while open and cancel
on close. Follow the cache pattern in [resources.go](../../internal/nativetui/resources.go).
Rendering does no I/O. Keep detail accessible on narrow screens.

## Compare periods

Domain readers see aggregate history only. Compare equal complete UTC periods
with the same definitions and eligible population. Show bucket ranges and
counts. For a zero baseline show only the absolute change. Suppress comparisons
across membership changes, gaps or privacy thresholds. Offer no drilldown.

When cloud is unavailable, replace the chart with **Local only** and the
reason. Reset comparison and scope labels together. Never mix cached domain
data with local results or add this host twice. CLI JSON reports requested
and effective scope. If local access is also denied, show no data.

## Change sharing from any device

Show effective policy, authority, personal choice, destination, included
data, retention, last sync and pending deletion. Default to **Local only**.
Explain domain denial. Permission to opt in leaves the switch off. Domain-wide
consent shows **Enabled by domain administrator** and a withdrawal control.

Preview scope across devices, first eligible period and impact on shared
history. Require explicit confirmation for administrator enablement and
individual opt-in. Offer **Withdraw everywhere** even if the originating
host is offline. Show **Stopped here · cloud deletion pending** until
confirmed. An offline request cannot stop other devices until received.
Display last confirmed state separately. Retrying must be safe.

Expose the policy audit and purge status to authorized users. Restoring
sharing starts a new interval. Deleted history stays deleted.
**Clear local history** has a separate scope preview and confirmation.
Explain that new local observations continue after clearing.
