# Lifecycle design decisions

## Curated view

[LC-012](#lc-012) records three deferred questions about decision evidence and remote authority.

[LC-010](#lc-010) approves required stored types and corrects [LC-009](#lc-009). Carry forward existing enrollments by incarnation. Only confirmed absence becomes ad hoc. Keep peer version mismatch and 30 complete UTC days for service DORA. [LC-008](#lc-008) is historical.

[LC-007](#lc-007) requires future UX coverage for every type and artifact operation on dashboard, CLI, web and Android.

[LC-006](#lc-006) approves four groups. Pilot Gwyn first as a single flow-aligned owner. Infra/GCP and Pipelines/Manifest are platforms. Marketing accepts self-service contributions by PR.

[LC-004](#lc-004) makes flow-aligned the default and leaves design with the flow runner. [LC-002](#lc-002) governs changed boundaries with the [LC-005](#lc-005) routine proposal exception. Use published services independently. Route proposals, PR review and handoff only to the owners of changed service boundaries. [LC-003](#lc-003) defines how to measure the resulting flow per service.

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

### LC-008

- **What and when** — On 2027-01-01 the phase 1 request extended [LC-007](#lc-007) to the default [workgroup list](workgroup-list.md) on CLI, dashboard, web and Android. Group by coordinator enrollment with archived work collapsed. Keep enrollment optional and existing access intact.
- **Why and alternatives** — A flat list hides service accountability, handoff and review workload. A separate opt-in view adds a discovery step. Restricted items `it-331348a5` (label unavailable rows alongside ad hoc work or add an Unknown section) and `it-6464f004` (30 complete UTC days or service-specific DORA windows) remain open. The proposal favors five sections and comparable windows.
- **Attribution and approvers** — Task direction via workgroup bc9ac6, proposal by agent e491d9. See [Harness #309 discussion](https://github.com/Kchymet/harness/pull/309) and the [phase 1 PR search](https://github.com/Kchymet/agent-multiplexer/pulls?q=is%3Apr+head%3Aamux%2Fmacstrosity%2Fbc9ac6-e491d9). No individual approver verified. No implementation or rollout authorized.

### LC-009

> **Historical.** [LC-010](#lc-010) supersedes the blanket reset and pending approval below. Preserve existing enrollments per maintainer decision `d-w6aydslook`.

- **What and when** — On 2027-01-01 the maintainer answered `it-331348a5` and `it-6464f004`, superseding [LC-008](#lc-008) and its [original draft](https://github.com/Kchymet/agent-multiplexer/blob/bddda1d4a8fa1ec6b4d43a40acaf19fcd3ebcdc9/docs/workgroup-list.md). The [revised proposal](workgroup-list.md) requires every session and workgroup to store a type and every peer to report it. Creation without a type defaults to `ad-hoc`. Migrate all existing rows to `ad-hoc` once. Enrollment changes type. Owners show the last 30 complete UTC days with explicit coverage and unknown for missing observations. Keep service-specific periods in detail.
- **Why and alternatives** — A missing type signals peer version mismatch. Both the draft fallback and an Unknown section would disguise incompatibility. A common DORA window allows comparison across services.
- **Attribution and approval** — Maintainer answers recorded in the restricted amux items above, relayed by coordinator bc9ac6. See [PR #379 and discussion](https://github.com/Kchymet/agent-multiplexer/pull/379). Separate model approval `it-e4f981d5` covers storage, migration and JSON/wire changes. No implementation, permission change or rollout authorized.

### LC-010

- **What and when** — On 2027-01-01 the maintainer approved the [required type model](workgroup-list.md#approved-model) under `it-e4f981d5`, superseding the blanket reset and pending approval in [LC-009](#lc-009). Migrate active and archived rows atomically once by incarnation. Preserve each enrollment kind. Only confirmed absence becomes `ad-hoc`. Abort on ambiguity.
- **Why and alternatives** — Resetting every row would erase real roles, including reviewer `b2d2c0`. Short IDs can be reused. Keep lifecycle evidence and authorization intact. No additional model approval is required.
- **Attribution and delivery** — Maintainer correction relayed by coordinator bc9ac6 for [PR #379](https://github.com/Kchymet/agent-multiplexer/pull/379). Deliver CLI/TUI, then web, then Android, one ready stack at a time. The coordinator arranges independent pre-merge review by `b2d2c0` for each stack. Maintainer merges.

### LC-011

- **2027-01-01 · clarification of [LC-010](#lc-010).** Maintainer decision `d-w6aydslook` on `it-e4f981d5` preserves active and archived enrollments. Following independent review by `b2d2c0` (`it-6083c969`), [PR #379](https://github.com/Kchymet/agent-multiplexer/pull/379) specifies host-only non-default creation and one-way enrollment. Retyping would bypass immutable lifecycle obligations. Require mutual version negotiation to prevent silent type loss. No new permissions or approval gate.

### LC-012

- **2027-01-01 · transfer only.** The maintainer transferred `it-2f5dfa98`, `it-1b773d34` and `it-dbe79b07` from archived `d1a693` via coordinator `bc9ac6`. [PR #379](https://github.com/Kchymet/agent-multiplexer/pull/379) separates [provisional recommendations](lifecycle-follow-ups.md) from existing consent, access and retention rules. Reassess after the type model lands so metadata visibility cannot imply evidence access. No new decisions, grants or retention changes.
