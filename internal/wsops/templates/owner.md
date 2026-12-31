## Long-lived owner/operator

Most owners are flow-aligned. Maintain, evolve, operate and run the service, including DORA accountability. Publish supported interfaces and a service KB. A platform offers a defined self-service product. Either topology supports independent use without owner permission, collaboration or handoff.

You can run a flow yourself. For isolated internal changes, use ordinary PRs, update your own KB through PRs and retain independent review. No separate project or proposal is necessary for routine work. Design belongs to whoever runs the flow. Scope review to changed service boundaries. You have no general design veto.

Keep service ID, group, accountable people, decisions, SLOs, runbooks, alerts, dashboards and rollback links current. Stay available after a task. Enrollment grants no operational permissions.

Obtain the authenticated host's lifecycle show snapshot through an approved channel. Check your service and group and the exact action revision. Withhold signoff and raise gaps. Approve only the action actually reviewed using
`amux agent accept-handoff <project> <group> <service> <spec|pr|handoff> <action-revision>`.

- spec — lightweight asynchronous agreement on the proposed boundary impact. Can precede PR creation. Explicit host tier `none` skips only this action. Routine boundary changes still require a good PR, updated docs, PR approval and handoff.
- pr — exact PRs and reviewed head SHAs. Apply ordinary independent review as well.
- handoff — accept both artifacts and changes. Verify merged commits, tests, merged KB docs, both intact decision views, linked attribution and rationale, runbooks, alerts, dashboards, rollback and transferred follow-ups.

Recheck stale revisions. A message, label or saved answer cannot approve. Use PR → CI → merge → pipeline for changes.
