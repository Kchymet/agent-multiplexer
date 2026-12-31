package daemon

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"amux/internal/access"
	"amux/internal/agent"
	"amux/internal/codexapp"
	"amux/internal/core"
	"amux/internal/engine"
	"amux/internal/items"
	"amux/internal/panespec"
	"amux/internal/queue"
	"amux/internal/store"
	hp "github.com/kchymet/agent-multiplexer/harnessproto"
)

func decisionID(it items.Item) string {
	if it.Revision == 0 && it.Raised <= 1 {
		return queue.EntryID(queue.KindDecision, it.ID)
	}
	return queue.EntryID(queue.KindDecision, it.ID, fmt.Sprint(it.Revision), fmt.Sprint(it.Raised))
}

func (d *Daemon) answerRecorded(id string) bool {
	if d.queue.wasAnswered(id, time.Now()) {
		return true
	}
	if d.answers == nil {
		return false
	}
	ok, err := d.answers.Answered(id)
	if err != nil {
		log.Printf("read inbox answer: %v", err)
	}
	return ok
}

func goneAnswer() core.Result {
	return core.Result{Type: "result", Code: codeAskerGone, Error: "the question is no longer open or the runtime changed"}
}

func duplicateAnswer() core.Result {
	return core.Result{Type: "result", Code: codeAnswered, Error: "this entry was already answered"}
}

// A permission event can precede the next snapshot. Validate against
// the runtime itself, without depending on the rail's waiting state.
func (d *Daemon) acceptPermission(ctx context.Context, a core.Action) core.Result {
	rid, gen := a.Fields[core.SteerRequestID], a.Fields[access.RuntimeGenerationField]
	if rid == "" || gen == "" || a.ID == "" {
		return goneAnswer()
	}
	id := queue.EntryID(queue.KindPermission, a.ID, gen, rid)
	if d.answerRecorded(id) {
		return duplicateAnswer()
	}
	src := d.queueSources()
	sess, found, err := src.lookup(a.ID)
	if err != nil || !found || sess.Archived {
		return goneAnswer()
	}
	for _, p := range src.perms(a.ID, sess) {
		if p.RequestID == rid && p.Generation == gen {
			group := sess.RootID
			if sess.Role() == store.RoleCoordinator {
				group = sess.ID
			}
			return d.acceptAnswer(ctx, queue.Entry{
				ID: id, Kind: queue.KindPermission, Session: a.ID, Workgroup: group,
				RequestID: rid, RuntimeGeneration: gen, Title: "permission: " + firstNonEmpty(p.Tool, "tool call"),
			}, a.Fields)
		}
	}
	return goneAnswer()
}

func (d *Daemon) acceptAnswer(ctx context.Context, e queue.Entry, f map[string]string) core.Result {
	if d.answers == nil {
		return fail("inbox delivery store unavailable")
	}
	a := store.Answer{Entry: e, Target: e.Session, Accepted: time.Now().UnixMilli()}
	text := strings.TrimSpace(f[core.QueueTextField])
	var it *items.Item
	var note string
	outcome := hp.QuestionAnswered
	choice, form, decision := f[core.QueueChoiceField], f[core.QueueFormField], f[core.SteerDecision]
	if (e.Kind != queue.KindPermission && decision != "") || (e.Kind == queue.KindPermission && text != "") ||
		(e.Kind != queue.KindQuestion && (choice != "" || form != "")) || (form != "" && (text != "" || choice != "")) {
		return fail("incompatible answer fields")
	}
	switch e.Kind {
	case queue.KindPermission:
		a.Decision = f[core.SteerDecision]
		if a.Decision != core.SteerAllow && a.Decision != core.SteerDeny && a.Decision != core.SteerAllowSession {
			return fail("permission requires allow, deny or allow_session")
		}
		if e.RuntimeGeneration == "" {
			return goneAnswer()
		}
	case queue.KindQuestion:
		ans, legacy, r := questionAnswer(e, f)
		if !r.OK {
			return r
		}
		switch {
		case e.Form == nil:
			choices := queue.ParseChoices(f[core.QueueChoiceField])
			if !queue.ValidChoices(e.Questions, choices) {
				return fail("invalid choice")
			}
			a.Text = queue.FormatAnswer(e.Questions, choices, text)
		case !legacy || e.Form.Delivery == hp.DeliveryStructured:
			if e.Form.Source == hp.FormSourceCodexUserInput && e.RuntimeGeneration == "" {
				return goneAnswer()
			}
			a.Form = &ans
			if ans.Action == hp.FormActionCancel {
				outcome = hp.QuestionCancelled
			}
		default:
			a.Text = typedReply(*e.Form, ans)
			outcome = hp.QuestionCancelled
		}
	case queue.KindGoalInput, queue.KindDecision:
		a.Text = text
		if e.Item != "" {
			item, found, err := d.answers.Item(e.Item)
			if err != nil {
				return fail("read decision: %v", err)
			}
			if !found || decisionID(item) != e.ID {
				return goneAnswer()
			}
			it = &item
			note, err = items.CleanNote("answered: " + boundRunes(text, items.MaxNoteRunes-len("answered: ")-1))
			if err != nil {
				return fail("%v", err)
			}
			for _, ev := range item.History {
				if ev.Action == items.EventEscalated && ev.By == item.Workgroup && ev.By != "" {
					c, ok, err := d.queueSources().lookup(ev.By)
					if err != nil {
						return fail("read coordinator: %v", err)
					}
					if ok && !c.Archived && c.Role() == store.RoleCoordinator {
						a.Target = c.ID
					}
				}
			}
		}
	default:
		return fail("unknown queue entry kind")
	}
	if a.Text == "" && a.Form == nil && a.Decision == "" {
		return fail("an answer needs text or a choice")
	}
	sess, found, err := d.queueSources().lookup(a.Target)
	if err != nil {
		return fail("read target: %v", err)
	}
	if !found || sess.Archived {
		if it == nil {
			return goneAnswer()
		}
		a.TargetCreated = -1
	} else {
		a.TargetCreated = sess.Created
		if a.Text != "" {
			keys := agent.HarnessFor(sess.Agent).Keys()
			if keys.Steerable() {
				if _, err := steerPayload(core.SteerPrompt, keys, map[string]string{core.SteerText: a.Text}); err != nil {
					return fail("%v", err)
				}
			}
		}
	}
	ids, err := d.answers.SessionIdentities([]string{a.Target, e.Workgroup})
	if err != nil {
		return fail("read delivery identity: %v", err)
	}
	a.TargetIdentity, a.GroupIdentity = ids[a.Target], ids[e.Workgroup]
	a.Generation = d.permissions.answerGeneration(a.Target)
	if e.RuntimeGeneration != "" && a.Generation != e.RuntimeGeneration {
		return goneAnswer()
	}
	if err := revalidateDeferred(ctx); err != nil {
		return fail("authorization changed: %v", err)
	}
	err = d.answers.SaveAnswer(a, it, note)
	switch {
	case errors.Is(err, store.ErrAnswered):
		return duplicateAnswer()
	case errors.Is(err, store.ErrDecisionGone):
		return goneAnswer()
	case err != nil:
		return fail("save answer: %v", err)
	}
	if e.Kind == queue.KindQuestion {
		d.questionWatch.noteOutcome(e.ID, outcome)
	}
	d.queue.markAnswered(e.ID, time.Now())
	d.triggerPoll()
	select {
	case d.answerWake <- struct{}{}:
	default:
	}
	return ok()
}

// Each target has at most one in-flight head. A delayed head also blocks
// its successors in SQL. Only this loop owns active, including at shutdown.
func (d *Daemon) answerLoop(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var wg sync.WaitGroup
	defer wg.Wait()
	done := make(chan string, 8)
	active := map[string]bool{}
	var prune time.Time
	for ctx.Err() == nil {
		now := time.Now()
		if now.After(prune) {
			if err := d.answers.PruneAnswers(now); err != nil {
				log.Printf("prune inbox deliveries: %v", err)
			}
			prune = now.Add(time.Hour)
		}
		heads, err := d.answers.AnswerHeads(now.UnixMilli())
		if err != nil {
			log.Printf("read inbox deliveries: %v", err)
		}
		for _, a := range heads {
			if active[a.Target] || len(active) >= cap(done) {
				continue
			}
			active[a.Target] = true
			wg.Add(1)
			go func() {
				defer wg.Done()
				d.processAnswer(ctx, a)
				select {
				case done <- a.Target:
				case <-ctx.Done():
				}
			}()
		}
		select {
		case <-ctx.Done():
			return
		case id := <-done:
			delete(active, id)
		case <-tick.C:
		case <-d.answerWake:
		}
	}
}

const uncertainDelivery = "Delivery is unconfirmed. Check the pane and transcript before resending. The agent may already have received this answer."

func (d *Daemon) processAnswer(ctx context.Context, a store.Answer) {
	reason := uncertainDelivery
	var retryAt int64
	if !a.Fenced {
		if err := d.answers.FenceAnswer(a); err != nil {
			log.Printf("fence inbox answer %s: %v", a.Entry.ID, err)
			return
		}
		var retry bool
		reason, retry = d.sendAnswer(ctx, a)
		if retry && a.Attempts < 7 && time.Since(time.UnixMilli(a.Accepted)) < 5*time.Minute {
			retryAt = time.Now().Add(time.Second << a.Attempts).UnixMilli()
		}
	}
	if err := d.answers.SettleAnswer(a, retryAt, reason, time.Now().UnixMilli()); err != nil {
		// Leave the fence intact. A later pass must report uncertainty.
		log.Printf("record inbox delivery %s: %v", a.Entry.ID, err)
		return
	}
	if retryAt == 0 {
		level, status := core.JournalInfo, "delivered"
		if reason != "" {
			level, status = core.JournalError, "failed: "+reason
		}
		journal(a.Target, level, "inbox answer "+a.Entry.ID+" "+status)
		d.triggerPoll()
	}
}

// The bool permits retry only when we know no answer reached a transport.
// Never include a runtime error (which may quote a secret) in a public item.
func (d *Daemon) sendAnswer(ctx context.Context, a store.Answer) (string, bool) {
	e := a.Entry
	release, ok := d.tryAdmitSession(a.Target)
	if !ok {
		return "The session is busy.", true
	}
	defer release()
	if ctx.Err() != nil || d.selfUpdate.restart.Load() {
		return "The daemon is restarting.", true
	}
	src := d.queueSources()
	sess, found, err := src.lookup(a.Target)
	if err != nil {
		return "Could not read the session.", true
	}
	if !found || sess.Archived || sess.Created != a.TargetCreated {
		return "The original agent is gone.", false
	}
	ids, err := d.answers.SessionIdentities([]string{a.Target, e.Workgroup})
	if err != nil {
		return "Could not verify the agent identity.", true
	}
	if ids[a.Target] != a.TargetIdentity || ids[e.Workgroup] != a.GroupIdentity {
		return "The session or its workgroup was replaced.", false
	}
	gen, _ := d.permissions.generation(a.Target)
	// A goal and a decision belong to the durable session. A permission,
	// a JSON-RPC request or pane selector belongs to one live runtime.
	durable := e.Kind == queue.KindDecision || e.Kind == queue.KindGoalInput
	if !durable && gen != a.Generation {
		return "The original runtime is gone.", false
	}
	if e.Kind == queue.KindPermission {
		act := core.Action{Action: core.ActionSteer, ID: e.Session, Fields: map[string]string{
			core.SteerVerb: core.SteerPermission, core.SteerDecision: a.Decision,
			core.SteerRequestID: e.RequestID, access.RuntimeGenerationField: e.RuntimeGeneration}}
		if err := d.steer(ctx, act); err != nil {
			return "Permission request closed or write failed. " + uncertainDelivery, false
		}
		return "", false
	}
	if a.Form != nil {
		if e.Form.Delivery != hp.DeliveryStructured {
			return "This question requires an answer in the agent’s pane.", false
		}
		switch e.Form.Source {
		case hp.FormSourceClaudeAsk:
			if err := d.holdAnswer(e.Session, e.ToolUseID, e.Form.Deadline, *a.Form); err != nil {
				return "Claude released, cancelled or could not accept this answer.", false
			}
			return "", false
		case hp.FormSourceCodexUserInput:
			if d.codex == nil {
				return "Codex stopped.", false
			}
			sup, ok := d.codex.Get(e.Session)
			if !ok {
				return "Codex stopped.", false
			}
			err := sup.AnswerUserInput(e.RequestID, *a.Form)
			if codexapp.IsDuplicate(err) || codexapp.IsStale(err) {
				return "Codex closed this question.", false
			}
			if err != nil {
				return uncertainDelivery, false
			}
			return "", false
		}
		return "The question has no supported delivery channel.", false
	}
	text := a.Text
	if e.Kind == queue.KindDecision {
		text = fmt.Sprintf("The user answered decision item %s %q:\n\n%s", e.Item, e.Title, text)
	} else {
		// Re-read only this target. Never wait for another session's
		// permissions or allow an unrelated selector to take the reply.
		src.rows = func() []core.Session {
			var out []core.Session
			for _, r := range d.queueSources().rows() {
				if r.ID == e.Session {
					out = append(out, r)
				}
			}
			return out
		}
		src.inbox = func() ([]items.Item, error) { return nil, nil }
		src.perms = func(string, store.Session) []queuePermission { return nil }
		entries, _, _, errs := d.deriveQueue(src)
		if len(errs) > 0 {
			return "Could not recheck the question.", true
		}
		if len(entries) == 0 && durable && gen == "" {
			return "The agent has no live runtime.", true
		}
		if len(entries) != 1 || entries[0].ID != e.ID {
			return "The question was cancelled or replaced.", false
		}
		current := entries[0]
		if current.Session != e.Session || current.ToolUseID != e.ToolUseID {
			return "The question was cancelled or replaced.", false
		}
	}
	if len(d.holds.heldFor(a.Target)) != 0 {
		return "Another question is open.", true
	}
	if d.queuePromptFn != nil {
		r := d.queuePromptFn(ctx, a.Target, text)
		return r.Error, !r.OK
	}
	if gen == "" {
		return "The agent has no live runtime.", durable
	}
	d.noteSteer(a.Target)
	if d.codex != nil {
		if sup, ok := d.codex.Get(a.Target); ok {
			wait, err := sup.BeginPrompt(ctx, text)
			if err != nil {
				return uncertainDelivery, false
			}
			d.startDeferredContext(ctx, func(work context.Context) { _ = wait(work) })
			return "", false
		}
	}
	if d.engine == nil {
		return "The target pane is unavailable.", false
	}
	h := agent.HarnessFor(sess.Agent)
	in, ok := d.engine.Lookup(engine.Key{AgentID: a.Target, Tab: panespec.TabAgent})
	if !ok || !h.Keys().Steerable() {
		return "The target pane is unavailable.", false
	}
	if e.Kind != queue.KindQuestion && d.questionOpen(h, sess) {
		return "Another question is open.", true
	}
	payload, err := steerPayload(core.SteerPrompt, h.Keys(), map[string]string{core.SteerText: text})
	if err != nil {
		return "The answer cannot be typed into this pane.", false
	}
	// Bypass queueSteer: this record is the only owner of retries.
	started := false
	err = d.deliverTyped(ctx, typedRequest{beforeInput: func() { started = true }, harness: h, session: sess, instance: in, keys: h.Keys(), payload: payload, text: text})
	var busy *composerBusyError
	if errors.As(err, &busy) && !busy.typed && !started {
		return "The composer is busy.", true
	}
	if err != nil {
		return uncertainDelivery, false
	}
	return "", false
}
