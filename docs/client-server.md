# amux client/server architecture

amux's native TUI connects directly to the local primary daemon. The optional
legacy relay and client library implement the architecture below for explicit
integrations; multi-server selection is not exposed by the default native UI.
Remote orchestrators normally connect through [provider mode](remote-provider.md).
Harness web and Android clients can instead use [direct HTTPS](direct-access.md);
the [architecture overview](architecture-overview.md) maps that separate path.

```
┌────────┐   UI ⇄ Server protocol    ┌────────────────┐   authenticated pane wire   ┌──────────────┐
│   UI   │ ───── (muxproto) ───────▶ │  Multiplexer   │ ─────────────────────────▶ │ Primary daemon│
│ legacy │ ◀──── newline-JSON ────── │     Server     │ ◀───────────────────────── │  (PTY owner)  │
└────────┘   TLS over unix / TCP     └────────────────┘     pinned TLS + host proof └──────────────┘
  renders        + bearer              protocol bridge                              owns engine /
  vterms                               + epoch routing                              process lifetime
```

## Roles

- **UI (client)** — renders the rail and the embedded agent panes. Owns no agent
  processes. It connects to one or more multiplexer servers (local socket and/or
  remote `host:port`), subscribes to their state, and opens **pane streams** for
  the agent it's viewing: server bytes feed a local vterm, keystrokes/resizes go
  back over the wire. Identical code talks to a local or remote server.

- **Multiplexer Server** — a legacy compatibility translator. It authenticates
  to the singleton primary daemon for every snapshot, lifecycle action, and
  pane stream; it never opens the store/access authority or receives a launch
  path, environment, argv, or credential. It bridges primary-owned pane I/O to
  authenticated UI clients. `amux serve [tls:HOST:PORT]`.

- **Primary daemon** — is the sole local process, PTY, store, and access-grant
  owner. Its existing pane wire resolves and starts/reuses engine instances,
  streams output, and accepts input/resize/detach. Raw `amux harness` stdio
  remains disabled because stdio alone authenticates no peer.

## Transport & framing

Both links use **newline-delimited JSON** over a byte stream. One JSON object
per line; pane payload bytes are base64 in the `data` field. Client links use
TLS over either Unix or TCP; the upstream uses the primary daemon's pinned-TLS
authenticated host socket. Every client connection opens with `hello`/`welcome` carrying a
protocol `version`; all first-frame, version, and token failures receive the
same terminal `unauthorized` response.

### Client transport security

A mux link runs over **TLS** and requires a **nonempty bearer token**, wrapping
the raw `net.Conn` under the wire framing (message handling is unchanged):

- **TLS** — `amux serve tls:HOST:PORT` presents the cert/key from `$AMUX_TLS_CERT`
  / `$AMUX_TLS_KEY` (optional `$AMUX_TLS_CLIENT_CA` enables mutual TLS). A client
  dials `tls:HOST:PORT` and verifies the server against the system roots plus an
  optional private CA (`$AMUX_TLS_CA`), with an optional server-name override
  (`$AMUX_TLS_SERVERNAME`). The shared helpers live in `internal/wiretls`.
- **Token** — `$AMUX_MUX_TOKEN` must be nonempty and the client presents it in
  its first `hello` (constant-time compared). Missing/mismatched credentials,
  wrong versions, non-hello first frames, and repeated hello all close the
  connection without exposing state.

Plain TCP is refused, including loopback. The default Unix listener is also
wrapped in TLS and the client verifies it with `$AMUX_TLS_CA` plus, when needed,
`$AMUX_TLS_SERVERNAME`; the pathname is routing rather than server identity.
This prevents a substituted Unix endpoint from soliciting the bearer. Native
local UI continues to use the primary daemon directly; it does not silently
start or fall back to this compatibility service.

When the native dashboard reconnects to the primary daemon, it waits for fresh
session inventory and reopens every previously open tab that still exists. Its
terminal mirrors bind input and resize callbacks to the new connection, and the
daemon replays their screens. The selected tab and sidebar focus are preserved.
Closing and reopening the dashboard also reattaches to existing agents; it does
not stop their processes. The sidebar's folds and selected row are saved to
`~/.local/state/gwyn/tui-state.json` and restored on the next open, reconciled
against the fresh inventory: archived or deleted rows never reappear, and
groups the dashboard has not seen before open expanded. Older dashboards that show a saved screen but ignore
keys after a daemon restart need to be reopened once after upgrading.

## Protocol 1 — UI ⇄ Multiplexer Server (`internal/muxproto`)

Client → Server (`ClientMsg.type`):
- `hello` `{version,token}` — mandatory first frame; the token is never blank.
- `subscribe` — start receiving `snapshot` frames (the rail state).
- `action` `{action,id,target,fields}` — lifecycle (open/delete/move/archive/
  add-agent/new-workgroup/…); mirrors today's `core.Action`.
- `pane.open` `{paneId,agent,tab}` — start streaming a pane (tab 0 agent / 1
  editor / 2 terminal). The client mints `paneId`.
- `pane.input` `{paneId,data}` — keystrokes (base64).
- `pane.resize` `{paneId,cols,rows}`.
- `pane.close` `{paneId}`.

Server → Client (`ServerMsg.type`):
- `welcome` `{ok,version,server,error?}` — server identity/capabilities, or the
  generic terminal rejection `unauthorized` before close.
- `snapshot` `{sessions}` — the `[]core.Session` rail state (push on change).
- `result` `{ok,error}` — action ack.
- `pane.output` `{paneId,data}` — process output (base64).
- `pane.reset` `{paneId}` — the server fell too far behind to stream losslessly
  and is about to replay a fresh repaint; the client must clear its emulator for
  the pane before applying subsequent output (else stale cells ghost through).
- `pane.exit` `{paneId,error}` — the pane's process ended.

Pane output is streamed **losslessly**: a terminal byte stream is stateful, so
the server coalesces per-pane output rather than dropping bytes from the middle
(which would corrupt the client's emulator). A client that falls catastrophically
far behind (past a 4 MiB per-pane cap) is trimmed to the most recent 256 KiB tail
preceded by `pane.reset`, bounding memory without silent corruption. Discrete
frames (snapshots, results) remain droppable — each is a full state.

## Upstream pane bridge

The mux reaches the daemon only through the shared host backend
(`internal/hostbackend`, see [connection-access.md](connection-access.md)), the
same operations the Harness relay provider uses.

Each legacy pane opens a separate freshly authenticated primary-daemon client
stream. The mux translates pane open/input/resize/close to the existing daemon
pane actions and translates pane output/reset/exit frames back to `muxproto`.
Closing either side closes and joins the other. A suspension epoch prevents an
in-flight admission/open or queued output from publishing after revocation, and
each successful snapshot removes archived/deleted target routes before exposing
the reduced inventory. The daemon, not the mux, decides process stop/regrant.

## How pane streaming replaces local PTYs

The **primary daemon** owns the PTY; the UI's vterm is fed
by `pane.output` frames and forwards keys via `pane.input`. The vterm already
emulates a screen from a byte stream, so the only change on the UI side is the
byte source: a server stream instead of a local `*os.File` PTY.

## Compatibility boundary

The native TUI retains its direct authenticated primary-daemon path. It does not
auto-start or fall back to the legacy mux. Operators who explicitly run the
compatibility relay must configure its TLS identity and nonempty bearer; the
relay then reauthenticates to the primary daemon for each snapshot, action, and
pane stream.

Gwyn uses these paths for fresh installations; existing amux directories remain in use when the Gwyn directory is absent. See [rename compatibility](rename-gwyn.md).
