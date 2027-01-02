# Documentation

## Using amux

- [Typed work, decision records and service handoff](lifecycle.md)
- [Independent AI review sufficient to merge (design and decision record)](merge-autonomy.md)

- [Install and first session](../README.md#install)
- [Security and trust boundaries](../SECURITY.md)
- [Sandbox configuration, shared accounts and restarting sessions](sandbox-config.md)
- [Default sessions: console, overseer, coordinators and repo homes](default-sessions.md)
- [PR watch: member PR state and coordinator wake-ups](pr-watch.md)
- [Items: upward signals from sessions to coordinators and the overseer](items.md)
- [Admin console, overseer and direct access (design; the question queue)](direct-console.md)
- [Workgroup permissions: host, coordinator and members](workgroup-permissions.md)
- [Codex App Server opt-in and rollback](codex-app-server-supervision.md#opt-in-and-fallback)
- [Providing personal compute pool capacity: remote provider setup and trust model](remote-provider.md)
- [Version compatibility and upgrades](versioning.md)
- [amux-managed Claude Code / Codex installs and updates](harness-installs.md)
- [Migrating older isolation/layout schemes](namespace-rollout.md)

## Integrating and developing

- [Level 3 local workload metrics and roadmap](level-3/README.md)
- [Architecture overview: clients, control APIs, compute broker and backends](architecture-overview.md)
- [Contributing and verification commands](../CONTRIBUTING.md)
- [Local daemon and optional legacy relay](client-server.md)
- [Connection access and the host backend seam](connection-access.md)
- [Daemon locking: what each lock owns and the lock order](daemon-locking.md)
- [Session RPC scheduling: wakeups, fast and slow lanes, ordering](session-rpc-scheduling.md)
- [Agent CLI access and authorization](agent-cli-sandbox.md)
- [Machine login and broker identity specification (discussion draft)](broker-identity-spec.md)
- [Scoped transcript/event queries](scoped-runtime-events.md)
- [Agent reporting protocol](agent-protocol.md)
- [Provider session, steering and runtime-event protocol](remote-provider-sessions.md)
- [Dated runtime validation results](agent-cli-validation.md)

The root [event-read design](../EVENT_READ_DESIGN.md) and
[dispatch reliability notes](../RELIABILITY_FIX.md) are implementation records.
Their checkpoint language and historical base revisions are not current setup
instructions. The source, CLI help and CI describe the merged implementation;
open PRs may describe behavior that has not shipped yet.
