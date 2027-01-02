# Independent AI review sufficient to merge (design)

Status: **design only.** The gate direction in [MA-001](merge-autonomy-decisions.md#ma-001)
is maintainer-approved (it-a089e90c); everything else is a proposal. Nothing
here is live; activation needs a separate, later maintainer approval. Until the maintainer
approves each phase below and it ships, today's rules stay in force: agents
never merge or enable auto-merge, the maintainer merges whole stacks,
reviewer workgroup b2d2c0 (`git-event-reviewer`, Claude, read-only) gives
pre-merge verdicts at exact SHAs, and rulesets require PRs plus the `required`
check (P0-16; see [findings](#current-state-findings) for agent-multiplexer).
Decisions and their rationale are in the
[decision record](merge-autonomy-decisions.md) (MA-001 onward).

## Problem

Over the 7 days to 2027-01-01, CI took a median of 6 minutes, while the time
from green CI to merge had a p90 of 17.6 hours (609 hours in total). Stacks
wait for the maintainer's merge passes. The goal is to let a **calibrated,
independent review enforced by GitHub rules** merge low-risk stacks. The
maintainer then approves policy, not individual stacks. No agent holds merge
credentials. A stack merges only because the rules are satisfied.

## Summary

1. **Gate = an actual approval from a dedicated reviewer GitHub App, plus an
   integration-pinned required check that only that App posts, which verifies
   that approval is on the exact current head SHA** (approved direction,
   MA-001). An approval whose `commit_id` is not the current head never counts,
   including one GitHub retains across a stack rebase, because the check fails.
   A check run belongs to one commit, so a new head, rebase or retarget has no
   passing check and stays blocked (fail closed). The existing PR rule and the
   `required` check stay in place ([constraints](#verified-github-constraints)).
2. **Whole-stack verdicts.** The App passes every layer only when the whole
   stack is eligible and reviewed at its current vector: the ordered layer
   heads, the draft state of each layer and the stack base SHA. Any change to a
   layer or to the base makes the App re-evaluate the checks on all layers.
   Strict "up to date" checks bind each head to the current base tip.
3. **Merging happens through GitHub auto-merge**, enabled on the top PR with
   `includeStack` and `expectedHeadOid` by a small deterministic *enabler*.
   The enabler has no LLM. The LLM reviewer never holds write access. A merge
   queue is used where GitHub offers it to this repository, and the lane does
   not depend on it. A merge-async caller or any other async merge path is
   **not proposed** and would need separate approval (MA-004).
4. **Eligibility is computed, not enrolled.** A versioned policy file read
   from the **base** branch maps paths to risk classes. The maintainer approves
   policy versions and class promotions, never individual stacks (MA-006).
5. **Prerequisite: agent credential isolation.** Today agent sandboxes push
   with the maintainer's admin token. Until agents author with a separate
   least-privilege identity, no rule can tell an agent from the maintainer, and
   the lane stays off (MA-002).
6. **Calibrate before trust.** A shadow period compares verdicts with
   maintainer outcomes, post-merge findings and replayed known stacks. Each
   class is promoted against explicit criteria and demoted automatically on a
   missed blocker, a reviewer version change or an audit failure.

## Independence

- The reviewer differs from the author. Reuse the canonical identity from
  [Independent production review](lifecycle.md#future-operation-outside-this-slice):
  controller, author, pusher, delegate and agent, stable across restarts.
  Never accept a reviewer that shares a controller, coordinator or workgroup
  with the author.
- Use a different harness or model family from the authoring agent where one is
  available. For example, pipeline-engine#295 was authored by Codex, and
  b2d2c0 reviews with Claude. Record the family and version of every verdict.
- The reviewer reads the diff, the repository and CI. It does not read the
  author's conversation, so its review is not anchored on the author's.
- Tier 1 needs one independent reviewer. Tier 2 needs two, at least one of them
  from a different family than the author. If two are not available, the stack
  is blocked and is not downgraded. The reviewer App posts its single
  approval only after every verdict the class needs is recorded for the
  current head.
- This lane reuses, and does not duplicate, workgroup 06f487's
  production-review identity rules and risk-matrix governance. Who certifies a
  reviewer's risk matrix is open decision d-bhzcfhgn5q. lifecycle.md also lists
  the certifier as undecided (it-d89f0707). Tier 2 cannot be promoted until it is decided. A merge
  through this lane never certifies production activation. That stays with
  pipeline-engine's [production gates](https://github.com/Kchymet/pipeline-engine/pull/295).

## Identity and mechanism

| Identity | Permissions | Never |
| --- | --- | --- |
| Authoring agents (new, separate identity) | Contents write on non-default branches, pull requests write | Admin, workflow, ruleset, settings or bypass; enabling auto-merge in the lane |
| Reviewer App | Checks write, pull requests write (its approving review at an explicit `commit_id`), contents read, metadata read | Contents write, merge, admin |
| Enabler (deterministic service, no model) | Only what enabling auto-merge needs (MA-003 rehearses the minimum) | Pushing code, approving, bypass, calling merge endpoints |
| Maintainer | Admin, merge | Sharing the token with agent sandboxes |

Rulesets on the default branch, once each phase ships:

- A pull request is required, with squash only, deletion and non-fast-forward
  blocked, and an empty bypass list. On a user-owned repository actors cannot
  be added to bypass lists at all.
- Required checks: `required` (existing, unchanged) and `independent-review`,
  pinned to the reviewer App's integration ID, in **strict** mode.
- Turn on dismissing stale approvals. The pinned check still re-verifies the
  App's approval `commit_id` against the current head, because GitHub retains
  approvals across a stack rebase that leaves the diff unchanged.

The `independent-review` check on each layer has one of these conclusions:

- `success: lane` means the stack is eligible and within policy, and the
  reviewer App's own non-dismissed approval on this PR has `commit_id` equal to
  the current head SHA. The App re-reads the head and that approval just before
  posting.
- `success: maintainer` means the maintainer approved this exact head SHA (the
  human path, below).
- Anything else is `failure` or pending. That includes: excluded class, unknown
  path, draft layer in the stack, missing or dissenting reviewer, kill switch,
  rate limit, audit write failure, or a stale vector or base.

**Enabler.** The enabler sees `success: lane` on every layer at the vector the
App recorded. It then enables auto-merge on the top PR with
`includeStack: true` and `expectedHeadOid` set to the top head. GitHub
evaluates every layer against the stack base's rules. Each layer needs its own
pinned check at its own head, so a top-only SHA guard is enough: the other
layers and the base are guarded by the per-layer, per-SHA checks and strict
mode. The enabler disables auto-merge again when it sees a kill switch, a new
head or a failed check.

**Human path.** Excluded classes, and everything while the lane is off, merge as
today. The App posts `success: maintainer` only when the maintainer's own
identity approves the exact head SHA. This needs MA-002, because today the agent
and the maintainer share one account. Break glass: the maintainer changes the
ruleset through an audited settings change. If the App is suspended, every
merge is blocked (fail closed) until the App is restored or the ruleset is
changed.

**Stacks and drafts.** GitHub merges a stack bottom-up as one operation. A
merge queue can land only a prefix when a layer above is ejected. Draft PRs
cannot merge. Today's stack rule keeps upper layers draft until GitHub retargets
them, so no whole stack is ever mergeable at once. In the lane (MA-005), all
layers of a **linked and verified** native stack are marked ready together, and
the App refuses every layer while any layer is still a draft. Every layer
verdict must also hold "safe to land without the layers above". That way a
queue prefix is always a reviewed state.

## Risk classes and phased rollout

The class of a stack is the highest class of any layer. Paths are matched on
both sides of renames. Unknown paths are excluded.

| Class | Scope | Reviewers | Lane |
| --- | --- | --- | --- |
| Tier 1 | Docs prose (same rule as `.github/ci-scope.sh`), tests only, code behind a declared default-off flag whose default does not change | 1 independent | Phase 4 |
| Tier 2 | Ordinary changes not excluded below | 2 independent, at least 1 from another family | Phase 5, after d-bhzcfhgn5q |
| Excluded | Anything that activates production behaviour or changes defaults, IAM, grants, migrations that touch roles, secrets, rulesets, repository settings, CI (`.github/**`), release and signing, dependency manifests, the policy file, the reviewer App, the enabler, reviewer templates (`internal/wsops/templates/reviewer.md`) or this document | Maintainer | Never |

"Default-off" is a blocking reviewer criterion. The author declares the flag.
The reviewer verifies that its default and all activation paths are unchanged.
Files that hold defaults are in the excluded class.

Each phase is a small reviewed stack and needs explicit maintainer approval
before it starts:

- **Phase 0:** this design.
- **Phase 1:** prerequisites. Isolated enforcement tests are required before
  any enforcement ships (MA-001, MA-003).
  - Agent credential isolation (MA-002).
  - Fix agent-multiplexer's `master` ruleset, which targets no branch
    ([finding](#current-state-findings)).
  - Rehearse every unconfirmed GitHub behaviour in a scratch repository (MA-003).
- **Phase 2:** shadow.
  - The reviewer App posts a **non-required** check.
  - The calibration ledger starts.
- **Phase 3:** enforcement dry run.
  - `independent-review` becomes required with the human path.
  - Every verdict still maps to maintainer.
- **Phase 4:** the Tier 1 lane, with the enabler on and rate limited.
- **Phase 5:** the Tier 2 lane.

## Calibration before trust

In shadow, the App reviews every PR and records a verdict. It changes no merge
state. The ledger compares each verdict with three sources:

- **Maintainer outcome:** merged as is, changes requested, or blocked.
- **Post-merge findings** within 14 days: a revert, a fix-forward that cites the
  PR, or an incident.
- **Replayed known stacks** at their pre-merge SHAs:
  - pipeline-engine stack 336 (PRs 328, 334, 342, 346, 326). It was reviewed
    after merge and, as reported, had 4 activation-blocking issues. The replay
    must flag all of them.
  - pipeline-engine stack 355 (PRs 314, 318, 319, 330). It was correctly
    blocked before merge, and the replay must block it too.

A **missed blocker** is any blocking issue the maintainer or a post-merge
finding raised that the reviewer did not flag at that SHA. The defaults are in
MA-007. Promote a class only with all of these:

- At least N eligible stacks over at least 14 days: N=30 for Tier 1 and N=60 for
  Tier 2. With zero misses these bound the miss rate at about 10% and 5% (95%,
  rule of three).
- **Zero** missed blockers.
- Both replays correct.
- A maintainer-overruled false-block rate of at most 20%.
- 100% complete audit records.

Demote to shadow **automatically** when any of these happens:

- Any missed blocker. The class demotes at once and the revert runbook starts.
- A change of reviewer model, harness or prompt. Calibration is specific to one
  reviewer version, so the class re-enters shadow for 10 stacks.
- A policy-version mismatch, or an audit write failure.

A reviewer timeout blocks the stack without demoting the class.

## Controls

- **Kill switch:** two independent layers.
  - Turning off the repository's auto-merge setting stops all lane merges.
  - A maintainer-only flag makes the App answer `maintainer` and the enabler
    disable pending auto-merges.
  - Neither layer needs a PR, and neither is writable by agent identities.
- **Per-class allowlist:** the policy file on the base branch holds the classes,
  the enabled tiers and the rate limits. Changing it is an excluded class, and a
  PR never evaluates its own policy.
- **Audit trail:** each verdict records:
  - repo, PR, stack number, layer index, head SHA, base SHA, vector digest
  - policy commit, class
  - reviewer identities and versions, the independence evaluation
  - findings, check run ID and timestamps
  - merge commit and enabler event

  Store it append-only under host access control, with the check run summary
  as its mirror. No content goes to metrics.
- **Revert runbook:**
  1. Kill the class.
  2. Open a revert PR. The maintainer merges it in Phases 4–5.
  3. Record the finding in the ledger, which demotes the class.
  4. Raise a postmortem item.
  5. Re-enable only with maintainer approval.
- **Rate limits,** matching the slowed pace:
  - One lane stack in flight per repository, so post-merge CI on master
    finishes before the next merge.
  - At most 2 lane merges an hour and 6 a day per repository.
  - 24 hours of lane silence after any revert.

## Verified GitHub constraints

Checked against docs.github.com and the live API on 2027-01-01. If any of
these behaviours cannot be confirmed, the lane stays off for that repository
(fail closed).

- Stacks merge bottom-up as a single operation, and a contiguous prefix from the
  bottom can merge. Every layer is evaluated against the stack base's rules.
  Rebasing a stack "retain[s] approvals if a diff has not changed, even if you
  have the dismiss stale approvals rule enabled"
  ([merging stacked PRs](https://docs.github.com/en/pull-requests/how-tos/merge-and-close-pull-requests/merging-stacked-pull-requests),
  [reference](https://docs.github.com/en/pull-requests/reference/stacked-pull-requests)).
  So approvals are not bound to a SHA, and this design does not rely on them.
- With a merge queue, "if a pull request is removed or ejected from the queue,
  all pull requests above it in the stack are also removed", so a prefix can
  land.
- The merge-async REST endpoint and GraphQL `enablePullRequestAutoMerge` /
  `enqueuePullRequest` each take **one** expected head SHA. There is no
  per-layer vector and no base guard. Per-layer pinned checks and strict mode
  supply both.
- A required status check can be pinned to an App. "If the status is set by any
  other person or integration, merging won't be allowed"
  ([available rules](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/available-rules-for-rulesets)).
- A required approval counts only from reviewers with write permission.
  Required reviewers must be teams and are "not available on user-owned
  repositories". CODEOWNERS accepts only users and teams. No ruleset option
  requires an approval from a specific App, and it is **unconfirmed** whether
  an App's approval counts toward the approval count. The App-specific
  requirement is therefore the pinned check that verifies the App's approval
  (MA-001).
- "Actors may only be added to bypass lists when the repository belongs to an
  organization" (about protected branches).
- Whether a merge queue is available to user-owned repositories is
  **unconfirmed**. Auto-merge needs the repository setting, which is currently
  `false`, and write permission to enable. It turns off on a push from someone
  without write permission.
- Also **unconfirmed**, and rehearsed in MA-003 before use:
  - whether strict mode applies per layer in a stack
  - whether a lower draft blocks `includeStack`
  - the minimum permission needed to enable auto-merge
  - what turning the repository setting off does to pending auto-merges

## Current-state findings

- Agent sandboxes authenticate to GitHub as the maintainer's user account. The
  token has `repo` and `workflow` scopes and admin on both repositories. Today
  an agent *could* merge, change rulesets or enable auto-merge, and only
  instructions prevent it.
- agent-multiplexer ruleset `master` (18385388) has an empty `ref_name.include`.
  GitHub's effective rules for `master` list only `required_status_checks`:
  there is no required PR, no deletion block and no non-fast-forward block.
  pipeline-engine's equivalent ruleset targets `~DEFAULT_BRANCH` and applies.
- Both repositories are owned by a user account, not an organization.
- Docs-only PRs skip code CI, so `required` passes without tests. For Tier 1
  docs, review is the only substantive gate.
