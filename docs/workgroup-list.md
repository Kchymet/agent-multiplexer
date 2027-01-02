# Find workgroups by lifecycle enrollment

**Phase 1 proposal · [LC-008](lifecycle-decisions.md#lc-008).** A maintainer scanning a mixed fleet should see who runs a service, which project awaits handoff and which reviewer has work without opening each session. Make grouping the default in the existing lists. Enrollment stays opt-in. This narrows [Harness #309](https://github.com/Kchymet/harness/pull/309) to read-only presentation across [Gwyn](lifecycle.md#gwyn-pilot).

## One list, in this order

Start with the rows already visible to the caller. Classify a workgroup once by its coordinator’s [enrollment](lifecycle.md#decision-and-boundaries) for this authority and incarnation. Archive wins. Never infer type from a name, goal, repo, machine, harness kind or member. Keep active members under their root even when independently typed. Preserve standalone, detached, repo and console placement, including scoped views missing a parent. Never synthesize a hidden parent.

| Section | What the maintainer sees alongside identity and current state |
| --- | --- |
| **Owners** · `owner-operator` | List distinct registry group/service pairs under the assigned owner once each, in ID order. One Gwyn root can show three services. For each show deployments per window, proposal-to-production lead time, change failure rate and time to restore with units, coverage and cutoff per [LC-003](lifecycle-decisions.md#lc-003). Attribute at deployment. Show “No assigned service” only for a confirmed empty assignment. |
| **Projects** · `living-project` | Goal status beside independent publication stage (unpublished, spec, PR, handoff). At handoff show current accepted/required service pairs or confirmed use-only. Show distinct open repo/PRs across visible members and root, with CI and review status. A green PR or completed goal supplies no receipt. |
| **Reviewers** · `git-event-reviewer` | Latest completed verdict with time, repo/PR and reviewed head. Mark superseded heads. Show count of assigned pending review rounds excluding cancelled and superseded work. “No verdict yet” and “0 queued” require complete observations. The general inbox and GitHub review state cannot supply these fields. |
| **Unenrolled / ad hoc** | Keep today’s name, ID, harness, state, attention and PR indicators. Confirmed untyped roots belong here. Proposed fallback for missing or unfamiliar types is the same layout with an explicit “Type unavailable” label. |
| **Archived** | Collapsed last with visible count where known. Reveal archived roots and archived members, including those of active parents, exactly once. Opening the list never restores a session. |

Sort owners by first group/service pair, unassigned or unavailable last. Within ties and all other sections sort by display title, then backend, authority and stable row ID. Compare UTF-8 bytes after ASCII case folding titles. Use ID for blank titles. Keep member order stable by the same title rule. Skip empty sections, preserve creation controls and distinguish “No visible workgroups” from loading or a failed read.

## What changes on each surface

- [`amux ls`](../cmd/amux/verbs.go) prints headings and indented members. Show an archive hint when available and expand with `--all`. Preserve flags, scoped reads and [`--json`](../cmd/amux/main.go) shape, order and omission rules. Human text order changes.
- [Native dashboard](../internal/nativetui/rail.go) subdivides Workgroups. Keep keyboard traversal, folds, selection by identity and [archive search](../internal/nativetui/archive_search.go).
- [Web rail](https://github.com/Kchymet/harness/blob/67e0f65e9b3c67fedb8ae8d8d1ea22f11d7e539b/frontend/src/rail/derive.ts) and PhoneHome group cloud and machine workgroups. Preserve backend-qualified navigation, palette and archived search.
- [Android Home](https://github.com/Kchymet/harness-android/blob/9e6fdbc92316cc20b71a0d474aedfd5409585a28/app/src/main/kotlin/dev/chynoweth/harness/ui/home/HomeScreen.kt) groups Work below Needs you. Keep [member folds](https://github.com/Kchymet/harness-android/blob/9e6fdbc92316cc20b71a0d474aedfd5409585a28/app/src/main/kotlin/dev/chynoweth/harness/ui/home/HomeViewModel.kt), Back position and the Archived tab as the closed entry point.

Use text labels and accessible counts. Wrap or disclose detail on narrow screens without dropping fields. Preserve existing actions and attention shortcuts.

## Evidence limits and acceptance

[Session snapshots](../harnessproto/session.go) can carry supervision and watched PRs. [Enrollment, registry and publication](../internal/store/lifecycle.go) live separately on the host. Current inventories lack a common lifecycle summary. [Service metrics and reviewer events](lifecycle.md#service-productivity-and-local-l3-joins) need future sources. Never query privileged records to fill gaps. Older peers keep ordinary rows. Show unavailable per missing field, never fabricated zeros. Label stale values with observation time. Discard mismatched revisions, heads or bindings as current evidence. Clear restricted detail on disconnect, access loss or backend switch.

**Open choices** in [LC-008](lifecycle-decisions.md#lc-008) include fallback placement and a proposed trailing 30 complete UTC days for DORA. Phase 1 ends with reviewed documentation. Implementation requires separate direction after approval. No permission, protocol, enrollment or runtime changes. Route any side effects exclusively through change management (PR → CI → maintainer merge → pipeline).

**Future check** — replay identical authorized fixtures on all four clients, including a multi-service owner, mixed members, duplicate IDs across hosts, empty and old peers, stale evidence, revocation and archive/restore. Require identical section order, visible identities exactly once, matching summaries and unknowns, unchanged JSON and zero mutations. On leakage or disagreement stop rollout and revert presentation through the same process. Keep both decision views together for the Gwyn KB at handoff.
