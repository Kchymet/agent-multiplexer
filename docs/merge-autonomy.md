# Independent AI review sufficient to merge (one-page summary)

**Status: design only. Nothing is live.** [MA-001](merge-autonomy-decisions.md#ma-001)
records the maintainer-approved gate direction (it-a089e90c). All other entries
are proposals. Activation needs a separate, later maintainer approval. Until
then today's rules hold: agents never merge or enable auto-merge, the maintainer
merges whole stacks, reviewer workgroup b2d2c0 gives pre-merge verdicts at exact
SHAs, and PRs plus the `required` check stay mandatory (P0-16). Evidence, tests,
rollout and runbooks are in the [decision record](merge-autonomy-decisions.md).

**Problem.** Over the 7 days to 2027-01-01, the median CI run took 6 minutes.
Green-to-merged p90 was 17.6 hours (609 hours in total), because stacks wait
for the maintainer's merge passes. Goal: a calibrated, independent reviewer,
enforced by GitHub rules, merges low-risk stacks. The maintainer approves
policy, not stacks. No agent holds merge credentials.

| Topic | Decision |
| --- | --- |
| Gate (MA-001, approved direction) | Every merge needs an actual approval from a dedicated reviewer App, and a required check pinned to that App. The App alone posts the check, which passes only while that approval's `commit_id` is the current head. An approval that is stale after a push or rebase never counts. The PR rule and the `required` check stay. |
| Independence | The reviewer is never the author and never shares a controller, coordinator or workgroup with the author. Use a different harness or model family where one is available. Tier 2 needs two reviewers. Identity rules come from [Independent production review](lifecycle.md#future-operation-outside-this-slice) and 06f487. Who certifies a reviewer's risk matrix is open decision d-bhzcfhgn5q. |
| Human path | The App's approval stays mandatory for every PR, including excluded classes and maintainer-authored ones. The App is never the author. Excluded classes merge only by the maintainer's own hand. Overriding the App needs an explicitly authorized exception (MA-009). |
| Credentials (MA-002) | A prerequisite. Agents never hold raw tokens. A host broker authorizes each operation by repository, ref and operation, and denies merge, auto-merge and settings changes. |
| Mechanism (MA-004, MA-005) | GitHub auto-merge of the whole stack, armed while the gate is still pending. No merge queue on these repositories. No prefix landing. Automation stays **off** until [MA-003](merge-autonomy-decisions.md#ma-003) shows GitHub itself guarantees the complete ordered stack, the base and current authorization when the merge executes. An async merge path needs separate approval. |
| Eligibility (MA-006) | A policy file on the base branch decides eligibility. There is no per-stack human enrollment. Unknown paths are excluded. The policy file itself is an excluded class. |
| Classes (MA-008) | Tier 1: docs, tests and default-off code. Tier 2: ordinary changes. Excluded, always maintainer-merged: production activation or default changes, IAM, secrets, rulesets, settings, CI, release and signing, dependencies, and the merge gate itself. |
| Calibration (MA-007) | Shadow first. Promote on zero missed blockers over N complete-outcome stacks, with correct replays of pipeline-engine stacks 336 and 355. Demote automatically on any miss or reviewer change. |
| Controls (MA-008) | Kill switch, per-class allowlist, append-only audit of verdicts, SHAs and rules, a revert runbook, and a limit of one lane stack in flight with a daily cap. |

**Phases**, each a small reviewed stack with its own explicit maintainer
approval:

- **0:** this design.
- **1:** broker and isolated enforcement tests.
- **2:** shadow.
- **3:** the required App gate with the lane off.
- **4:** Tier 1 lane.
- **5:** Tier 2 lane.
