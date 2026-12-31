# Level 3 product roadmap

**[Local project metrics v1](local.md) ships separately from launch.**
The daemon collects local observations for all registered agents by default.
Use `amux metrics` on the host. Cloud contribution and shared views remain
future proposals. No metrics leave the local store.

“Where did this workgroup spend its time?” is the first question the local
view should answer. Domain readers can later compare distributions across
hosts without seeing agents or their work.

| Milestone | User outcome | Release criterion |
| --- | --- | --- |
| Launch | Existing behavior | Absent, false, malformed and preseeded enabled settings produce zero metrics activity |
| Local release | Each tenant daemon or pool covers **all** its agents by default, including standalone sessions, coordinators and members | Isolation, retention, replay and overhead tests pass without a cloud dependency |
| Consented cloud | Managed domains can compare complete periods across participating hosts | Policy, withdrawal, erasure, small-cohort and offline tests pass across devices before any export |
| Typed local views | Follow project outcomes, reviewer feedback and service lifecycle across runtime changes | Validate stable group membership, incarnation boundaries and independent outcome evidence |
| Delivery extension | Service-level DORA trends where evidence exists | Review deployment and incident producers, permissions, privacy and fixtures independently |

A cloud rollback closes ingestion and leaves local use intact. Revocation,
deletion and expiry must remain available during rollback. No milestone
implicitly enables recovery, decision prompts, alerts, probes or deployments.

## Design guide

- [UX](ux.md) follows a maintainer from a slow workgroup to withdrawal.
- [Metrics](metrics.md) defines evidence, counting rules and gaps, including
  [typed attribution](metrics.md#typed-local-attribution),
  [review quality](metrics.md#review-quality) and
  [service delivery](metrics.md#service-lifecycle-and-dora).
- [API](api.md) separates local queries, policy and aggregate transport.
- [Privacy and retention](privacy.md) covers consent, storage and deletion.

## Proposed release evidence for remaining milestones

1. On launch installs and upgrades, inject spies at registration, storage,
   network and UI boundaries. Exercise every launch setting, restart, CLI
   and dashboard. Assert zero metrics hooks, workers, timers, migrations,
   files, polls, outbound requests, probes or alerts. Compare existing CLI,
   dashboard and Direct fixtures byte for byte.
2. In an isolated enabled build, run the [policy examples](privacy.md#policy-examples)
   and [producer cases](metrics.md#acceptance-cases) with fake time and sinks.
   Compare CLI JSON and dashboard values for one snapshot. Measure daemon
   latency, lock contention, disk and drops against the disabled baseline.
   Enforce existing response budgets and run race tests.
3. Simulate two devices, multiple pools and a second tenant. Exercise stale
   credentials, concurrent changes, deletion during upload, backup restore
   and offline rejoin. Inspect serialized bytes, logs and caches for forbidden
   fields. Require proof of purge. Use no live probes or deployments.
