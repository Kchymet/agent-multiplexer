# Keeping a live owner for every inbox item

An open decision from a retired agent can accumulate maintainer wait for days.
The recipient triages an item. The owner acts on the answer. Escalation
changes only the recipient. See [LC-013](lifecycle-decisions.md#lc-013).

## Retirement

Archive and removal cover the named session and its members. Runtime recreation
covers only the named session. Include every open and acknowledged kind,
including FYIs. List blocking IDs, kinds and titles before stopping anything.
An open PR override never skips this check.

* Review `amux agent items --raised`. Use `amux agent items done <item>
  --note "resolved by …"` or `amux agent items dismiss <item> --note
  "superseded by …"` for completed or superseded requests.
* For continuing work the host uses `--handoff <workgroup-id>` on archive,
  rm or recreate. Require a different, live coordinator. Keep the item ID,
  original author, references and bounded history. Route the next answer to
  the new coordinator through the global inbox. Invalidate old answer forms.
* The host can use `--withdraw` to dismiss remaining requests as no longer
  needed. For a mixed batch, disposition individual items first.
  With neither flag, refuse while any remain.

Check ownership inside the store write transaction, including late raises,
reopens and competing retirements. Check for blockers ahead of runtime
teardown. A rejected project retirement must leave the items unchanged.

## Existing backlog and measurement

Expose orphaned status alongside workflow state in the inbox API and doctor.
Review `amux inbox orphans` before acting. Hand off continuing work individually
or explicitly withdraw obsolete items. Recheck ownership on cleanup. Never
sweep on startup. Stop charging maintainer time when an owner or its parent
archives. Handoff ends the old wait and starts a new one.

The maintainer authorizes live cleanup and rollout through change management.
Review the stack with workgroup b2d2c0 before merge.
