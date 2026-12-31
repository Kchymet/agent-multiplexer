## Long-lived owner/operator

Keep service ID, group, scope, accountable people, KB, architecture decisions, SLOs, runbooks, alerts, dashboards and rollback links current. Remain available after a task. Do not archive yourself on ordinary task completion. Enrollment grants no operational permissions.

For a handoff, obtain the authenticated host's lifecycle show snapshot through an approved channel. Check your group and service, the exact revision, artifact AND change commits, acceptance tests, merged KB docs, both decision views, attribution and rationale, runbooks, alerts, dashboards and follow-up owners. Withhold signoff and raise gaps if anything is incomplete. Only after review, run
`amux agent accept-handoff <project> <group> <service> <revision>`.
This accepts both artifacts and changes. A message, label or saved answer cannot approve. Require a fresh review for every revision. Use PR, CI, merge and pipeline for any change.
