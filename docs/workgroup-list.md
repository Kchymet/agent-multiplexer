# Find workgroups by required session type

**Phase 1 · documentation only.** [LC-010](lifecycle-decisions.md#lc-010) records model approval with the migration correction (`it-e4f981d5`). The default [Gwyn](lifecycle.md#gwyn-pilot) lists show service ownership, handoff progress and review workload. Display stays read-only.

## Approved model

- **Authority.** Each session stores a required type. The coordinator carries the workgroup type. Members have independent types. Creation defaults to `ad-hoc` when omitted. Reject invalid types. Only the [authenticated host](../internal/daemon/lifecycle.go) may create with a non-default type or run `amux lifecycle enroll`. Both paths atomically enforce [existing lifecycle checks](../internal/store/lifecycle.go) for active role, goal capability, fixed grants, member scope and retention consent as applicable. Enrollment only moves `ad-hoc` to an enrolled type once per incarnation. No retyping or clearing. Type grants no permissions.
- **Migration.** Quiesce writes and back up. In one versioned transaction for active **and archived** sessions, copy `lifecycle.kind` where `lifecycle.token = sessions.incarnation` on that authority. Never join by short ID. `b2d2c0` stays `git-event-reviewer`. Only confirmed absence becomes `ad-hoc`. Roll back on read failure, invalid kind, missing identity or ambiguity. Commit the version with the data and skip completed migrations. Preserve retained decisions, evidence, receipts, registry bindings, grants, pins and retirement checks.
- **Compatibility.** Require type alongside harness `kind` in [inventory](../harnessproto/session.go), workgroups, updates and [`amux ls --json`](../cmd/amux/main.go). Preserve other fields, order and scope. On connect and reconnect both ends of each hop advertise and acknowledge the typed protocol before inventory flows. Upgrade authority and local CLI/TUI together, then Direct/provider and Harness relays, then web and Android. Until both sides agree, isolate that peer with **Version mismatch**. Do the same for missing, null or unrecognized types. Clear cached rows. Never downgrade or infer type. Compatible peers continue.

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

**Acceptance tests** for [Harness #309](https://github.com/Kchymet/harness/pull/309) parity and migration

- Compare all enrolled kinds, confirmed absence, mixed members, multi-service owners, empty data and JSON across clients. Require identical order and summaries, each row once and zero display mutations.
- Verify restart, replay, archive, restore and reused IDs preserve type by incarnation and existing safeguards. Inject failure before commit. Prove lossless rollback by comparing retained decisions, evidence, receipts and access against the original. Rehearse restoring the matching binary and backup before reopening writes.
- Test old client/new server and the reverse, malformed updates, isolated mismatch and successful reconnect after upgrade. Deny Direct, provider and restricted-session attempts at non-default creation or enrollment, and host retyping, with no writes or runtime effects.

**Delivery** — CLI and native dashboard first, then web, then Android. Keep one stack ready at a time. The coordinator arranges independent review by `b2d2c0` for each stack before maintainer merge. Route side effects only through change management (PR → CI → review → maintainer merge → pipeline).

[Deferred questions about decision evidence and remote authority](lifecycle-follow-ups.md) remain outside this display and type change.
