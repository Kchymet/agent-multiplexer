# Independent AI review sufficient to merge (one-page summary)

**Status: design only. Nothing is live.** The maintainer approved design
direction for four decisions:

- [MA-001](merge-autonomy-decisions.md#ma-001): the gate (it-a089e90c).
- [MA-004](merge-autonomy-decisions.md#ma-004): the enabler (it-27b7c358).
- [MA-005](merge-autonomy-decisions.md#ma-005): the AI-lane draft rule
  (it-6d095175).
- [MA-007](merge-autonomy-decisions.md#ma-007): live calibration (it-3ba3b55c).

All other entries are proposals. Implementation and activation each need a
separate, later maintainer approval. Until then today's rules hold:

- Agents never merge or enable auto-merge.
- The maintainer merges whole stacks.
- Reviewer workgroup b2d2c0 gives pre-merge verdicts at exact SHAs.
- PRs and the `required` check stay mandatory (P0-16).

Evidence, tests, rollout and runbooks are in the
[decision record](merge-autonomy-decisions.md).

**Problem.** Over the 7 days to 2027-01-01 the median CI run took 6 minutes,
but the p90 time from green CI to merge was 17.6 hours (609 hours in total).
Stacks wait for the maintainer's merge passes. The goal is for an independent
reviewer, enforced by GitHub rules, to merge low-risk stacks. The maintainer
approves policy, not stacks, and no agent holds merge credentials.

| Topic | Decision |
| --- | --- |
| Gate (MA-001, approved) | Every merge needs an actual approval from a dedicated reviewer App. It also needs a required check that is pinned to that App and that only the App posts. The check passes only while that approval's `commit_id` is the current head. Stale approvals are dismissed on push, and a stale approval never counts after a push or rebase. The approval and the check are bound to the repository, PR, stack base, the ordered layer heads, the policy and the reviewer versions. Only an affirmative verdict from an authenticated reviewer counts; a neutral, skipped or missing verdict never does. The App gets pull requests write, checks write and contents read, and no administration or merge. The PR rule and the `required` check stay. |
| Independence (MA-010) | The reviewer is never the author. Its controller differs from the author's, and two reviewers' controllers differ from each other. It never shares a workgroup with the author. Use a different harness or model family where one is available. Identity rules come from [Independent production review](lifecycle.md#future-operation-outside-this-slice) and 06f487. Who certifies a reviewer's risk matrix is open decision d-bhzcfhgn5q. A lane merge is never a pipeline-engine#295 production review. |
| Human path (MA-009) | The App's approval stays mandatory for every PR, including maintainer-authored ones. Excluded classes merge only by the maintainer's own hand. Overriding the App needs an explicitly authorized exception. |
| Credentials (MA-002) | A prerequisite. Agents never hold raw tokens. A host broker authorizes each operation by repository, ref and operation. It denies merge, auto-merge and settings changes. It builds on `internal/credentialbroker`. |
| Mechanism (MA-004, MA-005, approved) | A deterministic enabler with no model arms auto-merge with `includeStack` and `expectedHeadOid`. It arms only after every layer's App-pinned check passes. In the AI lane, all layers are marked ready together, any draft fails every check, and each layer's verdict must show it is safe to land alone. There is no merge queue here and no prefix landing (proposed). A separate disarm authority can only disarm, so disarming never depends on the enabler (proposed). merge-async stays out pending separate approval. The lane stays **off** until [MA-003](merge-autonomy-decisions.md#ma-003) shows GitHub guarantees the ordered stack, the base and the authorization at the moment of merge. |
| Eligibility (MA-006) | A policy file on the stack base (the landing branch) decides eligibility, and it applies to every layer. There is no per-stack human enrollment. Unknown paths are excluded. A stack takes the highest class of any of its layers, so one excluded layer excludes the whole stack from automatic landing. The policy file itself is an excluded class. |
| Classes (MA-008) | This design covers Tier 1 only: docs, tests and default-off code. Tier 2 (ordinary changes) is deferred to a separate design. Excluded and always maintainer-merged: production activation or default changes, IAM, secrets, auth and trust boundaries, agent instructions, CI and the files it executes or reads (such as `Makefile`, `scripts/` and `tools/`), rulesets and settings, release and signing, migrations, dependency manifests, lockfiles and vendored code, and the merge gate itself. |
| Calibration (MA-007, approved) | No gating shadow period and no minimum N. After activation, calibrate live on the low-risk lane. Count the post-merge bugs the reviewer should have caught, per reviewer version, including later reviews and maintainer findings. Demote the **entire lane** automatically on a missed blocker or a reviewer version change, and cancel every outstanding arm. An independent adjudicator classifies misses, and the maintainer can overrule it. A suspected blocker miss demotes the lane immediately. Tighten the criteria from data. |
| Controls (MA-008) | A kill switch that suspends automatic landing only. The App keeps reviewing, so the maintainer can still merge reverts, and auto-merge stays off until pending merges are reconciled. A per-class allowlist. An append-only audit of verdicts, SHAs and rules. A revert runbook. Rate limits: one lane stack in flight at a time, and a daily cap. |

**Phases.** Each phase is a small reviewed stack and needs its own explicit
maintainer approval:

- **Phase 0:** this design.
- **Phase 1:** the broker, the ruleset prerequisites and the isolated enforcement tests. All tests must pass before Phase 2.
- **Phase 2:** the required App gate, with the lane still off.
- **Phase 3:** the Tier 1 lane, calibrated live.
- **Deferred:** Tier 2.
