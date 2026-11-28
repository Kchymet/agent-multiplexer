# amux as a remote compute provider

Status: Implemented. `amux cloud` (package `internal/provider`) drives the v2
protocol end to end.

`amux cloud connect` runs it as a user service (systemd on Linux/WSL2, launchd
on macOS) from a config file, and `amux doctor` reports it — see
[User-service setup](#user-service-setup) below.

Landed: the TLS + bearer-token seam at the wire boundary (`internal/wiretls`,
shared with the mux server — see `client-server.md`), the harnessproto v2 message
types and codec (`register`/`registered`/`ping`/`pong`/`reset`, per-pane `seq`),
version negotiation and a constant-time token check, and — in `internal/provider`
— the dial-out FSM, jittered exponential reconnect/backoff, per-pane replay
buffers (4 MiB cap / 256 KiB keep-tail + `reset`), pane survival across
disconnects within the grace window, `PaneOffer`/`AdoptPane` resume with
`afterSeq` replay, and the ping/pong heartbeat. See the `amux cloud` command
under "Provider mode UX" below.

amux's harness already runs pane execution behind a protocol
(the published `harnessproto` module — see `docs/client-server.md`): an orchestrating side
sends `spawn/input/resize/kill`, the executing side streams `output/exit`
back, as line-framed JSON over any byte stream. This document specifies
**provider mode**: the amux daemon dials out to a **remote orchestrator**,
registers itself, and serves that same protocol over the connection — turning
any machine running amux into compute the orchestrator can schedule agent
processes onto. With Harness as the orchestrator, that registration is your
**personal compute pool** (see the next section).

The orchestrator is any service that speaks this contract. amux contains no
knowledge of, or code for, any particular orchestrator.

## Compute pools and machines

This section describes **Harness** as the orchestrator. Harness's user-facing
unit of scheduling and ownership is a **compute pool**, and a machine registered
with `amux cloud` under your own account is one kind of pool:

| Pool | Owner | How it comes to exist |
| --- | --- | --- |
| **Machine** (`kind=machine`) | the person whose account owns the registration | `amux cloud` registers this host; an owned, non-revoked registration **is** the pool |
| Grouped provider pool | a person | created on Harness from several of that person's own machines |
| Organization pool | an organization | created and managed on Harness |
| Global (paid) pool | — | reserved; unavailable until billing and budgets are designed |

An owned personal machine **is** a pool of kind `machine`, not a node inside
some implicit default pool. Its **pool ID is the `providerId`** Harness assigns
in `registered`, so for such a machine the id `amux doctor` prints is the id
Harness's **Compute pools** view schedules onto. Work is placed by naming a
pool; for a machine that is its provider ID.

The pool reading is Harness policy, not a property of the wire: a registration
Harness holds without an owner (a legacy provider nobody claimed) has no
personal pool, a revoked one has no *usable* personal pool (Harness archives a
revoked machine pool rather than deleting it), and another orchestrator speaking
this protocol may model providers however it likes. `amux doctor` therefore
reports the `providerId` as what it always was — the physical node's
diagnostic id — and does not assert pool membership.

Nothing about this changes what crosses the wire or what a machine is
physically: the registration, its bearer token, the TLS transport, the
`providerId`, the config keys, and the session verbs are exactly as specified
below. In particular the `machine` **identity mode** is unrelated to the pool
kind — it names the *credential source* (the harness CLI's existing
configuration on this physical machine; see
[Verified agent runtimes](#verified-agent-runtimes-for-remote-creation)), and
every amux provider advertises it whether or not it is a pool. Grouped and
organization pools are orchestrator-side objects: amux never creates, joins, or
names a pool, and carries no billing or budget logic.

```
   provider machine (amux)                      remote orchestrator
┌───────────────────────────┐   TCP + TLS    ┌──────────────────────┐
│ amux provider mode        │───── dial ────▶│ TLS listener         │
│  register {token, caps} ─▶│                │ verifies token       │
│                          ◀│── registered ──│                      │
│  then harnessproto v2:   ◀│── spawn/input──│ schedules work,      │
│  PTY owner, output buffer │─── output ────▶│ consumes I/O         │
│  ping ───────────────────▶│◀─── pong ──────│                      │
└───────────────────────────┘                └──────────────────────┘
```

## Trust model — read this first

Registration alone does not grant compute. `--allow-compute` deliberately hands
the orchestrator **arbitrary code execution on this machine, as your user**
(the same trust shape as a self-hosted CI runner). Without it, the authenticated
connection may still publish explicitly enabled inventory/runtime/control
features, but `spawn/input/resize/kill` and pane adoption are denied. Only grant
compute to orchestrators you control or trust. Mitigations on the provider side:

- Run the provider as a dedicated, minimally-privileged user.
- Compute requests supply their own argv, environment and working directory.
  Do not assume they use the protected local-session launcher. A reported
  `bwrap` capability is availability information, not enforcement.
- Labels let you constrain what the orchestrator schedules here by
  convention; they are advisory, not enforcement.
- TLS is mandatory in provider mode; there is no plaintext option. The token
  is a bearer credential — protect it like an SSH key (file mode 0600,
  `--token-file`, never argv).

Session publication is a separate grant from compute:

| Setting | Access granted to the authenticated orchestrator |
| --- | --- |
| None of the options below | Registration metadata, hostname/name, labels and verified harness versions |
| `--publish-sessions` | Session inventory and supported lifecycle/steering commands, including creating/starting agents and submitting prompts |
| Add `--read-only-sessions` | Inventory remains visible; lifecycle and steering commands are rejected |
| Add `--runtime-events` | Conversation text, tool arguments/results and other normalized transcript events for published sessions |
| `--allow-compute` | Independent arbitrary process/PTY execution as the provider's host user |
| `--account-status` | Safe machine profile, identity and subscription-limit projections (off by default) |
| `--account-manage` | Retired: rejected when enabled; use amux CLI/TUI for configuration |
| `--account-use` | Machine-account use for remote creation/start/prompt; inherited from writable session publication unless explicitly disabled |

`--read-only-sessions` and `--runtime-events` require `--publish-sessions`.
Disabling compute does not revoke session control. Read-only publication can
still disclose sensitive inventory and, with runtime events, transcript content.
There is no general secret-redaction guarantee for transcripts or terminal I/O.
The operator must trust the remote service with the enabled data and actions.

Machine account configuration and compatibility are documented in
[machine accounts v1](machine-accounts.md). Web account access is read-only.
The provider advertises manage=false and rejects every account mutation even
with an old saved manage grant. Status/use grants do not grant configuration
access. Local CLI/TUI ceremonies remain protected. The trusted console terminal
CLI uses its own narrowly authorized local socket; account-status does not grant
console access. See the console output boundary in the account documentation.

The provider's control connection is outbound and needs no inbound listening
port. That topology does not reduce the authority granted above. See
[Security](../SECURITY.md) and [session publication](remote-provider-sessions.md).

## Connection model

- One long-lived **TCP+TLS** connection, initiated by the provider (works
  behind NAT; no inbound port). All traffic — registration, heartbeats, pane
  I/O — multiplexes over it using the existing `internal/wire` line-JSON
  framing (one JSON object per line, `[]byte` as base64).
- TLS: standard hostname + chain verification against the system roots, with
  an optional CA file for private CAs. Authentication is a bearer token
  inside the TLS channel, issued by the orchestrator's operator.
- Code: the link is `provider.HarnessRelay`, a provider transport rather than a
  client access route. Session operations on this host go through the shared
  host backend (`internal/hostbackend`); see
  [connection-access.md](connection-access.md). A pending dial or TLS
  handshake is abandoned on operator stop.
- Reconnect: jittered exponential backoff (1s doubling to a 30s cap),
  forever — except terminal registration errors (`bad-token`, `revoked`,
  `unsupported-version`), which exit with a message instead of retrying.

## Protocol (harnessproto v2)

v2 is an additive extension of the v1 protocol in `docs/client-server.md`.
Message direction follows harnessproto: provider sends `HarnessMsg`, receives
`MuxMsg`. The package retains v1 codec types for compatibility, but standalone
raw-stdio `amux harness` is disabled: stdio alone authenticates no peer. The
legacy mux relay also requires TLS and a nonempty bearer token.

### Provider → orchestrator

- `register` — first message on every connection:
  `{versions:[1,2], token, name, labels:{...}, capabilities:{compute, maxPanes, bwrap,
  os, arch, features:[]}, panes:[{paneId, outSeq, running}]}`.
  `compute` must be literally true before the orchestrator schedules panes;
  absent/false is an inventory-only connection and is not a registration error.
  `panes` offers panes still running from a previous connection (resume);
  empty on cold start.
- `output` `{paneId, data, seq}` — pane bytes; `seq` is per-pane, monotonic
  from 1, counted in frames.
- `exit` `{paneId, error?, seq}` — process ended; last frame of the pane.
- `reset` `{paneId, seq}` — replay buffer overflowed; frames before `seq` are
  gone. Consumers rendering a terminal must clear their emulator before
  applying subsequent output.
- `ping` `{t}` — heartbeat at the cadence the orchestrator sets.

### Orchestrator → provider

- `registered` `{ok, error?, version, providerId, heartbeatSeconds,
  graceSeconds, adopt:[{paneId, afterSeq}], kill:[paneId,...],
  owner?:{userId, email?}}` — accepts or
  terminally rejects the registration; negotiates the version (highest
  common; no overlap ⇒ `unsupported-version`); resolves the resume offer
  (every offered pane is adopted or killed — omission means kill). For
  adopted panes the provider retransmits output frames `> afterSeq`.
  When the provider advertised `compute:false` (or omitted it), the orchestrator
  sends `adopt:[]` and lists every offer under `kill`; the provider independently
  refuses adoption and terminates every offer even if a peer sends contradictory
  directives. Because v2 has no kill acknowledgement, the orchestrator marks
  those durable pane cursors stopped after its `registered` response is committed;
  a disconnect before termination simply causes any survivor to be offered and
  killed again on the next registration.
- `spawn` `{paneId, dir, env, argv, cols, rows}` / `input` / `resize` /
  `kill` — exactly v1. The environment split holds: the provider supplies the
  local execution environment, the orchestrator supplies workload-specific
  vars (see `internal/harness/harness.go`).
- `pong` `{t}` — the answer to a `ping`, or an unsolicited keepalive (`t`
  omitted) the orchestrator sends while it has stopped reading to apply flow
  control (for example while persisting a large runtime-events replay).

### Liveness and disconnect semantics

- Heartbeat every `heartbeatSeconds` (default 15); either side treats 4
  intervals with nothing from its peer as a dead connection. Any inbound frame
  counts, not only a ping or pong: a peer that is streaming is alive, and a
  ping queued behind a large frame must not age the clock.
- **A dropped connection does not kill panes.** Processes keep running for
  `graceSeconds` (default 60) while output accumulates in per-pane replay
  buffers (bounded, default 4 MiB per pane). Reconnect within grace →
  register offers the panes, the orchestrator adopts, and output replays
  losslessly from `afterSeq`. If the gap exceeded the buffer, the provider
  trims to the most recent 256 KiB tail and sends `reset` first — bounded
  memory, bounded resync, never silent terminal corruption.
- Grace expiry, or the orchestrator listing a pane under `kill`: the pane is
  terminated and its buffer discarded. A provider process restart loses all
  panes (PTYs are children); the next `register` simply offers none.
- Operator stop (SIGINT/SIGTERM): the current implementation terminates panes
  and closes the connection immediately, rather than draining (letting panes
  exit and report first). Graceful drain-on-stop is a future refinement.

### Spawn conventions

`dir` must be a path valid on this machine; orchestrators either target
providers whose labels promise the needed layout or send argv that prepares
its own directory. `paneId`s are minted by the orchestrator and stable across
reconnect+adopt. First-class workspace provisioning (a `prepare` message) is
a possible future extension, not part of v2.

## Provider mode UX

### Revoke this machine's registration and relay access

From a host terminal, use the provider's saved transport configuration:

```sh
amux cloud revoke --yes
```

This permanently revokes the broker registration identified by the configured
provider token, including its relay access. **Existing direct-client grants
remain valid.** They are destination-issued credentials, independent of Harness
registration; use `amux device ls` and `amux device revoke
<client-id>` separately to revoke those. Local agent-session credentials and
central Claude/Codex logins are also independent.

The command is host-only. `--yes` is required before reading credentials or
contacting the broker. It accepts a positional address or `--orchestrator`,
`--token-file`, `--ca`, and `--server-name`, so foreground providers can use the
same transport settings without installing a service. Resolution matches running
the provider: endpoint flag/operand then saved endpoint; token-file flag then
saved token-file, otherwise `AMUX_PROVIDER_TOKEN`; TLS flags then `AMUX_TLS_CA`
and `AMUX_TLS_SERVERNAME`, then saved TLS settings. A missing or unreadable token
file is an error, never a fallback to an environment token. The token is never
accepted as a command-line argument.

Revocation opens a separate verified TLS connection and never registers again
or takes over the running provider's connection/status file. A successful
acknowledgment means revocation was durably recorded and the receiving broker
tore down its local relay access. Other broker replicas close existing sockets
through their existing revocation sweep while healthy; success does **not**
promise that every remote socket has drained. Effects already committed by a
session operation are not rolled back. The provider's ordinary disconnect path
cancels publication/stream hooks; reconnecting with the revoked token is rejected
and terminates provider panes. Disconnected compute panes may survive until
reconnect rejection or their existing grace timeout.

The entire exchange has a 15-second deadline and supports interruption. A timeout,
disconnect, malformed response, or unsupported broker returns an error and never
claims revocation succeeded. A lost acknowledgment can follow a committed revoke:
retry with the **same token**. The broker accepts that token for repeat revocation
only, not for registration. If the token has since been rotated, a stale token
cannot revoke its replacement. Broker rejection details are limited to known
error codes so an echoed credential cannot leak into terminal output.

Config, token files, and service installation are retained, including on failure.
Use `amux cloud disconnect` separately to stop/remove the service; uninstall
alone does **not** revoke the remote registration. Registering again requires a
new broker-issued credential. No local migration is needed; upgrade the broker
to support this exchange before using the new command. An older broker is never
treated as having confirmed revocation.

#### Standalone revocation exchange (harnessproto v2)

On the provider TLS listener, the first frame may be:

```json
{"type":"provider-revoke","versions":[2],"token":"synthetic-provider-token"}
```

It is not a `register` frame. The broker derives the target from the token,
atomically authenticates its current token hash and revokes that registration
(safe against concurrent rotation), and answers:

```json
{"type":"provider-revoked","ok":true,"version":2,"providerId":"prov-7"}
```

An already-revoked matching token receives the same success. The acknowledgment
follows durable revocation and teardown on the receiving broker, with the
cross-replica limits above. Failure uses `type:"provider-revoked"`, `ok:false`
(which the codec may omit), and `error:"bad-token"`, `"unsupported-version"`, or
`"internal"`. There is no caller-supplied provider ID and no capability or pane
offer. The client requires the exact success type, version 2, nonempty provider
ID, and no error. Golden fixtures live in `harnessproto/testdata/provider_revoke*`.

### User-service setup

Registering a machine (with Harness, providing your personal compute pool)
should not mean a terminal that has to stay open. Install
the provider as a **user service** — a systemd user unit on Linux/WSL2, a launchd
agent on macOS — and it starts at login, restarts on exit, and survives a reboot:

```sh
# 1. Prepare a private file without truncating any existing token.
config_dir=$(dirname "$(gwyn config path)")
mkdir -p "$config_dir"
(umask 077; touch "$config_dir/provider.token")
chmod 600 "$config_dir/provider.token"
# Save the orchestrator-issued token here using a trusted local editor or download.
# Do not overwrite an existing token or put the token itself in shell history.

# 2. write the config and install the service
amux cloud connect --orchestrator orch.example.com:7443 \
                     --token-file "$config_dir/provider.token" \
                     --name laptop --label zone=home \
                     --allow-compute=false --publish-sessions=false \
                     --runtime-events=false --read-only-sessions=false

amux doctor          # Provider section: config, token, service, last heartbeat
```

This registers the machine without publishing sessions or granting compute;
with Harness, an owned registration is your personal compute pool. Add the
capabilities from the trust table only when you intend to grant them.
The endpoint must be the orchestrator's provider TLS listener (`host:port`);
its dashboard HTTPS URL may name a different service. Obtain the provider token
and, for a private PKI, the public CA certificate from that service's operator.
Pass the certificate with `--ca /path/to/ca.pem`; never copy its private key or
disable TLS verification. Use `--server-name` only for the identity the server's
certificate actually covers.

For fresh installations (existing amux paths fall back as described in [rename compatibility](rename-gwyn.md)), `amux cloud connect` writes `~/.config/gwyn/provider.toml` and the service
unit; `amux cloud disconnect` stops and removes the service (the config file and
token are kept, so reinstalling is one command). `amux cloud run` with no arguments
reads the config file — that is exactly what the service runs.

**The token is never in the config file or in argv.** The config names the *path*
to a mode-0600 token file, so rotating the credential is a single write with no
reinstall, and a config that leaks is not a credential that leaks. Install
tightens the token file's mode if it is looser than 0600, and doctor keeps
checking it.

| | |
|---|---|
| Config file | `~/.config/gwyn/provider.toml` (honors `$XDG_CONFIG_HOME`) |
| Linux/WSL2 service | `~/.config/systemd/user/gwyn-provide.service` |
| macOS service | `~/Library/LaunchAgents/com.gwynlith.gwyn.provide.plist` |
| Status file | `~/.local/state/gwyn/provider-status.json` |

`install` takes the address positionally too, with flags on either side of it,
exactly as running the provider does.

Re-running `install` merges over the existing config, so `amux cloud connect
--name box` changes one setting and keeps the rest, and re-running it after
`make install` re-points the service at the new binary and restarts it.
`--dry-run` prints the config and the unit without writing either.

**Linux and WSL2: enable lingering.** A systemd *user* service only runs while
you have a session, so without lingering the provider dies when your last
terminal closes — the exact failure the service was meant to prevent:

```sh
loginctl enable-linger $USER
```

`amux cloud connect` and `amux doctor` both say so when it is off. WSL2 also
needs systemd itself turned on — put

```ini
[boot]
systemd=true
```

in `/etc/wsl.conf` and run `wsl --shutdown` from Windows. Install says so too if
the user bus is not reachable.

### The config file

```toml
# ~/.config/gwyn/provider.toml — written by `amux cloud connect`
orchestrator = "orch.example.com:7443"
token-file = "/home/you/.config/gwyn/provider.token"
name = "laptop"
max-panes = 8
allow-compute = false
harnesses = ["claude", "codex"]
identity-mode = "machine"
publish-sessions = false
features = ["bigdisk", "cuda"]

[labels]
zone = "home"
```

The keys are the `amux cloud run` flag names verbatim, so the file reads like the
command line it replaces. amux reads the subset of TOML it writes: a key it does
not recognize is an error you see, never a setting silently dropped.

### Running it by hand

```
amux cloud run orch.example.com:7443 \
             --token-file ~/.config/gwyn/provider.token \
             --label zone=home --label gpu=none \
             --feature cuda --feature bigdisk \
             [--allow-compute] \
             [--ca /path/to/private-ca.pem] [--name mybox] \
             [--max-panes 8] [--server-name mybox.internal]
```

The orchestrator address is the positional argument (or `--orchestrator`); a
`tls:` scheme prefix is accepted and stripped (provider mode is always TLS).
Flags may come before or after the address — `amux cloud run host:7443 --ca ca.pem`
and `amux cloud run --ca ca.pem host:7443` are the same command. Giving the address
twice, or leaving a stray word on the line, is an error rather than a silent
choice — a flag that goes unread surfaces much later as something else entirely
(an unread `--ca` looks exactly like a bad certificate).

Logs report the FSM plainly: dialing, registered (with negotiated version and
providerId), disconnect/grace, backoff, and terminal errors.

Configuration resolves from flags first, then these env vars (matching amux's
`AMUX_*` convention), then the config file:

| Setting | Flag | Env var |
|---|---|---|
| Bearer token | `--token-file` (path; never argv) | `AMUX_PROVIDER_TOKEN` |
| Display name | `--name` | `AMUX_PROVIDER_NAME` (default: hostname) |
| Scheduling labels | `--label k=v` (repeatable) | `AMUX_PROVIDER_LABELS` (comma-separated `k=v`) |
| Feature capabilities | `--feature s` (repeatable) | `AMUX_PROVIDER_FEATURES` (comma-separated) |
| Max panes capability | `--max-panes` | `AMUX_PROVIDER_MAX_PANES` |
| Remote process/PTY control | `--allow-compute` | `AMUX_PROVIDER_ALLOW_COMPUTE` |
| Verified harness allowlist | `--harness name` (repeatable) | `AMUX_PROVIDER_HARNESSES` (comma-separated) |
| Execution identity mode | `--identity-mode machine` | `AMUX_PROVIDER_IDENTITY_MODE` |
| Private CA | `--ca` | `AMUX_TLS_CA` |
| TLS server name | `--server-name` | `AMUX_TLS_SERVERNAME` |

Flags and env vars merge for labels and features (flags win on conflict), and the
config file supplies whatever neither set — so the service's bare `amux cloud run`
is fully configured by the file, while an ad-hoc run can still override any one
setting.

### Status file and doctor

Use `amux doctor` for status. There is no `amux cloud status` or `restart`
subcommand: an unrecognized positional word is interpreted as an orchestrator
address. To restart the user service after a binary or token change, re-run
`amux cloud connect` with its existing configuration. Token contents are read
when the provider starts; replacing the file does not update a running process.

The provider loop writes `~/.local/state/gwyn/provider-status.json` on every
state change. It is single-writer: `amux cloud` holds an exclusive lock on
`provider-status.json.lock` while it runs, and a second provider on the host
exits with `another amux cloud run (provider) is already running on this host (pid N)`.
The states are `dialing` → `registered` → `disconnected`/`rejected`/`stopped`,
plus the negotiated `providerId`, the registered owner Harness reported
(`owner_user_id`, and `owner_email` for display), the last successful
registration, the last heartbeat, the live pane count, and the last error. A provider that is running
but has never been accepted looks identical to a working one from the outside;
this file is the difference, and `amux doctor`'s **Provider** section reads it:

```
Provider
  ✓ config    /home/you/.config/gwyn/provider.toml
              orchestrator orch.example.com:7443 · name laptop · sessions
  ✓ token     /home/you/.config/gwyn/provider.token (mode 0600)
  ✓ service   systemd (user) · active
              /home/you/.config/systemd/user/gwyn-provide.service · enabled at login
  ✓ status    registered (3s ago)
              providerId prov-42 · registered 2m14s ago · heartbeat 3s ago · 2 panes
              owner usr_01HZXK5Q8M (you@example.com)
```

`providerId` is the physical node's id from `registered`. With Harness, an
owned registration's personal compute pool has that same id (see
[Compute pools and machines](#compute-pools-and-machines)); doctor prints the
node id and leaves the pool reading to the orchestrator. `owner` is present only
for an owned, unshared provider on a Harness that reports it; it defaults the
pins of [cloud-assisted direct enrollment](direct-cloud-enrollment.md#operator-guide).

Nothing here can fail the health check — provider mode is opt-in, so "not
configured" is a normal, healthy state. Doctor does contradict the one lie the
file can tell: a `registered` record whose process is gone (a SIGKILL, a reboot)
is reported as stale rather than repeated.
Feature strings are opaque: amux never interprets or hardcodes them — the
orchestrator matches on them by convention. `bwrap`, `os`, and `arch`
capabilities are detected automatically (`bwrap` is probed on `$PATH`).

### Verified agent runtimes for remote creation

The registration `capabilities.execution` block tells an orchestrator exactly
which harnesses this provider verified in its own host environment. amux runs
each candidate executable with `--version` before every dial and advertises only
the successful results, including their reported versions. It discovers every
supported local harness by default: Claude, Codex, and Hermes when installed.

Every harness is optional. A machine with only Claude and/or Codex registers
normally and advertises just those; a harness that is not installed is skipped,
not treated as a failure. The provider logs one summary line — again only when
the result changes across reconnects — such as:

```
amux cloud: harnesses: advertising claude (2.1.0), codex (codex-cli 0.9.0); not installed (optional, skipped): hermes
```

An installed CLI that fails its version check, or an allowlisted (`--harness`)
harness that is missing, is listed under `unavailable:` instead.

Restrict discovery when a provider should accept only selected runtimes:

```
amux cloud connect --orchestrator orch.example.com:7443 \
                     --token-file ~/.config/gwyn/provider.token \
                     --harness claude --harness codex
```

The installed config stores that as `harnesses = ["claude", "codex"]`.
`AMUX_PROVIDER_HARNESSES=claude,codex` supplies the same allowlist for an
unattended service, while `--harness auto` clears an earlier restriction and
returns to automatic discovery. An absent execution block denotes a legacy
provider; a present block with an empty `harnesses` array means discovery ran
but verified none, and a scheduler must not substitute a default harness.

amux providers advertise the `machine` identity mode: the selected CLI uses its
existing configuration on the physical provider machine. It is a credential
source, not the pool kind — every amux provider advertises it. The
registration never includes an account, organization, API key, or other
credential identity. `api-key` is a separate cloud-provider identity mode, not
valid for `amux cloud`.

At creation, the orchestrator sends the selected harness as the lifecycle
action's `agent` field and may include `identity_mode` (`machine` when omitted).
The provider rejects a harness or identity that is not in its verified execution
capabilities before it asks the local daemon to create the workgroup. The chosen
harness and model apply to the workgroup coordinator as well as any later
agents, so a Codex-only provider never creates a hidden Claude coordinator.

Browser workgroup creation additionally requires the
`sessions-new-workgroup-empty` provider feature. It sends the versioned
`new-workgroup-empty` lifecycle verb with a present `repos` grant ceiling, then
creates each intended member explicitly. A browser must not fall back to legacy
`new-workgroup`: on an older host that verb couples non-empty grants to one
implicit member and would change session counts. Updating the host is the only
safe mixed-version recovery.

## Failure behavior summary

| Event | Provider behavior |
|---|---|
| Bad/revoked token, version mismatch | exit with message; no retry |
| TLS verification failure | log + backoff (cert may be rotating) |
| Orchestrator restart / network flap | backoff-reconnect; panes survive within grace; lossless replay or trim+`reset` |
| Grace exceeded | kill orchestrator-owned panes, discard buffers |
| Buffer overflow (slow link, chatty pane) | trim to tail + `reset`; other panes unaffected |
| Malformed frame | close connection (line-JSON has no resync); reconnect recovers |
| Provider process crashes | the user service restarts it after `RestartSec` (5s) |
| Repeated terminal rejection | systemd's start limit gives up after 10 tries in 5 min; the service shows as failed and doctor reports it |

Gwyn uses these paths for fresh installations; existing amux directories remain in use when the Gwyn directory is absent. See [rename compatibility](rename-gwyn.md).
