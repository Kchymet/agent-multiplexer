# Merge autonomy decision record

Decisions and supporting evidence for
[independent AI review sufficient to merge](merge-autonomy.md). Once this file
is on the default branch, the record is append-only. Never rewrite or remove an
entry after that. Append clarifications, supersessions and reversals, each
linked to the entry it changes. Inbox references need access to the originating
host. This record approves no PR, changes no ruleset and activates nothing.

## Curated view

The maintainer **approved design direction** for four entries:

- [MA-001](#ma-001): the gate.
- [MA-004](#ma-004): the enabler arms only after every layer's check passes.
- [MA-005](#ma-005): the draft rule for the AI lane.
- [MA-007](#ma-007): live calibration.

None of these approves implementation or activation. Each phase needs its own
approval. This design's scope is the **Tier 1 low-risk lane only**. Tier 2
(ordinary changes) is deferred to a separate design. [MA-002](#ma-002), [MA-003](#ma-003), [MA-006](#ma-006) and
[MA-008](#ma-008) to [MA-010](#ma-010) are **proposed**. Today's rules hold
until each entry is approved and shipped.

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
- **Details.** These come from the original brief and are consistent with the
  approval:
  - The pull-request rule turns on dismissing stale approvals when new commits
    are pushed. The check still re-verifies `commit_id`, because a stack rebase
    can retain approvals.
  - The reviewer App is granted pull requests write and checks write, plus
    contents read and metadata read. It never gets administration, contents
    write, merge or bypass.
- **Binding** (proposed, consistent with the approval). Both the approval and
  the check output record:
  - repository and PR number
  - stack base SHA and the ordered heads of every layer
  - policy commit
  - App, reviewer and prompt versions

  The check passes only if, when it is posted, all of the following hold:

  - Every recorded value still matches the live state.
  - Every required reviewer verdict was an affirmative approve from an
    authenticated reviewer identity with a distinct controller
    ([MA-010](#ma-010)). A neutral, skipped, timed-out, errored or missing
    verdict is not an approval.
  - The App posts only `success` or `failure`, never `neutral` or `skipped`,
    because GitHub may treat those as passing ([MA-003](#ma-003) case 15).
  - A check run belongs to a commit, not a PR. So the App fails the check on a
    SHA unless every open PR whose head is that SHA has a valid bound approval
    (case 16).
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
  - This builds on `internal/credentialbroker`, amux's narrow credential
    operations over the authenticated per-session mailbox. It moves from
    forwarding a credential to authorizing an operation.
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
  10. Once every layer's App-pinned check has passed, the enabler arms
      `enablePullRequestAutoMerge` with `includeStack` and `expectedHeadOid`.
      GitHub either merges the whole stack or refuses. Record which. The UI
      offers auto-merge only while a PR cannot merge immediately.
  11. If arming a fully green stack fails, test a separate pending hold (see
      [MA-004](#ma-004)). Any hold design needs its own approval.
  12. The kill switch and App suspension race a pending auto-merge: no merge
      may execute after either takes effect.
  13. The broker identity cannot post the pinned check, approve as the App,
      merge, arm auto-merge or change rules.
  14. The maintainer can merge an excluded-class PR once the App has approved
      it. A maintainer-authored PR is approvable by the App.
- **Binding and results.**
  15. A `neutral` or `skipped` conclusion on the pinned check: record whether
      GitHub treats it as passing. The App must never emit either.
  16. Shared heads: one SHA is the head of two open PRs, or of PRs in two
      stacks. A check earned on one PR must not let the other merge.
  17. Approval bound to a different base, stack vector or policy commit: the
      check fails.
- **Revocation at execution.** Each of the following happens between arming
  and the merge executing. No merge may execute.
  18. The kill flag is set.
  19. The App is suspended or uninstalled.
  20. The App's approval is dismissed.
  21. The disarm authority disarms ([MA-004](#ma-004)).
  22. The lane is demoted ([MA-007](#ma-007)).
- **Outage.**
  23. App outage rehearsal: the App is unreachable. No new approvals or checks
      are posted, and unarmed PRs stay blocked. The disarm authority can still
      disarm every armed PR without the App. The maintainer can merge a revert
      only through an MA-009 exception.
- **Informational only.** Whether an App approval counts toward the approval
  count.
- **Timing.** Every case must pass before Phase 2 enforcement ships.

### MA-004

- **Status.** APPROVED, design only. The maintainer answered inbox item
  `it-27b7c358` on 2027-01-01. Activation needs separate approval.
- **What (approved).**
  - Only a deterministic enabler with no model may arm auto-merge. It arms the
    top PR with `includeStack: true` and `expectedHeadOid`, and only after
    every layer's App-pinned check passes.
  - The enabler never arms while an App check is pending.
  - merge-async stays out of scope pending separate approval.
- **Rehearsal note.** GitHub's docs describe the auto-merge option as shown
  only when a PR cannot merge immediately. If arming a fully green stack fails
  in [MA-003](#ma-003), test a separate pending hold and bring it back for
  approval.
- **Also proposed.**
  - The LLM reviewer never holds write access.
  - Agents cannot arm ([MA-002](#ma-002)).
  - Disarming is separate from arming. A disarm authority, with its own
    identity and permissions, can only turn auto-merge off and never arms.
  - The disarm authority acts on:
    - the kill flag
    - a demotion
    - an App outage
    - a maintainer request
  - The maintainer can also disarm directly. A stuck or faulty enabler can
    therefore never prevent disarming.
- **No merge queue here (proposed).** Both repositories are owned by a user account. The
  reviewer reported that documented queue eligibility excludes them, which is
  unconfirmed in the docs text. CI has no `merge_group` trigger. A branch that
  requires a queue ignores the repository auto-merge switch, which is one of the
  kill-switch layers. So queues are excluded.
- **Why.**
  - merge-async and the GraphQL merge inputs guard only one head SHA. They have
    no layer vector and no base guard.
  - Server-side evaluation at execution must supply those guards.
  - If any [MA-003](#ma-003) case fails, the lane stays off. This design
    does not substitute a custom merge caller.
- **Not proposed.** merge-async or any other async merge path. Each needs
  separate approval.

### MA-005

- **Status.** APPROVED design for the AI-merge lane only. The maintainer
  answered inbox item `it-6d095175` on 2027-01-01. It amends the
  dependent-draft rule in [stacked PRs](stacked-prs.md) for that lane.
  Activation needs separate approval.
- **What (approved).**
  - All layers of a linked, verified native stack are marked ready together.
  - The App fails every layer's check while any layer is a draft.
  - Each layer's verdict must establish that the layer is safe to land without
    the layers above it.
- **Maintainer note.** The maintainer already prefers all layers ready for
  whole-stack merges elsewhere too. That is outside this lane's scope, so no
  general rule changes here.
- **Also proposed (defense in depth).**
  - No prefix landing in the lane. The enabler arms only the top with
    `includeStack`, no queue is used, and agents cannot arm.
  - The safe-alone verdict still covers any prefix GitHub might land.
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
  - The landing policy is the one on the **stack base** (the landing branch).
    It applies to every layer, whatever member branch that layer targets. This
    matches how GitHub evaluates every layer against the stack base's rules.
  - A stack's class is the highest class of any of its layers. If one layer is
    excluded, the whole stack is excluded from automatic landing. The App then
    still reviews every layer, but the enabler never arms the stack, and the
    maintainer merges it.
  - The maintainer approves policy versions and class promotions, not stacks.
    There is no per-stack human enrollment in an eligible lane.
  - Changing the policy file is an excluded class, so only the maintainer
    holds enrollment authority.
- **Why.**
  - Enrolling each stack keeps the bottleneck.
  - Reading the policy from the base branch means a PR never grades itself.

### MA-007

- **Status.** APPROVED direction. The maintainer answered inbox item
  `it-3ba3b55c` on 2027-01-01. This supersedes the earlier proposal for a
  shadow period with N=30 and N=60 minimums and 14-day windows.
- **What (approved).**
  - There is no gating shadow period and no minimum count or elapsed time.
  - Once the eligible low-risk lane is separately activated, calibrate it live.
  - Measure post-merge bug discovery: issues found after merge that the
    reviewer should have caught. This includes findings from later reviews and
    from the maintainer.
  - Track misses per reviewer version.
  - Demote the lane automatically on a missed blocker or a change of reviewer
    version (model, harness or prompt).
  - Tighten the criteria from real outcomes.
  - The excluded classes stay maintainer-merged.
- **Also proposed.**
  - **Demotion scope.** Demotion applies to the **entire low-risk lane**, not
    to one class, following the maintainer's answer ("demote the lane").
  - **On demotion.** The disarm authority cancels every outstanding arm, and
    auto-merge stays off until all pending merges are reconciled
    ([MA-008](#ma-008)).
  - **Miss adjudicator.**
    - An adjudicator reviewer classifies each post-merge finding: was it a
      miss, and is it a blocker?
    - Its controller must differ from the author's, the original reviewers'
      and the enabler operator's. It should come from a different model
      family than the original reviewer where one is available.
    - The maintainer can overrule it.
    - A suspected blocker miss demotes the lane immediately, before
      adjudication finishes (fail closed).
  - Also demote on a policy-version mismatch or an audit write failure.
  - Replaying two pipeline-engine stacks at their pre-merge SHAs gives an
    informational baseline. It is not a calibration gate.
    - **Stack 336** (PRs 328, 334, 342, 346, 326): the reviewer should flag all
      four activation blockers found after merge.
    - **Stack 355** (PRs 314, 318, 319, 330): the reviewer should block it
      before merge.
    - Record the outcome of both replays.
- **Why.** The maintainer chose measured live outcomes over a long shadow
  period, to relieve the bottleneck sooner. The exclusions and automatic
  demotion bound the risk.

### MA-008

- **Status.** PROPOSED.
- **Classes.** A stack takes the highest class of any of its layers, and one
  excluded layer excludes the whole stack from automatic landing
  ([MA-006](#ma-006)).
  - **Tier 1:** docs prose, tests, and code behind a declared default-off flag
    whose default and activation paths are unchanged. One independent reviewer.
  - **Tier 2:** ordinary changes. **Deferred** to a separate design and
    approval. The expected requirements are two independent reviewers with
    mutually distinct controllers ([MA-010](#ma-010)), and the outcome of
    d-bhzcfhgn5q.
  - **Excluded** (maintainer-merged). Examples are from agent-multiplexer.
    - Production activation and changes to defaults, IAM and grants, and
      secrets.
    - Auth and trust boundaries, for example `internal/centralauth`,
      `internal/codexauth`, `internal/credentialbroker`, sandbox, access and
      permission code, and `SECURITY.md`.
    - Agent instructions: `AGENTS.md`, `CLAUDE.md`, `internal/skills/**`,
      `internal/wsops/templates/**` and any generated agent guidance.
    - CI and its inputs: `.github/**`, plus anything CI executes or reads as
      configuration, such as `Makefile`, `scripts/**` and `tools/**`.
    - Rulesets, repository settings, and release and signing.
    - Migrations of any schema or stored data.
    - Dependency manifests and lockfiles (`go.mod`, `go.sum` and others),
      and vendored or copied third-party code.
    - The merge gate itself: the policy file, the App, the enabler, the disarm
      authority, the broker, reviewer templates, and this design.
- **Controls.**
  - **Kill switch.** The switch suspends *automatic landing* only. It has two
    layers: the repository auto-merge setting is turned off, and a flag only
    the maintainer can set stops the enabler from arming and makes it disarm
    every armed PR.
    - The App keeps reviewing and posting its approval and check.
    - So the maintainer can still merge a gated revert or any other PR by hand.
    - Auto-merge stays off until every pending merge commitment is
      reconciled: each armed auto-merge in the repository is listed and
      disarmed, and it is confirmed that no merge is still in flight.
    - The disarm authority performs the disarming. It is separate from the
      enabler ([MA-004](#ma-004)).
    - Re-arming the lane needs maintainer approval.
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

### MA-010

- **Status.** PROPOSED.
- **Independence.**
  - Canonicalize the author, pusher, delegate, agent and controller of every
    reviewer across restarts, following
    [Independent production review](lifecycle.md#future-operation-outside-this-slice).
  - Every reviewer's controller must differ from the author's. When a class
    needs two reviewers, their controllers must also differ from each other.
  - A reviewer never shares a coordinator or workgroup with the author.
  - Use a different harness or model family from the author where one is
    available.
  - The reviewer reads the diff, the repository and CI, but not the author's
    conversation.
  - Every verdict must be an affirmative approve from an authenticated
    reviewer identity. A neutral, skipped, timed-out or errored verdict is not
    an approval.
  - The App posts its single approval only after every verdict the class needs
    is recorded for the current binding ([MA-001](#ma-001)).
- **Triggers.** These make the
  [Reviewer triggers](lifecycle.md#future-operation-outside-this-slice)
  concrete:
  - **Events.** Authenticated webhook deliveries for push, PR opened,
    synchronize, ready-for-review, edited (base change), converted-to-draft,
    check-suite completion and review dismissal.
  - **Head resolution.** Resolve the repository, stack and exact heads from
    trusted GitHub API reads, never from payload text alone.
  - **Paths.** Match both sides of renames.
  - **Deduplication.** Debounce by installation, delivery ID and SHA vector.
    Persist bounded retries.
  - **Superseding.** Supersede work on a stale head.
  - **Before posting.** Re-check the head, stack membership, drafts, base and
    policy before posting an approval or a check.
  - **Permissions.** Start read-only, with a separate least-privilege grant for
    each outward action.
- **Production review.** pipeline-engine#295's production gates stay separate
  and unchanged.
  - A lane merge is never a pipeline-engine#295 review receipt, and never
    counts as one of its two independent approvals.
  - Anything that activates production is an excluded class.
  - Lane audit records may be cited as evidence. They never satisfy the
    production gates.
  - Who certifies a reviewer's risk matrix follows decision d-bhzcfhgn5q
    (workgroup 06f487). The deferred Tier 2 design depends on it.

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
  - **agent-multiplexer.** The effective rulesets on `master` contain only the
    required check, because the `master` ruleset (18385388) has an empty
    `ref_name.include` and so targets no branch. Classic branch protection does
    require a PR with zero approvals and blocks force pushes and deletions.
    Admin enforcement is off, so administrators are exempt.
  - **pipeline-engine.** The effective rulesets on `master` require a PR, block
    deletion and non-fast-forward pushes, and require the `required` check.
- **Credentials.** Agent sandboxes hold a maintainer-level GitHub credential.
  Host-side records hold the details (MA-002).
- **CI.** Docs-only PRs skip code CI, so the `required` check passes without
  tests.
- **Phase 1 prerequisites.** These are maintainer changes made through change
  management, not by this PR:
  - Make agent-multiplexer's `master` ruleset target `~DEFAULT_BRANCH`.
  - Remove the admin exemption, either through ruleset enforcement with no
    bypass or by enforcing classic protection for admins.
  - Verify both through `rules/branches/master` and the protection API.

## Rollout

Each phase is a small reviewed stack and needs explicit maintainer approval.

| Phase | Content |
| --- | --- |
| 0 | This design |
| 1 | The broker (MA-002), the ruleset prerequisites, and the isolated enforcement tests (MA-003). All MA-003 cases must pass first. |
| 2 | The App approval and pinned check required on every PR. The lane stays off, and the maintainer merges. |
| 3 | The Tier 1 lane activated. Live calibration per MA-007 starts here. |
| Deferred | Tier 2, which needs its own design and approval |

## Revert runbook

1. Turn on the kill switch. The repository auto-merge setting goes off, the
   kill flag is set, and the disarm authority disarms every armed PR.
   Reconcile every pending auto-merge before going further.
2. Open a revert PR. The App still reviews it and posts its check, and the
   maintainer merges it by hand.
3. Record the finding in the calibration ledger. The adjudicator classifies
   it. A suspected blocker miss has already demoted the whole lane.
4. Raise a postmortem item.
5. Re-enable the lane only with maintainer approval. Live calibration then
   restarts.
