# Sandbox configuration: templates, private copies, and the feedback loop

Every amux agent runs its harness — Claude Code or Codex — inside a macOS Seatbelt or Linux/WSL2 bubblewrap
scope confined to the agent's own directory. This document describes how the
harness's *configuration* reaches that scope, why it is a copy rather than a
mount, and how an agent's edits to its configuration come back to amux.

## The model

- **Template.** Your own harness config dir — `~/.claude` (plus `~/.claude.json`)
  for Claude Code, `$CODEX_HOME` for Codex — is the template. amux never mounts it
  into a sandbox and never edits it on an agent's behalf.
- **Private copy.** When an agent is created (and again at every launch, if it is
  missing), amux seeds a copy of the template's *configuration* under the agent's
  dir: `<agent dir>/.amux/claude` or `<agent dir>/.amux/codex`. The harness is
  pointed at the copy with `CLAUDE_CONFIG_DIR` / `CODEX_HOME`, set for every pane
  of the agent — so `claude` typed in the agent's terminal tab uses it too. The
  copy is inside the one directory the scope already binds read-write, so it
  needs no mount of its own, and it is deleted with the agent.
- **The agent may edit its copy.** Settings, memory (`CLAUDE.md`), commands,
  skills, MCP servers, plugins — it is the agent's own configuration. What the
  agent does there stays there until you say otherwise.
  Config can contain inline credentials, including MCP tokens. Template copying
  does not scrub these; review what you place in the host template and what you
  promote back. Hooks, plugins and shell/editor configuration are executable
  inputs, not just preferences. See [Security](../SECURITY.md).
- **Central authentication by default.** Log in once on the host with
  `amux harness login` (Claude) and `amux harness login codex`. The daemon keeps each
  central credential outside every sandbox and delivers only a session
  credential to authorized sessions. No session receives a refresh token, the
  host harness login, or another session's credential. See
  [Central authentication](#central-authentication).
- **Every workload follows central auth.** The older `claude.auth` /
  `codex.auth` methods (`host`, `shared`, `environment`) are retired and were
  migrated once to central (see [Retired legacy modes](#retired-legacy-modes)).
  An API key is a central login too (`amux harness login <claude|codex> --api-key`).
  Codex MCP OAuth credentials keep their existing sharing: a hard link, because
  Codex requires a regular file when writing refreshed tokens.

### Central authentication

Central mode is the default for both harnesses. Run the logins from a host
terminal or the trusted amux console terminal; ordinary agent sessions are denied. The amux TUI supports
protected login and explicit new-workload selection; web Accounts only shows status and limits. See [machine accounts v1](machine-accounts.md)
for persisted workload bindings, replacement behavior and the remote grant setup.

#### Claude: one `setup-token` for every session

```sh
amux harness login            # runs `claude setup-token`, then asks for the token
amux harness login --token-stdin < token.txt
amux harness auth status           # selected profile, safe identity and limits
amux harness auth restart [--force]
```

`amux harness login` runs Claude Code's documented
[`claude setup-token`](https://code.claude.com/docs/en/authentication.md#generate-a-long-lived-token)
browser flow. Claude prints the token to the terminal and does not save it, so
amux asks you to paste it with terminal echo disabled (`--token-stdin` reads it
from standard input instead). The token is stored at
`<amux data>/auth/central/claude/credential.json` (normally under
`~/.local/share/amux`), mode 0600 in a 0700 directory, written atomically under
a lock. No pane mounts the auth root. Account status never returns the token.

Per Claude's documentation, a setup-token is a one-year OAuth token for a Pro,
Max, Team or Enterprise plan. It can only make model requests, so central
sessions cannot establish Remote Control sessions, fetch claude.ai connectors
or use Claude in Chrome. Locally configured MCP servers still work. Those
account features are not available in sessions.

**Delivery.** A Claude agent pane runs amux's launcher inside the protected
payload trampoline, after inherited descriptors are marked close-on-exec. The
launcher asks the daemon for the credential over the session's signed mailbox.
The daemon serves the request only if all of these hold:

- the signed principal is a live, unarchived Claude session;
- the request carries the pane's daemon-allocated process launch, and the
  central profile's delivery epoch is current (see
  [next process launch](machine-accounts.md#defaults-and-existing-workloads));
- no configuration selects another method (below).

It authorizes again after reading the store. The launcher then execs Claude with
the documented `CLAUDE_CODE_OAUTH_TOKEN` input. The token is never placed in
argv, the sandbox launcher environment, the engine spec, logs or runtime events.
The undocumented `CLAUDE_CODE_OAUTH_TOKEN_FILE_DESCRIPTOR` is not used.

The mailbox response is the credential transport. It is a signed regular file in
that session's own mailbox, readable only by that session. Like every mailbox
response, it is pruned after 60 seconds, and it can remain longer if the daemon
stops before pruning it. amux does not claim the token never touches disk.

**Scope.** The grant is per session, not per pane: every process in the session
shares the signed principal and can request the token, and Claude's own child
processes inherit its environment. A session can therefore read and use its
inference token. It cannot obtain a refresh token, the host login, or any other
credential. An archived or revoked session is refused. amux cannot revoke a
token it has already delivered.

Only agent panes are credentialed. A `claude` started by hand in a terminal or
editor tab gets no amux credential and no host credential store; `/login`
there creates a login private to that session's config copy.

**Renewal is not automatic refresh.** A setup-token has no refresh token. Run
`amux harness login` again before it expires to reissue it. The new token gets the
next generation, which every workload receives at its next process launch
without any rebind (see
[next process launch](machine-accounts.md#defaults-and-existing-workloads)).
Claude reads `CLAUDE_CODE_OAUTH_TOKEN` once per process, so a running agent keeps
its old token until it restarts (`amux harness auth restart` restarts idle Claude agents). amux records when it
stored the token, not an expiry: it cannot read one from the opaque token.
Reissuing does not revoke the previous token. It stays valid until it expires
or is revoked through your Claude account.

**Conflicting configuration fails closed.** Claude ranks cloud providers,
`ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_API_KEY` and `apiKeyHelper` above
`CLAUDE_CODE_OAUTH_TOKEN`, and `ANTHROPIC_BASE_URL` would send the token to
another endpoint
([precedence](https://code.claude.com/docs/en/authentication.md#authentication-precedence)).
In central mode a launch is refused, and the daemon will not deliver, if either
of these is set:

- an inherited `ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_BASE_URL`,
  `CLAUDE_CODE_OAUTH_TOKEN` or `CLAUDE_CODE_USE_BEDROCK|VERTEX|FOUNDRY`;
- an `apiKeyHelper` or one of those `env` keys in the agent's user settings, the
  project settings (`.claude/settings.json`, `.claude/settings.local.json`) in
  the session root, or the managed settings.

The error names the setting, never its value. Remove the setting; for an API
key use `amux harness login claude --api-key`. Cloud providers, `apiKeyHelper` and
gateways are not supported for sessions.

**Migration.** Workloads that used an older method were migrated to central
automatically (see [Retired legacy modes](#retired-legacy-modes)). Until the
first central login, a Claude agent pane refuses to start with
`run amux harness login claude`. A credential symlink left from the retired host
mode in an agent's private config copy is unlinked without being followed, so
nothing is written through to the host file. A private credential that is a
regular file, the retired shared store and the host login are never deleted.
The macOS Keychain broker refuses all Claude operations. Claude stores MCP OAuth
credentials with its login, so an MCP server that needs OAuth must be
authenticated inside the session.

#### Codex: a daemon-owned ChatGPT login

```sh
amux harness login codex   # prints a browser URL; Ctrl-C cancels
amux harness auth status codex  # mode, account email/plan, login state
```

The daemon owns the one central Codex home, `<amux data>/auth/codex` (mode 0700,
never mounted), through a host-only `codex app-server` that is never sandboxed.
A cross-process lock keeps any second owner out. The CLI only starts the
daemon's login and shows its URL.

Central Codex sessions always run under the supervised App Server, whatever
`codex.control` says. Before any thread starts, the supervisor installs the
current ChatGPT access token with `account/login/start` (`chatgptAuthTokens`).
When the App Server reports a 401, it asks for a newer token with
`account/chatgptAuthTokens/refresh`. The daemon checks that the session is a
live Codex session, performs one serialized native refresh on the central home
(`account/read` with `refreshToken: true`), and returns only the new access
token, account id and plan. Concurrent 401s share one refresh, and a refresh
that would switch the session's ChatGPT account is refused.

All native operations on the central home are serialized. New credential delivery
is fenced while a machine login ceremony is pending. A session's refresh is bounded at
8 seconds, inside the App Server's own wait. If a login holds the native server
longer than that, the refresh fails and the session sees an authentication
error for that request. Requests made after the login finishes use the current
token again only when the bound native account matches. Cancellation restores
the prior ready credential after the native writer has stopped.

A session's `config.toml` is its own editable copy, so a central App Server
pins `chatgpt_base_url` to the official ChatGPT backend, `model_provider` to
`openai`, and `openai_base_url` to empty, all with highest-precedence `-c`
overrides. A `config.toml` edit, including one made while the session runs,
therefore cannot send the central token to another server. Custom providers and
endpoints are not supported for sessions.

Session homes get no `auth.json`: a legacy link is unlinked without being
followed. Inherited `OPENAI_API_KEY`, `CODEX_API_KEY` and `OPENAI_BASE_URL` are
cleared. MCP credentials keep their existing sharing. A `codex` started by hand
in a terminal tab is not credentialed. A new login, including another account
or an API key, serves each session's next App Server launch; a running process
keeps its account (`amux do restart <id>` applies the new login now).

**Support status.** OpenAI's public App Server documentation lists
`chatgptAuthTokens` as an experimental authentication mode for host
applications that own the user's auth lifecycle. The upstream protocol source
annotates the same fields "UNSTABLE, FOR OPENAI INTERNAL USE ONLY". amux
follows the public documentation. A Codex that rejects the mode fails the
session launch with an upgrade message rather than falling back. This was
checked against Codex 0.153.4 and 0.157.1.

### Retired legacy modes

Older amux versions offered `claude.auth host` / `codex.auth host` (every session
reached the host login, refresh token included), `claude.auth shared` (an older
amux login shared read-write by every session) and `environment` (credentials
from the inherited environment and harness settings). They are retired: every
workload follows central auth, and `amux config set` accepts only `central`.

The account store's one-time version 2 migration moved every existing default
and binding (including dormant, archived and console sessions) to central. It
copies no credential: the host and shared logins hold rotating refresh tokens,
and copying one would fork its refresh chain. Until a harness's first central
login, Accounts and `amux harness auth status` report the migration as pending, and the
next launch of a migrated workload uses the normal central login flow. Running
processes are never stopped by the migration or by login. Old private credential
files, the shared store and the host login are left on disk and no longer used.

Central Codex auth requires App Server control, so a saved or environment
`codex.control pty` is reported and overridden. A Codex conversation last run
under PTY control resumes on the same thread and rollout under the App Server;
its earlier rollout is imported once, in order, into the session's structured
event log, so amux readers keep showing its history.

### GitHub CLI and Git HTTPS credentials

On macOS, every harness and its terminal/editor panes inherit the host's active
GitHub account through the daemon broker. A protected `gh` launcher requests the
token over the signed mailbox and passes it to that command and its children.
The token is not added to the harness environment or copied into an auth file.
The daemon invokes the host's native `gh auth token` for each request, preserving
GitHub CLI's Keychain encoding and active-account selection. Host account switches
take effect on the next command. Only configured hosts and the active account are
available; archived/revoked sessions, account overrides and credential mutations
are rejected. This grants sessions the same GitHub permissions as that account.

`gh api`, repository commands and `gh auth status` use the broker. The protected
Git configuration also routes HTTPS credential lookups through it, including
host configurations whose helpers name an absolute Homebrew `gh` path. Existing
Git identity/settings remain included. GitHub Enterprise host/repository overrides
are supported; token environment overrides explicitly set inside a session retain
GitHub CLI precedence. Run login, logout, refresh and account switching in a host
terminal. `gh auth status` in a session checks only the selected active account.

Use bare `gh` on the session's `PATH`: directly invoking the native binary by its
absolute path bypasses the launcher and cannot read macOS Keychain credentials.
It can still read plaintext tokens stored in the read-only `GH_CONFIG_DIR`.
The broker's active-account checks apply only to requests through the launcher.
Restart existing agent panes and reopen terminal/editor tabs after installing the
broker update so they receive its protected helpers, policy and Git configuration.
Linux/WSL2 retain their existing read-only GitHub configuration sharing.

### Native GitHub stacks

Install `gh extension install github/gh-stack` on the host and reopen panes.
The extension binary lives under GitHub CLI's data directory
(`$XDG_DATA_HOME/gh` or `~/.local/share/gh`), separately from its credentials.
The Linux namespace mounts the executable read-only. On macOS the protected
`gh` launcher uses a private extension directory for `gh stack` with one
read-only executable alias. This keeps other host extensions and manifests
outside the grant. Use `gh stack --help` in the pane to test discovery.
See [Native GitHub stacks](stacked-prs.md) for requirements and recovery.

### Checking a macOS pane

Run `amux agent health` or `amux doctor` **inside the affected pane**.
Both check the current PATH for the session's managed `git` launcher and
`gh` alias. The probe runs only the managed `gh api user --silent` and
reports success, HTTP 401, timeout or another failure without showing the
response. It exits nonzero on failure. A shell alias, an absolute path or
a token override can change what individual commands use. This checks
identity access only. It does not establish repository or push permissions.

Host `amux doctor` checks host authentication and looks for missing session
tools and startup files. It cannot see a running shell's PATH. If the wrappers
are missing or shadowed, save work, run `amux daemon restart` on the host,
reopen affected panes and repeat the check. Restarting can interrupt active
turns. For HTTP 401 also check `gh auth status` in a host terminal.

### macOS shell startup

Claude and Codex panes put the session tools first again after macOS
`path_helper` and user startup files change `PATH`. Agent shells get read-only
access to the individual zsh and Bash startup files, including regular files
reached through symlinks. This makes their contents visible to the agent.
Keep secrets out of those files. Plugin trees and other files sourced by
these scripts need their own existing read grants.

amux forwards zsh startup to the host's `ZDOTDIR` (defaulting to `HOME`) and
noninteractive Bash startup to the host's `BASH_ENV`, using absolute paths or
paths beginning with `~/`, `$HOME/` or `${HOME}/`. It does not evaluate arbitrary
shell expressions in those settings. Changes to `ZDOTDIR` in startup files
are honored for later stages, including the common switch from `~/.zshenv`
to `~/.config/zsh`. Other dynamically chosen directories must already be readable.

Use `bash` on PATH or the pane's Bash `$SHELL`. The launcher keeps native
login processing and `HOME`. For interactive or login `-c` calls it adds
one startup line to the command string to restore PATH and the protected
`BASH_ENV` hook. The original command follows on the next line with its
own positional arguments. For interactive logins without `-c`, restoration
runs at the first prompt unless the profile replaces `PROMPT_COMMAND`.

Explicit nested `/bin/bash` calls bypass the launcher. `/bin/bash -lc` still
uses the hook unless a profile replaces or clears `BASH_ENV`. Interactive
Bash ignores `BASH_ENV` entirely. Restart existing panes to pick up the new
startup files and read permissions.

Startup error handling is tested against Apple's Bash 3.2. With another
Bash version selected, amux sources the user file unconditionally so
`set -e` still stops on a failed command. An explicit nonzero `return`
with `set -e` may also stop startup on those versions.

### macOS certificate trust and restarting a session

The native sandbox blocks general Keychain IPC, which can prevent Codex from
enumerating TLS roots even when its login is available. amux supplies
`SSL_CERT_FILE=/etc/ssl/cert.pem` so Codex can verify HTTPS and WebSocket peers
using macOS's public PEM CA bundle. TLS verification remains enabled.

If the host daemon has `CODEX_CA_CERTIFICATE` or `SSL_CERT_FILE` set, amux keeps
that selection and grants read access to the specific certificate file. Set an
explicit PEM bundle for corporate/private roots; changes made only to the host
Keychain are not exported into the default bundle. Codex gives
`CODEX_CA_CERTIFICATE` precedence over `SSL_CERT_FILE`.

After updating the daemon, use **Alt+r** (then confirm) or
`amux do restart <id>` from the host to restart one Claude/Codex agent with its
saved conversation and current sandbox settings. This interrupts its current
turn. Workgroup coordinators restart independently of their agents, and
terminal/editor tabs remain running. For Codex App Server sessions, both the
supervised server and its attached agent UI are replaced using the saved thread.
The shortcut is configurable as `keys.restart-agent`.

For optional staggered retries and recovery after interruptions, enable
[interrupted work recovery](recovery.md). The following restart behavior
applies by default.

Restarts automatically continue work that was running. Claude Code and Codex
PTY sessions receive a one-time continuation prompt when resuming an existing
conversation with an explicit running hook state. Idle, waiting-for-input and
unknown sessions reopen without submitting work. The creation prompt is not
replayed, and a missing transcript never receives an interrupted-work prompt.
Claude supplies this state through its hooks; Codex's App Server mode
uses the native state described below. Legacy Codex PTY mode has no built-in
running hook, so it reopens without automatic submission unless one is reported.
Enable native Codex goal tracking with `amux config set codex.control app-server`,
then restart the daemon to apply it.

A Claude workgroup coordinator runs in goal mode through amux's hooks, and its
goal file is the record a restart decides from: a goal that was `active`, or
`waiting` on a background wake-up, is relaunched with a goal-aware continuation
even when the coordinator was idle between turns, because the wake-up died with
the runtime. Paused, complete, blocked, input-waiting and budget-limited goals
are left to the user. `amux config set goal.auto_resume off` disables this
(daemon restart required). See
[goal mode](default-sessions.md#claude-coordinators-goal-mode-through-amuxs-hooks).

For supervised Codex sessions, amux durably records whether the native goal
was last observed active, so a previously active goal resumes as active after a
daemon restart, an agent restart or a disconnect — even if a client paused it
while amux was not watching — preserving its objective, token budget and usage.
A goal the user paused while amux was watching stays paused;
blocked, completed and budget/usage-limited goals are never reactivated. Codex
continues already-active goals itself, avoiding an extra model turn from amux.
An ordinary running turn without a native goal receives the continuation prompt.

The same behavior applies to `amux daemon restart`: its restore journal records
work state as well as running processes, including headless Codex supervisors.
Each saved session restores individually, so an archived workgroup member cannot
prevent its coordinator or siblings from restarting. Reopening or reconnecting
a dashboard does not submit continuation work.

An upgrade from an older daemon or PTY mode may have no saved native goal intent.
The new daemon cannot infer whether a stopped goal was running or deliberately
paused before that transition. It leaves the goal's stored status intact; the
native UI can still ask to resume it. A `blocked` goal is also left stopped.
Future restarts use the state observed by the upgraded daemon.

### Git writes from Codex

Each newly-created agent repository is a genuine Git linked worktree. Its small
common directory is private under the session and holds that session's writable
refs, config, hooks, objects, logs, index, and worktree administration. Large
base objects are read through a daemon-built immutable pool containing only the
authoritative remote default branch's reachable closure. The legacy shared bare
cache is never a pool source.

Pool generations are append-only. An unchanged upstream reuses its existing
generation; session creation accepts a current record for at most 30 seconds
before checking the remote again. A normal fast-forward fetches only its delta
into a new generation while Git sees the retained predecessor closure through a
process-scoped flat object list. Published pool generations contain no recursive
alternate files, so ordinary update counts cannot hit Git's alternate-depth
limit; existing packs are neither copied nor repacked. Source/default-branch
changes and non-fast-forward updates start a new root lineage, while a rollback
to a cached base selects only that base's prior authorized lineage. Old
generations remain for sessions already pinned to them. Session creation itself
transfers zero object payload and duplicates zero base-pack bytes: it initializes
only private metadata, lists the selected generation closure as flat alternates,
and checks out the assigned linked worktree.

The pane namespace consumes daemon-authoritative GitObjectMount values and binds
each exact generation objects directory read-only. It never binds a pool parent,
pool refs/config/hooks, the legacy cache, another session's common directory, or
the broad amux data/state roots. Objects readable through an explicit network
fetch with shared upstream credentials remain outside this filesystem boundary.

Worktree and private-common publication uses anchored renames from the
StateDir()/git-staging directory into session storage. State-directory staging
and session storage must be on the same filesystem. In particular, a custom
XDG_DATA_HOME that moves session storage onto another filesystem is unsupported.
EXDEV fails closed without copying or rewriting a live checkout.

The authoritative remote remains origin, so status/add/commit/stash/rebase,
fetch, push -u, pull, gh, editors, and hooks use normal Git behavior. Before the
assigned branch exists remotely, plain fetch follows only remote HEAD into
FETCH_HEAD; after push -u, pull follows the exact upstream without a wildcard
sibling refspec. Host lifecycle code never runs Git against the
session-writable common directory after publication. Deletion and validation
use a daemon-private typed layout record plus anchored filesystem operations, so
session config, fsmonitor, hooks, credential helpers, upload-pack settings,
includes, external commands, and alternate edits cannot influence host Git.

Network HTTPS/SSH sources are the confidentiality-supported pool inputs.
Filesystem and file: sources require the explicit
AMUX_GIT_TRUST_LOCAL_SOURCE=1 host acknowledgement and are safe only when no
session can write the source; repository-side upload-pack configuration is part
of that trust decision. They must not be described as confidential, and a
legacy amux bare cache is never eligible. Automatic submodule initialization is
not performed. Network submodules may be initialized normally into the
session-private common directory, subject to their own remote credentials;
local/shared submodule caches and relative local URLs have no isolation claim.

Legacy sessions created as linked worktrees are **not migrated automatically**.
After relaunch, amux refuses them explicitly instead of restoring writable access
to their shared bare Git common directory. Preserve the session's conversation
and inspect all dirty, staged, untracked, rebase and submodule state from the
host before recreating or using a future host-authorized migration tool. Already
running legacy mount namespaces keep their old writable-cache access until they
exit; installing a new binary cannot change an existing namespace.

An already-running session's sandbox policy is not changed by rebuilding the
binary. Relaunching a legacy shared-common worktree reaches the explicit refusal
above. Private full clones briefly created by the superseded #133 design remain
usable and isolated but are retained compatibility state, not the new creation
or migration path.

### What is configuration, what is state

The seed copies configuration and leaves per-machine state behind, so each copy
starts with an empty transcript tree, history, and caches:

| harness | copied (config) | not copied (state) | shared (auth) |
|---------|-----------------|--------------------|---------------|
| claude  | `settings.json`, `settings.local.json`, `CLAUDE.md`, `keybindings.json`, `statusline-command.sh`, `commands/`, `skills/`, `agents/`, `hooks/`, `output-styles/`, `plugins/`, `.claude.json` (minus its per-project trust table) | `projects/`, `history.jsonl`, `sessions/`, `session-env/`, `shell-snapshots/`, `file-history/`, caches, `statsig/`, `todos/` | host Keychain through the scoped daemon broker on macOS; host `.credentials.json` on Linux/WSL2; optional separate account after `amux harness login` |
| codex   | `config.toml` (copied by default; generated from an allowlist with `codex.generated_config` on: see below), `AGENTS.md`, `prompts/`, `skills/`, `rules/` | `sessions/`, `history.jsonl`, `log/`, `memories/` | `auth.json`, `.credentials.json` (MCP OAuth), `mcp-oauth-locks/` |

### Agent config.toml

**Off by default.** Unless you turn on `codex.generated_config`, a Codex
agent's `config.toml` is a verbatim copy of yours, seeded when the agent is
created, like every other templated file. Everything in your config reaches the
agent, host integrations included. Turn the generated config on with:

```sh
amux config set codex.generated_config on
```

amux re-reads the switch at every seed, reset, launch and promote, so you do
not need to restart the daemon for the switch itself. The daemon must be
running an amux build that has the setting; after installing one, run
`amux daemon restart`. That stops the hosted agents. A running Codex keeps the
config it loaded at startup, so relaunch each Codex agent that is running when
you turn the switch on, for example with `amux recreate <id>`. Stopped or
archived Codex agents get the generated file at their next start.
`amux doctor` lists the agents that still need it. `amux config unset
codex.generated_config` (or `set … off`) restores the legacy copy: launches
stop regenerating, and `amux harness sandbox reset <id> config.toml` re-copies
your config verbatim.

With the switch on, a Codex agent's `config.toml` is **generated**, not copied
from yours. Your own config accumulates host integrations that must not reach an agent: a
`notify` hook that forwards every turn to a desktop app (and from there to your
phone), a `[desktop]` section, computer-use and browser plugins that drive your
desktop, plugin marketplaces, MCP servers bundled with desktop apps, and
`[projects]` trust for your own directories. amux takes only these root-level
inference settings from your config, each validated for type and shape
(a wrong type or an unknown value is dropped, not passed through). Your config
is decoded as TOML, so every spelling of a key counts; a file that does not
decode contributes nothing:

| key | accepted |
|-----|----------|
| `model`, `service_tier` | a single-line string identifier (`[A-Za-z0-9._:/+@-]`, at most 128 characters) |
| `model_reasoning_effort` | `none`, `minimal`, `low`, `medium`, `high`, `xhigh` |
| `model_reasoning_summary` | `auto`, `concise`, `detailed`, `none` |
| `model_verbosity` | `low`, `medium`, `high` |
| `model_context_window`, `model_auto_compact_token_limit` | a positive integer |

Everything else is dropped, including `notify`, `[desktop]`, `[plugins.*]`,
`[marketplaces.*]`, every `[mcp_servers.*]`, `[projects.*]`, `[notice]`,
`[features]`, `[profiles]`, provider and endpoint keys, and any key a future
Codex release adds. amux's own launch settings (approvals, sandbox, endpoint
pins, update check, goals) are `-c` overrides on the command line. The one
table amux writes into the file is the `[projects."<launch dir>"]` trust entry for
the agent's own launch directory. Codex's `-c` splits keys on every `.`, and agent
paths contain `.local` and `.amux`, so that entry cannot be passed on the
command line.

The file is a deterministic function of your config and the launch directory.
It is rewritten at **every launch**, so an agent whose home was seeded by an
older amux (a verbatim copy) is repaired when it next starts, and anything
written into the copy meanwhile (by the agent or by Codex) is discarded.
`amux harness sandbox reset <id> config.toml` regenerates it too, and
`amux harness sandbox promote` refuses it: the copy is a subset of your config
and must never overwrite it. This protection holds after you turn the switch
off: promote refuses any agent copy that starts with amux's generated-file
header, so a file generated earlier can never replace your config.

`amux doctor` always runs the check, whatever the switch says. It lists any
Codex agent home whose `config.toml` still carries `notify`, computer use,
`[desktop]`, plugins, marketplaces or MCP servers. With the switch on, the
remedy is to restart that agent. With it off, doctor shows the `amux config
set codex.generated_config on` command first.

### MCP inheritance

Claude agents inherit user-level `mcpServers` from `.claude.json`. By default
(`codex.generated_config` off) Codex agents inherit `[mcp_servers.*]` from your
`config.toml`, including server URLs, commands, environment settings and tool
policies. With `codex.generated_config` on, **Codex agents inherit no MCP
servers** (see above). amux does not translate MCP definitions between
harnesses.

*Proposal (not implemented):* if an agent legitimately needs one of your Codex
MCP servers, a future amux setting could name the servers to carry over, for
example `amux config set codex.mcp_servers linear`. The list would default to
empty, copy only the named `[mcp_servers.<name>]` tables and their subtables,
and `amux doctor` would list what is opted in. Until then, no user MCP server
reaches a Codex agent.

amux shares Codex MCP OAuth credentials with agent homes in both modes. With
the generated config on, no user MCP server is inherited, so agents do not use
those credentials.
For Codex MCP servers authenticated with OAuth, such as Linear, the file-backed
login lives in `$CODEX_HOME/.credentials.json`, separately from the account
login in `auth.json`. amux shares this file and the `mcp-oauth-locks/` directory,
so token refreshes use the same credentials and locks as the user's Codex.
The credential hard link requires the template and agent home to be on the same
filesystem; amux reports a seeding error if it cannot create the link. OS keyring
credentials continue to depend on Codex's configured backend and its availability
inside the sandbox; amux does not export keyring secrets into files.

For Codex and legacy Claude auth, missing shared credential links are added at the next launch, including for
existing agents and logins completed after an agent was created. Existing config
edits and private credential files are preserved. By default, to update an
existing Codex agent's MCP definitions, use
`amux harness sandbox reset <id> config.toml` (this resets the whole config
file), then relaunch. With `codex.generated_config` on, the file is
regenerated at every launch instead (see [Agent config.toml](#agent-configtoml)).
For a detached MCP credential, use
`amux harness sandbox reset <id> .credentials.json`, then relaunch the agent.
Existing private lock directories are overlaid with the shared directory inside
the sandbox. When running with the amux sandbox disabled, an existing private
lock directory must be reconciled before concurrent OAuth refreshes can share
locks; newly seeded homes link to the shared lock directory directly.

Two files get a small transform on the way in. `settings.json` has absolute
references to the template dir rewritten to the copy, so a status-line script or
hook command under `~/.claude` runs the copy's file inside the scope (where
`~/.claude` does not exist). `.claude.json` is copied without its `projects` table
(your trust and history for your own directories); amux trusts the agent's own dir
in the copy at launch.

Your Claude `settings.json` also flows down to **existing** agents, at each
launch or resume. An agent that never edited its copy gets the template's current
file (as `amux harness sandbox reset <id> settings.json` would). An agent that edited its
copy keeps those edits and gains only the `permissions.allow` rules it is
missing. Its drift entry stays, because the edit is still the agent's to promote
or reset. This is how a rule such as `Bash(amux agent done)` reaches every
coordinator: agents cannot add allow rules for themselves, so add it to
`~/.claude/settings.json` and relaunch (or wait for the next restart). Other
template changes still need `amux harness sandbox reset` or a decision in
`amux harness sandbox drift`.

Transcripts therefore live in the agent's private home. Host-side resume and
runtime readers operate on that explicitly selected home; restricted sessions
receive only role-filtered context through authenticated amux requests, never a
global transcript path. An agent created before this change has its conversation
in your `~/.claude`; its first launch afterwards carries that project dir over,
once, so nothing is lost — and until it launches, host-authorized readers fall
back to the old location.

### Namespace grants

On supported Linux hosts, protected panes require bubblewrap 0.12.0 or newer
and enter a private PID namespace with a fresh `/proc`. They receive the exact
session directory, selected runtime/config/account grants, their own App Server
socket directory, and daemon-issued file-RPC mounts. `/run`, amux data/state,
global hooks/transcripts, sibling directories and shared Git metadata are not
mounted. The mailbox is read-only except for its `requests/` overlay;
credentials and fixed `context.json` are read-only at the immediate-root
`/amux-session-access` directory. Host provider/TLS/management environment
variables and ambient API tokens are removed before the child starts. Immediately
before the final payload exec, an in-namespace trampoline marks every inherited
descriptor above standard error close-on-exec; a private `/proc` alone cannot
revoke an already-open host file descriptor.

The 0.12.0 floor is a security boundary, not a packaging preference. The
[bubblewrap advisory](https://github.com/containers/bubblewrap/security/advisories/GHSA-pxhw-h44j-8pfx)
marks older releases vulnerable to following an attacker-controlled mount-target
symlink through the setup-time `/oldroot`; 0.12.0 creates destinations with
`openat2(RESOLVE_IN_ROOT)`. amux refuses an older or missing binary rather than
falling back to a broad host view. Runtime acceptance on a host with an older
binary should use a disposable Linux VM or CI runner image that already contains
bubblewrap 0.12.0 or newer and enables unprivileged user and PID namespaces. This
tests the real mount/PID boundary without installing packages, restarting the
host daemon, or nesting a harness sandbox probe on the development host.

### macOS Seatbelt

macOS uses `/usr/bin/sandbox-exec` with a default-deny profile inherited by all
children. It grants system tools read-only, the exact own session writable,
selected config/account paths, immutable Git objects read-only, and the
own Unix socket paths plus the system DNS broker. Original host paths are used; there are no bind mounts
or private PID namespace. Signals and process inspection are limited to the
same sandbox. IP networking remains shared. Native DNS resolution is permitted
through the exact system `/private/var/run/mDNSResponder` socket; other host Unix
sockets remain excluded. This is needed by model APIs and remote MCP servers,
even when outbound IP connections are allowed.

Protected sessions do not receive `/usr/bin/open`, LaunchServices IPC or
`lsopen` authority. Seatbelt cannot restrict `lsopen` to HTTP(S) or to a browser,
so admitting it would permit arbitrary host-application launch outside the
session profile. Authentication is therefore attended from a host terminal:
run `amux harness login` for Claude or `amux harness login codex` for Codex, then copy
any printed authorization URL into the host browser. This keeps the existing
central credential/account broker and already enrolled model identity; it does
not add a browser broker or another in-session opener.

`TestSeatbeltRuntimeDNSService` checks the native DNS broker in ordinary macOS
CI without depending on external Internet availability. An additional public
network integration check is opt-in:

```sh
AMUX_TEST_NETWORK=1 go test ./internal/panespec -run '^TestSeatbeltRuntimePublicHTTPS$' -count=1 -v
```

The HTTPS check uses unauthenticated model/MCP endpoints and verifies certificate
validation. The ordinary macOS suite compares a harmless default-browser
discovery control with the same query inside the protected profile and requires
the protected query to fail; it never launches a host application. Passing that
fixture is source/profile acceptance, not attended login acceptance on a real
user Mac.

`AMUX_SESSION_ACCESS` locates the daemon-owned read-only credential/context.
The signed subject and kernel policy determine authority; changing or clearing
the locator cannot read another credential or gain host control. The original
mailbox is read-only except for its own `requests` directory. The launcher
publishes a protected executable copy for bare `amux` and generated hooks, and
sets both `TMPDIR` and `CLAUDE_CODE_TMPDIR` to a private session temporary directory.
Inherited descriptors above standard error are closed before payload execution.

macOS does not support applying a second Seatbelt profile inside the first.
The protected launcher therefore disables Claude's inner sandbox and sets
Codex's inner mode to `danger-full-access`, including app-server thread policy.
**amux's outer Seatbelt profile remains enforced** and approval controls remain
unchanged. `AMUX_CODEX_SANDBOX=read-only` further makes the agent's session tree
read-only, except for private harness configuration, temporary files, and mailbox
requests. Shell/editor tabs retain their ordinary writable session grant.
New settings take effect only when the process is relaunched.


## The feedback loop

Because a copy could otherwise drift from the template in silence, amux records
what each copy was seeded with — a manifest of content hashes, kept under amux's
state dir (`~/.local/state/gwyn/cfghome/`), which is *not* bound into any
sandbox, so an agent cannot rewrite its own baseline. Comparing copy, template,
and manifest attributes every difference:

| status | meaning | typical decision |
|--------|---------|------------------|
| `agent-changed` / `agent-added` / `agent-removed` | the agent edited its copy; the template still has what was seeded | `promote` (propagate) or `reset` (discard) |
| `template-changed` | you changed the template since the seed; the copy is stale | `reset` pulls the new version into the copy |
| `conflict` | both sides changed the same path differently | pick one with `promote` / `reset` |
| `shared-detached` | a legacy linked auth file was replaced with a private file | `reset` re-links it to yours; use `amux harness login` for durable Claude sharing |

Files the harness churns on its own are compared on their configuration only:
`.claude.json` on its config keys (`mcpServers`, `model`), `config.toml` without
the `[projects.*]` trust tables amux writes at launch, `settings.json` with the
path rewrite mapped back, in canonical key order, and with the
[unattended pre-answers](#unattended-launch-pre-answered-dialogs) factored out. So
a launch, a startup counter, a granted trust, or Claude reformatting its own
settings never reads as an edit.

Where you see it:

- **The rail.** The daemon's poll scans each live agent's copies (throttled to
  every 10s) and appends `⚙ N config edits` to the agent's status line while any
  edit awaits a decision. The daemon log records the moment an agent's pending
  edits first appear or change.
- **`amux harness sandbox drift [<id>] [--json]`** lists the diverged paths per agent with
  the paths of both versions, so you can diff them.
- **`amux harness sandbox promote <id> <path>`** copies the agent's version into the
  template — into your config, and so into every agent seeded from now on.
  `.claude.json` is merged on its config keys, never overwritten, so your own
  state in it survives.
- **`amux harness sandbox reset <id> <path>`** re-copies the template's version into the
  agent (or removes a file the template lacks; or re-links a detached credential).
- **`amux doctor`** summarizes how many agents have edits awaiting a decision.
- **`amux harness sandbox path <id>`** prints an agent's private config dir(s) and the env
  that points the harness at them.

Nothing propagates in either direction on its own. Where both sides end up
agreeing anyway — you made the same change by hand, or a promoted change settled
— the path drops out of the listing.

### Unattended launch: pre-answered dialogs

Agents and coordinators run with nobody watching the pane, so any Claude Code
dialog that waits for a keypress stalls them. amux pre-answers the ones a fresh
private home can hit:

| dialog | suppressed by | amux sets it |
|--------|---------------|--------------|
| first-run onboarding (theme picker, login walkthrough) | `hasCompletedOnboarding: true` in `.claude.json` | at every launch (state, never compared) |
| "Do you trust this folder?" | `projects.<dir>.hasTrustDialogAccepted` in `.claude.json` | at every launch, for the launch dir |
| auto mode opt-in / entry warning | `skipAutoPermissionPrompt: true` in user, flag, or managed settings | in `settings.json`, when the agent runs in auto mode |
| "Teach auto mode about your environment" onboarding (after 5 startups and 5 classifier denials) | a non-empty `autoMode.environment` in user, flag, or managed settings (project and local settings are ignored for `autoMode`) | in `settings.json`: your own entries plus `"$defaults"`, or just `["$defaults"]` |

`"$defaults"` splices in Claude's built-in environment entries, so
`["$defaults"]` alone tells the classifier exactly what it would have been told
anyway: it answers the dialog without loosening anything. amux never touches
`autoMode.allow`, `soft_deny`, or `hard_deny`. "Auto mode" means the launch
`--permission-mode` (`AMUX_PERMISSION_MODE`, default `auto`), or, when that is
`none`, the settings' `permissions.defaultMode`.

The keys are merged into the copy's `settings.json` when it is seeded and again
before every launch: creation, restart, and the relaunch after a daemon restart.
So sandboxes seeded before amux managed them catch up on their next launch. The
merge is idempotent (a home that already has them is not rewritten) and leaves
every other key alone.

**Drift.** These are amux-managed, so drift ignores them on both sides: a true
`skipAutoPermissionPrompt` is dropped before comparing, and `autoMode.environment`
is compared with `"$defaults"` ensured, so a bare `["$defaults"]` counts the
same as no environment. A real edit (an environment entry the agent added, any
other key) still shows as `agent-changed`. `promote` carries the edit but not the
plumbing: a `skipAutoPermissionPrompt` or a bare `["$defaults"]` your template
lacks stays out of your config. Promoting `settings.json` also maps the copy's
own paths back to yours. Comparing in canonical form changes `settings.json`'s
baseline hash once. A copy that agrees with your template settles silently on the
next scan, but one with a `settings.json` edit still pending from before this
change shows once as `conflict`, not `agent-changed`.

Codex needs nothing extra. Its blocking startup prompts are already handled at
launch: trust for the launch directory is written into the private `config.toml`, the update
check is turned off (`check_for_update_on_startup=false`), and approvals are
preset to **Approve for me**. Its other `[notice]` acknowledgements (the
full-access warning, model-migration prompts) only appear with
`danger-full-access` or after a model migration. With `codex.generated_config`
on, amux does not carry your `[notice]` acknowledgements into an agent's
generated `config.toml`, and the agent's own are discarded at its next launch.

## Why a copy, not a mount

Mounting `~/.claude` read-write into every sandbox (the previous design) meant
every agent shared one configuration with you and with each other: an agent that
added an MCP server or changed a permission changed it for everyone, immediately
and invisibly, and the whole tree — your transcripts and history included — was
readable and writable from inside the scope. A private copy gives each agent its
own configuration to own, limits the shared harness paths to credentials and
OAuth locks, and turns configuration change into an explicit, reviewable event.

The trade-off is intentional: nothing an agent configures reaches you unless you
promote it, and configuration changes reach an existing agent when you reset
its copy (new agents are seeded from the current template); missing shared
credential links are filled in at launch. The agent guide
(`CLAUDE.md` / `AGENTS.md`) tells the agent all of this.

## Code map

| package | role |
|---------|------|
| `internal/cfghome` | the generic machinery: `Seed`, `Scan`, `Promote`, `Reset`, `Binds`, the manifest, the rail summary cache |
| `internal/claudecfg` (`template.go`, `Home`) | what a Claude home is; which entries are config vs state vs auth; the `.claude.json` / `settings.json` transforms; every transcript lookup on an explicit `Home` |
| `internal/claudecfg` (`unattended.go`) | the unattended pre-answers: `ApplyUnattendedSettings` (seed), `Home.EnsureUnattendedRooted` (every launch, from `PrepareLaunch`), and their drift normalization and promote merge |
| `internal/codexcfg` (`template.go`, `Home`) | the same for Codex |
| `agent.Harness.Config` | a harness's spec for an agent (kind, env var, template, copy); `PrepareLaunch`, `Activity`, `RestoreTranscript`, `RuntimeTranscriptPath`, `ListSessions` all read the agent's home |
| `wsops.ensureConfigHome` | seeds at creation and at every launch; `AgentEnv` exports the config env |
| `panespec.configBinds` | binds shared auth and OAuth locks for the agent pane |
| `source.configSuffix` | the rail's `⚙ N config edits` |
| `cmd/amux/sandbox.go` | `amux harness sandbox drift / promote / reset / path` |

### Agent CLI mailbox access

All existing `amux agent ...` commands remain available through the ordinary
sandboxed shell. The launch's protected credential and per-session request mailbox
support Seatbelt on macOS and nested bubblewrap/harness policies on Linux. No
daemon socket exception or sandbox escalation is required. `name`/`label` and
`done` use the fixed launched subject; `sessions [--json]` uses a deliberate
read-only host discovery query. This query grants neither sibling mounts nor
cross-session write access. See [the dispatcher and transport audit](agent-cli-sandbox.md)
for flags, hook compatibility, restart/receipt semantics and validation limits.

Gwyn uses these paths for fresh installations; existing amux directories remain in use when the Gwyn directory is absent. See [rename compatibility](rename-gwyn.md).
