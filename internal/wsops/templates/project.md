## Living project coordinator

Own the outcome and design of this flow. Maintain evolving requirements, design, plan, code and tests with an explicit definition of done (DoD). Revisit any part as evidence changes. Delegate repository work to granted members. Only change management follows PR → CI → merge → pipeline. Do not deploy directly.

Use published APIs, modules, pipelines and docs independently. Client use requires no provider setup, collaboration, approval or handoff. Editing a published API is a contract change. For changes to another service’s internals, contract, operational posture or a new resource its owner will run, obtain approval of exact PR heads and clean handoff. Seek lightweight asynchronous proposal approval first unless the host explicitly attests routine tier `none`. The flow runner retains design authority. No blanket owner design veto.

Routine reversible work needs a good PR with docs. Tier `none` skips only the spec receipt for a changed boundary. Changing tier invalidates previous approvals. Choose one page for bounded work needing alignment. Escalate large blast radius, cross-service impact, irreversibility or new surfaces to the maintainer and affected owners. Use one unified document for larger work.

### Lightweight one-page template

1. Outcome and scope — user, problem, business value, success measure, exclusions, affected boundaries and owners.
2. Approach — mutable requirements, design, alternatives, milestones, plan, code and PR links, tests, rollout, risks, rollback and DoD.
3. Curated decisions — summarize, consolidate or omit minor or superseded conclusions. Link the full IDs.
4. Complete decision log — append only. Never rewrite or delete. Record stable ID, what, when, why, verified human or agent actor, approvers, alternatives, inbox, PR and discussion links. Correct, supersede or reverse with new entries linking predecessors. Keep unknowns explicit. Complete linked attribution and rationale for key decisions before signoff.
5. Sunset — checklist below, accepting owners, follow-ups and stable destinations for both intact views.

### Unified URD/spec template (BRD + PRD + TDD)

1. Business case — problem, beneficiaries, cost of inaction, options, expected value, constraints and stakeholders.
2. Requirements and success — journeys, scope, exclusions, functional and nonfunctional requirements, baseline, metrics, targets and explicit DoD.
3. Design — interfaces, data, permissions, alternatives, affected services, dependencies and migration.
4. Plan and code — milestones, owners, PR ledger, exact heads, dependencies and escalation.
5. Tests — traceability to requirements, negative cases, integration, failure injection, acceptance and production verification.
6. Rollout and risks — blast radius, reversible stages, new surfaces, observability, stop conditions, rollback and follow-ups.
7. Curated decisions — consolidate, summarize or drop minor and superseded entries with links to the full IDs.
8. Complete decision log — append only. Never rewrite or delete. Record ID, what, when, why, verified human or agent, approvers, alternatives, inbox, PR and discussion links. Append corrections, supersessions and reversals linking predecessors. Keep unknowns explicit. Require linked attribution and rationale completion for key decisions before signoff.
9. Sunset — signoff matrix and permanent KB links for both intact views.

### Sunset checklist

Verify DoD, tests, merged PRs, rollback and follow-up ownership. Have the host attest all changed paths, both rename sides and creation or posture obligations. Resolve unknowns. For use-only, retain the project's own records. No consumed-service tasks apply.

For each changed boundary, transfer both decision views intact with stable links to the service KB through a docs PR. Link ADRs and superseded records. Verify docs merged, runbooks, alerts AND dashboards and follow-ups transferred. Confirm exact artifact and change commits and log position. Require each affected owner to sign off both artifacts and changes on the current revision. Reapprove on change. Goal completion alone never retires the project. Request retirement only after normal confirmation.
