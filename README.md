# Gwyn by Gwynlith

Gwyn is the product; `gwyn` is its executable. `amux` remains a fully supported compatibility alias. Both run the same commands and show the same help, which retains `amux` command spellings. Environment settings prefer `GWYN_X` over `AMUX_X`, even when the Gwyn value is empty.

An experimental terminal app for coordinating coding agents across repositories
on **macOS and Linux/WSL2**. `gwyn` opens into a native full-screen UI: a switcher rail on
the left, the selected agent embedded on the right. Agents are grouped into
**workgroups**, each agent gets its own git **worktree** and a row of **tabs**
(the agent, an editor, a scoped shell). A local daemon owns the sessions so they
survive closing the UI. An optional provider connects them to a remote
orchestrator; the native TUI currently connects to the local daemon.

**Start here:** [Install and first session](#install) ·
[Security and trust boundaries](SECURITY.md) · [Documentation](docs/README.md) ·
[Contributing](CONTRIBUTING.md).

The sandbox deliberately grants network and selected account access. Read
[Security](SECURITY.md) before running unfamiliar agents or connecting a remote
orchestrator; this is not a hostile multi-tenant boundary.

```
┌ Gwyn ──────────────── ⌥ l ▸┬ 1 agent  2 editor  3 term ──────────────────────┐
│ ⚙ Gwyn console            │ ✻ Working… (payments-fix)                          │
│                           │ > implement the idempotency key on POST /charges   │
│ WORKGROUPS                │                                                    │
│ ▸ payments-fix            │   (worktrees: api/  web/)                          │
│   ◐ idempotency           │                                                    │
│   ◆ web-banner            │                                                    │
│ REPOS                     │                                                    │
│ ⛁ acme/api                │                                                    │
│ ⛁ acme/web                │                                                    │
│                           │                                                    │
│ ──────────────────────────┴────────────────────────────────────────────────  │
│ ↵ open  ↑↓ move           │ a +agent · w +group · m move · x done · q quit     │
└───────────────────────────┴────────────────────────────────────────────────────┘
   rail = workgroup / repo switcher       the focused agent's current tab
```

## Why

You run many agents across many repos with no single place to see, switch, and
control them. Gwyn is that place: a switcher rail plus an embedded view of the
focused agent, with first-class worktrees, per-agent editor/terminal tabs, and a
backend you can run locally or on a remote box.

---

## System design

amux has a primary daemon plus an optional legacy compatibility relay. The
native UI talks directly to the authenticated primary daemon. The legacy
**multiplexer server** relays state and lifecycle operations to that daemon and
bridges its primary-owned pane streams. The diagram below shows that legacy
path; the [architecture overview](docs/architecture-overview.md) also maps
direct HTTPS access for Harness web and Android clients.

```
        Legacy UI ⇄ Server protocol              authenticated pane wire
          (muxproto, line-JSON)                  (pinned TLS + host proof)
┌──────────────┐   TLS + token   ┌────────────────────────┐                 ┌───────────────┐
│   UI client  │ ───────────────▶│   Multiplexer Server   │ ───────────────▶│ Primary daemon│
│ (legacy UI)  │◀─ snapshots,    │      (amux serve)      │◀─ pane output,  │ • engine/PTY  │
│  renders     │   pane output   │ • protocol bridge      │   reset, exit   │ • policy/store│
│  vterms      │ ─ actions,      │ • no process/store/    │ ─ open, input,  │ • lifecycle   │
│  forwards    │   pane input ──▶│   authority ownership  │   resize, close▶│   authority   │
│  keystrokes  │                 │ • revocation epochs    │                 │               │
└──────────────┘                 └────────────────────────┘                 └───────────────┘
   one UI can connect to a local server and many remote servers at once
```

- **Local & remote** — `amux serve` uses TLS even on its local Unix socket and
  can additionally listen on `tls:HOST:PORT`. Both sides require a nonempty
  `AMUX_MUX_TOKEN`; clients pin the server with `AMUX_TLS_CA` and, for Unix
  paths, `AMUX_TLS_SERVERNAME`. Plain TCP is refused.
- **One runtime owner** — the primary daemon remains the only local process,
  PTY, store, and access-grant owner. Closing the relay only detaches streams;
  runtime stop/regrant decisions remain daemon-authoritative.

### Components

| Component | Package | Responsibility |
|-----------|---------|----------------|
| **UI / native TUI** | `internal/nativetui` | The full-screen client: rail switcher, embedded agent panes (vterm), per-agent tabs, modal forms/confirms, all keybindings. Renders; owns no agent lifecycle. |
| **Multiplexer server** | `internal/mux` | Authenticated legacy relay (`amux serve`). It obtains snapshots, applies lifecycle actions, and bridges primary-owned pane streams through the singleton daemon; it never opens the store/authority or receives launch argv, paths, environments, or credentials. |
| **Agent harness** | `internal/harness` | Provider-side process implementation. It is not a second local mux owner; standalone raw-stdio `amux harness` is disabled because stdio alone authenticates no peer. |
| **UI ⇄ Server protocol** | `internal/muxproto` | Message types + helpers for hello/welcome, subscribe/snapshot, action/result, and pane open/input/resize/close/output/exit. |
| **Provider protocol** | `harnessproto` (published module) | Remote provider registration, inventory/runtime events, optional compute, and control messages. It is not the local legacy mux authority. |
| **Wire transport** | `internal/wire` | Shared line-framed JSON codec used by both protocols over any stream (unix/TCP/stdio/pipe). |
| **UI client lib** | `internal/muxclient` | Dials a local/remote server and exposes its state stream + per-pane I/O to a UI. |
| **Session model / store** | `internal/store` | SQLite store (`~/.local/share/gwyn/amux.db`): repos, sessions (a one-level `root_id` tree), `scope` (work/repo) and `archived` flags, idempotent migrations. |
| **Rail state** | `internal/source` | Derives the rail snapshot (`[]core.Session`) from the store: console, workgroups + nested agents, repos + their agents, archived, detached. |
| **Lifecycle ops** | `internal/wsops` | Create/add/move/archive/delete workgroups & agents, worktree setup, and the shared action dispatch (`Apply`). Used by the server, daemon, and CLI. |
| **Pane spec** | `internal/panespec` | Resolves what to run for a tab (agent / editor / shell) and scopes every pane to the agent's worktree (Seatbelt on macOS, bubblewrap on Linux/WSL2), shared by the TUI and the server. |
| **Shared types** | `internal/core` | The normalized `Session`, the `Action` wire type, well-known paths/sockets. |
| **Agent resolver** | `internal/agent` | Maps an agent kind (`claude`, `codex`) to an absolute argv (+ per-harness flags/config paths); robustly finds `claude`/`codex` even when version managers keep them off PATH. |
| **Embedded terminal** | `internal/vterm` | A VT emulator over a PTY (and, for the client path, over a byte stream) so a full-screen agent renders inside a pane. |
| **Control console** | `internal/console` | The built-in `⚙` agent with machine-wide context (one of the default sessions; the others are resolved in `wsops`). |
| **Git / GitHub** | `internal/git`, `internal/gh` | Bare clones + worktrees; `gh`-driven repo discovery/clone. |
| **Claude config** | `internal/claudecfg` | A Claude Code home (`Home`): transcript lookups, pre-trust, status hooks, model defaults — and what of it is config vs state vs auth (`Template`). |
| **Config templates** | `internal/cfghome` | Seeds each agent's private copy of your harness config, scans it for the agent's edits, and promotes/resets them (`amux harness sandbox`). See `docs/sandbox-config.md`. |
| **Codex config** | `internal/codexcfg` | The Codex-CLI counterpart: `$CODEX_HOME` layout, rollout-session discovery/resume, project trust in `config.toml`, model defaults. |
| **Daemon** | `internal/daemon` | Owns agent processes in an engine and polls sources so UIs can attach/detach without stopping agents. |

> Status: the authenticated compatibility relay is covered by end-to-end tests.
> The default native TUI continues to use the singleton primary daemon directly;
> it does not auto-start or fall back to the legacy mux.

---

## Concepts

- **Repository** — a tracked upstream with daemon-managed shared object storage
  backing session-private Git worktrees. Add with `amux repo add <url|path|OWNER/REPO>`,
  or no-arg to fuzzy-find from your GitHub remotes via `gh`.
- **Workgroup** — a coordinator and any number of member agents, shown under
  **WORKGROUPS**. A workgroup can be limited to one repo or granted several.
  Create with `w`, `amux new "<task>"`, or `amux new "<task>" --repo <repo>`.
  The creation prompt is the coordinator's task: the TUI form (`w`, or `a` on a
  repo) sends it straight to the coordinator, which decides which members to
  start, and any repos picked there only limit the workgroup. (The CLI's
  `amux new --repo` and the `new-workgroup` verb also seed an idle first member
  on the selected repos.) Without a repository
  selection — including an empty `repos` field, as remote clients send — the
  coordinator may assign every repo tracked on the host, live (repos tracked
  later included). The host narrows or seals that with
  `amux repo grant <id> [--all | --none | repo...]`.
- **Agent** — one agent (Claude Code or Codex, picked per agent by its **harness**)
  with its own subdirectory and a git **worktree per repo** it works on. An agent
  always belongs to exactly one workgroup and appears under it; there is no
  agent outside a workgroup. `m` moves one into a new workgroup of its own
  (limited to its repos, with a confirmation dialog) and `amux move`
  into an existing workgroup whose repos cover the agent's. Older one-off agents
  on a repo become workgroups limited to that repo when the upgraded daemon
  first opens the database (see [Versioning](docs/versioning.md)).
- **Tabs** — every agent has a row of tabs, switched with **Alt+1/2/3**:
  **1** the agent (Claude Code or Codex), **2** an editor (`$AMUX_EDITOR`, default `nvim`),
  **3** a terminal. **All three are scoped to the agent's own directory** by
  macOS Seatbelt or Linux/WSL2 bubblewrap. System tools and authorized immutable
  Git object generations are read-only. Other sessions, host state, transcripts,
  shell histories, and daemon control credentials are excluded from direct access
  by the session process. These restrictions have deliberate exceptions described
  in [Security](SECURITY.md), including shared network and selected accounts. Each checkout
  keeps its writable Git metadata inside its session.
  Explicit grants supply the selected harness account, Git/GitHub authentication,
  editor configuration, and shell rc/theme files. Only the selected model's
  credential environment reaches the child; cloud/operator keys are excluded.
  Bare `amux` and generated Claude hooks use an exact protected copy or mount of
  the running executable. The signed file mailbox permits session commands
  without exposing the daemon's host control socket.
  IP networking remains shared. Linux also has a private PID namespace and
  `/proc`; macOS restricts process inspection and signals with Seatbelt but has
  no private PID namespace. Protected launch fails closed if isolation is
  disabled or unavailable. See [platform support](#platform-support) and
  [rollout requirements](docs/namespace-rollout.md).
- **Harness config is a private copy, not a mount.** Your `~/.claude` /
  `$CODEX_HOME` is a **template**: each agent gets a copy of its *configuration*
  (settings, memory, commands, skills, plugins, MCP servers — not your transcripts
  or history) under its own dir, and `CLAUDE_CONFIG_DIR` / `CODEX_HOME` point the
  harness at it. The agent may edit its copy. Authentication is central by
  default: `amux harness login` (Claude `setup-token`) and `amux harness login codex`
  (ChatGPT) sign in once on the host, and the daemon delivers only a session
  credential, never a refresh token, to each authorized session. TUI/web Accounts
  and `amux harness auth accounts` show one Claude and one Codex configuration and limits;
  configuration is through amux CLI/TUI only; web Accounts is read-only. Every
  workload follows the central configuration: each new harness process uses the
  newest successfully configured login (another account, subscription or API key
  included) while running processes keep theirs. Older host/shared/environment
  selections were migrated to central once, automatically. Codex MCP credential files stay shared. macOS GitHub
  authentication uses the daemon broker. Copied config
  can itself contain secrets such as inline MCP tokens; it is readable by the
  receiving session. See [machine accounts](docs/machine-accounts.md) and
  [central authentication](docs/sandbox-config.md#central-authentication).
  amux compares each copy with the template and flags an agent's edits on the rail
  (`⚙ N config edits`); `amux harness sandbox drift` lists them and `amux harness sandbox promote |
  reset <id> <path>` propagates or discards each one — nothing propagates on its
  own. See `docs/sandbox-config.md`.
- **Archive** — `x` marks an agent (or workgroup) done/archived: it drops into a
  collapsed **ARCHIVED** section and its session is stopped. Reversible (`x` again,
  or `amux wg unarchive <id>`). Goal completion alone never archives a
  workgroup: the workgroup stays on the active rail with its completed goal
  visible. While its PRs await only your merge, the coordinator waits for the
  merge without asking; once they are merged and nothing is pending it archives
  itself, and it asks whether to archive only when it is unsure the work is
  done. Its own finished members (PR merged or closed, or
  task delivered with no PR), though, it is expected to archive itself as it
  goes (`amux do set-archived <member> -f archived=true`), so a long-done
  workgroup does not keep showing live members; a member that still owns an
  open PR is never archived. The coordinator archives with
  `amux agent done`, which archives its workgroup and all direct members, stopping
  runtimes and revoking credentials. Host workgroup restoration also restores
  previously active members; already-completed members stay archived. Task-mode
  member agents still use `amux agent done` to archive only themselves — once
  their PR is merged or closed, never while it is open (archiving stops the
  runtime and would orphan the PR). A coordinator tracks every member PR to
  merged or closed in a `COORDINATION.md` PR ledger before reporting a goal
  complete, handing still-open PRs to the user with what needs a human.
- **[Native stacked PRs](docs/stacked-prs.md)** — use GitHub's `gh stack`
  extension for dependent layers. `amux doctor` checks prerequisites and
  repository support. The coordinator serializes changes across members.
- **Mode** — an agent runs as a **task** (short) or **loop** (long/autonomous),
  shown with a glyph and exported as `$AMUX_MODE` for your launch wrapper.
- **Default sessions** — every container on the rail hosts one long-lived agent
  scoped to it, so a workgroup or a repo can be opened, prompted, and read like
  an agent (`Enter` on its row; `amux do steer <id>` with the workgroup id or the
  repo name). Each gets its own sandbox, private harness config, pinned
  conversation, and a guide regenerated from the live inventory at every launch:
  - **Control console** (`⚙`, id `console`) — machine-wide context: every
    granted workgroup, agent, and repo, authorized event queries, and the CLI to
    operate them. Other sessions' transcript directories are not mounted.
  - **Workgroup coordinator** (`▸`, id = the workgroup id) — supervises that
    workgroup's agents from its own dedicated `coordinator/` directory. On the
    default (Codex) coordinator a task you give the workgroup becomes its native
    goal, which the runtime pursues turn after turn until it is complete or
    blocked on real input; a goal you paused stays paused, and a coordinator
    created on another harness runs tasks as ordinary turns
    (`docs/default-sessions.md`).
  - **Repo home** (`⛁`, id = the repo name) — persistent repository management notes; dispatches normal workgroups
    limited to that repo. Each workgroup's coordinator manages its members.
  See `docs/default-sessions.md`.

### Identity: which id is which

Three ids travel with a running agent. They look similar, they are **not**
interchangeable, and the names are older than the vocabulary above — so:

| id | set by | what it actually names |
|----|--------|------------------------|
| `AMUX_WORKGROUP` | amux, into every pane it launches | The **store id of the agent** whose pane you are in. Despite the name it is the *agent's* id, not its workgroup's — self-scoped commands (`amux agent name`, `amux agent done`) read it to find their caller. `AMUX_WORKSPACE` is a back-compat alias holding the same value. |
| `AMUX_ROOT` | amux, alongside it | The **workgroup id** that agent belongs to — the container `amux ls` lists. |
| `AMUX_SESSION_ID` | amux (pinned at create), adopted from the harness for kinds that mint their own | The **conversation id**: the Claude Code / Codex session uuid. It keys activity reports (`amux agent status`) and names the transcript file `amux agent sessions` prints. Empty until a self-minting harness (Codex) has adopted one. |

- **The db id** is what the first two hold: a short hex id (e.g. `3f7a9c`) that
  the store mints for *every* session row — workgroup roots and agents alike.
  It is what every CLI `<id>` argument takes, and what `amux ls` prints
  in its first column (workgroups flush left, their agents indented).
- **The conversation id** is a uuid and belongs to the harness, not to amux. It
  never appears as a CLI `<id>`; it appears in transcript paths.
- **The broker id** names the amux host itself (persisted in
  `~/.local/share/gwyn/broker-id`, derived from the short hostname on first use,
  overridable with `AMUX_BROKER_ID`). It is the middle segment of every agent
  branch, `amux/<broker>/<workgroup>-<agent>`, so machines sharing a GitHub repo
  never collide and each one's PR watcher claims only its own PRs. See
  [branch names](docs/branches.md).

So: an id from `amux ls` addresses something in the rail — pass it to
`amux workgroup …` or `amux do …`. A uuid addresses a transcript. If a command
says `$AMUX_WORKGROUP unset`, it is a self-scoped command asking to be run from
inside an agent's own terminal tab; from anywhere else, name the target by id.

## Harness behavior and launch settings

amux supplies isolation, account grants, launch settings and restart behavior.
The harness controls model execution, approval decisions and native goal loops.
`AMUX_MODE` conveys task/loop intent to wrappers; it does not itself implement a
universal autonomous loop. Launch metadata includes:

| env var            | meaning                                              |
|--------------------|------------------------------------------------------|
| `AMUX_MODE`        | `task` or `loop`                                     |
| `AMUX_WORKGROUP`   | the agent's own store id (`AMUX_WORKSPACE` = alias)  |
| `AMUX_ROOT`        | the workgroup id it belongs to                       |
| `AMUX_SCOPE`       | `work` or `repo`                                     |
| `AMUX_AGENT`       | the agent kind (`claude` or `codex`)                 |
| `AMUX_SESSION_ID`  | the harness conversation id (see *Identity* above)   |
| `CLAUDE_CONFIG_DIR` / `CODEX_HOME` | the agent's private copy of your harness config (`<agent dir>/.amux/claude|codex`) |

amux installs and updates its own copies of Claude Code and Codex, separate
from your global install. By default the daemon adopts a managed copy of each
harness you already use (binary on PATH or logged in), keeps it updated, and
restarts idle running sessions onto a new version with their conversations
resumed; `amux harness install | update | pin | rollback | uninstall` manage it
by hand, and `amux config set harnesses.update off` (or
`AMUX_NO_HARNESS_AUTO_UPDATE=1`) opts out (see
[docs/harness-installs.md](docs/harness-installs.md)). Without a managed install
amux launches the one on your PATH. Override the launch binary per harness with
`AMUX_CLAUDE_BIN` / `AMUX_CODEX_BIN` or `amux config set harnesses.<kind>.bin`
(point either at a wrapper that preserves launch arguments). Set launch variables
in the environment that starts the daemon, then restart it; changing another
shell's environment does not reconfigure a running daemon. Claude agents launch
**pre-trusted** and with `--permission-mode auto` (Claude's automatic approval
classifier); override with `AMUX_PERMISSION_MODE`. amux also pre-answers Claude's
first-run and auto-mode onboarding dialogs (`hasCompletedOnboarding`,
`skipAutoPermissionPrompt`, `autoMode.environment`), so an unattended agent never
stops on one. See
[Unattended launch](docs/sandbox-config.md#unattended-launch-pre-answered-dialogs). Automatic review can approve
actions and is not a guarantee that an action is safe. See
`scripts/claude-launch.example.sh`. Codex agents launch pre-trusted (project trust
written to the agent's private copy of `config.toml`) with **Approve for me**
(`approval_policy="on-request"`, `approvals_reviewer="auto_review"`). On Linux,
Codex additionally uses `--sandbox workspace-write`; override with
`AMUX_CODEX_SANDBOX` (`read-only`|`workspace-write`|`danger-full-access`, or `none`).
On macOS, amux owns the Seatbelt boundary because nested Seatbelt application is
unsupported: Claude's inner sandbox is disabled and Codex uses
`danger-full-access` **inside amux's restricted process**. Approval controls stay
in place. `AMUX_CODEX_SANDBOX=read-only` makes the macOS agent's worktree read-only
while allowing private harness config, temporary files, and mailbox requests.
This applies to native terminal launches and new/resumed app-server threads.

The model picker is live, not a baked-in list: Codex agents offer whatever your
Codex has cached as available to your account (`~/.codex/models_cache.json`, the
same list its own `/model` picker shows, in the same order; with no cache, amux
falls back to `gpt-6-astra`, `gpt-5.6-sol`, `gpt-5.6-terra`, `gpt-5.6-luna`,
`gpt-5.5`, `gpt-5.4-mini`, and `gpt-5.3-codex-spark`), and Claude agents offer
detailed model IDs — `claude-opus-5-5` (Claude Opus 5.5, the default),
`claude-sonnet-5-5` (Sonnet 5.5), `claude-haiku-5-5` (Haiku 5.5), and
`claude-fable-5-1` (Fable 5.1) — plus any extra
models Claude Code has cached for your account (`additionalModelOptionsCache` in
`~/.claude.json`). The model set in each CLI's own config (`model` in `config.toml`
/ `.claude.json`) is always offered and pre-filled. Run the CLI once outside amux
to refresh what it caches.

To select a model explicitly, choose it in a model picker or pass e.g.
`--agent claude --model claude-sonnet-5-5` when creating an agent. For a
workgroup coordinator, use `--coordinator claude --coordinator-model claude-opus-5-5`.
Claude Code's short aliases (`opus`, `sonnet`, `haiku`, `fable`, including a
`[1m]` suffix) are still accepted anywhere a model is given — on the command
line, in `-f model=…` fields, in `.claude.json`, or stored on agents created by an
older amux — and are resolved to the detailed ID above before launch. Opus 5.5 requires Claude Code
v2.1.280 or newer; see the [official model configuration guide](https://code.claude.com/docs/en/model-config).

An in-session `/model` switch is reconciled back into amux automatically. Claude
reports its live `model.id` through an amux-installed status-line wrapper (which
forwards any status line you already configured unchanged); Codex records the
selection in each rollout `turn_context`, which the daemon observes. The rail,
the next resume, and Codex App Server turns then use the newly selected model
rather than the model chosen when the session was created.

## Client/server usage

```sh
amux                       # native TUI (default; local)
amux serve                 # authenticated legacy relay (TLS over local Unix)
amux serve tls:0.0.0.0:7443 # optional TLS listener; plaintext TCP is refused
amux harness               # disabled without an authenticated inherited channel
```

## Keys (native TUI)

Global navigation uses configurable chords (no prefix):

| key | action |
|-----|--------|
| `↑/↓`, `k/j` | move the rail cursor (including section headers) |
| `Space` | fold/unfold the selected section or workgroup |
| `←/→`, `h/l` | collapse/expand a group; move to its parent/first child |
| `Enter` | open the selected session — an agent, or a workgroup's coordinator / a repo's home; fold/unfold a section header |
| `Alt+l` / `Alt+h` | focus the agent pane / the rail |
| `Alt+a` | toggle focus between rail and agent |
| `Alt+1/2/3` | switch the agent's tab (agent / editor / terminal) |
| `Alt+r` | restart the focused agent or rail selection and resume its saved conversation (confirm) |
| `Alt+PgUp` / `Alt+PgDown` | scroll the active pane's history up / down one page |
| `Alt+End` | return the active pane to live output |
| `Ctrl+U` / `Ctrl+D` | scroll focused pane history toward older / newer text, or page the focused rail, by half its height |
| `a` | add an agent — on a repo, a new workgroup limited to that repo (prompt goes to its coordinator); on a workgroup, another member (settings form) |
| `w` | new workgroup: type a prompt for its coordinator, which starts the agents it needs (optional repo limit, coordinator harness/model) |
| `R` | track a new repo — GitHub `owner/name`, a git URL, or a local path (form) |
| `m` | move the selected agent into a new workgroup of its own (confirm); `amux move` targets an existing one |
| `r` | rename the selected agent/workgroup (display name) |
| `x` | archive / restore the selected agent |
| `D` | permanently delete the selected agent/workgroup — worktrees + branch (confirm) |
| `Ctrl+r` | force a state refresh (the daemon also auto-polls) |
| `q` / `Alt+q` | quit |

Restart one agent from the host CLI with `amux do restart <id>`. This interrupts
its current turn and resumes the saved conversation with current launch settings.
Restarting a workgroup row restarts its coordinator only; other agents and the
editor/terminal tabs keep running. Rebind the shortcut with
`amux config set keys.restart-agent <chord>`.

Wheel over the pane scrolls its local history when the child has not enabled
mouse reporting. Reporting-enabled applications receive wheel events normally;
hold **Shift** to force local history instead, even with Alt held. Wheel over
the rail moves its selection. Local wheel handling never sends Up/Down keys to
the child, including at empty history or either boundary.

While viewing history, an `↑ offset/history` badge appears in the pane header
(just `↑` when narrow), leaving the pane's text uncovered. `Alt+End`, actual
child input, or new child output returns to live. Rebind history navigation
with `keys.scroll-up`, `keys.scroll-down`, `keys.scroll-live`,
`keys.scroll-half-up`, and `keys.scroll-half-down`:

```sh
amux config set keys.scroll-up ctrl+g
amux config set keys.scroll-down alt+PageDown
amux config set keys.scroll-live alt+End
amux config set keys.scroll-half-up f5
amux config set keys.scroll-half-down f6
```

Ctrl+U/Ctrl+D are reserved for pane history by default, including when an agent
is focused. The last two commands move half-page scrolling to F5/F6 and restore
child Ctrl+U line-kill and Ctrl+D EOF; reopen the dashboard to apply. Half-page
actions respect focus: pane history with pane focus, existing rail paging with
rail focus. The same rebindings apply in both places. Pane steps round down
with a one-row minimum. Full-page Alt chords remain global pane actions, and
modals handle their keys first. Pasted text does not invoke history shortcuts.
An existing explicit binding using Ctrl+U or Ctrl+D wins on upgrade: the
corresponding new half-page default is left unbound until that conflict is moved
or the half-page action is explicitly rebound (`amux config ls` shows this).

History is bounded and local to the attached pane; alternate-screen history
records completed synchronized redraws rather than reconstructing an entire
conversation. See [pane scrollback](docs/pane-scrollback.md) for the policy and
[real Codex evidence](docs/evidence/embedded-scroll/README.md) for validation.

`amux daemon restart` stops all hosted processes and, by default, relaunches the
previously live agent sessions with their saved conversations. `AMUX_RESTORE=0`
disables that automatic restore. Editor/terminal tabs reopen when attached.
Claude continues an existing conversation when its hooks reported running work.
Codex App Server mode durably records native goal state: a goal last observed
active resumes as active after a restart or disconnect. Goals the user paused,
and blocked, completed and limited goals, remain stopped; the native UI may
offer to resume them. The first upgrade
from a daemon that did not record goal state cannot reconstruct that intent.
See [restart behavior](docs/sandbox-config.md#macos-certificate-trust-and-restarting-a-session).

**macOS note:** the `Alt+…` bindings require the terminal to send Option as
ESC-prefixed Meta. With iTerm2's default profile (Option key = "Normal"),
`Option+l` types `¬` instead — inside or outside tmux — and the hotkeys never
fire. Fix: iTerm2 → Settings → Profiles → Keys → General → set "Left Option
(⌥) key" to "Esc+". In Terminal.app, enable Settings → Profiles → Keyboard →
"Use Option as Meta key". `amux doctor` flags this when it can detect it.

The global chords (the Alt ones — they work even while the agent is focused) are
rebindable via `amux config`; the defaults live in `~/.config/gwyn/config.json`
under `"keys"`:

```sh
amux config ls                          # every binding + which are custom
amux config set keys.focus-rail ctrl+g  # rebind (opt+/option+/meta+ = alt+)
amux config unset keys.focus-rail       # back to the default
```

A global chord must carry `ctrl` or `alt` (or be an f-key) — an unmodified key
would be swallowed before it reaches the focused agent. Reopen the dashboard to
apply changes.

### Rail states, color and plain terminals

Every session state has its own shape and its own word, so the rail never
depends on color:

| Glyph | State | Meaning | Color |
|---|---|---|---|
| `◆` | `waiting` | blocked on you (a prompt, a permission) | yellow; the word is a yellow chip with dark text |
| `◐` | `running` | a turn is in flight | blue |
| `●` | `ready` | turn finished or freshly launched | green |
| `○` | `idle` | no live process | dim |
| `◌` | `unknown` | live, but no state reported yet | neutral |

Yellow is reserved for attention and blue for running and keyboard focus (the
focused pane's border, the `▌` beside the open session). The selected row is
bold on a graphite fill with a `▎` leading edge. A workgroup with members
waiting on you says so under its title — `◆ 1 waiting` — even while folded, and
the line above Accounts counts workgroups by their most demanding state
(`◆ 2 waiting  ◐ 1  ● 0`, plus `◌ n` when any are unknown — unknown is never
counted as running). On a narrow rail that line sheds the word, zero categories
and spacing to keep every count whole; if the counts still cannot fit, or the
rail is too short, the line is omitted rather than clipped, and each workgroup
row still shows its own state. Rows keep the daemon's stable creation order;
they do not re-sort on activity.

The chrome adapts to the terminal; the embedded agent pane is the agent's own
output and is never recolored or rewritten.

- **Color depth** follows the terminal: 24-bit, 256 or the 16 ANSI colors. With
  16 colors amux trusts no fill but the attention chip and selects by reverse
  video. `AMUX_COLOR=truecolor|256|16|none` overrides detection.
- **`NO_COLOR`** (any non-empty value) removes color but keeps bold and reverse
  video, which then carry selection, focus and attention.
- **ASCII**: `AMUX_ASCII=1` draws the chrome without Unicode (`!` waiting, `~`
  running, `*` ready, `o` idle, `?` unknown, `>`/`v` folds). It is automatic on
  the Linux console and under a non-UTF-8 locale; `AMUX_ASCII=0` forbids it.
- **Narrow terminals**: below 72 columns the rail narrows from 26 to 18 columns
  and drops its per-row CPU/memory cells, giving the pane the difference.

Captures for each mode are in
[docs/evidence/switchboard-tui](docs/evidence/switchboard-tui/README.md).

## Commands

Help is hierarchical: `amux --help` lists the top-level commands, `amux <command>
[<subcommand>...] --help` details any level (flags, defaults, `amux do` action
fields, examples), and `amux help --all` (also `amux --help --all`, `-h -a`,
`--all-help`) prints the entire tree as one plain-text page — the form to hand an
agent — ending with the table of old spellings. The tree lives in
`cmd/amux/helptree.go`; every view, and the top-level dispatch, comes from it.

Plain verbs cover everyday work; a few nouns cover occasional management:

```
amux                        # open the dashboard (native TUI)
amux new ["task"]           # start a workgroup (no args: the create form)
amux ls [--all] [--json]    # workgroups and agents (state, PRs)
amux top [--mem] [-n 3]     # cached session CPU and RSS on Linux and macOS
amux open <id>              # open the dashboard on a workgroup or agent
amux send <id> "text"       # message an agent or workgroup (queued if busy; --now / --stop)
amux add <wg> "task"        # add an agent to a workgroup
amux archive <id>           # finish a workgroup (refuses while PRs are open)

amux inbox [ls|answer|dismiss|ack]          # questions and follow-ups waiting for you
amux repo add|ls|rm|set|grant               # tracked repos; an agent's repos; a workgroup's ceiling
amux device connect|ls|revoke|status|enable # phones and browsers that reach this machine directly
amux cloud connect|status|disconnect        # reach this machine through Harness cloud
amux harness ls|install|update|login        # Claude Code / Codex installs and logins
amux config | daemon | doctor | update | version | help
```

Less frequent: `amux rename`, `unarchive`, `rm`, `move`, `recreate`, `top`,
`refresh`, `licenses`. Agents use `amux agent ...` about themselves (`amux help
agent`); scripts use `amux do <action>` (`amux help api`).

- `amux new "task"` hands the task to a new workgroup's coordinator, which starts
  the member agents it needs. `--repo` limits the workgroup (and seeds a first
  member); detailed options (`--harness`, `--model`, `--coordinator-model`,
  `--interactive`) are on `amux new --help`.
- `archive`, `rm` (and `amux agent done`) refuse while the session's
  `amux/<broker>/<wg>-<member>*` branches still head an open PR; finish or close it,
  or pass `--force` (host). If gh is unavailable or errors, the check is skipped
  with a warning.
- Old spellings (`amux status`, `amux workgroup ...`, `amux queue`, `amux direct
  ...`, `amux provide`, `amux auth`, `amux sandbox`, `-f agent=`) keep working;
  on a terminal they print the new spelling on stderr.

Version compatibility is based on the CLI↔daemon protocol and the
daemon↔database schema, not equality of release strings. See
[Versioning and compatibility](docs/versioning.md).

### Providing this machine as remote compute (your personal compute pool)

Provider mode (`docs/remote-provider.md`) dials *out* to a remote orchestrator
over TLS and serves agent panes to it. With Harness as the orchestrator, work is
scheduled onto **compute pools**, and a machine registration owned by your
account *is* one: a personal pool of kind `machine` whose pool id is the
`providerId` Harness assigns (`amux doctor` prints it). People can also group
their own machines into a provider pool, and organizations have pools of their
own; both live on Harness, and amux neither creates nor names them. A
registration with no owner is not a pool. See
[Compute pools and machines](docs/remote-provider.md#compute-pools-and-machines).
Capabilities are opt-in: `--publish-sessions` shares inventory and allows session
control; `--read-only-sessions` disables that control; `--runtime-events` also
shares transcripts. `--allow-compute` separately permits arbitrary remote
process execution as your host user. Session control can start agents and submit
work even when compute is disabled. Trust the remote operator with each enabled
capability. See the [provider trust model](docs/remote-provider.md#trust-model--read-this-first).

For registration without publishing sessions or enabling compute:

```sh
mkdir -p ~/.config/amux
(umask 077; touch ~/.config/gwyn/provider.token)  # preserves existing contents
chmod 600 ~/.config/gwyn/provider.token
# Save the orchestrator-issued token in this file; do not overwrite an existing token.
# Keep the token itself out of shell history.
amux cloud connect --orchestrator orch.example.com:7443 \
                     --token-file ~/.config/gwyn/provider.token --name laptop \
                     --allow-compute=false --publish-sessions=false \
                     --runtime-events=false --read-only-sessions=false
amux doctor   # Provider: config, token mode, service state, last heartbeat
```

`amux cloud connect` writes `~/.config/gwyn/provider.toml` and a user service — a systemd
user unit on Linux/WSL2, a launchd agent on macOS — that runs a bare
`amux cloud run` from that config. The bearer token never enters the config file or
the command line: it stays in the 0600 file the config points at, so rotating it
is one write. On Linux/WSL2 run `loginctl enable-linger $USER` so the service
outlives your terminal; install and doctor both remind you. `amux cloud
disconnect` reverses it.

To run it in the foreground instead, hand `amux cloud run` the address itself.
Flags read the same before or after it:

```sh
amux cloud run orch.example.com:7443 --token-file ~/.config/gwyn/provider.token \
             --ca private-ca.pem --label zone=home --publish-sessions
amux cloud run --token-file ~/.config/gwyn/provider.token --ca private-ca.pem \
             --label zone=home --publish-sessions orch.example.com:7443
```

The token is never taken from argv — it lives in the file `--token-file` names
(mode 0600), or `$AMUX_PROVIDER_TOKEN`.

At registration, the provider verifies its installed agent CLIs with
`--version` and advertises the resulting harness names and versions to the
orchestrator. By default it discovers every supported local harness (Claude,
Codex, and Hermes when installed). Use `--harness claude` or repeated
`--harness` flags to restrict that list; `--harness auto` restores discovery.
The local provider uses the physical machine's existing harness credentials and
reports the `machine` identity mode — a credential source, unrelated to the pool
kind. It does not inspect or send account identity.

### Scripting the daemon: `amux do`

`amux do` is the command-line entrypoint to the daemon's control API — the same
action dispatch the rail and native TUI drive. It talks to the daemon over its
socket (single writer, automatic re-poll) rather than opening the store directly,
so scripts stay consistent with the live UI. The positional `[id]`/`[kind]` form
is kept for back-compat; flags reach the rest of the action. An unknown action
answers with the full list of valid ones:

```
--target, -t <root>   destination workgroup id (for "move")
--field, -f key=val   form field, repeatable (add-agent, new-workgroup, …)
```

```
amux do start <id>
amux do rename <id> -f name="api spike"
amux do move <id> --target <root>          # omit --target to make a new workgroup
amux do archive <id>
amux do add-agent <root> -f repos=api,web -f prompt="port the auth flow"
amux do new-workgroup -f name=infra -f repos=infra -f prompt="upgrade CI"
amux do add-repo -f source=OWNER/REPO
```

### Resource sampling on macOS

The host daemon samples CPU and RSS with `ps` and reads working directories
with `lsof`. If that lookup times out, a stored session attribution can survive
for less than ten seconds from the last successful observation. Reuse requires
matching kernel process start time, executable name and unchanged owner bindings.
A successful lookup replaces prior evidence. A missing or changed process,
changed ownership or unavailable identity prevents reuse. The fallback retains
neither paths nor command arguments. Processes without direct evidence can
still inherit their parent’s attribution.

## Platform support

Targets: **native macOS and Linux/WSL2**, on arm64 and amd64. Native Windows is
not supported; use WSL2. The native TUI hosts panes over PTYs and needs no tmux.

| Capability | macOS | Linux / WSL2 |
| --- | --- | --- |
| Agent, editor, terminal, TUI and client/server | Native Unix implementation | Native Unix implementation |
| Filesystem isolation | Seatbelt via `/usr/bin/sandbox-exec` | bubblewrap ≥ 0.12.0, usable user/PID namespaces |
| Process isolation | Seatbelt limits inspection and signals | Private PID namespace and `/proc` |
| Worktrees, private Git metadata, shared read-only object pool | Supported | Supported |
| Claude, Codex PTY, Codex App Server | amux OS sandbox; harness approval controls retained | amux namespace plus harness command sandbox |
| Provider service | launchd | systemd user service |

Missing or disabled isolation is an error; protected panes never fall back to
unrestricted host execution. Docker sockets, WSL host drives, and sibling
sessions are not available in protected panes. IP networking remains shared.
Protected WSL sessions omit Windows drives and interop paths, so `wslview` and a
Windows `.exe` are not agent-side browser solutions. Protected macOS sessions
deny LaunchServices and `lsopen` rather than granting a URL-unsafe host opener.
Run `amux harness login` / `amux harness login codex` in a host terminal and copy any
printed authorization URL into the host browser. Already enrolled sessions keep
their selected model identity. Claude receives its scoped central credential;
general Keychain access remains blocked. GitHub CLI and Git HTTPS authentication
continue through the broker for the host's active GitHub account in every
harness. Codex continues to receive its scoped central account credential.
Session settings and conversation histories remain private.

### Validation

The macOS suite exercises the real Seatbelt boundary, signed CLI mailbox,
credential rotation, denied peer/host access, inherited descriptors, Unix sockets,
and Git object access. Real Claude Bash, interactive Codex and Codex App Server
acceptance tests use local deterministic providers without paid model calls.
CI includes macOS runtime checks and the existing Linux bubblewrap/nested-harness
checks. `make cross` builds all four OS/architecture combinations. Cross-building
alone does not verify runtime behavior on each CPU or a live remote provider.

See [sandbox configuration](docs/sandbox-config.md),
[agent CLI access](docs/agent-cli-sandbox.md), and the
[validation record](docs/agent-cli-validation.md) for boundaries and reproduction.

## Install

Requires Git and a supported isolation backend: macOS
`/usr/bin/sandbox-exec`, or Linux/WSL2 `bwrap` ≥ 0.12.0 with usable user/PID
namespaces. Install and authenticate at least one supported harness (Claude Code
or Codex) in a normal host terminal first. `gh` is needed for GitHub discovery
and authentication; the editor tab uses `nvim` unless `AMUX_EDITOR` is set.
Run `amux doctor` to check local dependencies.

### From a release (recommended)

Every push to `master` that passes CI is published as a GitHub Release
(`v0.1.<n>`, macOS/Linux × amd64/arm64, with SHA256SUMS). The installer
downloads the latest one, verifies its checksum and installs
`~/.local/bin/amux` plus the shell shim:

```sh
curl -fsSL https://raw.githubusercontent.com/Kchymet/agent-multiplexer/master/scripts/install.sh | sh
export PATH="$HOME/.local/bin:$PATH"
amux doctor
amux repo add OWNER/REPO       # replace with a repo you can access
amux                         # select a repo and press a to create an agent
```

amux then keeps itself current: the daemon checks for a new release every few
hours and installs it. A daemon restart stops the agents it hosts, so the
daemon only restarts into a new release once no agents are running; until then
`amux version`, `amux doctor` and `amux ls` report the update as pending.
`amux update` installs the latest release on demand (`--check` only reports).
Opt out with `amux config set update.auto off` or `AMUX_NO_AUTO_UPDATE=1`. See
[upgrading](docs/versioning.md#upgrading) for the details.

### From source

Requires Go **1.26.12 or a newer patched release**.

```sh
git clone https://github.com/Kchymet/agent-multiplexer.git
cd agent-multiplexer
make install
export PATH="$HOME/.local/bin:$PATH"
amux doctor
amux repo add OWNER/REPO       # replace with a repo you can access
amux                         # select a repo and press a to create an agent
```

Builds `~/.local/bin/amux`. Run `amux` from a normal terminal to launch the TUI —
that is the standard way to invoke it. A checkout build reports a development
version (`0.1.<n>-dev+<sha>`, `.dirty` with local edits) and is never replaced
automatically; `amux update --force` switches it to the latest release, after
which it updates itself.

The supported `make build` / `make install` artifact path uses the exact Go
version declared by `go.mod`, `CGO_ENABLED=0`, and no custom build tags. Those
inputs are also used to generate the embedded dependency notices, and the build
verifies its recorded toolchain and linked modules against that bundle. A
custom toolchain, `GOFLAGS`, tags, or CGO configuration is a separate artifact
configuration: build it directly and regenerate/review its notice inventory
rather than treating the checked-in bundle as exact provenance for it.

Use the latest patch of a supported Go release. The module's minimum version
excludes known vulnerable older toolchains; with `GOTOOLCHAIN=auto`, Go can
download the required toolchain. `GOTOOLCHAIN=local` requires installing it
yourself. Go's standard library is compiled into amux: upgrading Go alone does
not patch an existing amux binary. For an existing checkout:

```sh
git pull --ff-only
make install
amux daemon restart          # interrupts hosted processes; reloads the new binary
```

Quit and reopen existing dashboards to load their new CLI code. If a busy daemon
outlasts the restart command's shutdown timeout, allow shutdown to finish, then
run `amux daemon start`. See [upgrade boundaries](docs/namespace-rollout.md)
before migrating a legacy session layout. Removing the executable with
`make uninstall` preserves session data; stop the daemon and uninstall an
optional provider service first if you want those processes stopped too.

Auto-launching amux on terminal open is optional and off by default. If you want
it, opt in by sourcing the shim (`scripts/amux.sh`) from your shell rc; set
`AMUX_SKIP=1` in any shell to bypass it.

### Codex App Server control

Central Codex auth delivers credentials through the supervised App Server, so
every Codex session runs under it; a saved or environment `codex.control pty` is
reported and overridden. Changes to `codex.control` require an
operator-controlled `amux daemon restart`, which stops hosted agents; they do not
change routing in a running daemon. `amux doctor` compares saved
config, the shell override, and the running daemon's reported selection. See the
[operator enable/restart/rollback sequence and override precedence](docs/codex-app-server-supervision.md#opt-in-and-fallback).

### Goal auto-resume

A workgroup coordinator's goal survives restarts: when its runtime comes back
(`amux do restart`, `amux do start`, or the daemon relaunching its live set after
its own restart) a goal that was still active, or waiting on a background
wake-up, is continued without a user turn. Codex coordinators get this from the
App Server's native goal; for Claude coordinators the daemon reads the goal file
and relaunches with a continuation. Paused, complete, blocked, input-waiting and
budget-limited goals are never resumed automatically. `amux config set
goal.auto_resume off` turns the Claude-side continuation off (default on; applied
at daemon start). See [goal mode](docs/default-sessions.md#goal-mode).

### PR watch

The daemon tracks the GitHub PRs each workgroup member owns (head branch
`amux/<broker>/<wg>-<member>[-suffix]`; see [branch names](docs/branches.md)) with the host's `gh` login, one `gh pr list` per
repository every 3 minutes (`AMUX_PR_POLL_INTERVAL`, `off` to disable). Members'
rows in `amux ls --json` carry a `prs` list, every change is a `pr_state`
event in `amux agent events <member>`, and a meaningful transition (CI red, CI
green after red, merge conflict, review, merged, closed, draft → ready) wakes
the coordinator with one short de-duplicated prompt once it is idle. A goal
coordinator's status shows its goal status (`goal waiting`, `goal active`, …).
See [PR watch](docs/pr-watch.md).

## Roadmap

- **Thin-client TUI** — migrate the native TUI onto `muxclient` so the default app
  is a client of `amux serve` (vterm fed by the server, keystrokes forwarded), and
  it can attach to remote servers.
- **Linear** — currently the issue URL is woven into the agent's prompt; a real
  Linear API/sync is a follow-up.
- **Additional harnesses** — Claude Code and Codex have full integrations. Hermes
  can be discovered/launched but has no managed config, activity hooks or resume
  integration; it does not have feature parity.
- Upstream pulls into the bare-clone store; per-repo branch selection.

See [Gwyn rename compatibility](docs/rename-gwyn.md) for existing installation paths and aliases.
