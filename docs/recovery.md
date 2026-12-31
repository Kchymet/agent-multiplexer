# Automatic recovery

The daemon checks workgroup coordinators and task-mode members after restoring
the live set, then every ten seconds. A stopped runtime needs a saved conversation
and evidence of interrupted work. An assignment may come from the initial task
or an observed user prompt. A running journal entry, a matching active goal or
an unfinished turn can establish interruption on the first upgrade. The daemon
never creates a new assignment just because a session looks idle.

The evidence reader checks the latest 256 normalized events. It recognizes
cancelled turns, SIGKILL when the runtime recorded it, and generic assistant
endings such as “Should I proceed?” and “Paused.” A process that disappears
without reporting a signal is described as an unexpected runtime exit. The
reader ignores tool output and declines ambiguous decisions. It can miss old
evidence outside the window. A question, pending answer, explicit stop, goal
hold, ScheduleWakeup tool call, sleep, review or merge wait takes precedence.
A fresh human assignment can clear a stop. Use the stop action or goal pause
to deliberately interrupt work. A bare terminal cancellation can look like an
unexpected interruption.

Codex resumes a matching native goal through the App Server. Other recoveries
use the pinned conversation and the normal launch, typed delivery or turn
start paths. The exact continuation is

> You were interrupted (reason). Re-read your goal and state, then continue from where you left off; don't redo finished work.

The daemon substitutes the observed reason. Both goal observers recognize the
closed list of continuations. A Claude continuation spends one unit of its
existing budget. Codex retains the existing objective and usage.

## Controls

Recovery defaults on. In the host's `config.json`, set `recovery.enabled` to
false to turn it off globally. Use session IDs in `exclude`. A coordinator ID
also excludes every member, including later additions. Restart the daemon to
apply these settings.

```json
{
  "recovery": {
    "enabled": true,
    "exclude": ["workgroup-id", "individual-member-id"]
  }
}
```

`AMUX_RESTORE=0` disables automatic restore and recovery.
`amux config set goal.auto_resume off` disables daemon goal recovery.
An already-active native goal remains under its harness's control. These
settings do not pause an active turn.

Harness approval policy still applies. Remaining requests stay in the inbox.
For a structured Codex approval a host policy can explicitly authorize one
open request by adding an object with `session`, `runtime_generation` and
`request_id` to `recovery.allow_once` in the same file. Read those exact
values from the current inbox request. The worker rereads grants on pending
permissions and saves a single allow through inbox delivery. A stale generation
cannot authorize a replacement runtime. Remove spent grants. PTY selectors
require a person. The worker never grants session-wide approval.

## Observing recovery

`amux ls`, the JSON inventory and the dashboard show the recovery reason,
attempt count and upcoming retry or attention state. The session journal
records attempts and escalation without copying prompts. Two workers spread
first attempts over 30 to 60 seconds. Each attempt is recorded before sending.
After 30 seconds, two minutes and ten minutes respectively, the daemon
rechecks the evidence. Only a new assignment, changed goal identity or
successful tool work resets the budget. Receiving the continuation or
starting a turn alone earns no credit.

After three unsuccessful attempts the daemon opens one global inbox risk.
If a submission may have landed and the transcript has not advanced, it
escalates early to avoid a duplicate. Inspect the conversation before sending
a manual prompt. Retry records survive daemon restarts under the host state
directory in `recovery/`. An hourly sweep removes records for deleted
sessions after a day.
