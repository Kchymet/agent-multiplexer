# Find workgroups by required session type

**Phase 1 · documentation only.** [LC-010](lifecycle-decisions.md#lc-010) records model approval with the migration correction (`it-e4f981d5`). The default [Gwyn](lifecycle.md#gwyn-pilot) lists show service ownership, handoff progress and review workload. Display stays read-only.

## Approved model

- Store a required type on every agent session and workgroup. The coordinator carries the workgroup type. Members have independent types. Default to `ad-hoc` only when creation omits type. Reject invalid values. `amux lifecycle enroll` changes the stored type under existing authority, eligibility and retention consent rules. Type grants no permissions.
- **Migrate once.** Back up first. In one transaction match each active or archived session, including coordinators and members, to [lifecycle records](../internal/store/lifecycle.go) by `sessions.incarnation = lifecycle.token` on its authority. Never join by short ID. Copy the unique valid enrollment kind verbatim (`b2d2c0` stays `git-event-reviewer`). Only confirmed absence becomes `ad-hoc`. Abort and roll back on read failure, invalid type, missing identity or ambiguous binding. Commit the schema version with the data so reruns and session restores cannot reset types. Preserve journals, evidence, receipts, registry bindings, grants, pins and retirement checks unchanged.
- **Version the contract.** Require a distinct type field alongside harness `kind` in [session inventory](../harnessproto/session.go), workgroup records, updates and [`amux ls --json`](../cmd/amux/main.go). Preserve existing fields, JSON order and caller scope. Coordinate daemon, Direct, provider, Harness, web and Android upgrades and wire fixtures. Every peer must report type. Incompatible version or missing, null or unrecognized type means **Version mismatch** for that peer. Withhold its inventory, including cached rows, and keep compatible peers usable. Never substitute a row label, extra section or default type.

## Default display · in this order

Group visible workgroups once by stored type. Archive wins. Keep active members under their root. Preserve standalone, detached, repo and console placement and scoped views missing a parent. Never infer type from name, goal, repo, placement or member.

| Section | What the maintainer sees alongside identity and current state |
| --- | --- |
| **Owners** · `owner-operator` | List distinct registry group/service pairs under the assigned owner once each, in ID order. One Gwyn root can show three services. For each show deployments per window, proposal-to-production lead time, change failure rate and time to restore with units, coverage and cutoff per [LC-003](lifecycle-decisions.md#lc-003). Use the last **30 complete UTC days** ending at today’s 00:00 UTC. Show explicit coverage and **unknown** for missing observations. Service-specific periods belong in detail. Attribute at deployment. Show “No assigned service” only for a confirmed empty assignment. |
| **Projects** · `living-project` | Goal status beside independent publication stage (unpublished, spec, PR, handoff). At handoff show current accepted/required service pairs or confirmed use-only. Show distinct open repo/PRs across visible members and root, with CI and review status. A green PR or completed goal supplies no receipt. |
| **Reviewers** · `git-event-reviewer` | Latest completed verdict with time, repo/PR and reviewed head. Mark superseded heads. Show count of assigned pending review rounds excluding cancelled and superseded work. “No verdict yet” and “0 queued” require complete observations. The general inbox and GitHub review state cannot supply these fields. |
| **Ad hoc** · `ad-hoc` | Keep today’s name, ID, harness, state, attention and PR indicators. |
| **Archived** | Collapsed last with visible count where known. Reveal archived roots and archived members, including those of active parents, exactly once. Opening the list never restores a session. |

Sort owners by first group/service pair, roots without a known assignment last. Within ties and all other sections sort by display title, then backend, authority and stable row ID. Compare UTF-8 bytes after ASCII case folding titles. Use ID for blank titles. Keep member order stable by the same title rule. Skip empty sections, preserve creation controls and distinguish “No visible workgroups” from loading or a failed read.

## What changes on each surface

- [`amux ls`](../cmd/amux/verbs.go) prints headings and indented members. Show an archive hint when available and expand with `--all`. Keep flags and scoped reads. Headings and grouping affect human text only.
- [Native dashboard](../internal/nativetui/rail.go) subdivides Workgroups. Keep keyboard traversal, folds, selection by identity and [archive search](../internal/nativetui/archive_search.go).
- [Web rail](https://github.com/Kchymet/harness/blob/67e0f65e9b3c67fedb8ae8d8d1ea22f11d7e539b/frontend/src/rail/derive.ts) and PhoneHome group cloud and machine workgroups. Preserve backend-qualified navigation, palette and archived search.
- [Android Home](https://github.com/Kchymet/harness-android/blob/9e6fdbc92316cc20b71a0d474aedfd5409585a28/app/src/main/kotlin/dev/chynoweth/harness/ui/home/HomeScreen.kt) groups Work below Needs you. Keep [member folds](https://github.com/Kchymet/harness-android/blob/9e6fdbc92316cc20b71a0d474aedfd5409585a28/app/src/main/kotlin/dev/chynoweth/harness/ui/home/HomeViewModel.kt), Back position and the Archived tab as the closed entry point.

Use text labels and accessible counts. Wrap or disclose detail on narrow screens without dropping fields. Preserve existing actions and attention shortcuts.

## Evidence limits and acceptance

Current snapshots can carry supervision and watched PRs. [Service metrics and reviewer events](lifecycle.md#service-productivity-and-local-l3-joins) need future sources. For missing optional summaries show unknown. Reserve zero for observed zero. Mark stale observations with time and exclude obsolete revisions, heads and bindings from current evidence. Clear restricted detail on disconnect, revocation or backend switch.

**Acceptance** — extend [Harness #309](https://github.com/Kchymet/harness/pull/309) with shared fixtures for mixed members, multi-service owners, duplicate IDs, archive/restore, missing metrics and incompatible peers. Require identical ordering and summaries, each visible row once and zero display mutations. Test all enrolled kinds, confirmed absence, reused IDs, atomic failure, replay after a type change, unchanged evidence and access, JSON and peer isolation.

**Delivery** — CLI and native dashboard first, then web, then Android. Keep one stack ready at a time. The coordinator arranges independent review by `b2d2c0` for each stack before maintainer merge. Route side effects only through change management (PR → CI → review → maintainer merge → pipeline).
