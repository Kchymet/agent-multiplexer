# Default sessions: the console, the overseer, workgroup coordinators, repo homes

Every container the rail shows hosts one long-lived agent session scoped to it.
These are amux's **default sessions**: they exist without being created, they
carry context about everything inside their container, and they are opened,
prompted, and read exactly like an agent — from the TUI, the CLI, and a remote
orchestrator over the provider protocol.

| container | role (`AMUX_ROLE`) | session id | sandbox (cwd) | scope (`AMUX_SCOPE`) |
|-----------|--------------------|------------|---------------|----------------------|
| the machine | `console` | `console` | `~/.local/share/gwyn/console/` | `global` |
| the machine | `overseer` | `overseer` | `~/.local/share/gwyn/overseer/` | `global` |
| a workgroup | `coordinator` | the workgroup id | `sessions/<workgroup>/coordinator/` — a dedicated own directory | `work` |
| a tracked repo | `repo` | the repo name | `sessions/<repo>/` | `repo` |

An ordinary member agent has an empty role. Every workgroup has a visible
coordinator, including workgroups limited to a single repo.

## What each one is for

- **The admin console** administers amux: health (`amux doctor`), updates,
  accounts and auth, direct clients and enrollment, repo tracking and grants,
  archive sweeps, cost and usage (`amux top`). It runs locally only and is never
  reachable over direct access ([direct-console.md](direct-console.md)). It keeps
  its operator powers and an all-items view, but nothing escalates to it any more.
- **The overseer** is the coordinator of coordinators. It supervises every
  workgroup coordinator, owns the cross-workgroup item inbox (the global
  inbox, [items.md](items.md)) and curates the user question queue
  (`amux inbox`). It can read every workgroup, steer and start coordinators,
  archive finished workgroups (never forced), create a workgroup from an item the
  user acknowledged, and triage items — and nothing administrative (see
  [workgroup-permissions.md](workgroup-permissions.md)). When it needs an admin
  action it raises a decision for the user to run at the admin console.
- Both machine-wide sessions have an explicit machine view: every granted
  workgroup, agent, and repo (the overseer: never the console), plus bounded
  normalized event queries for their history. Other sessions' filesystem
  transcripts are not mounted. Their guides carry a launch-time inventory.
  Neither writes code.
- **A workgroup coordinator** supervises that workgroup's agents: scopes the
  work, dispatches (`amux do add-agent <workgroup> …`), steers (`amux do steer
  <agent> …`), verifies what agents produce against evidence, and keeps notes in
  the container dir (a `COORDINATION.md` is the convention). Prompting the
  workgroup — `Enter` on its rail row, `amux do steer <workgroup id> -f
  verb=prompt …`, or the web — reaches the coordinator. `amux do start
  <workgroup>` still starts the *members*.
- **A repo home** keeps repository management context and dispatches normal
  workgroups with `amux do new-workgroup -f repos=<repo> -f prompt="…"`.
  It can only create workgroups explicitly limited to its own repo. Sharing a
  repo does not grant access to another workgroup's members or histories; the
  workgroup coordinator and host console manage them.

## Legacy one-off migration

`new-repo-agent` is retired and returns guidance without creating a session.
`amux new --repo <repo>` and the TUI repo shortcut use the normal constructor.
Writable store opening promotes legacy hidden wrappers to visible workgroups,
retaining root/member IDs, member directories, branches, conversations and archive
state. The old container and all its files stay in place; a dedicated
`coordinator/` directory is added for the root's own session. Existing runtime
and account bindings are preserved (historical empty wrappers use Claude).
The root receives explicit grants from its stored repo scope, never from member
history. Deleted repos grant nothing. Promotion is transactional and repeatable;
read-only authorization queries never perform it. Migration does not start agents.

Adding, re-scoping or moving a member checks the destination coordinator's grant
ceiling. Moving to a new workgroup grants exactly the member's assigned repos.
Only an explicit host grant update can expand a fixed ceiling. A workgroup
created without naming repos holds the all-tracked ceiling instead: it follows
the host's tracked repos as they are added and removed. Existing ceilings are never
rewritten: the host adjusts any workgroup's ceiling at any time with
`amux repo grant <id> [--all | --none | repo...]`, effective immediately.

## Scope

A default session uses the same protected launcher as an ordinary agent:
Seatbelt on macOS, bubblewrap with private PID/proc state on Linux/WSL2. It has
its dedicated own directory, explicit daemon-issued access grants, and a private
harness-config copy under `<sandbox>/.amux/`. macOS has no private PID namespace;
protected sessions deny host-application launching and use attended host-side
authentication instead. Selected accounts and network access are shared. See [Security](../SECURITY.md) and
[sandbox configuration](sandbox-config.md). A coordinator does not mount
the workgroup parent containing members; repo homes and the console do not mount
the amux data/state tree. Their wider views are explicit authenticated daemon
grants, so they change amux through the CLI and change code by steering an agent.
The hierarchy of those grants inside one workgroup, host over coordinator over
members, is drawn in [Workgroup permissions](workgroup-permissions.md).

Existing processes keep the namespace they started with. A legacy coordinator
that still sees its member-containing parent or broad state invalidates any
mixed-mode confidentiality claim until every such runtime is stopped and safely
recreated. See `docs/namespace-rollout.md`; launch refuses unsupported legacy
roots rather than relocating or deleting unknown state during a read.

## Guides

Like an agent's, a default session's guide (`CLAUDE.md` / `AGENTS.md`) is
regenerated from the live store at every launch, so its roster and inventory
are current. Durable instructions belong in the session's private config home
memory (`.amux/claude/CLAUDE.md`), which survives regeneration.

## Lifecycle

- The console and the overseer are synthetic (never store rows) and cannot be
  deleted, renamed or archived.
- The overseer starts lazily: the first wake-up for it (new items in its inbox,
  or a coordinator that asked the user, reported itself blocked or completed its
  goal) is a prompt that starts it, and it runs in goal mode like a coordinator.
  Its guide (`internal/wsops/overseer_guide.go`) is regenerated at every launch.
- A workgroup's coordinator is the root row itself: creating the workgroup
  creates it (sandbox dir + pinned conversation) and starts its runtime, even
  in its dedicated `coordinator/` directory, even for an empty workgroup or a
  CLI/remote creation with no UI attached. Opening
  its rail row attaches to that running session. When the workgroup creation
  form includes a prompt, that is the coordinator's own task (see **Goal mode**
  below); `coordinator`/`coordinator_model` choose its runtime, while
  `agent`/`model`/`mode` describe a first member that repositories request. A
  member is created idle for the coordinator to dispatch, so the same task never
  runs twice, and a prompt alone creates no member at all. Without a prompt the
  coordinator starts ready for input. A root that predates default sessions gets both the first
  time it is resolved. Deleting the workgroup
  removes the coordinator's own files and leaves any agent sandbox that still
  lives under the container (a moved-out agent) untouched. Moving the last
  agent out of a workgroup never drops the workgroup; moving an agent with no
  target makes it a new workgroup of its own, granted exactly its repos, and
  reports that workgroup's id.
- A repo home is a repo-scoped root whose id is the repo name. Tracking a repo
  creates it; a repo tracked earlier gets one on first open. It goes with the
  repo (`amux repo rm`), and cannot be deleted as a workgroup.

## Wire

Published rows carry `role` (`harnessproto.Role*`) alongside `runtime` and
`caps`; see `docs/remote-provider-sessions.md` §2.2. A consumer that predates
the field sees a root or repo row with a runtime and caps, which is enough to
offer it the session affordances; one that sorts sectionless or `repo`-kind rows
into a session list should stop — the console and a repo header are not
agents.

## Goal mode

A workgroup coordinator's job is to carry the user's task to a verified finish
with as little intervention as possible, so by default it runs on the runtime
that supervises exactly that natively: Codex's App Server thread goal
(`agent.GoalRuntime`). What this buys, and what it costs, in one place:

- **A task becomes the goal, whenever one is establishable.** The supervisor observes the canonical
  `userMessage` item the App Server broadcasts for *every* client — a rail or
  web `prompt`, the creation prompt, or a native TUI typing straight into the
  shared thread — and establishes it as the thread goal. There is no second
  kickoff turn: the goal is set inside the turn the message already started.
- **Codex continues it.** An active goal is continued by the runtime itself on
  every idle turn, with no TUI attached and nothing scheduled by amux. The
  objective, token budget and usage are the runtime's own, and `get_goal` /
  `update_goal` are the model's view of them. amux sets no budget of its own.
- **A completed goal leaves the workgroup open.** Goal completion itself
  archives nothing: the completed goal stays visible and the coordinator keeps
  running. The coordinator's guide makes archiving its own *finished* members
  (PR merged or closed, or task delivered with no PR, and not being
  reassigned) an expected step, done with
  `amux do set-archived <member> -f archived=true` during the task and for
  every finished member before it reports completion; a member that still owns
  an open PR is never archived, and a finished one is kept only when reuse is
  expected, with the reason. While member PRs await only the user's merge, the
  coordinator waits for the merge without asking (`amux agent goal wait`), and
  once every PR is merged and nothing is pending it archives its workgroup and
  members itself with `amux agent done`. It asks the user whether to archive
  only when it is unsure the work is done (a PR closed without merging, partial
  results, open decisions or items).
  The host can also archive it (`x` on the rail, `amux archive <id>`).
  Both stop runtimes and revoke credentials; transcripts and worktrees remain.
  Only the host can restore: restoring the workgroup also restores its previously
  active members. Already-completed members stay archived.
- **Only the user pauses it.** `amux do steer <workgroup> -f verb=goal
  -f status=active|paused|complete|clear [-f objective=…] [-f token_budget=N]`,
  and the same verb over the remote session wire, are the explicit controls. A
  paused or budget-limited goal stays that way: a further prompt runs as an
  ordinary turn rather than silently resuming what the user stopped. A `blocked`
  or usage-limited goal is resumed by the user's next message, which is the
  input it was waiting for. A completed goal is never reopened — the next task
  starts a fresh goal with its own accounting.
- **Restarts preserve it.** A restart (of the agent, or of the daemon) keeps the
  objective, progress and accounting, and resumes only a goal observed `active`
  before shutdown; this is the behaviour added in #158, unchanged here. Restart
  and the next-task rules above are separate paths: restart never reactivates a
  `blocked` or `usageLimited` goal — the user's next message does, being the
  input it was waiting for — and neither of them resumes one the user paused.
- **The supervisor is not the `codex.control` opt-in.** A coordinator on the goal
  runtime is always App-Server-supervised, because that is where its goal lives.
  `codex.control` still decides PTY vs structured control for *ordinary* Codex
  agents only, and amux enables the goals feature for that one process rather
  than through the user's own Codex config.
- **Only the coordinator.** Ordinary member agents are unaffected: they keep
  their harness, their PTY or App Server control mode, and their upstream native
  goal tracking. amux neither establishes nor controls goals on their behalf,
  and `SessionCaps.Goal` advertises exactly that scope.

The default is a *runtime selection*, not a new engine: choosing another
coordinator harness at creation (`-f coordinator=claude`, or the Runtime field
on the interactive page) is supported. A Claude coordinator still runs in goal
mode, by default (see below); any other harness says so plainly — its rail
status reads `no goal mode (<harness>; tasks run as ordinary turns)` and its
guide describes the lifecycle it actually has. A goal session whose Codex has the
feature disabled fails to start with a clear error rather than pretending.

### Claude coordinators: goal mode through amux's hooks

For a Claude coordinator amux runs its own goal engine (`agent.HookGoals`,
`internal/claudegoal`) rather than Claude Code's native `/goal`, because it
needs states `/goal` does not have (asking the user, waiting on members,
user pause/resume from the host, restart continuation). It is on for every
Claude coordinator; there is no opt-in.

- **Seeded at launch.** A fresh coordinator's launch task is written to the
  goal file as the active goal before Claude starts (`agent.claudeHarness`
  `launchPrompt`), so it never depends on `UserPromptSubmit` firing for the
  positional launch prompt. An existing goal on file is never overwritten.

- **State.** The goal lives in the coordinator's own session directory,
  `.amux/goal.json` (`$AMUX_GOAL_FILE` in its environment): objective, status
  (`active | paused | input | waiting | blocked | budgetLimited | complete`,
  the Codex spellings plus `input` and `waiting`), and a continuation count.
- **A task becomes the goal.** A `UserPromptSubmit` hook (`amux agent goal
  prompt --hook`) establishes every user prompt — rail, web, steer, typed — as
  the active goal. A reply while the coordinator waits for input (`input`) is
  appended to the objective instead of replacing it. The hook fires for every
  prompt Claude Code submits and its payload names no origin, so prompts that
  are not the user's are recognised by a strict prefix
  (`claudegoal.Origin`): amux's own wake-ups (resume nudge, restart
  continuation, PR watcher) start with `[amux goal]`, and Claude Code's own
  submissions are nothing but harness blocks (`<task-notification>`,
  `<system-reminder>`, `<bash-stdout>`, … — `claudegoal.HarnessTags`). Such a
  wake-up never replaces the objective or resets its creation time or
  continuation count; it only turns a `waiting` goal back to `active`.
- **amux continues it.** The `Stop` hook (`amux agent goal stop --hook`) blocks
  the stop of an active goal and hands Claude a continuation prompt restating
  the objective and the honest ways out. It also reports the turn's activity
  (`running` when continuing, `ready` otherwise), replacing the plain Stop
  status hook. A failure lets the turn end rather than trapping it.
- **The model moves its own goal** with `amux agent goal complete "<summary>"`
  (which, when direct members are neither archived nor running, lists them:
  those with no open PR with the `set-archived` command for the ones whose PR
  is merged or closed, and open-PR owners apart, to keep babysitting),
  `amux agent goal ask "<question>"` (stop and wait for the user — also
  `AskUserQuestion` for concrete choices), `amux agent goal wait "<on what>"`
  and `amux agent goal blocked "<reason>"`. `wait` is how a coordinator idles
  on a member or CI without busy-polling: it runs `goal wait`, which lets
  exactly the next Stop through, and ends its turn; the goal is active again
  after it, so the turn the next wake-up starts continues under goal pressure.
  The wait spends no continuation budget and refunds none. amux is the wake-up
  source: it prompts the coordinator the moment a member finishes its turn,
  needs the user, or stops, and when a member's PR changes state (see
  [PR watch](pr-watch.md)), so the coordinator arms no polling loop of its
  own; it arms a wake-up only for something amux does not watch. To block
  on one member inside a turn it runs `amux agent wait <member> --until
  ready,idle`, which blocks on amux's own events (see
  [scoped runtime events](scoped-runtime-events.md)); it never writes a sleep
  or until-loop. The `wait`
  note names what is awaited (member, repo#PR). A goal is complete only when
  every member PR is merged or closed, or explicitly handed to the user with
  what needs a human. Its guide tells it to ask for genuinely user-owned information
  rather than guess, and to pick a sensible default for anything optional.
- **Only the user pauses it.** The same `goal` steer verb (`status`,
  `objective`) moves the file through the pinned session root; resuming an idle
  coordinator also types a continuation nudge. `token_budget` is refused: a
  Claude goal is bounded by 100 continuations without a user turn
  (`budgetLimited`), since hooks see no token usage.
- **Restarts resume it.** The goal file is the goal's durable record, so when
  the coordinator's runtime comes back — `amux do restart`, `amux do start` of
  a stopped coordinator, or the daemon relaunching its live set after its own
  restart or a crash — the daemon reads the file and relaunches a goal that was
  `active`, or `waiting` on a background wake-up (which died with the runtime),
  with a goal-aware continuation and no user turn. The restart spends one
  continuation of the budget rather than resetting it, so a coordinator that
  crashes and restarts in a loop is bounded like one that never converges.
  `paused`, `complete`, `blocked`, `input` and `budgetLimited` goals are never
  resumed by a restart; they are the user's to move. A restart mid-turn of such
  a goal still gets the ordinary running-work continuation, and that
  continuation is never recorded as a new task. The switch is
  `amux config set goal.auto_resume off` (default on; read at daemon start). A
  `prompt` that cold-starts a stopped coordinator submits only that prompt: it
  is the new task.
- **Limits.** The state file is the coordinator's own sandbox state, like the
  model's `update_goal` on Codex — not an authority boundary.

### Claude members: Claude Code's native `/goal`

A Claude workgroup member in task mode starts in goal mode through Claude
Code's own `/goal` (`agent.NativeClaudeGoal`): a fresh launch passes
`/goal <task>` as the initial prompt instead of the bare task, so the task is
the session's active goal from its first turn and Claude's goal Stop hook keeps
it working until the condition holds. A task longer than `/goal`'s 4000-character
condition limit is written to `.amux/task.md` in the member's session directory
and the goal points at that file (a too-long condition would otherwise be
refused and leave no goal). Interactive members, resumed conversations and
every non-Claude harness (Codex included) launch with their prompt unchanged.

Gwyn uses these paths for fresh installations; existing amux directories remain in use when the Gwyn directory is absent. See [rename compatibility](rename-gwyn.md).
