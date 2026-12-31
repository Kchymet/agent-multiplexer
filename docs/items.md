# Items: upward signals

When a session finishes a turn or its work, the things someone upstream should
act on or know — a follow-up, outstanding work, a decision it needs, a risk, or
something it deliberately left out of scope — travel as **structured items**,
not as prose buried in a final message. Items are raised by sessions, triaged
by coordinators, and end up in the **global inbox** when they need the user.

## Flow

```
member ──raise──▶ its coordinator ──escalate──▶ global inbox
coordinator, repo home, agent outside a workgroup ──raise──▶ global inbox
coordinator archived/deleted ──carry-over──▶ global inbox
```

- A **member** of a coordinated workgroup raises to its coordinator.
- A **coordinator** triages what it receives: it resolves what it can
  (`done`, `ack`, `dismiss`) and **escalates** to the global inbox what needs
  the user or crosses workgroups. What a coordinator raises itself goes to the
  global inbox directly — so do the items of repo homes, agents outside a
  coordinated workgroup, and the owner's own.
- The **global inbox** spans every workgroup. Its owner is one session,
  resolved in exactly one place (`items.GlobalInbox()`): the **overseer**
  (`overseer`, [default-sessions.md](default-sessions.md)), the coordinator of
  coordinators. Routing, authorization, carry-over and delivery all go through
  that one resolution. The owner — and the admin console, as an operator view —
  see every item. A delivery to a stopped overseer starts it.
- `decision_needed` items in the global inbox also appear in the user's
  **question queue** (`amux inbox`, [direct-console.md](direct-console.md) §4).
  The user answers one there (the answer is recorded on the item and delivered
  as described in [answer delivery](#answer-delivery)) or acknowledges it (`amux inbox ack <item>`); only a
  **host** acknowledgment lets the overseer create a workgroup from the item
  (`history[].host`).

## Global inbox for the user

Every item the global inbox counts is listed to the user, with or without an
overseer session: the counts (`queue.Overview.Inbox`, per kind in `byKind`)
are counted from the list itself (`Overview.Items`, `queue.InboxItem`), so a
count never stands without its items. Each item carries its source, its
source workgroup's name, an **archived** (or **gone**) marker when that
workgroup — or, outside one, the source — is archived or deleted, and its age.

- `amux inbox` (`ls`) lists the questions, then every other counted item,
  grouped by kind (decisions are already questions and are listed once).
  `amux inbox items [--all] [--json]` lists every kind, decisions included;
  `--all` adds the most recently closed items (history, not counted).
  `amux inbox show <item> [--json]` prints one item in full: the whole
  detail and suggestion, every PR and link (`show <entry>` still shows a
  question).
- `amux inbox ack|resolve|dismiss <item>...` move items as the user (`resolve`,
  alias `close`, marks an item done). Acknowledged items stay listed and
  counted until resolved or dismissed.
- `amux inbox close-archived [--kind k]... [--yes] [--dry-run]` closes, after
  listing them and asking, every active item from an archived or deleted
  workgroup — the backlog nobody upstream can act on any more.
- In the TUI queue panel (`i`) the items follow the questions, grouped by
  kind: `Enter`/`v` full detail, `a` acknowledge, `x` resolve, `d` dismiss, and
  `X` closes the archived workgroups' items after a `y` confirmation.

Every action is an ordinary host item state change on the global inbox
(`item-state overseer`), recorded in the item's history and reopenable. A
bounded (session RPC) read that cannot hold every item drops details first,
then items, and says so (`itemsTruncated` and an `errors` note); the host
read is never truncated.

## Item

| Field | Meaning |
| --- | --- |
| `id` | `it-` + 8 hex digits |
| `kind` | `follow_up` · `outstanding` · `decision_needed` · `risk` · `fyi` |
| `title`, `detail` | one line (≤ 200 chars); free text (≤ 4000 chars) |
| `prs`, `links` | `owner/repo#n` or `repo#n`; http(s) URLs (≤ 10 each) |
| `suggested_action` | what the source recommends doing (≤ 1000 chars) |
| `state` | `open` · `acknowledged` (active) · `dismissed` · `done` (closed) |
| `source`, `workgroup` | the raising session; its coordinator when raised |
| `recipient` | whose inbox it is in now: a coordinator id or the global inbox owner (`items.GlobalInbox()`, the overseer) |
| `raised` | how many times the source raised it (de-duplicated raises) |
| `created`, `updated`, `closed` | Unix milliseconds |
| `history` | every raise, update, state change, escalation and carry-over: who, from → to, note |
| `unnotified` | the recipient has not been woken for the latest change |

**De-duplication.** Raising again with the same source, kind and normalized
title (case-folded, whitespace collapsed, surrounding punctuation trimmed)
while that item is active updates it — detail and suggestion replaced, PRs and
links merged, `raised` incremented, the current recipient re-notified —
instead of creating a duplicate. A closed item no longer absorbs raises. One
session may hold at most 100 active items.

## Asking for a decision

Structured decisions are **off by default**. Without the opt-in, a title
is sufficient for a decision. The dashboard keeps the existing text reply,
and `inbox show` only displays the item. To enable the feature on the host, run

```sh
amux config set questions.actionable_decisions on
amux config get questions.actionable_decisions
```

The daemon reads this setting on each decision raise and queue read.
Relaunch agents to refresh their generated CLAUDE.md or AGENTS.md guidance.
Host CLI help follows the saved setting. Sandboxed agents need no access
to the host configuration. The daemon enforces validation for every caller.

Use `amux config unset questions.actionable_decisions` or set it to `off`
to restore the original workflow. Missing or unreadable settings default
to off. Stored questions and choices stay readable. Text replies, revision
checks and saved asynchronous deliveries continue through a setting change.
The host rejects new structured raises while disabled.

Give the maintainer a question they can answer, a consequence for each
choice, a recommendation and links to the material to review.

```sh
amux agent raise --kind decision_needed --title "Site copy" \
  --question "Should I publish the draft this afternoon?" \
  --option "Publish: deploy the reviewed copy today" \
  --option "Revise: keep the draft private and wait for edits" \
  --recommend Revise --pr example/site#42
```

With the switch on, a new decision requires `--question` (500 characters) and at least one
`--option` or explicit `--free-text` for an open question. Use up to nine
unique labels (100 characters each). The first colon separates the label
from its optional description (300 characters). `--recommend` must match a
label. A written answer is always allowed. Escalation preserves these fields.
Raising again replaces the question and options and invalidates older forms.

In the dashboard, click a decision or press Enter or r. Pick a choice or
use o to write an answer, then submit on Review. In a terminal, run
`amux inbox show <id>` or `amux inbox answer <id>` with the item or decision
entry ID. Enter a number, accept the marked default or type a response.
Ctrl-D cancels. JSON and redirected show output never prompt. Scripts can
pass answer text directly. Existing decisions without a question still
accept text using the title as the prompt.

## Commands

All act as the caller; identity comes only from the fixed session context.

```
amux agent raise --kind <kind> --title "…" [--detail "…" | --detail -]
                 [--pr repo#n]... [--link url]... [--suggest "…"] [--json]
amux agent items [--raised | --inbox] [--state open,acknowledged | --all] [--limit n] [--json]
amux agent items show <id> [--json]
amux agent items ack|dismiss|done|reopen <id>... [--note "…"]
amux agent escalate <id>... [--note "…"]          # coordinator → global inbox
```

The host may act as any session through the control socket:
`amux do raise-item <session> -f kind=… -f title=…`,
`amux do item-state overseer -f item=it-… -f state=done` (acting as the global inbox owner),
`amux do escalate-item <coordinator> -f item=it-…`. A host `query items`
without an id reads as the global inbox owner (every item).

## Authorization

Every item verb names the acting session as its target (`Action.ID`), and the
route rules in `internal/access/scope.go` admit it only for the caller itself
(`allowSelfItem`; escalation also requires the coordinator role). Which item
the caller may then see or move is decided from stored state in
`internal/access/items.go`:

| | sees | ack / reopen | dismiss / done | escalate |
| --- | --- | --- | --- | --- |
| source | its own items | no | while active (withdraw) | no |
| recipient | its inbox | yes | yes | coordinator only, to the global inbox |
| coordinator | also every item raised in its workgroup, after escalation too | only what it holds | only what it holds | only what it holds |
| global inbox owner, admin console | every item | yes | yes | no (already at the top) |

An item the caller may not see answers `item_not_found`, so its existence
never leaks. Inputs are validated server-side (kind, lengths, control
characters, PR and link shapes). Archived callers have no access.

## Delivery

Items reuse the PR watcher's wake-up queue ([PR watch](pr-watch.md)). Any
change that leaves an item unnotified for its recipient — a raise, a
de-duplicated re-raise, an escalation, a reopen, a carry-over — queues one
`items` wake for that recipient; bursts coalesce in the 3-second window, one
wake per recipient. At delivery the daemon re-reads the recipient's unnotified
items, types one prompt listing them —

```
[amux goal] Items raised (amux wake-up, not a new task):
- item it-1a2b3c4d [follow_up] "Document the --foo flag" (from m1)
Check these items and act on them as your task requires. Triage them with `amux agent items` …
```

— under the same gating as every wake-up (live, between turns, no prompt open,
a continuable goal), and marks exactly those items notified. A coordinator
gets item lines in the same batch as member and PR lines. The global inbox
owner is woken the same way when it is live and idle. An undelivered notice is never lost:
the items stay unnotified, and the next change, a coordinator leaving the rail,
or a daemon restart offers them again.

## Archive carry-over

Archiving a session (or deleting it) moves every **active** item whose
recipient it is to the global inbox **in the same store transaction**
(`store.SetArchivedFlag`, `store.DeleteSession`), reopening it there and
recording a `carried_over` history entry. In practice that is a coordinator's
inbox: members never receive items, and a member's raised items stay with its
live coordinator for triage when the member is archived. When the archived
coordinator leaves the rail, the daemon offers the global inbox owner the carried items.

Archiving a **workgroup** (its coordinator) also marks done, in the same
transaction and before the carry-over, every active (open or acknowledged)
`fyi` item raised in it — by the coordinator or a member, wherever the item
now sits, escalated or not. The row and its history stay (`done`, note
`auto-closed: workgroup archived`, not unnotified); restoring the workgroup
reopens nothing. Follow-ups, outstanding work, risks and decisions stay
active, listed with an **archived** marker for the user to triage or close in
bulk (`amux inbox close-archived`). Archiving a member alone closes nothing.
Items from workgroups archived before this rule are not swept: the confirmed
bulk close handles that backlog.

A coordinator does not archive itself to hand items off silently: its guide
has it triage its inbox first, and if items are still open, ask the user
(naming them) before `amux agent done` — which then hands them to the global inbox.

## For implementers

- `internal/items` — kinds, states, validation, de-dup key, transitions.
- `internal/store/items.go` — the additive `items` table (JSON document plus
  indexed columns; no schema version bump), raise/de-dup, filters,
  carry-over, notification marks.
- `internal/itemsvc` — the internal API every surface uses:
  `Raise`, `Get`, `List(Query{States, AllStates, Box, Limit})`, `Transition`,
  `Escalate`, `UnnotifiedRecipients`, `Unnotified`, `MarkNotified`. Every
  method takes the acting session id and applies the access rules.
- `internal/daemon/items.go` — session RPC and host handlers, the bounded
  list response, wake rendering and delivery to the global inbox owner.

## Answer delivery

`amux inbox answer` validates and saves one answer. On success the question
leaves the active inbox immediately. A decision closes in the same database
transaction. An escalated decision goes to the coordinator that escalated
it when that coordinator is still identifiable and active. Otherwise the
original source receives it. Reopening a closed decision creates a fresh
answer identity.

Use `amux inbox ls --all` for the last 100 answers and
`amux inbox show <entry>` for one. Both support `--json`. Delivery states
are `delivering`, `delivered` and `failed`. The session journal records
terminal outcomes. A permanent failure creates one outstanding global
inbox item. On a host terminal, show the failure item or the original entry
to recover the saved answer, including a structured form as JSON.
Treat this output as private. When delivery is unconfirmed, **check the
pane and transcript before resending**. The original answer may have arrived.

The store clears successful payloads on delivery. History is eligible for
cleanup after 30 days. Failed payloads remain available while the recovery
item is active. The overview, direct API and agent-visible item contain no
saved recovery payload. See [steering](steering.md#saved-inbox-answers).
