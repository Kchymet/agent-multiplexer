# Level 3 privacy and retention proposal

[Roadmap](README.md) · [API](api.md) · [UX](ux.md)

[Local v1](local.md) is active by default. The cloud policy below remains gated and unimplemented.

## Consent precedence

The reviewed local release covers **all agents** in the tenant daemon or pool.
Nothing leaves that boundary by default. Collection, cloud contribution and
permission to read domain totals are three independent decisions.

1. Before activation, everything is off. After local activation, cloud still
   requires its own released capability and current authoritative policy.
   Missing, invalid, expired or unreachable authority fails closed.
2. Domain deny wins over every grant. Local-only is the default. A domain
   administrator can explicitly enable the entire domain or allow individual
   opt-in. Permission alone grants nothing.
3. In individual mode require affirmative account consent for this domain
   and policy version. In domain-wide mode require recorded administrator
   consent. A personal withdrawal blocks both modes everywhere until the
   person explicitly rejoins under an allowing policy. A new administrator
   grant cannot silently clear a withdrawal.
4. Resolve ownership locally. Exclude ambiguous, mixed-consent or transferred
   work without provable eligibility. A domain change, narrower scope or
   policy replacement invalidates old grants. Require fresh applicable
   consent. No offline grant or grant inherited from another tenant.

**No implicit backfill.** Start with the first full UTC day following all
required grants and host enrollment. Exclude earlier local history, partially
covered lifecycles and intervals spanning withdrawal. No catch-up of unsent
days after an outage. Re-enabling starts fresh. Show the effective start.

## Policy examples

These are design fixtures, not configuration. Columns represent local release,
cloud release, domain mode, current personal grant, withdrawn, fresh authority,
expected local collection and expected contribution. Domain mode `all` assumes
a confirmed administrator grant. All examples assume an eligible complete day.

```json
[
  [false,false,"local",false,false,false,false,false],
  [false,true,"all",true,false,true,false,false],
  [true,false,"all",true,false,true,true,false],
  [true,true,"local",false,false,true,true,false],
  [true,true,"deny",true,false,true,true,false],
  [true,true,"allow",false,false,true,true,false],
  [true,true,"allow",true,false,true,true,true],
  [true,true,"all",false,false,true,true,true],
  [true,true,"all",true,true,true,true,false],
  [true,true,"allow",true,true,true,true,false],
  [true,true,"all",true,false,false,true,false]
]
```

## Withdrawal without exported identifiers

A stored aggregate cannot identify which counts to subtract. Accept the
cost of losing shared history in exchange for keeping contributor identifiers
out of measurements.

1. From any device submit withdrawal to the authoritative account/domain
   control plane. Persist a revocation barrier before acknowledging receipt.
   Deny ingestion and reads for affected rounds, invalidate all outstanding
   grants and channels for those rounds, abort in-flight work and notify
   every connected device. Serialize publication against revocation. Old
   sessions cannot publish even if they missed the notification.
2. An offline requester stops locally and persists a pending revocation.
   Send it before any sync on reconnect. Other devices remain subject to
   the last server decision until receipt. On every reconnect discard
   obsolete batches and cached results before refreshing authorization.
   No persistent client cache of domain results. Require online validation
   for display and clear the view on disconnect.
3. Erase the affected domain's entire retained aggregate history, staging,
   comparison results, replicas and derived reports. Retire backup keys and
   apply deletion barriers before restoring any snapshot. Record pending,
   failed or verified deletion independently of consent. Retry until verified.
   Domain deny, membership loss and grant expiry use the same path.
4. If rebuilding is supported, replace only previously published windows
   from continuously consenting sources with independently proven prior
   participation for those windows. Restrict replay to retained eligible
   aggregates and unchanged definitions. Never import extra days or accept
   a revoked participant. Without proof or complete coverage leave a gap.
   Suppress overlapping before/after results that could reveal a removed
   contribution. Default to fresh periods only.

Audit policy changes in the existing protected control plane with actor,
authority, time, scope, prior and effective state, expiry and purge outcome.
Keep these records separate from metrics. No workload identifiers or content.
Undo changes through a new audited decision. Erasure itself is irreversible.

## Storage and expiry

Keep group, project, owner, reviewer, service and incarnation identifiers
local, including every alias and join table. Expire metrics mappings with
their last retained use. Stable group continuity grants no additional access.
Test with distinct canaries for every field, including agent type. Reject
leakage through request paths, headers, hashes, diagnostics or bucket labels.
Suppress shared outcomes if any contributing party lacks effective consent.

Proposed defaults are 30 days for tenant-local facts and 90 for local daily
rollups, with 30 for cloud daily totals. Allow independent whole-day settings
from 1 through 365 subject to stricter tenant limits. Reject invalid writes.
Apply the shortest applicable limit and never extend consent by raising TTL.
Shortening hides expired data immediately and queues physical removal.
Expiry follows occurrence time, never upload or replay time.

Use tenant-private SQLite with owner-only files and directory, including
WAL and temporary files. Keep only the minimal transactional projection
beside operational data. Bound pending projections, cursors, dedupe keys
and queues by age and size. Reject replay below the expiry watermark.
Reclaim in indexed batches on startup and periodically. Under disk pressure
drop expired then oldest data, mark gaps and protect primary operations.
A local clear removes all selected facts, keys, projections, buckets and
cached views and prevents reimport. Cloud withdrawal clears local export
state while ordinary local history follows its own policy.

Proposed purge objective is immediate access denial on receipt and verified
removal within 24 hours, including backups via key retirement. Report overdue
deletion until confirmed. Keep policy audit retention explicit and separate.
Test TTL boundaries, disk exhaustion, interrupted purge, stale offline devices
and restoration from pre-withdrawal backups.
