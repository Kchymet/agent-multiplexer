package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"amux/internal/agent"
	"amux/internal/amuxcfg"
	"amux/internal/claudegoal"
	"amux/internal/codexapp"
	"amux/internal/continuation"
	"amux/internal/core"
	"amux/internal/engine"
	"amux/internal/items"
	"amux/internal/panespec"
	"amux/internal/store"
	hp "github.com/kchymet/agent-multiplexer/harnessproto"
)

const assignmentLine = `{"type":"user","message":{"content":"fix the build"}}` + "\n"
const pauseLine = `{"type":"assistant","message":{"content":[{"type":"text","text":"Should I proceed?"}],"stop_reason":"end_turn"}}` + "\n"

func enableRecovery(t *testing.T, d *Daemon) {
	t.Helper()
	// HOME alone does not redirect config writes when XDG_CONFIG_HOME is set.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := amuxcfg.Write(map[string]json.RawMessage{"recovery": json.RawMessage(`{"enabled":true}`)}); err != nil {
		t.Fatal(err)
	}
	d.recovery = newRecoveryScheduler()
	if d.recovery == nil {
		t.Fatal("scheduler disabled")
	}
}

func TestRecoveryDisabled(t *testing.T) {
	for _, raw := range []string{"", "{}", `{"enabled":false}`} {
		t.Run("config"+raw, func(t *testing.T) {
			isolateControl(t)
			if raw != "" {
				if err := amuxcfg.Write(map[string]json.RawMessage{"recovery": json.RawMessage(raw)}); err != nil {
					t.Fatal(err)
				}
			}
			d := New("", nil, time.Hour)
			defer d.cancelDeferredLife()
			if d.recovery != nil {
				t.Fatal("recovery enabled without opt-in")
			}
			for _, runtime := range []string{"claude", "codex"} {
				s := putCoordinator(t, runtime, runtime)
				if d.managedRecovery(s) {
					t.Fatal("restart intercepted")
				}
				spec := &panespec.LaunchSpec{Session: s}
				work := &codexapp.RestartWork{GoalKey: "goal"}
				got := d.restartIntent(startIntent{record: &restartRecord{Runtime: runtime, Conversation: s.ClaudeID, ResumeWork: true, Codex: work}}, spec)
				if !spec.ResumeWork || got != work {
					t.Fatal("legacy restart lost", runtime)
				}
			}
		})
	}
}

func recoveryFixture(t *testing.T, tail string) (*Daemon, *fakeEngine, store.Session, string) {
	t.Helper()
	isolateControl(t)
	d, eng := steerDaemon(t)
	fastTyped(d)
	putSession(t, "member", "claude")
	s, ok, err := lookupSession("member")
	if !ok || err != nil {
		t.Fatal(err)
	}
	enableRecovery(t, d)
	d.sessions = []core.Session{{ID: s.ID, RootID: s.RootID, Section: core.SectionWorkgroups, Source: "workspace"}}
	d.answers, err = store.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.answers.Close() })
	path, _ := agent.HarnessFor(s.Agent).RuntimeTranscriptPath(s)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(assignmentLine+tail), 0600); err != nil {
		t.Fatal(err)
	}
	if err := core.WriteSessionHookState(s.ID, s.ClaudeID, core.StateReady, ""); err != nil {
		t.Fatal(err)
	}
	return d, eng, s, path
}

func TestRecoveryConfigIsolation(t *testing.T) {
	outer := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", outer)
	t.Run("opt in", func(t *testing.T) { recoveryFixture(t, pauseLine) })
	if files, err := os.ReadDir(outer); err != nil || len(files) != 0 {
		t.Fatalf("changed inherited config directory %v %v", files, err)
	}
}

func TestRecoveryLiveAndReload(t *testing.T) {
	d, eng, s, _ := recoveryFixture(t, pauseLine)
	in := eng.running(s.ID)
	in.pane = &fakePane{}
	now := time.Now()
	tick := func() { d.recoveryTick(t.Context(), s.ID, now); now = now.Add(time.Minute) }
	tick()
	if _, got := in.pane.state(); len(got) != 0 {
		t.Fatal("no stagger")
	}
	tick()
	d.recovery = newRecoveryScheduler()
	tick()
	tick()
	_, got := in.pane.state()
	want := "You were interrupted (assistant asked to continue). Re-read your goal and state, then continue from where you left off; don't redo finished work."
	if len(got) != 1 || strings.TrimSpace(got[0]) != want {
		r, _ := readRecovery(s.ID)
		t.Fatalf("submission %q record %+v", got, r)
	}
}

func TestRecoveryRestoreThenSend(t *testing.T) {
	d, _, s, _ := recoveryFixture(t, "")
	d.pendingRestore = []restartRecord{{Key: engine.Key{AgentID: s.ID, Tab: panespec.TabAgent}, Conversation: s.ClaudeID, Runtime: s.Agent, ResumeWork: true}}
	d.resolve = func(spec panespec.LaunchSpec, tab int) (string, []string, []string, error) {
		if spec.ResumeWork || spec.Session.ClaudeID != s.ClaudeID {
			t.Fatal("restore also submitted work or lost identity")
		}
		return "", nil, []string{"claude"}, nil
	}
	d.restoreLiveAgents(t.Context())
	live, ok := d.currentRuntime(s.ID)
	if !ok {
		t.Fatal("no restore")
	}
	in := live.(*fakeInstance)
	in.pane = &fakePane{}
	now := time.Now()
	for i := 0; i < 4; i++ {
		d.recoveryTick(t.Context(), s.ID, now.Add(time.Duration(i)*time.Minute))
	}
	_, got := in.pane.state()
	if len(got) != 1 || strings.TrimSpace(got[0]) != continuation.Prompt(continuation.Restart) {
		t.Fatalf("restart submissions %q", got)
	}
}

func TestRecoveryCrashBackoff(t *testing.T) {
	d, _, s, path := recoveryFixture(t, "")
	putCoordinator(t, s.RootID, "claude")
	n := 0
	d.resolve = func(spec panespec.LaunchSpec, tab int) (string, []string, []string, error) {
		n++
		if !spec.ResumeWork || spec.ResumePrompt != continuation.Prompt(continuation.Crash) {
			t.Fatalf("missing cold resume %v", spec)
		}
		return "", nil, nil, context.DeadlineExceeded
	}
	now := time.Now()
	tick := func() { d.recoveryTick(t.Context(), s.ID, now); d.recovery = newRecoveryScheduler() }
	tick()
	for i, delay := range []time.Duration{time.Minute, 30 * time.Second, 2 * time.Minute, 10 * time.Minute, time.Hour} {
		now = now.Add(delay)
		tick()
		if n != min(i+1, 3) {
			t.Fatalf("%d launches at step %d", n, i)
		}
	}
	list, _, err := d.answers.Items(store.ItemFilter{Recipient: items.GlobalInbox()})
	if err != nil || len(list) != 1 || list[0].Raised != 1 {
		t.Fatalf("inbox %+v %v", list, err)
	}
	// A new assistant phrase is not progress. A successful tool operation is.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.WriteString(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"a","name":"Edit","input":{}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"a","content":"saved"}]}}
`)
	tick()
	now = now.Add(time.Minute)
	tick()
	if n != 4 {
		t.Fatal("progress failed to rearm")
	}
}

func TestRecoveryHolds(t *testing.T) {
	for _, tail := range []string{
		strings.Replace(pauseLine, "Should I proceed?", "Delete the database? Should I proceed?", 1),
		strings.Replace(pauseLine, "Should I proceed?", "Done. Paused.", 1),
		strings.Replace(pauseLine, "Should I proceed?", "Waiting for merge.", 1),
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"w","name":"ScheduleWakeup","input":{"delaySeconds":900}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"w","content":"scheduled"}]}}
` + pauseLine,
	} {
		d, _, s, _ := recoveryFixture(t, tail)
		if c, _ := d.recoveryCandidate(s.ID, false); c.identity != "" {
			t.Fatalf("resuming %s", tail)
		}
	}
	d, _, s, _ := recoveryFixture(t, pauseLine)
	d.recovery.policy.Exclude = []string{s.RootID}
	if c, _ := d.recoveryCandidate(s.ID, false); c.identity != "" {
		t.Fatal("group opt-out ignored")
	}
	d.recovery.policy.Exclude = nil
	if err := d.recordRecoveryStop(s.ID); err != nil {
		t.Fatal(err)
	}
	d.recoveryTick(t.Context(), s.ID, time.Now())
	if r, _ := readRecovery(s.ID); !r.Stopped {
		t.Fatal("stop lost")
	}
}

func TestRecoveryAdmissionAndOptOut(t *testing.T) {
	d, eng, s, _ := recoveryFixture(t, strings.Replace(pauseLine, "Should I proceed?", "Paused.", 1))
	in := eng.running(s.ID)
	in.pane = &fakePane{}
	now := time.Now()
	d.recoveryTick(t.Context(), s.ID, now)
	if r, _ := readRecovery(s.ID); r.Reason != continuation.Paused {
		t.Fatalf("pause was not scheduled %+v", r)
	}
	now = now.Add(time.Minute)
	d.selfUpdate.restart.Store(true)
	d.recoveryTick(t.Context(), s.ID, now)
	d.selfUpdate.restart.Store(false)
	d.sessions[0].SubState = "waiting_review"
	d.recoveryTick(t.Context(), s.ID, now)
	d.sessions[0].SubState = ""
	if err := amuxcfg.Write(map[string]json.RawMessage{"recovery": json.RawMessage(`{"enabled":true,"exclude":["test-root"]}`)}); err != nil {
		t.Fatal(err)
	}
	d.recovery = newRecoveryScheduler()
	d.recoveryTick(t.Context(), s.ID, now)
	if d.recoveryEnabled(store.Session{ID: s.RootID}) || d.recoveryEnabled(s) {
		t.Fatal("workgroup exclusion did not reach all sessions")
	}
	if _, got := in.pane.state(); len(got) != 0 {
		t.Fatalf("sent during drain, review or opt-out %v", got)
	}
	if r, _ := readRecovery(s.ID); r.Attempts != 0 {
		t.Fatal("hold consumed an attempt")
	}
}

func TestRecoveryNativeTurn(t *testing.T) {
	isolateControl(t)
	t.Setenv("AMUX_JAIL", "off")
	d := New("", nil, time.Hour)
	enableRecovery(t, d)
	d.engine = newFakeEngine()
	d.codex = codexapp.NewManager(t.Context(), "")
	t.Cleanup(func() { d.cancelDeferredLife(); d.deferredWG.Wait(); d.codex.Shutdown() })
	root := putCoordinator(t, "wg", "codex")
	d.sessions = []core.Session{{ID: root.ID, IsRoot: true, Role: store.RoleCoordinator, ControlMode: hp.ControlModeStructured}}
	server := newGoalAppServer(t)
	sup, err := d.codex.Ensure(t.Context(), root.ID, root.Dir, nil, []string{"sleep", "60"}, server.endpoint, "", "", "", codexapp.LaunchOptions{Goals: true, ScheduledRecovery: d.managedRecovery(root)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.permissions.observe(root.ID, sup); err != nil {
		t.Fatal(err)
	}
	goal := map[string]any{"threadId": server.threadID, "objective": "ship", "status": "active", "createdAt": 123}
	server.notify("turn/started", map[string]any{"threadId": server.threadID, "turn": map[string]any{"id": "old"}})
	server.notify("turn/completed", map[string]any{"threadId": server.threadID, "turn": map[string]any{"id": "old", "status": "interrupted"}})
	server.notify("thread/goal/updated", map[string]any{"threadId": server.threadID, "goal": goal})
	deadline := time.Now().Add(5 * time.Second)
	for {
		c, _ := d.recoveryCandidate(root.ID, false)
		if c.reason == continuation.Cancel {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no interrupted goal %+v", c)
		}
		time.Sleep(10 * time.Millisecond)
	}
	now := time.Now()
	for i := range 3 {
		d.recoveryTick(t.Context(), root.ID, now.Add(time.Duration(i)*time.Minute))
	}
	select {
	case start := <-server.starts:
		if !strings.Contains(start, continuation.Prompt(continuation.Cancel)) || !strings.Contains(start, server.threadID) {
			t.Fatal(start)
		}
	default:
		t.Fatal("no continuation")
	}
	if len(server.starts) > 0 {
		t.Fatal("duplicate turn")
	}
	server.notify("turn/started", map[string]any{"threadId": server.threadID, "turn": map[string]any{"id": "resumed"}})
	server.write(map[string]any{"id": 123, "method": "item/commandExecution/requestApproval", "params": map[string]any{"threadId": server.threadID, "turnId": "resumed", "itemId": "cmd", "command": "pwd"}})
	deadline = time.Now().Add(5 * time.Second)
	for len(sup.OpenApprovals()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("permission did not open")
		}
		time.Sleep(10 * time.Millisecond)
	}
	d.answers, err = store.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer d.answers.Close()
	p := d.openPermissionsFor(root.ID, root)
	if len(p) != 1 {
		t.Fatalf("open permissions %v", p)
	}
	d.recoveryTick(t.Context(), root.ID, now)
	heads, err := d.answers.AnswerHeads(time.Now().UnixMilli())
	if err != nil || len(heads) != 0 || len(sup.OpenApprovals()) != 1 {
		t.Fatalf("residual approval consumed %+v %v", heads, err)
	}
	entries := d.queueOverview(nil).Entries
	if len(entries) != 1 || entries[0].RequestID != p[0].RequestID {
		t.Fatalf("permission missing from inbox %+v", entries)
	}
}

func TestRecoveryProgressThenKill(t *testing.T) {
	const tail = `{"type":"assistant","message":{"content":[{"type":"text","text":"I can review the patch or push if tests pass. I will wait until the build finishes."},{"type":"tool_use","id":"build","name":"Bash","input":{"command":"go test ./..."}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"build","content":"pass"}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"second","name":"Bash","input":{"command":"go vet ./..."}}],"stop_reason":"tool_use"}}
`
	d, _, s, _ := recoveryFixture(t, tail)
	// SIGKILL leaves no exit hook or final turn event. An old closed PR
	// must not suppress the new assignment.
	prs := hp.SessionPRs{{State: "merged"}, {State: "closed"}}
	d.sessions[0].PRs = &prs
	count := 0
	d.resolve = func(spec panespec.LaunchSpec, tab int) (string, []string, []string, error) {
		count++
		if spec.ResumePrompt != continuation.Prompt(continuation.Crash) {
			t.Fatalf("unexpected prompt %q", spec.ResumePrompt)
		}
		return "", nil, []string{"claude"}, nil
	}
	now := time.Now()
	d.recoveryTick(t.Context(), s.ID, now)
	d.recoveryTick(t.Context(), s.ID, now.Add(time.Minute))
	if count != 1 {
		t.Fatalf("recoveries %d", count)
	}
	markBusy(t, s.ID)
	d.recovery = newRecoveryScheduler()
	d.recoveryTick(t.Context(), s.ID, now.Add(2*time.Minute))
	value, ok := d.recovery.status.Load(s.ID)
	if !ok || !strings.Contains(value.(string), "last resume") {
		t.Fatalf("lost status %v", value)
	}
}

func TestRecoveryFulfilledWaits(t *testing.T) {
	for _, tc := range []struct{ name, input, after string }{
		{"ScheduleWakeup", `{"delaySeconds":60}`, `{"type":"user","message":{"content":"<scheduled-wakeup>check the build</scheduled-wakeup>"}}` + "\n"},
		{"Bash", `{"command":"sleep 30"}`, ""},
		{"Sleep", "{}", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"wait","name":"` + tc.name + `","input":` + tc.input + `}],"stop_reason":"tool_use"}}` + "\n"
			result := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"wait","content":"ok"}]}}` + "\n"
			d, _, s, path := recoveryFixture(t, tool)
			if c, _ := d.recoveryCandidate(s.ID, false); c.identity != "" {
				t.Fatal("woke while sleeping")
			}
			f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if _, err = f.WriteString(result + tc.after + strings.Replace(pauseLine, "Should I proceed?", "Waiting for permission to continue.", 1)); err != nil {
				t.Fatal(err)
			}
			if c, _ := d.recoveryCandidate(s.ID, false); c.reason != continuation.Continue {
				t.Fatalf("hold survived fulfillment %+v", c)
			}
		})
	}
}

func TestRecoveryGoalPrompt(t *testing.T) {
	g := claudegoal.State{Status: claudegoal.StatusActive, Objective: "original", Created: 12, Continuations: 4}
	next := claudegoal.OnPrompt(g, continuation.Prompt(continuation.Cancel), time.Now())
	if next.Objective != g.Objective || next.Created != g.Created || next.Continuations != 5 {
		t.Fatalf("goal changed %+v", next)
	}
}

func TestRecoveryNativeRestart(t *testing.T) {
	isolateControl(t)
	t.Setenv("AMUX_JAIL", "off")
	d := New("", nil, time.Hour)
	enableRecovery(t, d)
	d.engine = newFakeEngine()
	d.codex = codexapp.NewManager(t.Context(), "")
	t.Cleanup(func() { d.cancelDeferredLife(); d.deferredWG.Wait(); d.codex.Shutdown() })
	root := putCoordinator(t, "wg", "codex")
	d.sessions = []core.Session{{ID: root.ID, IsRoot: true, Role: store.RoleCoordinator, ControlMode: hp.ControlModeStructured}}
	launch := func(server *goalAppServer) *codexapp.Supervisor {
		sup, err := d.codex.Ensure(t.Context(), root.ID, root.Dir, nil, []string{"sleep", "60"}, server.endpoint, "", "", "", codexapp.LaunchOptions{Goals: true, ScheduledRecovery: d.managedRecovery(root)})
		if err != nil {
			t.Fatal(err)
		}
		return sup
	}
	server := newGoalAppServer(t)
	launch(server)
	goal := map[string]any{"threadId": server.threadID, "objective": "ship", "status": "active", "createdAt": 123}
	server.notify("turn/started", map[string]any{"threadId": server.threadID, "turn": map[string]any{"id": "old"}})
	server.notify("turn/completed", map[string]any{"threadId": server.threadID, "turn": map[string]any{"id": "old", "status": "completed"}})
	server.notify("thread/goal/updated", map[string]any{"threadId": server.threadID, "goal": goal})
	deadline := time.Now().Add(5 * time.Second)
	for codexapp.ActiveGoalKey(root.ID, server.threadID) == "" || codexapp.ResumeThread(root.ID, "") == "" {
		if time.Now().After(deadline) {
			t.Fatal("no saved native goal")
		}
		time.Sleep(time.Millisecond * 10)
	}
	d.codex.Close(root.ID)
	d.pendingRestore = []restartRecord{{Key: engine.Key{AgentID: root.ID, Tab: panespec.TabAgent}, Runtime: "codex", Conversation: root.ClaudeID}}
	d.restoreLiveAgents(t.Context())
	if r, err := readRecovery(root.ID); err != nil || r.Reason != continuation.Restart || r.Attempts != 0 {
		t.Fatalf("restore did not stage native goal %+v %v", r, err)
	}
	goal["status"] = "paused"
	resumed := newGoalAppServer(t, goal)
	sup := launch(resumed)
	if sup.PendingRecovery() == "" {
		t.Fatal("lost native restart intent")
	}
	now := time.Now()
	d.sessions[0].SubState = hp.RollupWaitingReview
	d.recoveryTick(t.Context(), root.ID, now.Add(-time.Hour))
	d.sessions[0].SubState = ""
	d.recoveryTick(t.Context(), root.ID, now)
	r, err := readRecovery(root.ID)
	if err != nil || r.Reason != continuation.Restart || !r.Due.After(now) {
		t.Fatalf("no stagger %+v %v", r, err)
	}
	capped := r
	capped.Attempts = 3
	if err := capped.save(root.ID); err != nil {
		t.Fatal(err)
	}
	d.recoveryTick(t.Context(), root.ID, now.Add(time.Minute))
	if len(resumed.starts)+len(resumed.sets) != 0 {
		t.Fatal("native restart bypassed review, stagger or cap")
	}
	if err := r.save(root.ID); err != nil {
		t.Fatal(err)
	}
	d.recoveryTick(t.Context(), root.ID, now.Add(time.Minute))
	d.recoveryTick(t.Context(), root.ID, now.Add(2*time.Minute))
	if len(resumed.starts) != 1 || len(resumed.sets) != 1 {
		t.Fatalf("starts %d sets %d", len(resumed.starts), len(resumed.sets))
	}
	if start := <-resumed.starts; !strings.Contains(start, continuation.Prompt(continuation.Restart)) || !strings.Contains(start, server.threadID) {
		t.Fatal(start)
	}
	if set := <-resumed.sets; !strings.Contains(set, `"status":"active"`) || strings.Contains(set, "objective") || strings.Contains(set, "budget") {
		t.Fatal(set)
	}
}
