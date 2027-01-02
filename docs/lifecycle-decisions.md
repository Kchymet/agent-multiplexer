# Lifecycle design decisions

## Curated view

[LC-007](#lc-007) requires future UX coverage for every type and artifact operation on dashboard, CLI, web and Android.

[LC-006](#lc-006) approves four groups. Pilot Gwyn first as a single flow-aligned owner. Infra/GCP and Pipelines/Manifest are platforms. Marketing accepts self-service contributions by PR.

[LC-004](#lc-004) makes flow-aligned the default and leaves design with the flow runner. [LC-002](#lc-002) governs changed boundaries with the [LC-005](#lc-005) routine proposal exception. Use published services independently. Route proposals, PR review and handoff only to the owners of changed service boundaries. [LC-003](#lc-003) defines how to measure the resulting flow per service.

## Progress views

### LC-progress-views

[Project and owner progress](level-3/progress-views.md) extends [LC-003](#lc-003) and [LC-007](#lc-007) on the required types in [#379](https://github.com/Kchymet/agent-multiplexer/pull/379). Only these two maintainer rulings are approved, recorded 2027-01-01.

- **Whole stacks · `it-e17ef146`.** The maintainer merges whole stacks. Ready iff every remaining layer is open, out of draft, conflict-free and green on its current head for the named required check. Landing-layer evidence alone or gaps cannot establish readiness. Show the reviewer gate separately. Count each actionable stack and its time once while ready with all applicable gates cleared. A terminal stack with both merged and abandoned layers counts once as abandoned with a partial-merge flag.
- **Owner change failure rate · `it-17004446`.** For exposures in the last 30 complete UTC days, divide distinct eligible deployments requiring remediation during their own follow-up by all eligible deployments. Require full incident coverage and `t + W ≤ T` at midnight UTC cutoff T. Equality qualifies. An empty denominator means unknown. Keep v1’s sliding cohort separately labeled in detail.

Whole-stack accounting avoids duplicate queue time. Mature coverage avoids treating unfinished observation as success. Other details remain proposed and implementation is pending. No permission or cloud changes. CLI stack 383 first, then CLI/TUI progress, web and Android. For this rollout keep one stack ready at a time with independent `b2d2c0` review before each maintainer merge.

## Complete append-only record

Never rewrite or remove an entry. Append clarifications, supersessions and reversals with stable predecessor links. The inbox references below require access to the originating host. This record does not confer approval of any PR.

### LC-001

- **What and when** — The first draft of [PR #367](https://github.com/Kchymet/agent-multiplexer/pull/367) used every service in each project grant as the retirement set. Recorded 2026-12-31. See the [original design at d16ada7](https://github.com/Kchymet/agent-multiplexer/blob/d16ada79e8efcd3bc7f6d184dd03db8cc3216856/docs/lifecycle.md).
- **Why and alternatives** — A conservative set avoided trusting a project’s own change list. Alternatives included path-based impact and manually assigned services.
- **Attribution and approvers** — Agent design it-dda80634, followed by coordinator implementation direction favoring fixed grants and conservative routing. No individually verified human approver recorded. See the [PR discussion](https://github.com/Kchymet/agent-multiplexer/pull/367) and restricted workgroup context d1a693.

### LC-002

- **What and when** — On 2026-12-31 the maintainer superseded [LC-001](#lc-001). Inbox reference `d-gdgj7xukwr`. Default to X-as-a-service. A consumer of published APIs, modules, pipelines or docs needs no permission, collaboration, approval or handoff from that service. Changing internals, a contract or operational posture, or creating something an owner will operate requires asynchronous proposal/spec and PR approval plus clean handoff from each affected owner.
- **Why and alternatives** — Repository grants overstate impact and turn independent use into queues. Reject both all-repo approval and a project-selected skip flag. Use host-attested paths, both sides of renames, explicit operational impact and registry boundaries. Unresolved impact blocks.
- **Attribution and approvers** — Maintainer direction relayed by the coordinator in workgroup d1a693. Individual identity, exact decision time and additional approvers are unrecorded. The authority here is design direction. Separate owner receipts are required for affected changes. [PR and discussion](https://github.com/Kchymet/agent-multiplexer/pull/367).

### LC-003

- **What and when** — On 2026-12-31 adopt the [local L3 join contract](lifecycle.md#service-productivity-and-local-l3-joins) for future measurement. Link to [LC-002](#lc-002), workgroup 5eaa99 and restricted coordination item `it-0d4d749d`.
- **Why and alternatives** — Service-level DORA preserves operational accountability while showing project contributions. Avoid counting one deployment per contributing PR, attributing past service outcomes to today’s owner or summing overlapping waits.
- **Attribution and approvers** — Coordinator relayed maintainer requirements and 5eaa99 alignment. Individual actor and additional approvers unverified. [PR and discussion](https://github.com/Kchymet/agent-multiplexer/pull/367). No telemetry implementation authorized here.

### LC-004

- **What and when** — On 2026-12-31 the maintainer corrected the platform assumption in the [original boundary design](https://github.com/Kchymet/agent-multiplexer/blob/d10fad217942ee7296d34162f67bf15cfce4b408/docs/lifecycle.md#team-boundaries-and-impact-routing). This supersedes that assumption and clarifies [LC-002](#lc-002). Most services are flow-aligned. Topology is a per-service registry attribute. X-as-a-service describes the default interaction with published interfaces across both topologies.
- **Why and alternatives** — Treating every owner as a platform introduces a design veto and unnecessary projects. The person or team running the flow owns design. The owner operates, maintains, evolves and runs its service and accounts for DORA. Owners can run their own flows and update the KB by ordinary reviewed PRs. Keep independent review, changed-boundary proposal/PR approval and clean handoff. Alternatives considered were mandatory project creation for internal work and classifying infrastructure as platform before it offers a self-service product.
- **Attribution and approvers** — Maintainer correction relayed by the coordinator, restricted inbox reference `d-s7scbt3g63`. Individual identity and additional approvers unverified. See [proposed initial classifications](lifecycle.md#proposed-service-groups-and-workgroup-map) and [PR discussion](https://github.com/Kchymet/agent-multiplexer/pull/367). No owner group creation authorized.

### LC-005

- **What and when** — On 2026-12-31 the maintainer clarified [LC-002](#lc-002) and [LC-004](#lc-004) after reviewing [3c62da7](https://github.com/Kchymet/agent-multiplexer/commit/3c62da7e7336aaef06369753ba1168444251a3ee). The trusted host can designate routine work with tier `none`. This skips only proposal review. A changed boundary still requires exact PR and handoff receipts and updated docs.
- **Why and alternatives** — A routine bug fix should need a good PR and docs without manufacturing a proposal. Treating it as published use would lose operational accountability. Default to requiring a proposal for a changed boundary unless the host explicitly selects none. Invalidate stale approval revisions when the tier changes.
- **Attribution and approvers** — Maintainer direction via coordinator in workgroup d1a693. No individually verified identity, separate inbox ID or additional approver recorded. [PR discussion](https://github.com/Kchymet/agent-multiplexer/pull/367).

### LC-006

- **What and when** — On 2026-12-31 the maintainer answered `it-61dd629f` via restricted inbox decision `d-s7scbt3g63`. The [four approved groups](lifecycle.md#approved-service-groups-and-workgroup-map) supersede the [six-group proposal](https://github.com/Kchymet/agent-multiplexer/blob/1c39bd5e2beb157e6785fa2580847ee1355923f3/docs/lifecycle.md#proposed-service-groups-and-workgroup-map) associated with [LC-004](#lc-004). Gwyn is one flow-aligned owner across Harness backend and web, Android and amux/Gwyn CLI. Infra/GCP and Pipelines/Manifest are platforms. Marketing is a standalone site with self-service contributions by PR.
- **Why and alternatives** — Keep a single Gwyn product flow accountable end to end while retaining specialized release checks. Separate owners per client would add handoffs. The previous infra classification was flow-aligned. The approved platform classification takes precedence. Pilot Gwyn first with a portable registry example and isolated executable test. Provisioning live owners is outside the MVP.
- **Attribution and approvers** — Maintainer decision relayed by coordinator d1a693. Individual identity and other approvers unverified. [PR and discussion](https://github.com/Kchymet/agent-multiplexer/pull/367). No automatic enrollment or production change.

### LC-007

- **What and when** — On 2026-12-31 the maintainer required the future Harness UX plan to cover all session and workgroup types and every artifact operation on the dashboard, CLI, web and Android.
- **Why and alternatives** — Keep capabilities consistent across surfaces. Plan UX independently in Harness docs so this default-off backend can ship without waiting for client work.
- **Attribution and approvers** — Maintainer direction relayed by coordinator d1a693. No separate inbox ID, verified individual identity or additional approver recorded. [PR discussion](https://github.com/Kchymet/agent-multiplexer/pull/367).
