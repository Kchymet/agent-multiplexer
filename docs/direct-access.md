# Direct access (S1)

`amux device` lets the Harness web client and the Android app reach this host's
sessions over a route you already have (your LAN, or a VPN/tailnet you already
run), with no cloud service in the data path. It is opt-in and off by default.

This is the first delivery step. Optional, off-by-default cloud-assisted
enrollment is described in [direct-cloud-enrollment.md](direct-cloud-enrollment.md);
Headscale and a Harness identity provider are later work, and nothing here
depends on any of them.

## What it is

`amux device serve` is a separate process: an HTTPS listener on a private
address. It is the **remote authorization boundary**. Every request passes a
destination-issued grant check before the process makes any elevated call to
the local daemon (through `internal/hostbackend`, as the Harness relay provider
does). The local daemon's authentication and the Harness relay wire are
unchanged.

The server serves exactly:

| Route | Permission | What it does |
| --- | --- | --- |
| `POST /direct/v1/hello` | none | Server identity proof bound to the client's nonce, endpoint and protocol |
| `POST /direct/v1/token` | none (code / refresh token) | Enrollment and refresh |
| `POST /direct/v1/revoke` | none (the token) | Client sign-out (revokes the whole grant) |
| `GET /direct/v1/sessions` | read | The grant's inventory |
| `GET /direct/v1/sessions/watch` (WebSocket) | read | The same inventory, pushed on change |
| `GET /direct/v1/sessions/{sid}/history?before_seq=&limit=` | read | One newest-first transcript page |
| `GET /direct/v1/sessions/{sid}/stream?after=` | read | Live transcript tail (SSE format) |
| `POST /direct/v1/sessions/{sid}/actions` | the verb's own (below) | `prompt`, `interject`, `stop` and the [workflow verbs](#workflow-actions) |
| `POST /direct/v1/workgroups` | create, `all_sessions` only | `new-workgroup` or `new-workgroup-empty` |
| `GET /direct/v1/capabilities` | read | The grant's verbs and the machine's creation catalog |
| `GET /direct/v1/accounts` | accounts, `all_sessions` only | Machine account status, read-only ([below](#machine-accounts)) |
| `GET /direct/v1/queue` | read | The question queue and the global inbox, in scope ([below](#question-queue-and-overseer)) |
| `GET /direct/v1/queue/watch` (WebSocket) | read | The same, plus the summary, pushed on change |
| `POST /direct/v1/queue/{entry_id}/answer` | steer (approve for `permission`) | Answer one entry |
| `GET /direct/v1/summary` | read | Workgroup summary: needs you / running / waiting for review / done |
| `POST /direct/v1/items/{item_id}/state` | steer (`ack`: steer + create, `all_sessions`) | Triage one global-inbox item |

Everything else fails closed:

- delete, move, repo tracking and grant-ceiling changes, restart, account
  and login actions, and any configuration or host administration;
- panes and terminals;
- raw runtime records and host paths.

Inventory rows are an allowlisted projection. Working directories, process ids,
account bindings and local attach affordances are never sent.

**The console is never exposed.** The machine-wide admin console carries operator
and account powers. No grant can reach it, `all_sessions` included:
`all_sessions` means every ordinary session, and `--workgroup console` is
refused. Nothing the console raises appears in the queue either. This is
permanent (`TestConsoleNeverExposedAnywhere`). Workgroup supervision lives in
the **overseer**, which has no admin power and is reachable as described in
[Question queue and overseer](#question-queue-and-overseer).

## Operator guide

1. **Get a certificate.** Browsers need one they trust. A good choice is a
   certificate from a public CA for a name you own that resolves to the host's
   private address (DNS-01 validation needs no inbound exposure). Android can
   also use a private CA it trusts. No hosted certificate service is involved.
2. **Run the server.**

   ```sh
   amux device serve --listen 192.168.1.20:8443 \
     --endpoint https://amux.home.example:8443 \
     --allow-origin https://harness.example \
     --tls-cert ~/certs/amux.pem --tls-key ~/certs/amux.key
   ```

   - **Bind address.** `--listen` must be a private or loopback IP literal:
     RFC 1918, 100.64/10, ULA, link-local or loopback. Anything else, including
     `0.0.0.0`, needs `--allow-public-bind`.
   - **HTTPS.** It is mandatory, even on a private network. The listener
     offers HTTP/2, so a browser carries every request and transcript stream
     on one connection. Over HTTP/1.1 a browser opens at most six connections
     per origin, and with a few streams open, a refresh or hello queued behind
     them indefinitely. The watch WebSocket stays on HTTP/1.1.
   - **Address changes.** The listener checks every 30 seconds that its
     address is still assigned to this host. If the LAN or VPN address moves
     (a new DHCP lease, a VPN reconnect), `amux device status` warns and the
     log records `network_changed`. Use an address that does not move (a
     DHCP reservation, or [tailnet mode](#tailnet-mode), which re-derives).
   - **`--endpoint`.** Lists the exact origins clients dial. A request whose
     `Host` is not one of them gets `421 endpoint_not_bound`.
   - **`--allow-origin`.** Lists the exact browser origins allowed. There is
     no wildcard and no credentialed CORS.
3. **Enroll a client.**

   ```sh
   amux device connect --label "Pixel" --permissions read,steer --workgroup 771951
   ```

   The scope defaults to every ordinary session (`--all-sessions`); give one
   or more `--workgroup <root-id>` to narrow it. The amux console is never in
   any scope, defaulted or not, and the effective scope is printed (marked
   "(default)") before anything is minted. Permissions default to
   `read,steer,approve` (read, steer and the execute set); `--permissions`
   replaces the default with an explicit list of `read` plus any of `steer`,
   `respond`, `approve`, `manage`, `create` and `accounts` (see
   [Permissions](#permissions)). `manage`, `create` and `accounts` are always
   opt-in. Each is explicit and none implies another; `execute` is an alias for
   `approve`. The label defaults to `<hostname>-<YYYYMMDD-HHMM>`. Before
   minting, the command prints the effective label, permissions and scope on
   stderr. It then prints one line on stdout, `amux-direct:1:<base64url
   JSON>`. Paste it into the client within its lifetime (default 10 minutes,
   at most 1 hour). It works once. `amux device connect --help` lists every flag.

   **Scan instead of paste.** `amux device connect --qr` draws the enrollment as
   a QR code for the Harness Android app (Backends → Connect a machine from a
   QR code):

   ```sh
   amux device connect --qr                      # asks for the scope; read-only
   amux device connect --label pixel --permissions read,steer --workgroup 771951 --qr
   ```

   - The code is a **local device ticket** (`amux-direct:2:`, see
     [Device tickets](direct-cloud-enrollment.md#device-tickets-connect-another-device-by-qr)),
     minted by this host with no cloud involved. The phone verifies the
     server's signed hello, claims the ticket with its own PKCE challenge, then
     redeems it with its verifier, so a photo of the code is useless once the
     phone has claimed it. It keeps the scope, lifetime and single use of a
     bundle.
   - The same ticket (one credential) is printed alone on stdout, so it can be
     piped or pasted into the app's ticket box. There is no v1 bundle in this
     mode: a ticket cannot be redeemed as one.
   - The QR code and its instructions go to stderr when stderr is a terminal,
     else to `/dev/tty`, so `amux device connect --qr | …` still shows it; with
     no terminal at all `--qr` fails before minting.
   - The QR pins black-on-white colors (fixed xterm-256 entries), so it scans
     on dark and light themes. With `NO_COLOR` or `TERM=dumb` it uses the
     terminal's colors, drawn for a light background; add `--invert` on a dark
     one. It is error-correction level M with a 4-module quiet zone: a ticket
     with one endpoint is about 300 bytes, QR version 13 (69 modules).
   - `--qr-png <path>` also writes a PNG. The file is created new with mode
     0600 (an existing path, including a symlink, is refused and left
     untouched). It is a live credential until used or expired: delete it
     after enrolling.
4. **Manage clients.**
   - `amux device ls` shows the enrolled clients.
   - `amux device revoke <client-id>` revokes one. It returns only
     after that client's open streams have closed and its in-flight calls have
     finished or been cancelled.
   - `amux device reset-identity --yes` replaces the server identity and
     revokes every client.

### Run it with the daemon

Running `amux device serve` by hand means keeping a terminal open and
restarting it yourself. Instead, the daemon can run the listener for you. This
is off by default and starts only after you turn it on:

```sh
amux device enable --listen 192.168.1.20:8443 \
  --endpoint https://amux.home.example:8443 \
  --allow-origin https://harness.example \
  --tls-cert ~/certs/amux.pem --tls-key ~/certs/amux.key
```

`enable` takes the same flags as `serve` and checks them the same way before it
saves anything:

- a private bind address, unless you pass `--allow-public-bind`, which it
  warns about
- canonical https endpoints and origins
- a certificate and key that load
- lifetimes within their limits

It then saves the settings and sets `direct.enabled` to on in `config.json`.
If the daemon is stopped, `enable` starts it the usual way. It returns once
the listener's server answers. `--no-wait` skips that wait but still starts
the daemon. Running `enable` again with some flags changes only those
settings. A repeatable flag you type, such as `--endpoint`, replaces the saved
list.

**What is saved.** The settings live in the `direct` section of
`config.json`: the listen address, endpoints, origins, lifetimes, and the
*paths* to the certificate and key. No secret is written there. The server
identity, enrolled clients and cloud policy stay in the protected direct
store, exactly as with a manual `serve`.

**Lifecycle.** While `direct.enabled` is on, the daemon runs
`amux device serve --managed` as a child process. The child reads only the
saved settings, so its command line never changes and holds nothing
sensitive. The daemon:

- starts it when the daemon starts
- restarts it with backoff when it exits (1 second, doubling to at most a
  minute)
- restarts it when the settings change, or when the certificate or key file
  changes (renewing a certificate in place takes effect within seconds).
  Tailnet mode is the exception for certificate files: there the child reloads
  them itself without a restart (see [Tailnet mode](#tailnet-mode))
- stops it when the setting is turned off or the daemon stops

Before exec, the daemon passes its own pid to the child in the environment
(`AMUX_DIRECT_SUPERVISOR_PID`). The child checks that this pid is still its
parent before it reads its settings or binds, and keeps checking while it runs.
A child whose daemon died first, even before the child got that far, exits
instead of serving. On Linux the kernel also signals it. This way a stale
listener never keeps holding the direct store.

**Readiness belongs to the child.** Once its listener and admin socket are up,
the child writes `~/.local/state/gwyn/direct-managed-ready.json` with its pid,
server id and configuration fingerprint. The daemon removes the marker before
every start and after every exit, so a marker left by an earlier child cannot
match a new one that reuses its pid. `enable` and `status` call the
listener running only when that marker matches the daemon's current child and
configuration. A manual `amux device serve` answering the same admin socket
never counts as the managed listener being ready.

**Commands.**

- `amux device status [--json]` shows the listener's phase (`off`,
  `configured`, `starting`, `running` or `failed`, with the reason), the saved
  settings, the daemon supervisor's record (child pid, restarts, last error),
  the live server identity and cloud policy, and whether the provider is
  advertising enrollment.
- `amux device logs [-n lines]` shows the listener's log
  (`~/.local/state/gwyn/direct.log`, rotated at 8 MiB).
- `amux device disable` turns the listener off and keeps its settings for the
  next `enable`.
- `amux config ls` and `amux config get direct.enabled` show the setting.

**Disabling is not revocation.** `disable` stops the listener. Enrolled
clients and the cloud enrollment policy stay as they are, so they cannot
connect while it is off and work again after the next `enable`. To end access,
use `amux device revoke <client-id>`, `amux cloud enroll disable` or
`amux device reset-identity --yes`.

**Provider advertisement.** `amux cloud run --direct-enroll` still has a single
provider identity. Instead of reading the direct server's offer only when it
registers, the running provider now re-checks it every 30 seconds. When the
offer changes, the provider registers again with the same token and name:

- the listener started or stopped
- cloud enrollment was turned on or off
- the endpoints or server identity changed

Running panes and relay sessions carry over within the grace window. One
failed check is treated as the listener restarting and ignored. Two in a row
change the offer. A disabled listener therefore stops being advertised within
about a minute. `amux device status` reports the offer the provider actually
registered with (from its status file). An expected offer that is not yet
registered is labelled as inferred, and a mismatch is flagged as stale.

**Existing manual setups.** Nothing changes until you run `enable`. A manual
`amux device serve` keeps working. If one is running when you enable, it keeps
owning the store. The daemon's child then fails with "already owns the direct
store", shown in `status`, and retries with backoff until you stop the manual
server. To move over, stop the manual server and run `enable` with the same
flags. The server identity and enrolled clients carry over, because both use
the same store.

### Tailnet mode

On a machine in a Tailscale tailnet, one command configures the
daemon-managed listener from the machine's tailnet identity:

```sh
amux device enable --tailnet
```

This is the same managed listener as above, configured differently. It adds
no service, no `tailscale serve` proxy, and no second listener. The daemon's
supervised child is still the only process that binds the address and owns the
direct store.

**What it derives.** `enable --tailnet` reads tailscaled's LocalAPI
(`/localapi/v0/status` and `/localapi/v0/prefs`) over its local socket. It
uses the request shape the official client uses and never changes the socket's
permissions.

- **Name.** `Self.DNSName`, with the trailing dot trimmed, e.g.
  `monstrosity-40.example-tailnet.ts.net`.
- **Address.** The IPv4 address from `Self.TailscaleIPs`, or the IPv6 one if
  the node has no IPv4. It is in 100.64.0.0/10, which counts as private, so
  `--allow-public-bind` is never needed.
- **Listen and endpoint.** Listen is `<address>:8443` and the endpoint is
  `https://<name>:8443`. `--port <n>` changes the port of both.

The socket is `/var/run/tailscale/tailscaled.sock` on Linux and
`/var/run/tailscaled.socket` with the open-source daemon on macOS. Use
`--tailscale-socket <path>` or `AMUX_TAILSCALE_SOCKET` to change it.

**Certificate.** HTTPS stays mandatory. amux reuses a certificate before it
requests one:

1. **amux's managed store.** It reuses the store's current pair for the name
   if more than 30 days remain.
2. **An existing pair in `~/.config/gwyn/tls/`.** For example `server.crt` and
   `server.key`. The pair must cover the name, have a matching key, chain to a
   public root, and have more than 30 days left. It is *copied* into the
   store; the original files are only read, never changed.
3. **tailscaled.** Otherwise amux asks for one with
   `/localapi/v0/cert/<name>?type=pair`. tailscaled obtains it from Let's
   Encrypt and caches it.

The store is `~/.config/gwyn/tls/tailnet/<name>/`:

- each pair is a version directory `v<time>/` (mode 0700) with `cert.pem` and
  `key.pem` (0600)
- a `current` symlink names the committed version, and the saved setting
  points at `current/cert.pem` and `current/key.pem`
- a new version is written, synced and checked before `current` is replaced
  by an atomic rename. Writers (an `enable` and the serving child's renewal)
  take an exclusive lock on the store, so installs and pruning never race
- a failed check, write or sync aborts the install and leaves the previous
  pair committed, on disk and in the running listener. A sync error after
  the switch is reported as a failed install, and the listener keeps its
  current certificate until a later check succeeds
- the pointer, not the newest directory, defines what is served, so a version
  left half-staged by a crash is never picked up
- across a power loss, these guarantees hold as far as the filesystem honours
  `fsync` on files and directories
- three versions are kept, and the version `current` names is never pruned

**Renewal while serving.** About every 12 hours, the listening process checks
the certificate. It checks sooner when renewal falls due, and an hour after a
failure. With 30 days or less left, it asks tailscaled for a fresh pair, stores
it, and swaps it in for new TLS handshakes:

- Connections that already exist, including open event streams, keep the
  certificate they negotiated. Nothing is dropped.
- A newer version written by a later `enable` is picked up the same way.
- A failed renewal keeps serving the current certificate and is shown in
  `status` and `doctor`.
- In tailnet mode the supervisor's restart fingerprint leaves out the
  certificate files, which the child reloads itself. Every *setting* still
  counts, so a changed setting still restarts the child.
- Outside tailnet mode, the restart-on-certificate-change policy above is
  unchanged.

**Your own certificate.** Pass `--tls-cert` and `--tls-key` to use a pair you
manage, which may come from a private CA (issuer trust is not checked). The
pair must load and cover every endpoint host, by DNS name, wildcard or IP SAN.
amux checks this at `enable`, again at every start against the endpoints
actually served after re-derivation, and on every reload. It never asks
tailscaled for a certificate, never checks the tailnet's HTTPS setting or your
operator rights, and never writes the files. The listener reloads them in place
when they change. A half-written pair, or a replacement that does not cover
the endpoint, is refused: the previous certificate keeps serving, and the
reason is shown in `status` and `doctor`. A start whose certificate does not
cover the re-derived endpoint (for example, after the MagicDNS name changed)
fails with that reason, and the supervisor retries. A certificate with under 30 days left is served
with a warning, since amux does not renew explicit certificates. Typing both
flags empty (`--tls-cert= --tls-key=`) switches back to an amux-managed
certificate.

**Browser origins.** By default the allowed origin is your orchestrator's web
origin, derived from `provider.toml`'s `orchestrator`. Host and port are kept;
only the scheme maps:

| `orchestrator` | origin |
|---|---|
| `tls:host:port`, `tls://host:port`, `host:port` (the provider always dials TLS) | `https://host:port` |
| `wss://host[:port]` | `https://host[:port]` |
| `ws://host[:port]` | `http://host[:port]` |

The default port is dropped, as in every canonical origin. In some cases amux
saves no default and prints a note instead:

- there is no provider config
- the address has a path
- a `server-name` override names a different host, so the web host is unknown

In those cases, and whenever the web app is not on the orchestrator's host and
port, pass `--allow-origin <exact origin>`. It is repeatable and kept across
re-enables. `--no-default-origin` drops the derived origin. Origins are exact;
there are no wildcards.

**Saved mode and precedence.** The setting records `tailnet` (port, socket,
certificate source, the last derived name and the default origin with its
source). For listen, endpoint and certificate, amux uses:

1. a flag typed now
2. an explicit value saved from an earlier flag
3. a value derived from tailscaled

An empty value (`--listen=`, `--endpoint=`) returns that setting to
derivation. A plain `amux device enable` keeps tailnet mode, and
`--tailnet=false` leaves it.

**Re-derived at every start.** Each time the managed child starts, it reads
the name and address from tailscaled again, unless they are explicit. It
serves and advertises those effective values: the admin socket, the provider's
direct offer and the readiness marker all carry them.

- The child never writes `config.json`, so the configuration fingerprint
  readiness correlates with is unchanged.
- If tailscaled is down or logged out at start, the child exits with that
  reason. The supervisor retries with backoff rather than binding a stale
  address.
- While serving, the child re-reads its identity every 30 seconds. A changed
  name or address is reported in the log, `status` and `doctor` instead of
  being served silently. When something it derived changed (the address, or
  the name when the endpoint or certificate comes from it), the **managed**
  child exits with `network_changed: …` as its reason, and the supervisor
  starts it again on the new identity with its usual restart backoff (1
  second after a run of more than a minute). A failure to
  re-read tailscaled (it is restarting, or briefly logged out) is not treated
  as a change. A manual `amux device serve` only reports the change; restart
  it yourself.

**Plain `amux device serve`.** With tailnet mode saved and `direct.enabled`
on, plain `serve` refuses, because the daemon owns that configuration. With it
off (after `amux device disable`), plain `serve` runs the saved tailnet
configuration in the foreground. It re-derives and renews the same way, and the
store lock still refuses to run beside another server. `serve` with flags is
unchanged.

**Preflight.** `enable --tailnet` checks everything before it saves anything.
Each check names its fix:

| problem | message and fix |
|---|---|
| tailscaled not reachable | start Tailscale, or `--tailscale-socket` |
| socket not usable by this user | use an account that runs `tailscale` without sudo (amux does not change permissions) |
| logged out / awaiting approval / stopped | `tailscale up`, or approve the machine |
| MagicDNS off | enable it on the [DNS page](https://login.tailscale.com/admin/dns) |
| HTTPS certificates off | enable *HTTPS Certificates* on the same page, or pass your own certificate |
| certificate request refused (not operator) | `sudo tailscale set --operator=$USER`, or pass your own certificate |
| rate limited | retry after the time shown |
| port in use by another program | free it or choose `--port` |

Re-running `enable` while the managed listener holds the port is not a
conflict, but only when all of these hold:

- the supervisor's status, the child's readiness marker and the server
  answering the admin socket agree that the daemon's current child holds it
- that child's effective address is the one being checked

Nothing is stopped or probed to decide this.

**Status.** `amux device status` and `amux doctor` add:

- name, port and certificate source
- the *effective* listen address and endpoints, and the saved ones when they
  differ
- certificate expiry and last renewal error
- the allowed origins, and where the default came from
- enrolled clients (through the running server's admin socket)
- identity drift
- a reachability check: a bounded, read-only HTTPS GET (4 seconds) of the
  endpoint from this host, made with system trust as a client would

Neither command changes anything on the host.

**Custom control servers (Headscale).** amux reads the control URL from prefs
and calls any server other than Tailscale's hosted control plane a *custom
control server*, never Tailscale. Name and address derivation works wherever
tailscaled's LocalAPI and MagicDNS do. Certificate issuance through tailscaled
depends on the control server: when it offers no certificate names, `enable
--tailnet` says so and asks for `--tls-cert/--tls-key`, which work regardless.

**Limits.**

- The macOS App Store / standalone GUI app exposes LocalAPI on a loopback
  port with a token, not on a socket. amux does not support that transport,
  and `--tailnet` cannot work there even with your own certificate, because it
  still needs LocalAPI for the name and address. Use the manual mode instead,
  with values from `tailscale status` and your certificate:
  `amux device enable --listen <100.x.y.z>:8443 --endpoint https://<name>:8443 --tls-cert … --tls-key …`.
  There is no re-derivation or renewal in that mode.
- Windows is not supported.
- Certificates from tailscaled are published in Certificate Transparency logs,
  as Tailscale's documentation on enabling HTTPS explains.

### Administration is host-only

The admin socket is `admin.sock` in the direct state directory. The CLI and the
running server talk over it.

**Location.** The directory is `~/.local/state/gwyn/direct/v1`. It is resolved
from the login account, not `$HOME`, with mode 0700 and files 0600. Pane
sandboxes never mount it (`TestManifestNeverMountsDirectState`).

**Reaching the socket is not authority.** Before any request is read, the
caller must prove the current host credential:

- It loads the credential from the protected, HOME-independent directory.
- It signs the daemon's own issuer-signed challenge.
- The direct server relays the challenge and the proof to the daemon's host
  socket (`daemon.RelayHostProof`).

The daemon admits only `SubjectHost` keys there. Session, provider and
direct-client credentials are refused, and a refused caller writes nothing.

**When no server is running,** `list`, `update`, `revoke` and `reset-identity` take the
store's exclusive lock and require the same host proof. They never create a
store. `enroll` (with or without `--qr`) needs a running server, because it
publishes the server's endpoints into the bundle. All of `amux device` refuses to run inside an agent
session.

## Wire contract

- **Fixtures.** The fixtures in [`direct/fixtures/v1`](direct/fixtures/v1) are
  the contract that clients copy byte for byte. Pin [`SHA256SUMS`](direct/fixtures/v1/SHA256SUMS).
- **Go reference.** The types are in `internal/direct/wire.go`. The reference
  client checks are `VerifyHello` and `DecodeBundle`.
- **Changing a fixture** is a cross-repo contract change.

### Identity and hello

The server has a dedicated P-256 key. It is separate from the daemon's keys
and persists across restarts. `server_id` is the key's RFC 7638 SHA-256 JWK
thumbprint (base64url), and it is carried in the bundle.

**Request.** `POST /direct/v1/hello` with this body:

```json
{"protocol":"amux-direct/1","client_nonce":"<base64url 32 bytes>","endpoint":"<the origin dialed>"}
```

**Response.** `{"proof": "<compact JWS>"}`.

- Header: `alg` ES256, `typ` `amux-direct-hello+jws`, and the public `jwk`.
- Payload: `server_id`, `protocol`, `endpoint`, `client_nonce`, `iat`, and
  `exp` (`iat` + 60).

**Client checks.** Before sending any code or credential, the client verifies,
with a maintained JOSE library:

- the algorithm, which must be ES256 only;
- that the key is a public P-256 JWK whose thumbprint equals the expected
  `server_id`;
- the signature;
- that the nonce, endpoint and protocol match what it sent;
- `iat` and `exp`, within ±60 s of skew.

Hello does not replace TLS validation. A client validates TLS first, and an
Android pin must check the configured destination, never trust-all.

### Tokens (RFC 6749, 6750, 7009)

**Enrollment.** `POST /direct/v1/token`, form-encoded:

```
grant_type=urn:amux:params:oauth:grant-type:enrollment-code&code=…&client_label=…&client_kind=web|android
```

**Refresh.** `grant_type=refresh_token&refresh_token=…`.

**Token response.** Sent with `no-store`:

```json
{"access_token":"amxa_…","token_type":"Bearer","expires_in":600,"refresh_token":"amxr_…",
 "scope":"read steer","client_id":"c_…","server_id":"…","grant_expires_at":…,
 "resource_scope":{"kind":"workgroups","workgroups":["771951"]}}
```

**Errors.** `{"error":"invalid_request"|"invalid_grant"|"unsupported_grant_type"|"temporarily_unavailable"}`.

| Status | `error` | Was the presented code or refresh token consumed? | Client action |
| --- | --- | --- | --- |
| 400 | `invalid_request`, `unsupported_grant_type` | No: refused before the grant store | Fix the request |
| 400 | `invalid_grant` | It is unusable, whether unknown, expired, used or revoked. Reuse of a consumed refresh token also revokes the grant | Enroll again |
| 429 | `temporarily_unavailable`, with `Retry-After` | No: the per-source limiter refused it before the grant store | Wait, then retry with the same token |
| 503 | `temporarily_unavailable` | **Unknown**: the store write did not confirm, and it may have committed after its rename. No token was returned ([fixture](direct/fixtures/v1/token-error-unavailable.json)) | Do **not** assume the old token still works and do not retry with it automatically; report "reauthorization required" |

**Rules:**

- **Secrets.** Never put a secret in a URL. A query string on the token
  endpoint is rejected.
- **Token format.** Every token carries 32 random bytes. The server stores
  only SHA-256 hashes.
- **Lifetimes.** Access tokens last 10 minutes at most and live in server
  memory only, so a restart invalidates them. Refresh lasts 30 days idle and
  90 days absolute. All lifetimes are configurable downward only.
- **Strict rotation.** Each refresh consumes the presented token and durably
  commits its successor before responding. A consumed refresh token presented
  again revokes the whole grant, except within the lost-answer grace below.
- **Lost-answer grace (60 seconds).** A refresh answer can be lost after the
  server committed it: a connection drops, the network changes, or the
  listener restarts mid-response. The client then still holds only the token
  it sent. For 60 seconds after a rotation, the token that rotation consumed
  may be presented **once more per rotation**, as long as nothing the rotation
  issued has been used (no request with its access token, no refresh with its
  refresh token). The server then rotates again: it answers a fresh pair and
  retires the lost pair. Reuse detection is kept, because the retired refresh
  token becomes consumed history and presenting it later revokes the grant.
  Outside those conditions (later than 60 seconds, an older token, or after
  the lost answer's tokens were used), reuse revokes the grant as before. The
  grace is memory only: a listener restart forgets it.
- **Rotation limit.** A grant's consumed-token history is never truncated. At
  20,000 rotations the grant ends and the client must enroll again.
- **Clients serialize refresh per backend, across browser tabs too.** When a
  refresh POST got **no answer at all** (a transport error or timeout, never
  an HTTP status), a client may retry it **once** with the same refresh token
  within 60 seconds of sending it. Any HTTP answer is final: a `400
  invalid_grant` means enrolling again, and so does a `503
  temporarily_unavailable` (see the table). If the one retry also gets no
  answer, or the window has passed, report "reauthorization required".
  Servers before this change have no grace and revoke on that retry. A client
  that cannot tell the server's version keeps the old rule and never retries.
- **Rate limits are per source.** Failed attempts are counted per source
  address: 5 per minute, then `429` for that source only. One peer presenting
  bad tokens cannot block other clients' renewals.
- **Revoke.** `POST /direct/v1/revoke` with `token=…` revokes the grant that
  owns the token. It always answers 200.

These are bearer credentials. A stolen live token works until it expires or is
revoked, and script running on the web origin can reach stored tokens. Nothing
here claims key possession or protection from a compromised frontend.

### Resource API

**Authentication.** Requests use `Authorization: Bearer amxa_…`. Clients send
`credentials: 'omit'` and refuse redirects. The server ignores and never sets
cookies.

**Errors.** The body is `{"code","error"}`.

| Status | Code | Client action |
| --- | --- | --- |
| 401 | `auth.invalid` | Unknown token (e.g. after a server restart): one serialized refresh, then retry once |
| 401 | `auth.expired` | Refresh, then retry |
| 401 | `auth.revoked` | The grant is gone: purge this backend only, and enroll again |
| 403 | `denied` | The grant lacks the verb's permission (named in `WWW-Authenticate` `scope`) |
| 403 | `origin_not_allowed` | — |
| 404 | `not_found` | Unknown, out-of-scope and console sessions all look the same |
| 409 | `archived` | Target or one of its ancestors is archived |
| 409 | `unsupported_verb` | — |
| 409 | `idem_in_progress` | — |
| 409 | `idem_ambiguous` | — |
| 409 | `idem_expired` | The key was already used and its recorded result has expired. Terminal for this key: it will not run again, and this is **not** proof that it did not run. Never retry it automatically with the same or a fresh key; check the machine (session list, transcript) first ([fixture](direct/fixtures/idem-retention-v1/api-error-idem-expired.json)) |
| 421 | `endpoint_not_bound` | — |
| 422 | `rejected` | The daemon answered not-OK. This is a known reply, not proof of no side effect (a stop can fail after the interrupt was delivered; a creation may have made the session, then failed to start it, or left a partial workgroup or worktree). Repeating a stop is safe; never retry a rejected creation automatically with a fresh `idem_key` |
| 422 | `idem_conflict` | — |
| 422 | `not_in_catalog` | A creation names a harness or repo this machine or target workgroup does not offer ([fixture](direct/fixtures/workflow-v1/api-error-not-in-catalog.json)) |
| 409 | `capacity_exhausted` | The grant holds too many unresolved or recent actions; retrying will not help. Enroll again ([fixture](direct/fixtures/v1/api-error-capacity.json)) |
| 429 | `rate_limited` | — |
| 503 | `unavailable` | — |
| 409 | `created_target_unavailable` | Replay of a recorded creation whose created session or workgroup no longer exists as the exact session that was created (deleted, its id reused by another session, the store replaced, or the member moved to another workgroup). The creation ran; no ids are returned. Terminal for the key: never retry it automatically with the same or a fresh key ([Replaying a creation](#replaying-a-creation)) |
| 409 | `created_identity_unverifiable` | Replay of a creation recorded before the server kept session identities: its ids cannot be confirmed, so none are returned. The creation ran. Terminal for the key, as above |
| 503 | `created_identity_unavailable` | Replay of a recorded creation whose identity could not be checked right now (a transient daemon failure, or a daemon that no longer supports identities). The creation ran and the record is unchanged: retry the **same** request later. Never treat it like `unavailable`, never retry the intent with a fresh key because of it |
| 503 | `daemon_upgrade_required` | A creation was refused because the local amux daemon predates creation identities; nothing was sent to the daemon. Ask the host to upgrade and restart amux. Not in the zero-effect list ([Asynchronous creation](direct-async-create.md)): if it was answered after the key was recorded, the key replays the same answer, and the intent needs a new key once the host is upgraded |

**Order of checks.** Credential, then permission, then (for actions) verb and
field validation. A failure at any of these reaches no backend at all. Only
then does the server read the fresh inventory (`Snapshot`) to check that the
target is in scope and not archived. An out-of-scope target causes no `Apply`,
transcript read or stream.

**Scope.** It is judged from current daemon state on every request: the
workgroup root plus every row whose root chain leads to it. Nothing
client-supplied counts.

**Actions.** `POST /direct/v1/sessions/{sid}/actions` with
`{"verb":"prompt","fields":{"text":"…"},"idem_key":"…"}`,
`{"verb":"interject","fields":{"text":"…"},"idem_key":"…"}` or
`{"verb":"stop","fields":{},"idem_key":"…"}`. Fields are an exact allowlist.
The other verbs are described under [Workflow actions](#workflow-actions).

`interject` uses the same daemon path as relay/local steering. Claude queues the
text at its next boundary; supervised Codex steers the active turn. It does not
start a stopped agent, and supervised Codex rejects it when no turn is active.
There is no separate `queue` verb or direct-server queue. `prompt` retains its
existing behavior, including starting a stopped agent.

Both inventory routes advertise `caps.interject` from the daemon's matching
capability, gated by the grant's `steer` permission and the target/ancestor
archive state. Clients must treat a missing `caps.interject` on older servers as
false and use this capability to gate their interject/queue affordance. Text
fields are nonblank UTF-8, at most 32 KiB, with no additional fields accepted.
This is an additive `amux-direct/1` change; restart the direct listener after
upgrading. Existing grants need no migration or re-enrollment. Client owners
should refresh the pinned [v1 fixtures](direct/fixtures/v1/SHA256SUMS), including
`action-request-interject.json` and both inventory snapshots.

**Idempotency.** It is grant-scoped and durable, and the record matches the
body.

- **Before execution.** The key is recorded before the action runs. Expiry
  before execution denies the action.
- **During execution.** Once handed to the daemon, the call runs under a
  60-second execution bound. Token expiry and client disconnect do not cancel
  it; revocation does.
- **Outcome known.** The daemon's not-OK answer, or a failure before the
  daemon was reached, is recorded and replayed for the same key. A not-OK
  answer is the daemon's report, not a guarantee that nothing happened.
- **Outcome unknown.** Cancellation, or a transport failure after dispatch,
  is recorded as ambiguous. That key never executes again, and its records are
  never pruned.
- **Retention.** A completed record keeps its full result (replayed as
  above) for 24 hours from admission. After that it is compacted to a
  spent-key tombstone that lasts as long as the grant. The same key and body
  then answer `409 idem_expired` and never run again; a different body under
  that key is still `422 idem_conflict`. This holds for every action verb and
  both creation routes, sync and async; an async creation's status `GET`
  answers `404 not_found` once its retention has passed.
- **Capacity.** A grant can hold 1,024 records at most. Unresolved ones count
  toward that, so at the limit new actions fail closed with `409
  capacity_exhausted`, and the client enrolls again. It can also hold 16,384
  tombstones (each two 16-hex-digit hash prefixes, 38 bytes of JSON). When
  they are full, nothing is evicted: an expired record is kept whole instead
  (and still answers `idem_expired`, never its old result), so the grant then
  reaches the 1,024 limit and fails closed the same way. A full set is about
  620 KB of `grants.json` per grant, rewritten with every commit; that is the
  accepted cost of the bound.
- **Crashes.** Exactly-once execution across a process crash is not claimed.
- **Creations.** A successful creation's replay is checked against the
  machine's current sessions first; see [Replaying a creation](#replaying-a-creation).

**Client handling of `idem_key`.** Use a fresh random key for each user
intent, and reuse it only to retry that same intent with the identical body.
Treat `idem_expired`, like `idem_ambiguous`, as terminal for the key: show the
user that the earlier attempt may have run, and only send the intent again
under a new key after the user (or a check of the machine) confirms it is
still wanted. It is never a transient error, and it never means "safe to
resend".

**Limitations.** A tombstone is keyed by 64-bit prefixes of
`sha256(idem_key)` and of the body hash; a collision can only refuse a
request, never run one twice. Protection ends with the grant record. It is not
retroactive: a server before this change deleted completed records after 24
hours, and those keys are unknown to it now, so a client must still never
reuse a key it has used before. The registry moved to schema version 3 for the
tombstones. An older binary cannot use a version-3 registry: it refuses to
load it rather than silently dropping them, and direct access stays
unavailable until a binary with this change runs again. Any other way back
(an older registry, or enrolling clients again) loses the replay history, and
clients must still not reuse keys. A version-1 or -2 registry migrates forward
with one atomic file replace on open. If that write fails before the rename,
the old file is left in place; if it fails after the rename (the directory
sync), the complete version-3 file may be in place. Either way that open
fails, and the next open loads whichever complete file is there; the registry
is never partially written or reset.

#### Replaying a creation

A creation's `new_id` and `root_id` mean "the session this creation made". The
machine may later delete either session and reuse its id for an unrelated one
(ids are short), or its store may be replaced or restored. So with the
recorded success the server also records each session's store *incarnation*,
a random token the daemon assigns when it inserts a session and never
changes. Incarnations are host-only: they are never sent to a client, a
relay, the inventory or a log.

Every success replay — a synchronous `POST` with the same key and body, an
asynchronous `POST` (`"async": true`) with them, and `GET
/direct/v1/creations/{creation_id}` — reads the current incarnations of both
ids first and answers with the ids only when both still match and the member
still belongs to that workgroup:

| Current state | Sync `POST` | Async `POST` / `GET` |
| --- | --- | --- |
| Both match (archived or not) | `200` with the recorded ids | `ready` with the recorded ids |
| Either is missing or another session now has the id, or the member moved | `409 created_target_unavailable`, no ids | `failed`, `code: created_target_unavailable`, `uncertain: false`, no ids |
| The record predates incarnations | `409 created_identity_unverifiable`, no ids | `failed`, `code: created_identity_unverifiable`, `uncertain: false`, no ids |
| The identities cannot be read now | `503 created_identity_unavailable` | `503 created_identity_unavailable` |

None of these change the record: a later replay checks again. Access is
checked before and after the lookup, so a revocation during it answers `401`.

**Client treatment.** `created_target_unavailable` and
`created_identity_unverifiable` are terminal for the key. They are **not**
"did not run" answers — the creation did run — so neither belongs with the
zero-effect codes listed under [Asynchronous creation](direct-async-create.md),
and a client never retries the intent with a fresh key because of them; show
the user that the session it made is gone or cannot be confirmed, and let them
decide. `created_identity_unavailable` is transient: retry the same request
(same key, same body) later. It is never `unavailable`, which on a first
attempt means the action did not run.

**Daemon upgrade.** Creation identities need a daemon that speaks them (the
host socket's `host-capabilities` query). With an older daemon, capabilities
report `daemon_upgrade_required: true` with `create_workgroup` and
`async_create` false, and every creation answers `503
daemon_upgrade_required` before its key is recorded and before anything is
sent to the daemon; other verbs and reads keep working. The direct server
checks this again on the very connection it creates on, so a daemon swapped
for an older one between the check and the creation is still refused before
anything is sent (that rare answer is recorded under the key). The host
upgrades and restarts amux; no client or grant changes are needed.

**Limits.** A record written before this change replays as
`created_identity_unverifiable`, and so does one an older binary rewrote
(it drops the incarnation fields). The check covers the created session and
its workgroup root, not later changes to either (a rename, archive or new
members). Incarnations live in the amux store, so a store restored from a
backup taken after the creation still matches; a store from before it, or a
new store, does not.

**Transcripts.** They use amux's own sequence space and never reuse a relay
cursor. The stream ends with a terminal SSE event:

- `event: auth` with `{"code":"auth.expired"}` or `{"code":"auth.revoked"}`;
- `event: end` with `{"code":"not_found"|"unavailable"}`. The listener sends
  `unavailable` too when it shuts down or restarts under the stream.

The stream closes at access-token expiry even when idle. A stalled daemon call
is cancelled then. Reconnect with `?after=<last seq>` after refreshing.

**Watch (WebSocket).**

- **Authentication.** The first frame must be `{"type":"auth","access_token":"…"}`,
  within 5 seconds and at most 4 KiB. Nothing is sent before it is verified.
- **Messages.** Then `welcome`, then `snapshot` whenever the filtered
  inventory changes.
- **Liveness.** The server sends a WebSocket ping every 20 seconds. A peer
  that answers nothing (no pong and no frame) for 60 seconds is closed as
  dead, which is what a client whose network vanished without a FIN looks
  like: a Wi-Fi or VPN switch, or a laptop that slept. Every client
  WebSocket stack answers pings by itself. The pings also keep NAT and VPN
  state alive while the inventory is quiet.
- **Heartbeats (opt-in).** Browsers cannot see pings, so a client can ask for
  application frames: `{"type":"auth","access_token":"…","heartbeat":true}`.
  The welcome then carries `"heartbeat_ms":25000`, and the server sends
  `{"type":"heartbeat"}` whenever it has sent nothing else for that long. A
  client that sees no frame for about twice `heartbeat_ms` should treat the
  socket as dead and reconnect. Without `heartbeat` (and from older servers,
  whose welcome has no `heartbeat_ms`), nothing changes.
- **Shutdown.** When the listener stops or restarts, an open watch closes
  with 1001 (going away) and reason `server_closed`. Reconnect with backoff.
- **Close codes:**

  | Code | Reason |
  | --- | --- |
  | 4001 | `auth.invalid` |
  | 4002 | `auth.expired` |
  | 4401 | `auth.revoked` |
  | 4403 | `denied` |

  [`ws-close-codes.json`](direct/fixtures/v1/ws-close-codes.json) is the table.

### Revocation

**What a revoke does.** Revoking (host CLI, client sign-out, or refresh reuse)
does all of the following under the authority's single lock, then waits:

- marks the grant revoked;
- invalidates its access and refresh tokens;
- prevents any new admission;
- cancels the grant's in-flight leases.

The acknowledgment comes only after every registered stream and call of that
grant has finished. A side effect already admitted may have completed; nothing
is rolled back. Other clients are unaffected.

**If the revocation cannot be written to disk,** it still takes effect in the
running process, but the command reports failure, not success. Repair the
storage and run the revoke again **before restarting**: a restart re-reads
disk and would revive the unpersisted grant.

### Changing a grant

`amux device ls update <client-id> [--permissions <list>] [--all-sessions
| --workgroup <id>...]` changes a live grant in place. The client keeps its
client id, refresh token and access tokens, so there is no re-enrollment and no
duplicate client. Omitted parts are kept. It is host-only like every admin
operation (`OpUpdate` on the admin socket; host tools call it through
`internal/directadmin.UpdateClient`).

- **Widening** applies to the client's next request: admission always reads the
  grant's current permissions and scope. Nothing open is interrupted. The next
  token refresh reports the new `scope`.
- **Narrowing** applies to every new request at once (a dropped right answers
  403 `denied`, a dropped session 404 `not_found`). Before the command returns,
  open work that depended on what was dropped is ended with
  `auth.grant_changed`:
  - every stream or call admitted under a dropped permission;
  - every read lease (SSE streams, the inventory watch, reads), because their
    filters were computed from the old grant;
  - when the scope shrank, every lease of the client.

  SSE streams end with `event: auth` `{"code":"auth.grant_changed"}`, the
  watch WebSocket closes 4002 with reason `auth.grant_changed`, and an
  interrupted call answers 401 `auth.grant_changed` (a creation cut after
  dispatch reports an unknown outcome, as under revocation). The credential is
  still good: the client renews if it must, re-reads capabilities and
  reconnects under the new grant. Clients that predate the code treat it as
  `auth.expired` (renew and reattach), which is the same recovery.
- **Scope and all-sessions rights.** `create` and `accounts` need
  `all_sessions`. Narrowing to workgroups drops them when they were inherited,
  and refuses them when they are listed in `--permissions`.
- **Record.** Every change is kept on the grant (the newest 20, shown by
  `clients list`: when, who, old and new) and appended to the audit log (`amux
  direct audit`, route `grant`, verb `update`, text `old -> new`).
- **Durability.** An update that cannot be written leaves the old grant in
  place. A narrowing whose write is uncertain stays in effect in the running
  process (like a revocation) and the command reports failure.

**A client's own grant.** `GET /direct/v1/capabilities` already returns
`permissions` and `resource_scope`; it now also carries an optional `grant`
object `{client_id, label, permissions, resource_scope, created_at,
updated_at?, expires_at, origin?}` read from the live grant. Clients show it as
"this device can: …" and re-read it after `auth.grant_changed` or a token
refresh. A server without it omits the field; clients fall back to
`permissions`/`resource_scope`.

**Duplicates.** `amux device ls --stale [--idle-days N]` lists active
clients superseded by a newer enrollment from the same device, or not seen (no
token refresh) for N days (default 14). `amux device connect --replace` marks the
code so that, once redeemed, the prior active clients with the same `--label`
from the same device are revoked in the same commit as the new grant (audit
verb `replace`, `replaced_by` in `clients list`). "Same device" is an equal
`device_id` when both clients sent one (an optional token-request form field: a
random per-install id, stored only as a hash, never authority), otherwise the
same `client_kind` and `client_label`. Servers that predate it ignore
`device_id`.

**Cloud-brokered raises.** `Authority.CloudRaiseGrant` raises a grant on the
cloud broker's authority under the cloud policy: cloud enabled, the requester
matches the owner pin, every added permission is within the ceiling, and a new
scope covers the old one and lies within the ceiling's. It only ever adds: the
host's own grants beyond the ceiling are kept and the cloud can never narrow.
Each raise is recorded with source `cloud` and audited as `cloud_raise`. The
wire route that reaches it builds on direct-approval-v1 (the enrollment
approval bridge) and is not served yet; see the design below.

**Upgrade requests (design, not yet served).** A client asks for more rights,
and a human approves:

1. Host-approved: `POST /direct/v1/grant/request` (bearer, `read`)
   `{permissions, resource_scope?, note?}` stores one pending request on the
   grant (replacing any earlier one; bounded note; expires after 24 h).
   `clients list` shows it, `amux device ls update <id> --approve-request`
   applies it through `UpdateGrant`, `--deny-request` clears it, and
   capabilities' `grant.request` reports `{permissions, requested_at, state}`.
2. Cloud-approved: the client asks Harness, Harness approves (as for
   enrollment), and the client posts the approval to `POST
   /direct/v1/grant/upgrade` with its bearer token. The host verifies it over
   the provider connection (`direct-approval-verify`, extended with the
   `client_id` the approval names), then calls `CloudRaiseGrant`. A requested
   right outside the ceiling is refused with `scope_exceeds_ceiling`, which
   the client shows as "ask the host operator" (path 1).

## Workflow actions

These verbs give a direct client the same session workflow as the Harness
cloud relay: everything except panes and host administration.

### Permissions

| Permission | Verbs |
| --- | --- |
| `read` | (mandatory) inventory, history, stream, watch, capabilities |
| `steer` | `prompt`, `interject`, `stop` (interject joined steer in #295) |
| `respond` | `goal` |
| `approve` | `permission` |
| `manage` | `start`, `rename`, `archive`, `unarchive` |
| `create` | `add-agent`; `new-workgroup` and `new-workgroup-empty` for an `all_sessions` grant |

**Nothing widens beyond current master.** Interject already joined `steer`
on master in #295 (c267381), so a `read,steer` grant there already has
`prompt`, `interject` and `stop`. This change adds nothing to `steer` or
`read`.

A permission is stored on the code, on the grant it becomes, and in the cloud
ceiling, and it is copied unchanged on refresh. So every grant, refresh
token, pending code, device ticket, bundle and cloud policy that exists before
this change keeps exactly the powers it has on master. A new permission takes
effect only when the operator names it in `amux device connect --permissions`
or in the `amux cloud enroll enable --permissions` ceiling. There is no `all`
alias.

**The `execute` alias.** `execute` is a name, not a permission: wherever a
permission list is parsed (`enroll --permissions`, `clients update
--permissions`, `cloud enable --permissions`, admin requests, relayed cloud
requests and raises) it expands to `approve`. Grants, codes and ceilings store
the concrete names, and everything displays them, so an older server or
client never sees `execute`.

**Defaults.** `amux device connect` without `--permissions` grants
`read,steer,approve`; `amux cloud enroll enable` without `--permissions` sets the
ceiling to `read,steer,approve` over `all_sessions`. `manage`, `create` and
`accounts` are never defaulted. The effective grant is printed before anything
is minted. Existing grants, codes and policies keep exactly what they have.

**Compatibility.**

- An older amux reading a store that holds the new permissions loads it
  unchanged. At a82bf7d, `loadState` decodes with a lenient `json.Unmarshal`
  and does not validate perms, and `Admit` admits only an exact
  `slices.Contains` match. The new names are therefore inert there, and S1
  routes behave as before.
- An older binary's cloud issuance runs `ValidatePerms` on the request, so it
  refuses the new names.
- An older binary drops the `newId`/`affected` fields of an idempotency record
  on its next rewrite. Its replay then answers `{"ok":true}` without the id.
  `TestUnknownStoredPermissionIsInert` checks the same property for this
  binary.

### Order of checks

Every action runs these checks in order, and a failure at any step makes no
`Apply`:

1. The credential.
2. The verb's own permission (403 `denied`, with
   `WWW-Authenticate: … scope="<permission>"`). An unknown verb needs `steer`,
   as in S1.
3. The exact field allowlist (400).
4. The idempotency key.
5. A fresh `Snapshot`:
   - scope; the console is never in scope (404 `not_found`);
   - archive state (409 `archived`);
   - the row's own capability (409 `unsupported_verb`);
   - for creation verbs, a fresh catalog (422 `not_in_catalog`).
6. Only then does `Apply` run.

### Verbs and fields

Keys are exact. Unknown keys, control characters in names and ids, and
oversized values are refused.

| Verb | Fields | Notes |
| --- | --- | --- |
| `interject` | `text` | Needs `steer` (see above); only where `caps.interject` |
| `permission` | `request_id`, `runtime_generation`, `decision` (`allow`/`deny`), optional `reason` | Both ids are required. The daemon consumes the decision only for that request observed open on that live runtime generation, once. A replacement runtime or an answered prompt is refused. There is no "always allow" |
| `goal` | any of `status` (`active`/`paused`/`complete`/`clear`), `objective`, `token_budget` | Goal sessions only; `clear` takes nothing else |
| `start` | none | |
| `rename` | `name` | |
| `archive` | none | Explicit, never a toggle. The daemon's open pull-request guard applies, and `force` is not accepted |
| `unarchive` | none | The target must itself be archived and have no archived ancestor. A member of an archived workgroup is restored by unarchiving the workgroup |
| `add-agent` | optional `agent`, `prompt`, `mode`, `model`, `repos`, `identity_mode` | The target is an in-scope, non-archived workgroup root. `repos` must lie inside that workgroup's current repo ceiling, which the daemon enforces again |
| `new-workgroup` | optional `name`, `prompt`, `repos`, `agent`, `mode`, `model`, `coordinator`, `coordinator_model`, `identity_mode`, `linear` | `POST /direct/v1/workgroups` |
| `new-workgroup-empty` | `repos` (required), optional `name`, `prompt`, `coordinator`, `coordinator_model`, `identity_mode`, and `agent`, `model`, `mode` (accepted, but no member is created) | A coordinator with no members. Named repos limit it to exactly those. An empty `repos` means every tracked repo, live, as on the daemon |

More rules:

- `identity_mode`, when present, must be `machine`.
- Every harness a creation launches must be in the catalog.
- Repo names must be tracked repos, or inside the target workgroup's repo
  ceiling for `add-agent`.
- `linear` (one line, at most 512 bytes) is accepted on `new-workgroup`. The
  daemon prepends it to the coordinator's task, as on the relay.
- An empty `prompt`, `name`, `model`, `coordinator_model` or `linear` counts
  as absent, which is how the cloud client sends unset fields. Every other
  key is kept as sent, so an unknown key, or an empty `identity_mode`, is
  still refused.
- `defaultAgent`, `force`, `source`, account fields and paths are refused.

**A workgroup-scoped grant can never create a root.** A new root lies outside
every named workgroup, so creating one would mint authority outside the grant.
Such a grant can only add agents to its own workgroups.

**Results.** Success is `{"ok":true}`. A creation adds `"new_id"` and
`"root_id"`:

- for `add-agent`, the new agent, and the target workgroup as its root;
- for `new-workgroup` and `new-workgroup-empty`, the new root (its coordinator
  session) in both fields.

A first member that `new-workgroup` creates with repos is not named in the
result. It appears in the next inventory under that root. `archive` and `unarchive` add `"affected"`,
the sessions whose effective archive state changed: the target, plus for a
workgroup root each member that is not archived in its own right. Both are
recorded with the idempotency key, so a replay returns the same `new_id` and
`affected` and runs nothing. A creation whose outcome is unknown can never run
again under its key:

- a transport failure after dispatch;
- a revocation mid-call;
- a crash after the key was recorded;
- a daemon success with no usable id.

All of these answer `idem_ambiguous`.

**Asynchronous creation.** A creation that may outlive the 60-second
synchronous bound (a large repo fetch or worktree preparation) can be sent
with `"async": true`: it answers `202` with a `creation_id` at once and is
followed with `GET /direct/v1/creations/{creation_id}` (queued → preparing →
ready | failed, long-pollable). `async_create` in capabilities advertises it.
Clients that do not send `async` are unaffected. See
[direct-async-create.md](direct-async-create.md).

**Per-session caps.** Inventory rows add `goal`, `permission`,
`start`, `rename`, `archive`, `unarchive` and `add_agent`. Each is omitted
when false, so a `read,steer` grant sees exactly the v1 fixture bytes
(`prompt`, `interject`, `stop`). A flag is true only
when the grant holds the verb's permission and the server would admit the
verb for that row now. The flags come from the same table and checks the
authorizer uses.

### Capabilities

`GET /direct/v1/capabilities` (read) returns:

- `permissions` and `resource_scope`;
- `server_verbs`: every verb this server implements;
- `verbs`: the session verbs this grant may use;
- `create_workgroup`;
- `daemon_upgrade_required` (only for a grant holding `create`, only when
  true): the local daemon predates creation identities, so `create_workgroup`
  and `async_create` are false and creations answer `503
  daemon_upgrade_required` until the host upgrades and restarts amux;
- for a grant holding `create`, a `catalog`:
  - `harnesses`: name and version verified on this machine, plus `models`.
    These are the plain model names that harness's local picker offers, at
    most 64. Names with `:`, `/` or `@`, or a run of nine or more digits, are
    left out, so provider paths such as Bedrock ARNs, Vertex
    `projects/…` paths and `ft:` fine-tune ids do not appear. This is a shape
    filter, not proof that a name carries nothing sensitive. The `model` field
    accepts more than the list, so such models can still be submitted;
  - `identity_modes`: `["machine"]`;
  - `modes`: `task`, `interactive`;
  - `repos`: tracked repo names, only when the grant may create roots;
  - `workgroups`: each in-scope live workgroup's id and repo ceiling names.

The catalog never carries repository sources, URLs, host paths, branches,
account bindings, credentials or configuration.

**Prompting during a turn.** Interject delivers text into the running turn
(`caps.interject`). A `prompt` is never refused because a turn is running.
Its 200 means the daemon accepted the prompt, not that it was delivered, and
amux keeps no queue of its own. What happens next depends on the runtime:

- A PTY session (`control_mode` empty or `pty`) gets the text typed into the
  harness's own input. The harness decides what to do with it.
- A structured session (`structured`) gets a new turn start dispatched
  asynchronously.

Neither case guarantees the text is queued. Any failure appears in the
transcript, not in the HTTP answer.

**Acting on a new id.** A request naming a session that the same grant created
within the last minute can arrive before the daemon's inventory publishes the
new row. If so, the server waits for it only when the machine's current
session with that id is exactly the one created: the wait starts only if its
incarnation matches the recorded one, and then re-reads the inventory for up
to 3 seconds. A row that appears during the wait is used only if its
incarnation still matches; otherwise the request answers `404 not_found`.
Without a match the server does not wait, and the missing row answers `404
not_found`. This applies only to an id missing from the inventory: a row
already visible is checked by the ordinary scope rules, like any other.

**Telling cases apart.**

| What the client sees | Meaning |
| --- | --- |
| 404 from capabilities without a JSON `code` body, or a verb absent from `server_verbs` | The server is too old. An old server answers a new verb with 409 `unsupported_verb` (for a steer grant) or 403 |
| The verb is in `server_verbs` but not in `verbs`, or 403 `denied` naming a scope | The grant lacks the permission: re-enroll with it |
| 409 `unsupported_verb` | The server has the verb, but this session cannot serve it |

Fixtures are in [`direct/fixtures/workflow-v1`](direct/fixtures/workflow-v1)
(additive; the `v1` set and its `SHA256SUMS` are unchanged).

### Machine accounts

This is the read-only account status the cloud relay serves (a status
request, managed central profiles, no ceremony). Login, logout, default,
rebind and every ceremony stay local to the CLI and TUI. Nothing on direct
reaches them.

**Who can read it.** An `all_sessions` grant holding `accounts`. Nothing else
implies it. A workgroup-scoped grant, or one without the permission, gets
`403 denied` with `WWW-Authenticate: … scope="accounts"`, and no backend
call is made. One rule decides all four places it applies:

- the route;
- `capabilities.account_status`;
- `account_binding` on `GET /direct/v1/sessions` rows;
- `account_binding` on every watch snapshot.

**`capabilities.account_status`** is always serialized by a server that has
it:

| Value | Meaning |
| --- | --- |
| absent | The server predates machine accounts |
| `false` | Supported, but this grant or its scope may not read it |
| `true` | Allowed |

**`GET /direct/v1/accounts`** returns this shape
([fixture](direct/fixtures/accounts-v1/accounts-response.json)):

```json
{"server_id":"…","defaults":{"claude":"claude:central","codex":"codex:central"},
 "accounts":[{"harness":"codex","profile_id":"codex:central","source":"central","state":"ready",
   "mode":"subscription","supported_modes":["subscription","api"],"login_method":"browser","error":"<fixed code>",
   "identity":{"state":"known","account_id":"…","email":"…","plan":"…","evidence":"native"},
   "limits":{"state":"known","source":"codex-native","observed_at":0,"attempted_at":0,"refresh_error":"<fixed code>",
     "retry_at":0,"fresh_until":0,"resets_available":0,
     "windows":[{"name":"…","used_percent":0,"window_minutes":0,"resets_at":0}]}}]}
```

**Timestamp units.** These are copied unchanged from the daemon's producers:

- `limits.observed_at`, `attempted_at`, `retry_at` and `fresh_until` are Unix
  **milliseconds**. Compare them with `Date.now()` or `Instant.ofEpochMilli`.
- `limits.windows[].resets_at` is Unix **seconds**, the provider's reset
  time. Use `new Date(resets_at * 1000)` or `Instant.ofEpochSecond`.

The fixture uses small placeholder values (`1000`, `2000`). Client tests that
check units should use realistic values.

**What the server guarantees:**

- **Profiles.** Only the managed `claude:central` and `codex:central`
  profiles appear.
- **Defaults.** These are the daemon's actual ones. A harness without a
  central default has no entry, and none is invented.
- **Errors.** `error` and `limits.refresh_error` are fixed codes from the
  daemon. Any other value, which could be native or provider text, is sent
  as `unrecognized`.
- **Limits are pre-attributed.** The response does not carry the fields a
  client would need to check attribution, so the server applies the cloud
  client's rule. Windows and `resets_available` appear only when all of
  these hold:
  - the observation is for this exact profile and delivery epoch;
  - it comes from the harness's expected source (`claude-statusline`,
    `codex-native`);
  - it has the evidence that source needs: a Claude observation names its
    session and runtime generation, and a Codex one needs a known
    `account_id`.

  Otherwise `limits.state` is `unknown` with no windows, and `source` is
  kept. Unknown never means unlimited.
- **Never sent:** ceremonies, revisions or CAS data, delivery epochs,
  `migration_pending`, auth URLs, attempt ids, tokens, per-session
  attribution (session id, runtime generation), and any non-central profile
  id.

**Inventory rows** under the same rule carry
`"account_binding":{"profile_id":"claude:central","source":"central"}`. A row
bound to a non-central profile carries its `source` only.

**Consent.** Issuing an `accounts` grant (`amux device connect --permissions
read,accounts --all-sessions`), or a cloud ceiling that includes it, is the
host's consent. The relay's `--account-status` flag does not apply to direct,
and direct has no account-use switch: the explicit steer, manage and create
permissions are the consent to use the machine's accounts.

The full cloud-relay comparison is in [direct-cloud-parity.md](direct-cloud-parity.md).

## Question queue and overseer

The user question queue and the overseer (the coordinator of coordinators) are
described in [direct-console.md](direct-console.md). Over direct access they are
additive and need no new permission name: everything is derived from the
permissions that already exist. The canonical shapes are pinned by
[`direct/fixtures/queue-v1`](direct/fixtures/queue-v1); text fields come from
agents and repositories and are rendered as plain text.

### Scope

| Grant | Sees |
| --- | --- |
| `all_sessions` | every entry and global-inbox item, except what the admin console raised |
| `workgroups` | entries and items whose source session is in its workgroups (or, for a source that is gone, whose recorded workgroup is) |

### Reads

**`GET /direct/v1/queue`** (read, no query parameters) returns
`{server_id, entries[], items[]}`. This is one consistent read of the open
entries and the active global-inbox items.

- **Entries** (`QueueEntry`):
  - Common fields: `id`, `kind` (`question` · `permission` · `goal_input` ·
    `decision_needed`), `state` (always `open`), `session_id`, `session_title`,
    `workgroup`, `title`, `body`, `created_at` (Unix ms, when known).
  - `question`: `questions[]`, each `{header, question, options[{label, description}], multi_select}`.
  - `permission`: `tool`, `action`, `request_id`, `runtime_generation` (a
    string; echo it back unchanged).
  - `decision_needed` includes `item_id`, `suggested_action`, `prs`, `links`.
    Only when the host opts in with `amux config set questions.actionable_decisions on`
    do the entry and item carry structured decisions. The default keeps the
    original queue-v1 shape, including after rollback. See the
    [opt-in fixtures](direct/fixtures/decisions-v1/queue-response.json).
    Both the entry and item may carry `decision` with `question`, optional
    `options` (each has a `label` and optional `description`), optional
    `recommend` (a label) and `free_text: true`. Open the picker on selection.
    Show the question above context and review links. Mark and preselect the
    recommendation, allow custom text and wait for explicit submission.
    Send the label or written response as `answer` against the displayed
    entry ID. A repeat raise changes that ID. Refresh a stale form before
    asking again. Older decisions use the title and a text box.
- **Ids are deterministic.** The prefix carries the kind (`q-`, `p-`, `g-`,
  `d-`). An answered or stale question leaves the list rather than changing
  state.
- **Items** (`InboxItem`) have these fields: `id`, `kind`, `title`, `detail`,
  `prs`, `links`, `suggested_action`, `state` (`open` · `acknowledged`),
  `source`, `workgroup`, `raised`, `created`, `updated`.
  - `prs` are `owner/repo#n` or `repo#n` strings, and `links` are URL
    strings.
  - Timestamps are Unix milliseconds.
  - A `decision_needed` item also appears as a `decision_needed` entry, whose
    `item_id` names it. An inbox view may leave such items out.

**`GET /direct/v1/summary`** (read) returns
`{server_id, buckets, workgroups}`.
- `buckets` holds the counts `{needs_you, running, waiting_review, done}`.
- Each `workgroups[]` entry is `{id, title, bucket, state, goal, needs_you[], open_prs[], members, queue}`.
- Only the grant's active workgroups count.

**`GET /direct/v1/queue/watch`** is a WebSocket with the sessions-watch
handshake:
1. The client sends the auth frame first.
2. The server answers `welcome`.
3. The server sends `{type:"snapshot", entries, items, summary}` on connect
   and whenever any part changes.

It closes with the same codes as the sessions watch.

### Answering

**`POST /direct/v1/queue/{entry_id}/answer`** takes
`{idem_key, answer?, choice?, decision?, runtime_generation?}`, with an exact
allowlist per kind:

| Kind | Permission | Fields |
| --- | --- | --- |
| `question` | steer | `answer` (free text) **or** `choice` (option labels). `choice` applies only to an entry with exactly one question, and takes several labels only when that question is `multi_select`. Answer a multi-question entry with formatted text. `runtime_generation` is accepted and ignored |
| `permission` | approve | `decision` (`allow` · `deny`) and `runtime_generation` (the entry's) |
| `goal_input` | steer | `answer` |
| `decision_needed` | steer | `answer` (recorded on the item and queued for its coordinator or source) |

**Checks, in order:**
1. The credential and the kind's permission, read from the id prefix. A
   refusal answers 403 with `scope=`, and no backend call is made.
2. The strict body and the idem key.
3. The field rules (400).
4. A fresh read:
   - an entry open but outside the grant's scope answers 404 `not_found`;
   - a mismatched `runtime_generation` answers 409 `asker_gone`.
5. The audit record.
6. The daemon's own host verb, which re-checks the question against live
   runtime state and answers 409 `asker_gone` (the question went away) or 409
   `answered` (someone answered first).

**On success** the route returns `{ok: true}`. A replayed `idem_key` returns
the recorded result, 409s included.

### Delivery status and client compatibility

Success means durable acceptance. The response body and `idem_key` semantics
are unchanged. This also applies to a session permission action. A new
answer for an already accepted entry conflicts. The queue read and watch
snapshot may now include a `deliveries` array, projected from the latest
100 records through the grant's session and recorded workgroup scope.
Each element has `entry_id`, `state` (`delivering`, `delivered` or `failed`)
and an optional `reason`. Recovery text stays on the host. Clients can
ignore this additive field. No new request field or version gate is needed.

Harness web and harness-android should clear on acceptance and join status
by entry ID. Show the recovery item for failure. A cloud session action
arrives through the provider as `answer` or `permission` and gets the
existing accepted result. A question resolution closes the card on save.
The daemon is the broker for its own sessions, including Claude's local
PreToolUse long poll. The provider protocol here has no outbound operation
to answer a question held exclusively by another broker, or a separate
cloud delivery receipt. Harness would need to define those operations,
including stable request identity and duplicate handling, before remote
ownership or cloud-only status can be supported.

### Triage

**`POST /direct/v1/items/{item_id}/state`** takes `{state, idem_key}`, where
`state` is `ack` · `dismiss` · `done` · `reopen`; `acknowledge` is accepted for
`ack`. It returns `{ok: true, state}` with the item's new state: `acknowledged`,
`dismissed`, `done` or `open`.

**Permissions.**
- `dismiss`, `done` and `reopen` need steer, on an item in scope.
- `ack` needs steer **and** create **and** `all_sessions`, because a user
  acknowledgment authorizes the overseer to create a workgroup from the item.

Only global-inbox items can be triaged.

### The overseer

**Inventory.** The overseer row (`role: "overseer"`, id `overseer`) appears in
`GET /direct/v1/sessions` and `/sessions/watch` only with `?include=overseer`,
and only for an `all_sessions` grant. Without the parameter an older client's
inventory is byte-identical. `include` is the only query parameter these routes
read; others are ignored, as before.

**History and stream** are readable by an `all_sessions` grant.

**Steering.**
- **Verbs.** Only `prompt`, `interject` and `stop`, through the ordinary
  actions route.
- **Permissions.** They need `all_sessions` + steer + manage + create:
  everything the overseer could do itself, so steering it never widens a grant.
- **Refusals.** A partial grant is refused with 403 `denied`
  (`scope="steer manage create"`). Any other verb answers 409
  `unsupported_verb`.
- **Row caps** advertise exactly this.

### Capabilities

`capabilities.queue` is `{read, answer_kinds[], triage, acknowledge}`.
`capabilities.overseer` is `{read, steer}`. Both are absent from a server that
predates them; that server also answers 404 (without a JSON code) on the new
routes.

A daemon that predates the queue answers 503 `daemon_upgrade_required`.

### Audit

Every answer, item triage and overseer steer made over direct is appended to
`direct-audit.jsonl` in the direct state directory (0600).

- **Rotation.** At 10 MiB the log rotates to `.1`, keeping one generation.
- **Records.**
  - **Contents:** `{at, client_id, label, route, verb, target, text, outcome}`.
  - **Text** is capped at 4 KiB.
  - **Two records per action.** One is written before the daemon is asked
    (`admitted`) and one with the outcome. If the first cannot be written, the
    request answers 503 and nothing runs.
- **Reading it.** `amux device audit [--client <id>] [--limit N] [--json]`
  reads it, host-only, the same way `clients list` does.

**Revocation** is the existing `amux device revoke`.

## Connection diagnostics

When a client cannot connect, the cause lies in one of a few places: the
network path, TLS trust, the endpoint or origin configuration, the
credential, or the listener's own lifecycle. The server and every client
describe a connection attempt in the same terms, so a host-side record and a
client-side record of the same failure can be read side by side.

### Phases

An attempt records the **furthest phase it reached**:

| Phase | Reached when |
| --- | --- |
| `tcp` | a TCP connection was established (server: accepted) |
| `tls` | the TLS handshake completed |
| `http` | a request passed the server's Host and Origin gates (client: any HTTP answer from the endpoint) |
| `auth` | a bearer token was admitted, or a refresh or enrollment exchange succeeded |
| `stream` | a live stream was established (the watch's `welcome`, or an SSE transcript stream's `200`) |

### Failure reasons (stable taxonomy)

Each failed attempt, and each ended stream, carries exactly one `reason`.
These values are a cross-client contract: the web and Android clients use
the same strings. A value is never renamed or given another meaning. New ones
may be added, and a client shows an unknown one as `other`.

| Reason | Meaning | Who can see it | Typical fix |
| --- | --- | --- | --- |
| `unreachable` | No TCP connection: DNS, no route, refused, firewall, VPN down, Chromium Local Network Access denied | client | Check the route (LAN/VPN up, right address), the listener (`amux device status`) and the browser permission |
| `tls_mismatch` | TLS handshake failed: certificate untrusted, wrong name, expired, pin mismatch, protocol version | both | Use a certificate the client trusts that covers the endpoint name |
| `identity_mismatch` | TLS succeeded but the hello proof (or watch `welcome`) names another `server_id` | client | The host's identity was reset or this is another host: enroll again |
| `config_mismatch` | The dialed host is not a configured endpoint (`421 endpoint_not_bound`) or the browser origin is not allowed (`403 origin_not_allowed`) | both (a browser often sees only a CORS failure) | `--endpoint` / `--allow-origin` |
| `auth_invalid` | Unknown access token, usually because the listener restarted (access tokens are memory only) | both | One serialized refresh, then retry |
| `auth_expired` | Access-token lifetime ended (also `auth.grant_changed`) | both | Refresh, reconnect. Normal every ≤ 10 minutes for streams |
| `auth_revoked` | The grant is gone: revoked, refresh token expired, unknown or reused, or the identity was reset | both | Enroll again |
| `rate_limited` | `429` from the per-source failure limiter | both | Wait `Retry-After` |
| `timeout` | A connect, handshake, read, write or keepalive deadline passed (on the server: no pong from a watch peer, or a stalled reader) | both | Usually a dying network path; see `network_changed` |
| `server_closed` | The listener stopped or restarted under an open connection (watch close 1001 `server_closed`, or a stream `end` while it shuts down) | both | Reconnect with backoff; check `amux device status` for restarts |
| `server_unavailable` | The listener answered but the amux daemon behind it did not (`503 unavailable`, stream `end` `unavailable`) | both | Check the daemon |
| `network_changed` | Client: the OS reported a network change during the attempt. Server: the listen address is no longer assigned to this host, or the tailnet identity changed | both | Re-derive or rebind; see below |
| `client_closed` | The client went away, which is a normal end for a stream. On the server, a TLS handshake the client abandoned is recorded with this reason too, since clients that reject a certificate often just hang up | server | — |
| `protocol` | Malformed or unsupported request: plain HTTP to the HTTPS port, a bad hello, a failed WebSocket upgrade | both | Client bug or wrong port |
| `other` | Anything else | both | Read `detail` |

Only connection-level failures get a reason. Application answers on a
working connection (`denied`, `not_found`, `idem_*`, `rejected` and so on)
are recorded as `ok` with their `code`.

### Server side

**Log.** Each attempt that matters writes one logfmt line to the listener's
log (`amux device logs`), with no token, code or body:

```
direct: conn route=token phase=auth ok=true status=200 client=c_3f… remote=100.101.7.9:52144 dur_ms=4 detail=refresh
direct: conn phase=tcp ok=false reason=tls_mismatch remote=192.168.1.40:51022 dur_ms=12 detail="remote error: tls: bad certificate"
direct: conn route=sessions/{sid}/stream phase=stream ok=true reason=auth_expired code=auth.expired status=200 client=c_3f… remote=100.101.7.9:52150 dur_ms=600004
direct: conn route=unrouted phase=tls ok=false reason=config_mismatch code=endpoint_not_bound status=421 remote=192.168.1.40:51030 dur_ms=0
direct: conn route=listen phase=tcp ok=false reason=network_changed remote=192.168.1.20:8443 dur_ms=0 detail="the listen address is no longer assigned …"
```

The lines that are written:

- every TLS handshake failure;
- every hello, token, claim, revoke and cloud-enrollment exchange,
  successful or not;
- every refused request;
- every stream, when it ends, with why it ended;
- every change in whether the listen address is assigned.

Successful ordinary requests are only counted. For a refresh, `detail` says
`refresh` or `refresh <why>`, where `<why>` is `unknown`, `reused`,
`expired`, `revoked` or `rotation_limit`.

**Counters.** `amux device status --json` reports them under
`server.connections`, since the listener started (`since`). They are
memory only:

| Field | Meaning |
| --- | --- |
| `tcp_accepted`, `tls_ok`, `tls_failed` | TCP connections accepted, and how their TLS handshakes ended |
| `requests`, `authenticated` | HTTP requests, and how many reached `auth` |
| `streams_opened`, `streams_active` | Live streams (watch sockets and SSE), total and open now |
| `failures`, `failures_by_phase` | Failed attempts by reason, and by the furthest phase they reached |
| `stream_ends` | Why streams ended, by reason (`client_closed` and `auth_expired` are normal) |
| `refresh` | Refresh outcomes: `ok`, `grace_retry` (a lost answer recovered), `reused` (the grant was revoked), `expired`, `revoked`, `unknown`, `rotation_max`, `unavailable` |
| `listen` | `addr`, `present` (still assigned to this host), `changed_at`, `changes` |
| `recent` | The latest 64 recorded attempts, oldest first, each `{at_ms, route, client_id, remote, phase, ok, reason, code, status, duration_ms, detail}` |

Plain `amux device status` prints a summary, the stream ends, the refresh
line, a warning when the listen address is gone, and the last five attempts.

**How to read it.**

- Many `tls_failed` with `tls_mismatch`, or `client_closed` at phase `tcp`,
  mean clients reach the host but reject its certificate.
- `config_mismatch` means a client dials a name or origin that is not
  configured.
- `auth_invalid` right after `managed.restarts` went up means a listener
  restart: expected, followed by one refresh.
- A rising `refresh.reused` means a client lost a refresh answer outside the
  grace, or two of its copies raced. Each one revoked a grant.
- `stream_ends.timeout` means peers vanished without closing, which is
  network churn on the client side.
- `listen.present: false` means the LAN or VPN address the listener is bound
  to has left the host. A manual `--listen` address must be fixed by hand. In
  tailnet mode, the managed child re-derives on its own.
- No counters moving at all while a client fails means the attempt never
  reached the host: `unreachable` on the client.

### Client side

Each client keeps a **connection diagnostics record** per backend, visible in
its UI and copyable or exportable as JSON. It holds no token, code or
credential. Its shape:

```json
{
  "backend": "<local backend id>", "server_id": "…", "endpoint": "https://amux.home.example:8443",
  "client_id": "c_…", "app": "web|android", "app_version": "…", "exported_at_ms": 1764264000000,
  "attempts": [
    {"at_ms": 1764263990000, "kind": "hello|token|watch|stream|request", "route": "sessions/watch",
     "phase": "tls", "ok": false, "reason": "tls_mismatch", "code": "", "status": 0,
     "duration_ms": 31, "reconnect_attempt": 3, "backoff_ms": 4000, "detail": "net::ERR_CERT_AUTHORITY_INVALID"}
  ]
}
```

`attempts` is a bounded ring, newest last; 100 entries is a good size.
`reconnect_attempt` counts consecutive retries since the last success, and
`backoff_ms` is the delay before that attempt. A user reporting a failure
attaches this record and the host's `amux device status --json`. Matching
`at_ms`, `remote` and `client_id` lines one up with the other.

## S1 limits

- **Storage.** The registry is one JSON file, rewritten in full on every
  change. Lookups scan linearly. This is sized for a handful of personal
  devices, not many clients.
- **Ambiguous writes.** A durable write whose directory sync fails after the
  rename is "ambiguous". The process keeps the new state, issues no credential
  or code that depends on it, and refuses further issuance until it is
  restarted and re-reads disk.
- **Browsers.**
  - **Chromium.** Calls from a public page to a private address need the
    Local Network Access permission, and a denial is visible only as a
    network failure. Clients must not report a timeout or fetch `TypeError` as
    "Headscale enrollment missing".
  - **Other browsers and tailnets.** End-to-end behaviour must be verified
    before support is claimed.

Gwyn uses these paths for fresh installations; existing amux directories remain in use when the Gwyn directory is absent. See [rename compatibility](rename-gwyn.md).
