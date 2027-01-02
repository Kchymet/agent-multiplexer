# Merge autonomy decision record

Decisions for [independent AI review sufficient to merge](merge-autonomy.md).
This is an append-only record. Never rewrite or remove an entry; append
clarifications, supersessions and reversals with links to the entries they
change. Inbox references need access to the originating host. This record
approves no PR, changes no ruleset and activates nothing.

## Curated view

[MA-001](#ma-001) is the only **approved** entry, and it approves design
direction only. Merge enforcement combines an actual approval from a dedicated
reviewer GitHub App with a required check pinned to that App, which verifies
the approval on the exact current head SHA. The existing PR rule and the
`required` check stay in place. Enforcement needs isolated tests first.
Activation needs a separate maintainer approval.

[MA-002](#ma-002) to [MA-008](#ma-008) are **proposed** and waiting for the
maintainer. Today's rules hold until each entry is approved and shipped: agents
never merge or enable auto-merge, and the maintainer merges whole stacks.

## Complete append-only record

### MA-001

- **Status:** APPROVED, design direction only. Recorded 2027-01-01 from the
  maintainer's answer to inbox item `it-a089e90c`.
- **What:**
  - The merge gate combines two things: an actual approving review from a
    dedicated, least-privilege reviewer GitHub App, and a required status
    check pinned to that App's integration ID.
  - Only that App posts the check. It passes only when the App's own
    non-dismissed approval has a `commit_id` equal to the PR's current head
    SHA.
  - An approval never counts once it is stale after a push or a rebase. That
    includes an approval GitHub retains because a stack rebase left the diff
    unchanged.
  - The existing pull-request rule and the `required` check stay intact.
- **Conditions:**
  - Enforcement ships only after isolated enforcement tests pass
    ([MA-003](#ma-003)).
  - Activation of any merge lane is a separate, later maintainer approval.
- **Why:**
  - GitHub cannot require an approval from a specific App. Required reviewers
    are teams only and are unavailable on user-owned repositories, and
    CODEOWNERS accepts only users and teams.
  - It is unconfirmed whether App approvals count toward the approval count.
  - A stack rebase retains approvals even with stale dismissal on.
  - A check pinned to one integration can be satisfied only by that App, and
    it belongs to one commit. It therefore binds the real approval to the
    exact head and fails closed on any new head.
- **Alternatives:**
  - The approval alone: not SHA-bound across a rebase, and not enforceable for
    one App.
  - The check alone: there is no actual approval to audit on the PR.
  - A custom merge bot: it holds merge credentials.
- **Attribution and approvers:** Agent design in workgroup fad8dc. Maintainer
  decision relayed by the coordinator. Individual identity verification is not
  recorded here.

### MA-002

- **Status:** PROPOSED. A prerequisite for any enforcement or lane.
- **What:** Agent sandboxes stop using the maintainer's GitHub token. Agents
  author and push with a separate least-privilege identity:
  - contents write on non-default branches only
  - pull requests write
  - no admin, workflow, ruleset, settings or bypass access
- **Why:** On 2027-01-01 agents authenticate as the maintainer's user account.
  The token has `repo` and `workflow` scopes and admin on both repositories.
  As a result:
  - "No agent gets merge credentials" is false today.
  - The maintainer cannot approve an agent-authored PR (authors cannot approve
    their own PRs).
  - No rule can tell agent actions from maintainer actions.
- **Alternatives:**
  - Keep the shared token and rely on instructions. This is rejected, because
    instructions are not enforcement.
  - A machine user instead of an App. This is acceptable if it has equivalent
    scopes.
- **Recommendation:** an author GitHub App per repository, with short-lived
  installation tokens brokered by the host.

### MA-003

- **Status:** PROPOSED test plan. Isolated enforcement tests are required by
  [MA-001](#ma-001).
- **What:** Rehearse in a scratch repository of the same ownership type, with
  test Apps. Nothing changes in agent-multiplexer or pipeline-engine. Each case
  records its expected and observed results:
  1. App approval at head H, then a push to H′. The check on H′ fails. The old
     approval does not count.
  2. A GitHub stack rebase retains the approval. Its `commit_id` differs from
     the new head, so the check fails until the App approves again.
  3. A same-named check posted by Actions, another App or a user does not
     satisfy the pinned rule.
  4. Strict mode in a stack: when the base moves, every layer is blocked.
  5. A draft lower layer blocks auto-merge with `includeStack`.
  6. Auto-merge with a mismatched `expectedHeadOid` is rejected.
  7. A push to a lower layer after auto-merge is enabled blocks the merge.
  8. Turning the repository auto-merge setting off affects pending
     auto-merges. Record exactly how.
  9. A suspended App blocks every merge. Break glass through a ruleset change
     works and is audited.
  10. The maintainer's approval at the exact head produces `success: maintainer`.
  11. The author identity cannot post the pinned check, change rulesets,
      enable the lane or impersonate the App.
  12. Queue prefix landing, if a merge queue is available to user-owned
      repositories.
  13. Whether an App approval counts toward the approval count (informational
      only).
- **Fail closed:** any unconfirmed behaviour keeps that path off.

### MA-004

- **Status:** PROPOSED.
- **What:**
  - Stacks merge through GitHub auto-merge. A deterministic enabler with no
    model enables it on the top PR with `includeStack` and `expectedHeadOid`,
    and only after every layer's pinned check passes.
  - A merge queue is used only where GitHub offers it to the repository.
  - The LLM reviewer never holds write access.
- **Why:**
  - Merge-async and the GraphQL merge inputs guard only one head SHA. They
    have no layer vector and no base guard.
  - The per-layer pinned checks and strict mode supply the vector and base
    guards inside GitHub's own evaluation, so merging happens because the rules
    are satisfied.
- **Not proposed:** an enabler or service calling merge-async, or any other
  async merge path. That would need its own separate approval.
- **Open:** who enables auto-merge. The alternative is the author identity at
  ready time.

### MA-005

- **Status:** PROPOSED amendment of the dependent-draft rule in
  [stacked PRs](stacked-prs.md), for the lane only.
- **What:**
  - The current rule is: "Keep member-base PRs draft until natively retargeted
    and verified."
  - Under the amendment, every layer of a linked and verified native stack is
    marked ready together.
  - The App fails every layer's check while any layer is a draft.
  - Each layer verdict must also hold "safe to land without the layers above".
- **Why:**
  - Draft PRs cannot merge, so under today's rule no whole stack is ever
    mergeable at once. The result is a prefix-by-prefix, one-layer-per-cycle
    merge.
  - The pinned, SHA-bound check makes draft state unnecessary as a gate.
  - The per-layer "safe alone" criterion makes any queue prefix a reviewed
    state.
- **Alternatives:** keep the rule and accept serial prefix merges. This is
  safe, but slower, and it lands partial stacks.

### MA-006

- **Status:** PROPOSED.
- **What:**
  - Eligibility is computed from a versioned policy file read from the
    **base** branch, with paths matched on both rename sides. Unknown paths are
    excluded.
  - The maintainer approves policy versions and class promotions. There is no
    per-stack human enrollment in an eligible lane.
  - Changing the policy file is an excluded class.
- **Why:** Enrolling each stack keeps the maintainer as the bottleneck. Reading
  policy from the base branch stops a PR from loosening its own policy.
- **Enrollment authority:** maintainer only, through an excluded-class PR.

### MA-007

- **Status:** PROPOSED defaults.
- **Promotion** requires all of:
  - a shadow period of at least 14 days
  - at least N eligible stacks, with N=30 for Tier 1 and N=60 for Tier 2
  - zero missed blockers
  - correct replays of pipeline-engine stacks 336 (flag all blockers) and 355
    (block)
  - a maintainer-overruled false-block rate of at most 20%
  - complete audit records
- **Demotion** to shadow is automatic on any of:
  - a missed blocker
  - a change of reviewer model, harness or prompt (re-calibrate over 10
    stacks)
  - a policy-version mismatch
  - an audit write failure
- **Why:** With zero misses in N trials, the 95% upper bound on the miss rate is
  about 3/N. Calibration belongs to one reviewer version.

### MA-008

- **Status:** PROPOSED.
- **Classes:**
  - Tier 1: docs, tests and declared default-off code. One independent
    reviewer.
  - Tier 2: ordinary changes. Two independent reviewers, at least one from a
    different family than the author. Requires decision d-bhzcfhgn5q.
- **Maintainer-merged:** production activation or default changes, IAM and
  grants, secrets, rulesets and settings, CI, release and signing, dependency
  manifests, and the merge gate itself.
- **Controls:**
  - A two-layer kill switch: the repository auto-merge setting, and a
    maintainer-only flag.
  - A per-class allowlist.
  - An append-only audit trail.
  - A revert runbook.
  - Rate limits: one lane stack in flight, 2 an hour, 6 a day, and a 24-hour
    hold after any revert.
- **Reuse:** workgroup 06f487's identity canonicalization and risk-matrix
  governance, without duplicating them.
