# Merge autonomy decision record

Decisions and supporting evidence for
[independent AI review sufficient to merge](merge-autonomy.md). Once this file
is on the default branch, the record is append-only. Never rewrite or remove an
entry after that. Append clarifications, supersessions and reversals, each
linked to the entry it changes. Inbox references need access to the originating
host. This record approves no PR, changes no ruleset and activates nothing.

## Curated view

[MA-001](#ma-001) is the only **approved** entry, and it approves design
direction only. [MA-002](#ma-002) to [MA-009](#ma-009) are **proposed** and wait
for the maintainer. Today's rules hold until each entry is approved and
shipped.

## Complete record

### MA-001

- **Status.** APPROVED, design direction only. Recorded 2027-01-01 from the
  maintainer's answer to inbox item `it-a089e90c`.
- **What.**
  - The merge gate has two parts. One is an actual approving review from a
    dedicated, least-privilege reviewer GitHub App. The other is a required
    status check pinned to that App's integration ID, which only that App posts.
  - The check passes only while the App's own non-dismissed approval has a
    `commit_id` equal to the PR's current head SHA.
  - An approval that is stale after a push or rebase never counts. That includes
    an approval GitHub retains because a stack rebase left the diff unchanged.
  - The existing pull-request rule and the `required` check stay intact.
- **Conditions.** Enforcement ships only after the isolated enforcement tests
  in [MA-003](#ma-003) pass. Activating any lane is a separate, later maintainer
  approval.
- **Why.**
  - GitHub cannot require an approval from a specific App
    ([constraints](#verified-github-constraints)).
  - Approvals survive stack rebases.
  - A pinned check can be satisfied only by that App, and it belongs to one
    commit.
- **Alternatives rejected.**
  - Approval alone: not bound to a SHA, and not specific to the App.
  - Check alone: no actual approval to audit.
  - A merge bot: it would hold merge credentials.
- **Attribution.** Agent design in workgroup fad8dc. Maintainer decision relayed
  by the coordinator. Individual identity is unverified.

### MA-002

- **Status.** PROPOSED. A prerequisite for any enforcement or lane.
- **What.**
  - Agent sandboxes never hold raw GitHub tokens.
  - A host broker authorizes each operation and executes it with a
    short-lived, least-privilege identity that is separate from the
    maintainer's.
  - The broker enforces an allowlist of repository, ref and operation. It
    permits pushes to the session's own non-default branches and PR create,
    update, ready and comment operations.
  - The broker denies:
    - merging and enabling auto-merge
    - approving
    - ruleset, settings and workflow changes
    - pushes to the default branch
    - any bypass
  - Each request and decision is audited.
- **Why.**
  - Today agents hold a maintainer-level credential. Only instructions stop an
    agent from merging or changing rules.
  - Agent and maintainer actions are indistinguishable.
  - The maintainer's account authors agent PRs, so it cannot approve them.
  - Credential details stay out of public docs and live in host-side records.
- **Alternatives.**
  - Keep the shared credential. Rejected.
  - Give agents scoped tokens directly. Rejected, because a raw token escapes
    operation-level policy.

### MA-003

- **Status.** PROPOSED. This is the isolated enforcement test plan that
  [MA-001](#ma-001) requires.
- **What.**
  - Run in a scratch repository with the same ownership type and rulesets,
    using test Apps. Never touch agent-multiplexer or pipeline-engine.
  - Record the expected result, the observed result and API evidence for each
    case.
  - Any case that fails or cannot be shown keeps the lane off (fail closed).
  - Webhook-driven cleanup does not count as a control, because it races the
    merge.
- **Approval and head.**
  1. An approval at head H, followed by a push to H′: the check fails on H′, and
     the old approval does not count.
  2. A GitHub stack rebase that retains the approval: the check fails until the
     App approves the new head again.
  3. Dismissing the App's approval: the check fails, even on the same SHA.
  4. A same-named check from Actions, another App or a user does not satisfy
     the pinned rule.
- **Whole stack at execution.** GitHub itself must refuse the merge in each of
  these cases:
  5. Same-SHA reuse after a retarget: a layer's base changes while its head SHA
     stays the same.
  6. A layer is added to or removed from the stack while the other heads stay
     the same.
  7. A layer is toggled to draft after the gate passed.
  8. The base moves after the gate passed (strict mode, evaluated per layer).
  9. A lower layer gets a new push after auto-merge was armed.
- **Arming and authorization.**
  10. Arming `enablePullRequestAutoMerge` (with `includeStack` and
      `expectedHeadOid`) succeeds while the gate is pending, and the merge
      executes only after the App completes the check.
  11. Arming when everything is already green is refused or impossible.
  12. The kill switch and App suspension race a pending auto-merge: no merge
      may execute after either takes effect.
  13. The broker identity cannot post the pinned check, approve as the App,
      merge, arm auto-merge or change rules.
  14. The maintainer can merge an excluded-class PR once the App has approved
      it. A maintainer-authored PR is approvable by the App.
- **Informational only.** Whether an App approval counts toward the approval
  count.

### MA-004

- **Status.** PROPOSED.
- **What.**
  - Merge whole stacks with GitHub auto-merge, armed on the top PR with
    `includeStack` and `expectedHeadOid`.
  - A deterministic enabler with no model arms it while the App's check is still
    pending. GitHub documents auto-merge as offered only when a PR cannot merge
    immediately.
  - After arming, the App re-reads the stack, the base and its approvals, then
    completes the check. That completion triggers the merge.
  - The LLM reviewer never holds write access. Agents cannot arm (MA-002).
- **No merge queue here.** Both repositories are owned by a user account. The
  reviewer reported that documented queue eligibility excludes them, which is
  unconfirmed in the docs text. CI has no `merge_group` trigger. A branch that
  requires a queue ignores the repository auto-merge switch, which is one of the
  kill-switch layers. So queues are excluded.
- **Why.**
  - merge-async and the GraphQL merge inputs guard only one head SHA. They have
    no layer vector and no base guard.
  - Server-side evaluation at execution must supply those guards.
  - If [MA-003](#ma-003) cases 5 to 12 fail, the lane stays off. This design
    does not substitute a custom merge caller.
- **Not proposed.** merge-async or any other async merge path. Each needs
  separate approval.

### MA-005

- **Status.** PROPOSED amendment of the dependent-draft rule in
  [stacked PRs](stacked-prs.md). It applies to the lane only.
- **What.**
  - All layers of a linked, verified native stack are marked ready together.
  - The App fails every layer's check while any layer is a draft.
  - Prefix landing is denied. The enabler arms only the top with
    `includeStack`, no queue is used, and agents cannot arm.
  - A stack merges whole or not at all.
- **Why.**
  - Draft PRs cannot merge, so today's rule never lets a whole stack merge at
    once.
  - A prefix that lands leaves a state nobody reviewed as a unit.
- **Alternatives.** Serial merges of the bottom layer only. These are safe but
  land partial stacks. Rejected for the lane.

### MA-006

- **Status.** PROPOSED.
- **What.**
  - Eligibility is computed from a versioned policy file read from the **base**
    branch.
  - Paths are matched on both sides of renames. Unknown paths are excluded.
  - The maintainer approves policy versions and class promotions, not stacks.
    There is no per-stack human enrollment in an eligible lane.
  - Changing the policy file is an excluded class, so only the maintainer
    holds enrollment authority.
- **Why.**
  - Enrolling each stack keeps the bottleneck.
  - Reading the policy from the base branch means a PR never grades itself.

### MA-007

- **Status.** PROPOSED defaults.
- **Promotion** requires all of the following:
  - A shadow period of at least 14 days.
  - At least N eligible stacks whose full 14-day post-merge outcome window has
    closed. N is 30 for Tier 1 and 60 for Tier 2.
  - Zero missed blockers.
  - The replay acceptance tests pass (they are not counted as samples):
    - pipeline-engine stack 336 (PRs 328, 334, 342, 346, 326): every reported
      activation blocker is flagged.
    - stack 355 (PRs 314, 318, 319, 330): the stack is blocked.
  - A false-block rate, as overruled by the maintainer, of at most 20%.
  - Complete audit records.
- **Demotion** to shadow is automatic on any of the following:
  - A missed blocker.
  - A change to the reviewer model, harness or prompt. Recalibrate with the
    full N again, because a short resample cannot support the stated bounds.
  - A mismatched policy version.
  - An audit write failure.
- **Why.** With zero misses in N, the 95% upper bound on the miss rate is about
  3/N: 10% for Tier 1 and 5% for Tier 2.

### MA-008

- **Status.** PROPOSED.
- **Classes.**
  - **Tier 1:** docs prose, tests, and code behind a declared default-off flag
    whose default and activation paths are unchanged. One independent reviewer.
  - **Tier 2:** ordinary changes. Two independent reviewers, at least one from a
    different family than the author. Tier 2 waits on d-bhzcfhgn5q.
  - **Excluded** (maintainer-merged):
    - production activation or changes to defaults, IAM and grants, secrets
    - rulesets and settings, CI (`.github/**`), release and signing
    - dependency manifests
    - the policy file, the App, the enabler, the broker and reviewer templates
    - this design
- **Controls.**
  - **Kill switch.** The repository auto-merge setting, plus a flag only the
    maintainer can set. When the flag is on, the App holds every check pending
    and the enabler disarms.
  - **Per-class allowlist.** Held in the policy file.
  - **Append-only audit.** Each entry records:
    - repository, PR, stack, layer and head SHA
    - base SHA and stack vector
    - policy commit
    - reviewer identities and versions, and the independence evaluation
    - findings and the check run
    - arm and merge events
  - **Rate limits.** One lane stack in flight per repository, at most 6 lane
    merges a day, and a 24-hour hold after any revert.
- **Reuse.** 06f487's identity canonicalization and risk-matrix governance. This
  design does not duplicate them.

### MA-009

- **Status.** PROPOSED: no exception by default.
- **What.** The App's approval stays mandatory for every merge. If the App is
  down, dissents or is suspended, merges are blocked (fail closed) until it is
  restored. Overriding the App requires an exception the maintainer explicitly
  authorizes, recorded as an appended entry with the PR, SHA and reason. The
  mechanism is an audited ruleset change made through change management.
- **Why.** MA-001 makes the approval mandatory. A maintainer-only success path
  would contradict it.

## Verified GitHub constraints

These were checked against docs.github.com and the live API on 2027-01-01.
Anything unconfirmed fails closed.

- **Stacks and approvals.**
  - Stacks merge bottom-up as one operation. A contiguous prefix from the
    bottom can merge.
  - Every layer is evaluated against the rules of the stack base.
  - A rebase "retain[s] approvals if a diff has not changed, even if you have
    the dismiss stale approvals rule enabled"
    ([merging stacked PRs](https://docs.github.com/en/pull-requests/how-tos/merge-and-close-pull-requests/merging-stacked-pull-requests),
    [reference](https://docs.github.com/en/pull-requests/reference/stacked-pull-requests)).
  - A queue ejection removes the layers above, so a prefix can land.
- **Single-SHA merge inputs.** The merge-async REST endpoint and the GraphQL
  `enablePullRequestAutoMerge` and `enqueuePullRequest` mutations each take one
  expected head SHA.
- **Auto-merge.**
  - "The option to enable auto-merge is shown only on pull requests that cannot
    be merged immediately"
    ([auto-merge](https://docs.github.com/en/pull-requests/collaborating-with-pull-requests/incorporating-changes-from-a-pull-request/automatically-merging-a-pull-request)).
  - It needs the repository setting, which is currently off, and write access.
  - A queue-required branch ignores that setting.
- **Pinned checks.** A required check can be pinned to an App: "If the status is
  set by any other person or integration, merging won't be allowed"
  ([available rules](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/available-rules-for-rulesets)).
- **Approvals and reviewers.**
  - Required approvals count only from reviewers with write permission.
  - Required reviewers must be teams, and that rule is unavailable on
    user-owned repositories.
  - CODEOWNERS accepts only users and teams.
  - Bypass lists are for organizations only.
- **Unconfirmed:**
  - merge queue eligibility for user-owned repositories
  - whether an App approval counts toward the approval count
  - whether strict mode applies per layer
  - whether a draft blocks `includeStack`
  - what the API does when asked to arm an already-green PR

## Current state

- **Branch protection.**
  - Neither repository has effective ruleset protection on `master` beyond the
    required check. agent-multiplexer's `master` ruleset (18385388) has an
    empty `ref_name.include`, so it targets no branch.
  - agent-multiplexer's classic branch protection on `master` requires a PR with
    zero approvals and blocks force pushes and deletions. Admin enforcement is
    off, so administrators are exempt.
  - pipeline-engine's `master` ruleset applies the PR rule.
- **Credentials.** Agent sandboxes hold a maintainer-level GitHub credential.
  Host-side records hold the details (MA-002).
- **CI.** Docs-only PRs skip code CI, so the `required` check passes without
  tests.

## Rollout

Each phase is a small reviewed stack and needs explicit maintainer approval.

| Phase | Content |
| --- | --- |
| 0 | This design |
| 1 | The broker (MA-002) and the isolated enforcement tests (MA-003) |
| 2 | The reviewer App in shadow, with a non-required check and the calibration ledger |
| 3 | The App approval and pinned check required on every PR. The lane stays off, and the maintainer merges. |
| 4 | The Tier 1 lane, when MA-003 and MA-007 hold |
| 5 | The Tier 2 lane, after d-bhzcfhgn5q |

## Revert runbook

1. Turn on the kill switch for the class, and turn off the repository
   auto-merge setting.
2. Open a revert PR. It goes through the gate, and the maintainer merges it.
3. Record the finding in the calibration ledger. The class demotes
   automatically.
4. Raise a postmortem item.
5. Re-enable the class only with maintainer approval after recalibration.
