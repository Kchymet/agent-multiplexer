# Decision evidence and remote authority

The maintainer transferred three questions from archived workgroup `d1a693` to `bc9ac6`. [Harness #309](https://github.com/Kchymet/harness/pull/309) records design proposals. Its [attribution correction](https://github.com/Kchymet/harness/blob/4876a3a693fdf2903d85ac42cfa1d1a0f94b00df/docs/design/lifecycle.md#d6) identifies the coordinator as the source of the remote authorization recommendation. The transfer grants no access and changes no retention policy.

## Existing boundary

[Workgroup metadata](workgroup-list.md) such as type and handoff counts confers no right to read questions, answers, identities or receipts. [Lifecycle management and export](../internal/daemon/lifecycle.go) require the authenticated host. Only the assigned owner can accept through its private mailbox.

Living-project enrollment requires [explicit retention consent](../cmd/amux/lifecycle.go) (`--retain-decisions`). The [journal](../internal/store/project_decisions.go) binds project and source incarnations at raise. [SaveAnswer](../internal/store/answers.go) records an accepted, scoped decision once per inbox entry in the closing transaction. New decisions invalidate live publication and receipts. The [permanent host record](lifecycle.md#operator-walkthrough), including free text, survives delivery, pruning, archive and session deletion. Backups also contain it. An answer supplies no approval.

## Provisional recommendations only

- **Remote reads · `it-2f5dfa98`.** Prefer [on-demand reads](https://github.com/Kchymet/harness/blob/4876a3a693fdf2903d85ac42cfa1d1a0f94b00df/docs/design/lifecycle.md#placements-and-privacy) over replication. Have the authoritative host check project, log and field grants on each page. Keep results in memory only. Clear on disconnect, revocation or account change. Refetch on reconnect. Never queue offline approvals or apply them to stale revisions.
- **Sensitive actions · `it-1b773d34`.** For CLI, dashboard, web and Android, require fresh verification on the initiating surface. Preview target, effect and immutable revision. Bind a short-lived, single-use proof to the actor, surface, authority, action, target incarnation, revision, payload and reason. Recheck grants and revision at commit. Reject stale or replayed proof and require a new preview. Audit the result privately and return a redacted receipt. Preserve owner-only signing.
- **Evidence retention · `it-dbe79b07`.** Keep permanent local retention limited to scoped project decisions. Disclose scope, free text, backups and survival after deletion before consent. Keep [host export](lifecycle.md#decision-journal-and-service-kb) restricted to authorized readers. For any future delegated export, verify recipient access and write only to an approved destination on the authority. Return a receipt without raw evidence.

After the [type model](workgroup-list.md#approved-model) lands, compare these recommendations with shipped behavior. Raise a new decision with a recommendation only for a remaining unresolved choice. None of these proposals authorizes implementation.
