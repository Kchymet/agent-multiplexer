# Typed work and service handoff

## Decision and boundaries

A service outlives a project. Keep requirements and implementation decisions available to the people and agents operating it. Give the maintainer a reliable answer to “who accepted these exact artifacts and changes?” before a team goes away.

This slice adds optional metadata, generated instructions, an ordered service registry, a scoped decision journal and a retirement check. It enrolls **nothing by default**. No discovery-based typing, owner creation, AI certification, monitoring, scheduled work, review posting, merge, deployment, repository writes or grant expansion. Existing goal behavior and opt-in interruption recovery stay independent.

A workgroup type belongs to its coordinator row. A member can have a separate session type. The type follows the session incarnation across runtime restarts. It confers no authorization. The following instructions replace ordinary coordinator completion guidance on the next launch.

| Type | Enrollment | Job and lifetime |
| --- | --- | --- |
| [git-event-reviewer](../internal/wsops/templates/reviewer.md) | Workgroup or member | Review a supplied change at a precise SHA, report evidence, then wait for the next request. |
| [living-project](../internal/wsops/templates/project.md) | Goal-capable workgroup | Maintain a living outcome through changes, verification and handoff. Codex native goal or Claude goal hooks. |
| [owner-operator](../internal/wsops/templates/owner.md) | Workgroup or member | Long-lived service stewardship. Check inherited knowledge, artifacts and implementation, accept or withhold signoff. |

Use a separate durable workgroup for each owner or its supervising team. A member remains subject to its parent’s permissions and lifetime. No project may satisfy its own handoff via its members. Keep service identity independent of a mutable display name, session ID or pool owner.

## Team boundaries and impact routing

See the [curated decisions and complete append-only log](lifecycle-decisions.md), especially [LC-002](lifecycle-decisions.md#lc-002). This is a provisional Team Topologies mapping. A living project approximates a stream-aligned team following its own flow. [LC-004](lifecycle-decisions.md#lc-004) makes most owners flow-aligned. Ownership means maintaining, evolving, operating and running the service with DORA accountability. An owner publishes interfaces, support expectations and a KB. Design belongs to whoever runs the flow. An owner has no general design veto. A reviewer provides enabling support and guardrails. Types describe work, without granting authority.

Owners may run their own flows, especially isolated internal changes, without creating a project. Update the service KB directly through ordinary reviewed PRs. No self-handoff or routine proposal is required. Preserve independent review. For changes across boundaries, limit any proposal and PR approval to the changed boundary and transfer responsibilities cleanly.

**X-as-a-service is the default interaction.** Using a published API, module, pipeline or documentation needs no provider permission, collaboration, review or handoff. Normal repository permissions and change management still apply to the consumer’s own work. Editing the API definition, module internals, pipeline implementation or operational policy can change the provider boundary. A shared repository is neither evidence of impact nor a reason to involve every owner.

| Host-attested impact | Routing |
| --- | --- |
| Published use only | Explicit use-only declaration and complete resolved evidence. Zero owner receipts. No provider KB transfer. |
| Internals or contract changed | Route only to the matching group and service. |
| Posture changed or something created for an owner to operate | Add the responsible service explicitly, including when paths alone would indicate use. |
| Mixed or renamed | Resolve both old and new paths independently. Union changed services and operational additions. A use match never removes a change obligation. |
| Unknown path, scope, service, incomplete declaration, invalid mapping or stale evidence | Block normal retirement and correct the evidence or registry. Never treat missing evidence as use. |

### Implementation contract

1. Grants bound permissible scope. The trusted host attests a complete change manifest at exact commits, including additions, deletions, edits and old/new rename paths. Check normalized paths, repo membership and completeness. Never accept an owner list from the project. Enforce an explicit use-only declaration iff the derived change set is empty.
2. Registry rules distinguish consumption paths from internal and contract changes. Resolve by repo and last matching glob. Declare creation and operational posture impacts by stable service and group. Validate assignments against the registry. A published-use rule needs no active owner. Reject unresolvable changes. Preserve every affected pair across different paths, repos and rename sides.
3. For each affected pair require approval of exact PR heads and clean handoff covering both artifacts and changes. Also require lightweight asynchronous proposal approval unless the trusted host explicitly selects routine tier none. Never infer approval from an advisory answer, generic PR state or another service’s receipt.
4. Bind the manifest, registry version, artifact commits, tier, optional spec revision, PR references and head SHAs, operational additions, KB evidence and decision log position to fresh revisions. Authenticate the current assigned owner at approval and revalidate at use. Invalidate affected receipts on change, including a changed head or registry. Host attestation is the source for external changes until verified Git event ingestion exists. Withdraw before edits.
5. Include both complete templates below in the generated project guide. Condition the service sunset checklist on boundary changes. A use-only project still records its outcome and decisions and verifies its own DoD. No provider paperwork is needed.

## Deployment and access

The authoritative amux daemon owns the SQLite database on a workstation, personal pool machine or cloud provider host. Use an authenticated operator shell and the host CLI there, including on remote hosts. Enroll existing sessions after placement. Owner acceptance uses the enrolled session's private mailbox on that daemon. All three types use the same paths in each placement. There is no distributed registry, remote management verb, cross-daemon signoff or automatic replication. A project and its enrolled accepting owners must share an authority. Preserve that database and its credential boundary when recovering a host.

The Direct and provider creation maps cannot enroll sessions. Inventory and Harness wire formats are unchanged. Remote archive goes through the same store check (`internal/direct/actions.go`, `internal/provider/sessions.go`, `internal/hostbackend/hostbackend.go`). Harness machine pool scheduling and cloud grants still determine placement and remote access. Neither implies service ownership. An operator on the authority is trusted as a maintainer. The host stream proves an access grant, not a named human. A future delegated transport needs explicit capabilities, verified principals, replay protection, redacted responses and version negotiation.

| Caller | Allowed here |
| --- | --- |
| Authenticated host | Enroll, replace or inspect rules, inspect state, export scoped answers, publish or withdraw evidence, explicitly override. Cannot submit a session acceptance by claiming an owner ID. |
| Assigned active owner session | Approve a boundary spec, exact PR heads or both handoff artifacts and changes for its own group/service at the corresponding action revision. |
| Project coordinator and members | Existing scoped coordination, raising decisions and normal archive requests. |
| Other sessions, Direct and provider clients | Existing grants only. No lifecycle management or export. |

Management and approval use disjoint verbs. A typed owner still needs the live repository grant (and member assignment where applicable). The daemon checks the current credential under session admission, derives the subject and resolves it to the incarnation pinned by the registry. A restored or replaced owner must sign again. Rebind a replacement explicitly. Item state, free text, operator prompts, labels and CI success cannot sign.

## Operator walkthrough

**Privacy before enrollment.** Living projects permanently retain scoped inbox decision answers, including free text, in the host database and its backups. Records survive successful delivery, normal answer pruning, archive and session deletion. Do not enroll where this retention is inappropriate. Keep secrets out. Limit host and backup access. Export only to authorized readers. Review disclosure and reference sensitive evidence by access-controlled links before opening a docs PR. Never send content or identities to metrics.

Use fixed nonempty tracked repo grants for the project. The default empty creation selection means all tracked and must be narrowed first. Check existing members fit. No membership moves across the project boundary or later grant changes. New members use the same grant ceiling. Use another project for a different scope. Archive is reversible. Even a retired project pins its granted repositories so restoring it cannot silently lose grants. Permanent project deletion releases the pin. Check independent worktree and registry dependencies before repository removal. Enrollment is immutable, works on existing rows and starts no runtime.

```sh
amux lifecycle enroll "$reviewer" git-event-reviewer
amux lifecycle enroll "$operator" owner-operator
amux lifecycle enroll "$project" living-project --retain-decisions
amux lifecycle registry --replace < services.json
amux lifecycle registry
amux lifecycle match harness backend/server.go
amux lifecycle show "$project"
```

Example services.json. Assign only existing owners. Stable service IDs have one group, owner and topology across all paths. Topology defaults to `flow-aligned` and can be `platform`. A use rule describes client code that consumes a published interface. Omit group, service, topology and owner entirely on such rules. A registry containing only the use rule below needs no owner setup. Limit the rule to known client paths. A broad use wildcard could incorrectly exempt provider changes.

```json
[
  {"repo":"harness","pattern":"clients/*","boundary":"use"},
  {"repo":"harness","pattern":"backend/*","boundary":"internal","group":"harness","service":"api","owner":"abc123","topology":"flow-aligned"},
  {"repo":"harness","pattern":"openapi/*","boundary":"contract","group":"harness","service":"api","owner":"abc123"}
]
```

Import is atomic, at most 256 rules and 64 KiB. Last repo-relative Go path.Match glob wins. Only a lone * matches across directories. No negation or recursive globstar. Unmatched paths are unresolved. An unused grant has no effect. Publish the complete trusted manifest from the host. Include each add, edit, delete or rename. A rename requires both path (new) and previous (old) in the same repo. Represent cross-repo moves as delete plus add. Declare owner-operated creation and posture changes in obligations even when no provider files changed. Obligations only add affected owners and must resolve to registered group/service pairs.

For a routine project using published interfaces, a final publication like this suffices. No spec, PR receipt, provider evidence or owner is needed. Normal repository PR, docs and tests still apply. The example uses illustrative SHAs and assumes an empty journal.

```json
{
  "stage":"handoff",
  "impact":{"paths":[{"repo":"harness","kind":"edit","path":"clients/request.go"}],"useOnly":true},
  "changes":{"harness":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},
  "through":0
}
```

For a **routine bug fix that changes a service boundary**, use the host-attested field `"tier":"none"`. Start at PR review, omit spec and retain the exact PR heads, good PR description, updated docs and full handoff evidence. The affected owner must still approve both PR and handoff. Omitted tier on a changed boundary retains the spec requirement. A new tier always invalidates previous receipts, even if the head stays the same. See [LC-005](lifecycle-decisions.md#lc-005).

For a cross-boundary proposal (`one-page` or `unified`), publish this spec before any PR exists. Ask only for agreement on the interface change and duties. Supply the proposed paths now and replace them with the complete verified paths later. A different manifest requires new approvals. Use the exact commit containing the proposal and the latest through value from show.

```json
{
  "stage":"spec",
  "tier":"one-page",
  "impact":{"paths":[{"repo":"harness","kind":"edit","path":"openapi/orders.yaml"}],"useOnly":false},
  "spec":"cccccccccccccccccccccccccccccccccccccccc",
  "through":0
}
```

At PR review publish the same fields with stage `pr` and the exact prs array. At handoff include the full candidate below. It illustrates an **additional** posture obligation. If known at proposal time include that obligation from the outset. For a new resource use kind `creation`. Each touched repo needs an exact change commit and, for changed boundaries, an artifact commit and PR head evidence. List all PRs. Use immutable manifests to cover multiple merged changes. Verify approved heads map to merges and linked evidence on the authoritative repositories.

```json
{
  "stage":"handoff",
  "tier":"one-page",
  "impact":{
    "paths":[{"repo":"harness","kind":"edit","path":"openapi/orders.yaml"}],
    "obligations":[{"group":"harness","service":"api","kind":"posture"}],
    "useOnly":false
  },
  "spec":"cccccccccccccccccccccccccccccccccccccccc",
  "prs":[{"repo":"harness","number":42,"head":"dddddddddddddddddddddddddddddddddddddddd"}],
  "artifacts":{"harness":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
  "changes":{"harness":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},
  "mergedDocs":"kb/harness/index.md#merged",
  "curated":"kb/harness/decisions.md",
  "fullLog":"kb/harness/log.md",
  "through":0,
  "attribution":"kb/harness/log.md#key-decision-evidence",
  "runbooks":"kb/harness/runbooks/",
  "alerts":"kb/harness/operations.md#alerts",
  "dashboards":"kb/harness/operations.md#dashboards",
  "followUps":"kb/harness/tickets.md"
}
```

```sh
# Host, once per publication. Use the latest revision from show.
amux lifecycle publish "$project" "$current_revision" < evidence.json
amux lifecycle show "$project"
# Assigned owner, each command only after its own review.
# Copy the corresponding value under actions, never the project revision.
# Skip the spec command for tier none. Use-only skips all three.
amux agent accept-handoff "$project" harness api spec "$spec_revision"
amux agent accept-handoff "$project" harness api pr "$pr_revision"
amux agent accept-handoff "$project" harness api handoff "$handoff_revision"
# Host after normal checks and confirmation
amux archive "$project"
```

Share the authenticated show snapshot through an approved channel. Review affected pairs, scoped commits, linked contents and log position. Withhold signoff and raise gaps. Actions can be accepted asynchronously. Each action has its own immutable revision. New proposal scope invalidates everything downstream. Advancing to PR or handoff preserves unchanged upstream receipts. New PR heads require fresh PR and handoff approval. Every final publication requires fresh handoff approval. Registry replacement, withdrawal, recording a decision or project restore clears live publications. Withdrawing with `amux lifecycle withdraw "$project" "$current_revision"` invalidates the candidate before external edits. Recheck owner eligibility at acceptance and retirement.

The database checks exact revisions, fields, routing, scope and authenticated receipts. The host attests completeness of changed paths, obligations, heads and freshness. Owners verify external facts including docs merged, operational readiness, linked attribution and rationale completion. No live Git or monitoring lookup runs here. Unreported external changes cannot be detected in this slice.

The exceptional host command `amux lifecycle override "$project" "$current_revision" "incident ticket and reason"` archives that project once, records the revision, time and reason, and preserves the ordinary open-PR guard. It works even if no eligible owners remain. The authority is the authenticated host, without personal attribution. No generic force flag, toggle, delete, kill or agent self-completion can override. Delete a project only after archive. Restoration starts a new handoff cycle.

## Decision journal and service KB

For an enrolled project, #362 structured decision items and legacy decision_needed items bind to source and project incarnations at raise. During #361 SaveAnswer, the same SQLite transaction that checks and closes the live item appends the accepted answer once by inbox entry ID. A reopen or new revision has a new entry ID. Retry, delivery failure and settlement never append again. Sequence numbers establish commit order independent of wall-clock changes. Each record has a permanent random 128-bit ID. Keep that ID across exports and KB moves. Scope follows verified project and source binding, never the delivery target. Missing or ambiguous historic bindings, unrelated questions, permission requests and answers before enrollment are excluded. No backfill from truncated history.

Use `amux lifecycle export "$log_id" 0` with the logId from show. Pass the returned next value as the next cursor until there is no record. Save the log ID securely before deletion. The host-only evidence reference joins to the inbox entry and retained snapshot, original item, revision, raise count, time, question, options, recommendation, answer, source, PRs and discussions. An authenticated answering client does not identify a human. The raiser is not necessarily the decider. Unknown actor, rationale and approvers stay unknown until verified. Never infer approval from the answer. No automatic repository write. Use approved PRs to incorporate records, reconcile IDs idempotently and append linked completion evidence.

Keep two views in **both** proposal formats below. Move both intact to the service knowledge base. Use a restricted durable log location if access differs. Preserve stable IDs, ACLs and redirects. A public summary can point to restricted evidence without copying private text.

- `services/<group>/<service>/index.md` holds purpose, owners, SLOs, dependencies, current architecture and project links.
- `decisions/index.md` is curated. Consolidate, summarize or drop minor and superseded entries here. Link every retained conclusion to the full IDs.
- `decisions/log/<event-id>` is complete, append-only and never rewritten or deleted. Store what, when, why, verified human or agent decision maker, approvers, alternatives, inbox evidence, PR and discussion links. Add corrections, supersessions and reversals as new events pointing to predecessors. Include offline decisions and linked provenance completions via PR.
- `adrs/`, `runbooks/`, `operations/` and `follow-ups/` contain architectural decisions, superseded links, rollback, on-call procedures, alerts, dashboards, tickets and accepting owners. Retain a pointer in the former project location.

## Coordinator specification

A project is a living set of requirements, design, plan, code and tests with an explicit definition of done. Any can change as evidence arrives. Revisit requirements after a failed test or change the design after review. No phase pipeline governs thought or forces a proposal on routine work. Only change management follows **PR → CI → merge → pipeline**. Delegate repository changes to granted members, keep the PR ledger current and follow normal review and merge policy. Pause, resume, replace or complete a goal independently from retirement.

Assess blast radius, cross-service impact, irreversibility and new external, security or operational surfaces. A routine local reversible fix needs a good PR and updated docs. Use one page for bounded work needing alignment. Escalate material impact, ambiguity, new trust boundaries or difficult rollback to a maintainer and affected owners with a single unified document. Reassess when scope changes.

### Lightweight one-page template

1. Name the user, problem, business value, outcome, success measure, scope and affected owners.
2. List mutable requirements, design, alternatives, plan, code links, tests, rollout, risks, rollback and definition of done.
3. **Curated decisions** summarize, consolidate or omit minor and superseded conclusions with links to full IDs.
4. **Complete append-only log** records ID, what, when, why, human or agent and verified attribution, approvers, alternatives, inbox, PR and discussion links. Never rewrite or delete. Link predecessors in new supersession or reversal entries. Complete key attribution and rationale through linked entries before signoff.
5. Track the sunset checklist and stable KB destinations for both intact views.

### Unified URD/spec template for larger work (BRD + PRD + TDD)

| Section | Maintained content |
| --- | --- |
| Business case | Problem, beneficiaries, cost of inaction, options, expected value, constraints and stakeholders |
| Requirements and success | User journeys, scope, exclusions, functional and nonfunctional requirements, metrics, baseline, targets and explicit DoD |
| Design | Interfaces, data, permissions, alternatives, service dependencies and migration |
| Plan and code | Milestones, owners, PR ledger, verified SHAs, dependencies and escalation |
| Tests | Requirements traceability, negative cases, integration, failure injection, acceptance and production validation |
| Rollout and risks | Blast radius, reversible stages, new surfaces, observability, stop conditions, rollback and follow-ups |
| Curated decisions | Consolidate, summarize or omit minor or superseded decisions, linking full IDs |
| Complete append-only log | Record ID, what, when, why, verified human or agent actor, approvers, alternatives, inbox, PR and discussion links. Never rewrite or delete. Append supersessions or reversals with predecessor IDs. Require linked attribution and rationale completion for key decisions before signoff. |
| Sunset | Checklist below, signoff matrix and permanent KB links to both intact views |

### Definition of done and sunset checklist

Apply provider approval and KB transfer only to affected services as defined above. Published use creates no dependency on a provider.

- Verify the stated outcome and acceptance tests. Resolve or explicitly transfer remaining risks, duties and follow-ups to named accepting owners.
- Merge service KB docs, ADRs, superseded links, both intact decision views and verified attribution and rationale for every key decision. Check stable links and access.
- Validate runbooks and rollback, alerts **and** dashboards. Verify owning teams can operate the change.
- Confirm exact artifact and change SHAs, log position and affected service matrix. Obtain each affected owner's explicit current acceptance of **both artifacts and changes**. Reapprove on change.
- Confirm normal PR closure and retirement authorization. Archive the project. Keep owners active.

<a id="proposed-service-groups-and-workgroup-map"></a>

## Approved service groups and workgroup map

[LC-006](lifecycle-decisions.md#lc-006) records the maintainer answer to it-61dd629f, decision d-s7scbt3g63. The following four groups replace the initial proposal. This is an operating model. The default registry stays empty. No group, session, grant or production resource is created. The MVP works before any owner is provisioned.

| Group | Topology and responsibility | Interaction |
| --- | --- | --- |
| Gwyn (`gwyn`) | Flow-aligned. One owner, product flow and shared KB across Harness backend and web, Harness Android and amux/Gwyn CLI. | Coordinate releases around the user journey. Keep specialist acceptance checks per surface and DORA per service. |
| Infra/GCP (`infra`) | Platform. Cloud infrastructure, access, reliability and operations. | Consume published infrastructure interfaces independently. Route changes to those interfaces, internals and operational duties to Infra. |
| Pipelines/Manifest (`pipelines`) | Platform. Manifest, pipeline-engine and terraform-provider-pipeline. | Use published pipelines, modules and provider contracts independently. Coordinate changes to the platform boundary. |
| Marketing (`marketing`) | Standalone marketing site. Owns the publishing surface, templates and editorial standards. | Self-service contributions through the PR path below, with minimal collaboration. |

### Gwyn pilot

Use the [example registry](../internal/store/testdata/gwyn-services.json) as the pilot input. The three service IDs share a single `gwyn` group and one operator. Service IDs distinguish the artifacts and operational evidence covered by each receipt. They do not create three teams. Use one shared proposal when needed. The same owner can accept each affected service at the same action revision.

| Repository and surface | Service ID | Specialized verification |
| --- | --- | --- |
| harness backend | gwyn-harness | API compatibility, authorization, migrations, rollback, latency and service health |
| harness web | gwyn-harness | Browser flows, accessibility, client/server compatibility, asset rollout and rollback |
| harness-android | gwyn-android | Supported devices, API compatibility, signing, staged release and crash monitoring |
| agent-multiplexer (amux/Gwyn CLI) | gwyn-cli | CLI compatibility, protocol fixtures, daemon upgrade and recovery, macOS and Linux isolation |

The example describes edits within Gwyn repositories. The contract rules override repository defaults. External clients simply consuming Gwyn interfaces do not need this owner. Register their known consumer paths separately as use. No Android checkout is needed to run the pilot.

```sh
go test ./internal/store -run '^TestGwynRegistryPilot$' -count=1 -v
```

The test reads that JSON, rejects import without an enrolled owner, then supplies one synthetic operator and three repo names in a temporary database. It checks routing for all four surfaces, contract overrides and per-service receipts. No live daemon is contacted.

For a later, explicitly authorized rollout, substitute the actual enrolled operator ID for the fixture placeholder. The operator needs grants for all three tracked repositories. Review the result together with any existing registry entries before importing. Import replaces the whole registry and invalidates live publications.

```sh
jq --arg owner "$GWYN_OPERATOR_ID" 'map(.owner = $owner)' internal/store/testdata/gwyn-services.json
```

### Marketing contribution path

For content, pages and launch announcements, follow the site's documented templates and publishing conventions. Open a normal site PR with the proposed copy, assets, preview link, publication timing and relevant checks. Run link, accessibility and preview checks, use ordinary editorial review, then merge through the normal pipeline. No separate project, kickoff or owner coordination is required for routine contributions. Escalate changes to publishing infrastructure, contracts, templates with wider impact or new operational duties through the changed-boundary path.

### Workgroup references

| Workgroup | Interpretation and interface |
| --- | --- |
| d1a693 | This lifecycle design and rollout project. Keep policy separate from operational ownership. |
| 5eaa99 | [L3 roadmap](level-3/README.md), project. Aggregate project outcomes, owner application lifecycle and DORA, reviewer quality by type. No identity, event IDs, paths or content exported. |
| 401163 | Archived recovery project. [#365](https://github.com/Kchymet/agent-multiplexer/pull/365) is opt-in interruption recovery, not a scheduler. |
| e1fd02 | [#362](https://github.com/Kchymet/agent-multiplexer/pull/362) decision project. Structured items are advisory. Integrate [#361](https://github.com/Kchymet/agent-multiplexer/pull/361) saved answers from 01f5af at acceptance. |
| 67ece6 | [Native stacks](stacked-prs.md) project. Use `gh stack submit --auto` for stacks under the stacking policy. Ordering and retargeting never establish signoff. |
| 06f487 | Production review project. Future AI approvers are reviewers. See [review policy work](https://github.com/Kchymet/pipeline-engine/pull/295) and independence requirements below. |
| f9708f | Project candidate spanning [merge evidence](https://github.com/Kchymet/pipeline-engine/pull/300) and [export verification](https://github.com/gwynlith/infra/pull/21). |
| 212920 | Infrastructure project candidate based on [exports](https://github.com/gwynlith/infra/pull/15) and [monitoring](https://github.com/gwynlith/infra/pull/16). |

## Service productivity and local L3 joins

Future contract with 5eaa99 (it-0d4d749d). Before measurement starts, require registry revision and assignment interval emitters, project change-link emitters, handoff emitters and changed-boundary blocked/unblocked wait emitters (it-50fad971). Mark pre-emitter periods unknown. Never backfill historical ownership from current assignments. No new event producers, scheduler, export or metrics in this implementation. Measure DORA per service under its accountable owner. Projects contribute to service outcomes. Do not rank agents or assign a separate deployment to each project.

- Primary lead time runs from the earliest recorded proposal of the change to verified production. Include the first request or recorded intent for no-document work, even if it precedes the first PR. For combined work use the earliest linked proposal. Preserve that timestamp through revisions. Owner-led work needs no project log_id. Never fabricate the start from a commit or a later spec approval. Report conventional commit-to-deploy separately. Missing proposal, verification or linkage is unknown. Track coverage and preserve incomplete work separately.
- Measure deployment frequency from distinct verified production deployments per service and time window. Change failure rate counts distinct deployments linked to failures divided by eligible deployments. Time to restore runs from service incident start to verified restoration. Deduplicate incident and restore IDs.
- Keep joins on the authoritative side. Normalize owner-operator to owner. Map service_id to registry service and group_id to group. Version assignments by registry revision with half-open intervals [from, to). Resolve accountable owner at verified production. Preserve prior spans through reassignment.
- Join stable change_id and optional project log_id (absent for owner-led flows without a project) to service fanout, proposal creation, optional spec revision and approval, repo + PR + exact heads, verified merge SHA, pipeline apply ID, verified service deployment ID, incident and restore IDs. Many PRs can contribute to one deployment. A change can contribute to several services.
- Handoff published, accepted and retired records carry project, service, group, revision, log position and event time. Dependency blocked and unblocked records pair by wait ID and carry change, service, blocking group and timestamps. For each change clip waits to its observation window, union overlaps per blocker, then union again across blockers for the change. Report dependency wait and the fraction of elapsed time outside dependency waits. Open waits are censored at the observation cutoff. Never add overlapping fractions or infer active work from unblocked time.
- No actor identities, event IDs, join keys, decision text, paths, URLs or other content in metrics. Keep provenance and raw spans local under access control. Publish only approved aggregates.

## Future operation, outside this slice

- **Reviewer triggers.** Authenticate Git push, PR open/update, CI transitions and review requests. Resolve repo and exact head against trusted Git data, match affected paths on both sides of renames, debounce by installation, delivery ID and SHA, and persist bounded retries. Supersede stale work. Recheck head and policy before publishing a comment, risk finding, change request or approval. Start read-only. Require separate least-privilege grants and explicit policy for each outward action.
- **Independent production review.** Require two independent human or AI approvers. Canonicalize controller, author, pusher, delegate and agent identities across restarts. Exclude conflicts and shared controllers. Bind evaluations to exact reviewed SHA and verified merge, matrix ID and version, content digest excluding mutable labels, independent approval receipt digest, independent criteria and evaluation IDs. Re-evaluate changed content or identity. The certifier is undecided (it-d89f0707). Service handoff receipts do not certify a production merge.
- **Project supervision.** Continue goals through the runtime's supported mechanisms. Future durable checkpoints can reconcile pending PRs and requirements at wake-up. Respect pauses, budgets, explicit stops and operator decisions. Keep stack order independent of approvals.
- **Owner duties.** Future authorized schedules and incident, deploy, SLO and product events can initiate triage, health checks, dependency review, postmortems, release validation and product follow-ups. Use bounded queues, explicit on-call ownership, deduplication and escalation. Build on opt-in interruption recovery for interrupted work. Recovery supplies neither cron nor new duties. Propose remediation only through change management.

## Storage, rollout and verification

Schema 4 adds separate tables keyed by session incarnation and a durable random journal ID. Empty enrollment preserves existing behavior. Archive commits the retirement check, archive timestamp and item carryover in one SQLite writer transaction. Direct dispatch commits a guarded project archive before stopping engines. Self-completion keeps the existing receipt-before-shutdown path. The store rejects unchecked project archive transitions. Registry replacement invalidates active publications conservatively. Registry pins, evidence versions, override audit and journal data are durable host records. Current acceptance rows are live authorization state and can be invalidated. Archive, restore and reuse of a short ID must never resurrect an acceptance.

Back up the database and secure the backup before upgrading. Upgrade the authoritative daemon first. A previous binary cannot safely open schema 4. Roll back by restoring the matching pre-upgrade database and binary offline after reconciling newer records and grants. For a behavioral rollback stop enrolling, preserve the journal, and retire existing projects normally. Test on isolated authorities before broader enrollment. Risks include retaining private answers, missed external changes, stale owner bindings, accidental over-broad registry replacement and unavailable owners. Mitigate with consent, evidence freeze and withdrawal, scoped exports, explicit rebind and exceptional audited override.

Verify use-only flow without owners, mixed changes, both rename sides, posture and creation additions, unresolved paths, stale approvals, migration and legacy absence, reopen, fixed scopes, competing publications, owner identity reuse, denials without runtime effects, toggle/force/delete, self-completion receipts, host versus mailbox permissions, retries and journal durability. On each deployment enroll an existing test session on its authority, compare show before and after restart, check a remote archive denial, then collect signoff and verify the normal archive response. No external service, owner or scheduler should appear from enrollment.
