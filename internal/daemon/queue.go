package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"amux/internal/agent"
	"amux/internal/amuxcfg"
	"amux/internal/claudegoal"
	"amux/internal/codexapp"
	"amux/internal/core"
	"amux/internal/items"
	"amux/internal/itemsvc"
	"amux/internal/queue"
	"amux/internal/runtimeevents"
	"amux/internal/sessionrpc"
	"amux/internal/store"
	"amux/internal/wsops"
	"github.com/kchymet/agent-multiplexer/harnessproto"
)

// The user question queue (internal/queue, docs/direct-console.md §4). Live
// entries are derived here at read time from the same signals the rail and the
// phone already use — #327's waiting state and #316's open-question reader for
// AskUserQuestion, the runtime permission records, and a Claude coordinator's
// goal file for `amux agent goal ask` — plus decision_needed items in the
// global inbox. Only the host (the user) answers or dismisses an entry; the
// daemon re-derives the entry before delivering, so an answer never lands on a
// question that went away or was replaced.

// Queue result codes (core.Result.Code).
const (
	codeAskerGone = "asker_gone" // the question is no longer open
	codeAnswered  = "answered"   // someone already answered it
)

// queueAnsweredTTL bounds the in-memory cache of durable answer IDs.
const queueAnsweredTTL = 10 * time.Minute

// maxQueueBodyRunes bounds an entry's body (question text, goal note).
const maxQueueBodyRunes = 4000

// queueState caches entries the user hid and
// entries recently answered. Both are keyed by deterministic entry id, so a new
// question (a new tool call, request or ask) is a new entry.
type queueState struct {
	mu        sync.Mutex
	dismissed map[string]time.Time
	answered  map[string]time.Time
	// claims cover validation and commit. SQLite arbitrates across restarts.
	claims map[string]harnessproto.FormClaim
}

// claim takes id for by, or reports the claim already held.
func (q *queueState) claim(id, by string, now time.Time) (harnessproto.FormClaim, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if c, held := q.claims[id]; held {
		return c, false
	}
	if q.claims == nil {
		q.claims = map[string]harnessproto.FormClaim{}
	}
	c := harnessproto.FormClaim{By: by, At: now.UnixMilli()}
	q.claims[id] = c
	return c, true
}

func (q *queueState) unclaim(id string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	delete(q.claims, id)
}

func (q *queueState) claimOf(id string) (harnessproto.FormClaim, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	c, ok := q.claims[id]
	return c, ok
}

func (q *queueState) isDismissed(id string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	_, ok := q.dismissed[id]
	return ok
}

func (q *queueState) dismiss(id string, now time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.dismissed == nil {
		q.dismissed = map[string]time.Time{}
	}
	q.dismissed[id] = now
}

func (q *queueState) markAnswered(id string, now time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.answered == nil {
		q.answered = map[string]time.Time{}
	}
	q.answered[id] = now
	for k, at := range q.answered {
		if now.Sub(at) > queueAnsweredTTL {
			delete(q.answered, k)
		}
	}
}

func (q *queueState) wasAnswered(id string, now time.Time) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	at, ok := q.answered[id]
	return ok && now.Sub(at) <= queueAnsweredTTL
}

// prune forgets dismissals of entries no longer derived (the question was
// answered elsewhere or went away), so memory stays bounded by what is open.
func (q *queueState) prune(live map[string]bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for id := range q.dismissed {
		if !live[id] {
			delete(q.dismissed, id)
		}
	}
}

// steerAnswerAction maps a SteerAnswer steer (harnessproto.VerbAnswer) onto
// the queue answer it is: the request id names the entry, the answer is its
// form answer, and the steered session binds it.
func steerAnswerAction(a core.Action) core.Action {
	return core.Action{Action: core.ActionQueueAnswer, Fields: map[string]string{
		core.QueueEntryField:   a.Fields[core.SteerRequestID],
		core.QueueFormField:    a.Fields[core.SteerAnswerField],
		core.QueueSessionField: firstNonEmpty(a.ID, "-"),
		core.QueueByField:      "cloud",
	}}
}

// isQueueVerb reports whether an action is a queue verb.
func isQueueVerb(verb string) bool {
	return verb == core.ActionQueueAnswer || verb == core.ActionQueueDismiss || verb == core.ActionQueueRelease
}

// queueSources is what deriving the queue reads; tests replace it.
type queueSources struct {
	rows      func() []core.Session
	lookup    func(id string) (store.Session, bool, error)
	questions func(h agent.Harness, s store.Session) []openQuestion
	perms     func(id string, s store.Session) []queuePermission
	// inputs lists a structured Codex session's open request-user-input
	// requests (nil: none).
	inputs func(id string) []codexapp.UserInput
	goal   func(s store.Session) (claudegoal.State, error)
	inbox  func() ([]items.Item, error)
	// origins reads the sessions inbox items came from (nil: every origin
	// not in rows counts as gone).
	origins func(ids []string) (map[string]store.Session, error)
	// closed lists recently closed global inbox items (QueueAllField; nil:
	// none).
	closed func(limit int) ([]items.Item, bool, error)
}

// openQuestion is one unanswered AskUserQuestion call: its legacy questions
// and, when its input parsed as one, the full v2 form (previews included).
type openQuestion struct {
	ToolUseID string
	Questions []queue.Question
	Form      *harnessproto.Form
}

// form is the question's v2 form, built from the legacy questions when the
// source did not provide one.
func (q openQuestion) form() harnessproto.Form {
	if q.Form != nil {
		return *q.Form
	}
	raw, _ := json.Marshal(struct {
		Questions []queue.Question `json:"questions"`
	}{q.Questions})
	f, _ := queue.ClaudeForm(raw)
	return f
}

// queuePermission is one open permission request with its bound generation.
type queuePermission struct {
	RequestID, Generation, Tool, Action string
}

func (d *Daemon) queueSources() queueSources {
	if d.queueSourcesFn != nil {
		return d.queueSourcesFn()
	}
	return queueSources{
		rows:      func() []core.Session { return d.snapshot().Sessions },
		lookup:    lookupSession,
		questions: claudeOpenQuestions,
		perms:     d.openPermissionsFor,
		inputs:    d.openUserInputsFor,
		goal:      readHookGoal,
		inbox:     readGlobalInbox,
		origins:   readItemOrigins,
		closed:    readClosedGlobalInbox,
	}
}

// readItemOrigins reads the given sessions on one read-only handle; the
// console and overseer resolve as their synthetic sessions.
func readItemOrigins(ids []string) (map[string]store.Session, error) {
	out := make(map[string]store.Session, len(ids))
	var rest []string
	for _, id := range ids {
		if s, ok := wsops.SyntheticSession(id); ok {
			out[id] = s
		} else {
			rest = append(rest, id)
		}
	}
	if len(rest) == 0 {
		return out, nil
	}
	db, err := store.OpenReadOnly()
	if err != nil {
		return out, err
	}
	defer db.Close()
	for _, id := range rest {
		s, found, err := db.GetSession(id)
		if err != nil {
			return out, err
		}
		if found {
			out[id] = s
		}
	}
	return out, nil
}

// readGlobalInbox lists the global inbox owner's active items.
func readGlobalInbox() ([]items.Item, error) {
	db, err := store.OpenReadOnly()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	list, _, err := db.Items(store.ItemFilter{IncludeOrphans: true, Recipient: items.GlobalInbox(), States: []string{items.StateOpen, items.StateAcknowledged}})
	return list, err
}

// readClosedGlobalInbox lists the global inbox's most recently closed items
// (at most limit; truncated when there are more).
func readClosedGlobalInbox(limit int) ([]items.Item, bool, error) {
	db, err := store.OpenReadOnly()
	if err != nil {
		return nil, false, err
	}
	defer db.Close()
	return db.Items(store.ItemFilter{Recipient: items.GlobalInbox(), States: []string{items.StateDismissed, items.StateDone}, Limit: limit})
}

// openPermissionsFor lists a session's open permission requests, each bound to
// the current runtime generation (the binding the `permission` verb checks).
// A request that cannot be bound (no live runtime) is listed without one and
// cannot be answered until it can.
func (d *Daemon) openPermissionsFor(id string, s store.Session) []queuePermission {
	var out []queuePermission
	seen := map[string]bool{}
	add := func(p queuePermission) {
		if p.RequestID == "" || seen[p.RequestID] {
			return
		}
		seen[p.RequestID] = true
		// Do not block a queue read behind the delivery of this request.
		if gen := d.permissions.answerGeneration(id); gen != "" && d.answerRecorded(queue.EntryID(queue.KindPermission, id, gen, p.RequestID)) {
			return
		}
		gen, err := d.bindPermissionRequest(id, p.RequestID)
		if err != nil {
			return
		}
		p.Generation = gen
		out = append(out, p)
	}
	if d.codex != nil {
		if sup, ok := d.codex.Get(id); ok {
			for _, rid := range sup.OpenApprovals() {
				add(queuePermission{RequestID: rid})
			}
		}
	}
	rec := permissionRecord(agent.HarnessFor(s.Agent), s)
	if rec.Path != "" {
		for _, p := range runtimeevents.OpenPermissions(rec) {
			add(queuePermission{RequestID: p.RequestID, Tool: p.Tool, Action: p.Action})
		}
	}
	return out
}

// openUserInputsFor lists a structured Codex session's open request-user-input
// requests.
func (d *Daemon) openUserInputsFor(id string) []codexapp.UserInput {
	if d.codex == nil {
		return nil
	}
	sup, ok := d.codex.Get(id)
	if !ok {
		return nil
	}
	return sup.OpenUserInputs()
}

// claudeOpenQuestions returns a live Claude session's unanswered
// AskUserQuestion calls with their questions (the same tail reading as
// claudeQuestionOpen, #316).
func claudeOpenQuestions(h agent.Harness, sess store.Session) []openQuestion {
	if agent.Canonical(sess.Agent) != harnessproto.RuntimeClaude {
		return nil
	}
	switch h.RailState(sess) {
	case core.StateRunning, core.StateWaiting:
	default:
		return nil
	}
	path, ok := h.RuntimeTranscriptPath(sess)
	if !ok {
		return nil
	}
	return claudeOpenQuestionsIn(path)
}

// claudeOpenQuestionsIn reads a transcript tail's open AskUserQuestion calls.
func claudeOpenQuestionsIn(path string) []openQuestion {
	lines, ok := transcriptTail(path)
	if !ok {
		return nil
	}
	st := &runtimeevents.ClaudeState{}
	var open []openQuestion
	for _, line := range lines {
		for _, ev := range runtimeevents.MapClaudeLine([]byte(line), st) {
			switch ev.Type {
			case harnessproto.TypeToolCall:
				var p struct {
					Title    string          `json:"title"`
					RawInput json.RawMessage `json:"raw_input"`
				}
				if json.Unmarshal(ev.Payload, &p) != nil || p.Title != claudeQuestionTool || ev.ItemID == "" {
					continue
				}
				qs, ok := queue.ParseQuestions(p.RawInput)
				if !ok {
					continue
				}
				oq := openQuestion{ToolUseID: ev.ItemID, Questions: qs}
				if f, ok := queue.ClaudeForm(p.RawInput); ok {
					oq.Form = &f
				}
				open = append(open, oq)
			case harnessproto.TypeToolResult:
				for i := range open {
					if open[i].ToolUseID == ev.ItemID {
						open = append(open[:i], open[i+1:]...)
						break
					}
				}
			case harnessproto.TypeTurnStart:
				open = nil
			}
		}
	}
	return open
}

// deriveQueue builds every live entry and every decision_needed entry. A
// source that fails is reported in errs and the rest of the queue stands.
func (d *Daemon) deriveQueue(src queueSources) (entries []queue.Entry, inbox []queue.InboxItem, rows []core.Session, errs []string) {
	rows = src.rows()
	for _, row := range rows {
		if row.Archived || row.Section == core.SectionArchived || row.Kind == "repo" && row.Role == "" {
			continue
		}
		goalInput := row.Supervision != nil && row.Supervision.Goal == claudegoal.StatusInput
		structured := row.ControlMode == harnessproto.ControlModeStructured
		if row.State != core.StateWaiting && !goalInput && !structured {
			continue
		}
		sess, found, err := src.lookup(row.ID)
		if err != nil || !found || sess.Archived {
			continue
		}
		workgroup := row.RootID
		if row.IsRoot && row.Role == store.RoleCoordinator {
			workgroup = row.ID
		}
		base := queue.Entry{Session: row.ID, SessionTitle: row.Title, Workgroup: workgroup}
		h := agent.HarnessFor(sess.Agent)
		gen := d.permissions.answerGeneration(row.ID)
		identity := questionIdentity(sess)
		perms := src.perms(row.ID, sess)
		for _, p := range perms {
			e := base
			e.Kind = queue.KindPermission
			e.ID = queue.EntryID(queue.KindPermission, row.ID, p.Generation, p.RequestID)
			e.RequestID, e.RuntimeGeneration, e.Tool, e.Action = p.RequestID, p.Generation, p.Tool, p.Action
			e.Title = "permission: " + firstNonEmpty(p.Tool, "tool call")
			e.Body = boundRunes(p.Action, maxQueueBodyRunes)
			entries = append(entries, e)
		}
		asked := false
		if src.inputs != nil {
			for _, in := range src.inputs(row.ID) {
				if len(in.Form.Questions) == 0 {
					continue
				}
				asked = true
				e := base
				e.Kind = queue.KindQuestion
				e.ID = queue.EntryID(queue.KindQuestion, row.ID, gen, "codex-input", in.RequestID)
				e.RequestID, e.RuntimeGeneration = in.RequestID, gen
				f := in.Form
				e.Form = &f
				e.Title = boundRunes(f.Questions[0].Question, 200)
				if len(f.Questions) > 1 {
					e.Title += fmt.Sprintf(" (+%d more)", len(f.Questions)-1)
				}
				queue.ProjectLegacy(&e)
				entries = append(entries, e)
			}
		}
		seenCalls := map[string]bool{}
		if row.State == core.StateWaiting {
			for _, q := range src.questions(h, sess) {
				seenCalls[q.ToolUseID] = true
				asked = true
				e := base
				e.Kind = queue.KindQuestion
				e.ID = queue.EntryID(queue.KindQuestion, row.ID, identity, q.ToolUseID)
				e.ToolUseID, e.Questions = q.ToolUseID, q.Questions
				e.Title = boundRunes(q.Questions[0].Question, 200)
				if len(q.Questions) > 1 {
					e.Title += fmt.Sprintf(" (+%d more)", len(q.Questions)-1)
				}
				if f := q.form(); len(f.Questions) > 0 {
					f.Delivery = d.formDelivery(h, sess, q.ToolUseID, f)
					if hq, ok := d.holds.get(row.ID, q.ToolUseID); ok && d.holds.isHeld(row.ID, q.ToolUseID) {
						f.Deadline = hq.deadline.UnixMilli()
					}
					e.Form = &f
					queue.ProjectLegacy(&e)
				}
				entries = append(entries, e)
			}
		}
		if held := heldQuestionEntries(d.holds.heldFor(row.ID), base, identity, seenCalls); len(held) > 0 {
			asked = true
			entries = append(entries, held...)
		}
		// A coordinator wrapping up runs `goal ask` and then AskUserQuestion for
		// the same question (wrapUpAsk): the question, with its options, is the
		// one entry; answering it resumes the goal too.
		if goalInput && !asked && agent.HookGoals(sess) {
			st, err := src.goal(sess)
			if err != nil {
				errs = append(errs, fmt.Sprintf("goal %s: %v", row.ID, err))
			} else if st.Status == claudegoal.StatusInput {
				e := base
				e.Kind = queue.KindGoalInput
				e.ID = queue.EntryID(queue.KindGoalInput, row.ID, identity, fmt.Sprint(st.Created), fmt.Sprint(st.Updated), st.Note)
				e.Title = boundRunes(firstNonEmpty(st.Note, "the coordinator needs your input"), 200)
				e.Body = boundRunes(st.Note, maxQueueBodyRunes)
				e.Created = st.Updated
				entries = append(entries, e)
			}
		}
	}
	list, err := src.inbox()
	if err != nil {
		errs = append(errs, fmt.Sprintf("global inbox: %v", err))
	}
	inbox, oerr := inboxItems(list, rows, src.origins, true)
	if oerr != nil {
		errs = append(errs, fmt.Sprintf("global inbox origins: %v", oerr))
	}
	// Use the projected entry ID so listing and answer lookup agree on ownership.
	for _, it := range inbox {
		if it.Entry == "" {
			continue
		}
		entries = append(entries, queue.Entry{
			Decision: it.Decision, ID: it.Entry, Kind: queue.KindDecision,
			Session: it.Source, Workgroup: it.Workgroup, Item: it.ID,
			Title: it.Title, Body: boundRunes(it.Detail, maxQueueBodyRunes), Suggest: it.Suggest,
			PRs: it.PRs, Links: it.Links, Created: it.Created,
		})
	}
	return entries, inbox, rows, errs
}

// inboxItems projects the global inbox's active items for the user, each
// labelled with its source and workgroup names and whether its origin (its
// workgroup, else its source) is archived or gone. Names and lifecycle come
// from the rail snapshot, then the store for sessions the rail does not show.
func inboxItems(list []items.Item, rows []core.Session, origins func([]string) (map[string]store.Session, error), active bool) ([]queue.InboxItem, error) {
	type info struct {
		title    string
		archived bool
	}
	known := make(map[string]info, len(rows))
	for _, r := range rows {
		known[r.ID] = info{title: r.Title, archived: r.Archived || r.Section == core.SectionArchived}
	}
	var missing []string
	asked := map[string]bool{}
	need := func(id string) {
		if _, ok := known[id]; !ok && id != "" && !asked[id] {
			asked[id] = true
			missing = append(missing, id)
		}
	}
	for _, it := range list {
		need(it.Source)
		need(it.Workgroup)
	}
	var err error
	if len(missing) > 0 && origins != nil {
		var found map[string]store.Session
		found, err = origins(missing)
		for id, s := range found {
			known[id] = info{title: s.Display(), archived: s.Archived}
		}
	}
	out := make([]queue.InboxItem, 0, len(list))
	for _, it := range list {
		if it.Active() != active {
			continue
		}
		v := queue.NewInboxItem(it, maxInboxDetailRunes)
		v.SourceTitle = known[it.Source].title
		v.WorkgroupTitle = known[it.Workgroup].title
		origin, seen := known[v.Origin()]
		switch {
		case seen:
			v.OriginArchived = origin.archived
		case err == nil:
			// Not on the rail and not in the store: deleted. (A failed origin
			// read labels nothing rather than guessing.)
			v.OriginGone = true
		}
		source, found := known[it.Source]
		v.Orphaned = active && (it.Orphaned || v.Archived() || source.archived || (!found && err == nil && origins != nil))
		if v.Orphaned {
			v.Entry = ""
		}
		out = append(out, v)
	}
	return out, err
}

// maxInboxDetailRunes is the detail the overview carries: all of it (a raise
// is validated to items.MaxDetailRunes), so the host's full-detail view is
// the whole item. Only a bounded session read drops detail (boundedOverview),
// and marks each item it dropped it from.
const maxInboxDetailRunes = items.MaxDetailRunes

// maxClosedInboxItems bounds the recently closed items an --all read lists.
const maxClosedInboxItems = 100

// queueOverview is the QueryQueue read: entries (dismissed ones only when
// asked), counts, the global inbox counts and the workgroup summary.
func (d *Daemon) queueOverview(fields map[string]string) queue.Overview {
	entries, inbox, rows, errs := d.deriveQueue(d.queueSources())
	live := make(map[string]bool, len(entries))
	all := fields[core.QueueAllField] == "1"
	out := entries[:0]
	for _, e := range entries {
		live[e.ID] = true
		if d.answerRecorded(e.ID) {
			continue // answered; gone once the runtime records it
		}
		e.Dismissed = d.queue.isDismissed(e.ID)
		if c, held := d.queue.claimOf(e.ID); held && e.Form != nil {
			f := *e.Form
			f.Claim = &c
			e.Form = &f
		}
		if e.Dismissed && !all {
			continue
		}
		out = append(out, e)
	}
	d.queue.prune(live)
	queue.Sort(out)
	ov := queue.Overview{
		ActionableDecisions: amuxcfg.ResolveActionableDecisions(),
		Entries:             out, Counts: queue.Count(out), Inbox: queue.CountInbox(inbox), Items: inbox,
		Summary: queue.Summarize(rows, out), Errors: errs,
	}
	if all {
		if d.answers != nil {
			var err error
			ov.Deliveries, err = d.answers.Deliveries("")
			if err != nil {
				ov.Errors = append(ov.Errors, err.Error())
			}
		}
		src := d.queueSources()
		if src.closed != nil {
			list, more, err := src.closed(maxClosedInboxItems)
			if err == nil {
				ov.Closed, err = inboxItems(list, rows, src.origins, false)
				ov.ClosedTruncated = more
			}
			if err != nil {
				ov.Errors = append(ov.Errors, fmt.Sprintf("closed inbox items: %v", err))
			}
		}
	}
	return ov
}

// findQueueEntry re-derives the queue and returns the entry with id.
func (d *Daemon) findQueueEntry(id string) (queue.Entry, bool) {
	entries, _, _, _ := d.deriveQueue(d.queueSources())
	for _, e := range entries {
		if e.ID == id {
			return e, true
		}
	}
	return queue.Entry{}, false
}

// handleQueueAction serves ActionQueueAnswer and ActionQueueDismiss on the
// host path. Answer success means durable acceptance.
func (d *Daemon) handleQueueAction(ctx context.Context, a core.Action) core.Result {
	id := strings.TrimSpace(a.Fields[core.QueueEntryField])
	if id == "" {
		return fail("%s needs -f %s=<entry id> (amux inbox ls)", a.Action, core.QueueEntryField)
	}
	now := time.Now()
	e, found := d.findQueueEntry(id)
	if found && a.Fields[core.QueueSessionField] != "" && a.Fields[core.QueueSessionField] != e.Session {
		return goneAnswer() // not this session's question: never answer across sessions
	}
	if answered := d.answerRecorded(id); !found || answered {
		// Answered by amux: the runtime may not have recorded the answer yet,
		// so the entry can still derive, but it must not be answered twice.
		if answered {
			return core.Result{Type: "result", Code: codeAnswered, Error: fmt.Sprintf("queue entry %s was already answered", id)}
		}
		return core.Result{Type: "result", Code: codeAskerGone, Error: fmt.Sprintf("queue entry %s is no longer open (the question was answered, replaced or its session went away); `amux inbox ls` shows what is open, and you can still prompt the session directly", id)}
	}
	if a.Action == core.ActionQueueRelease {
		// Answer in the pane: hand a held Claude question back to its dialog.
		if e.Form == nil || e.Form.Source != harnessproto.FormSourceClaudeAsk || !d.releaseHold(e.Session, e.ToolUseID) {
			return fail("queue entry %s is not held; it is already in the agent's pane", id)
		}
		return ok()
	}
	if a.Action == core.ActionQueueDismiss {
		if e.Kind == queue.KindDecision {
			return d.queueItemState(ctx, e, items.VerbDismiss, "dismissed from the queue")
		}
		d.queue.dismiss(id, now)
		return ok()
	}
	// First answer wins: the claim is taken before anything is delivered, so
	// two concurrent answers cannot both reach the agent.
	by := firstNonEmpty(a.Fields[core.QueueByField], "host")
	if c, ok := d.queue.claim(id, by, now); !ok {
		return core.Result{Type: "result", Code: codeAnswered, Error: fmt.Sprintf("queue entry %s is already being answered (by %s at %s)",
			id, c.By, time.UnixMilli(c.At).Format(time.Kitchen))}
	}
	defer d.queue.unclaim(id)
	return d.acceptAnswer(ctx, e, a.Fields)
}

// formDelivery is how amux delivers an answer to an open form right now
// (harnessproto.Delivery*). Without a structured channel or a verified key
// path for this prompt it is DeliveryPane: a v2 answer requires manual recovery,
// while a legacy answer keeps the legacy typed reply.
//
// Driving Claude's drawn dialog by keys (DeliveryKeys, §4.2) stays gated off
// until its screens are captured from a real Claude Code and the dialog
// reader is verified against them: a released or unheld Claude question is
// answered in the pane (a legacy answer keeps the #316 typed reply).
func (d *Daemon) formDelivery(h agent.Harness, sess store.Session, toolUseID string, f harnessproto.Form) string {
	if f.Source == harnessproto.FormSourceClaudeAsk && d.holds.isHeld(sess.ID, toolUseID) {
		return harnessproto.DeliveryStructured
	}
	return harnessproto.DeliveryPane
}

// questionAnswer reads a question entry's answer: a v2 FormAnswer (form
// field), or a legacy one (choice/text) mapped onto the form. legacy reports
// the latter.
func questionAnswer(e queue.Entry, f map[string]string) (a harnessproto.FormAnswer, legacy bool, res core.Result) {
	if raw := strings.TrimSpace(f[core.QueueFormField]); raw != "" {
		if e.Form == nil {
			return a, false, fail("queue entry %s has no question form", e.ID)
		}
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&a); err != nil {
			return a, false, fail("invalid form answer: %v", err)
		}
		if dec.Decode(new(any)) != io.EOF {
			return a, false, fail("trailing data in form answer")
		}
		if err := harnessproto.ValidateAnswer(*e.Form, a); err != nil {
			return a, false, fail("%v", err)
		}
		return a, false, core.Result{OK: true}
	}
	text := strings.TrimSpace(f[core.QueueTextField])
	choices := queue.ParseChoices(f[core.QueueChoiceField])
	if e.Form == nil {
		return a, true, core.Result{OK: true} // no form: the legacy path alone
	}
	a, err := queue.LegacyAnswer(*e.Form, choices, text)
	switch {
	case errors.Is(err, queue.ErrNeedsNewerClient):
		return a, true, core.Result{Type: "result", Code: harnessproto.CodeNeedsNewerClient,
			Error: fmt.Sprintf("queue entry %s needs a newer amux client to answer (amux inbox answer, or the latest web/Android app)", e.ID)}
	case err != nil:
		if len(choices) == 0 && text == "" {
			return a, true, fail("an answer needs -f %s=<label> or -f %s=<text>", core.QueueChoiceField, core.QueueTextField)
		}
		return a, true, fail("%v (choice must name the question's option labels, one line per question, | between labels of a multi-select)", err)
	}
	return a, true, core.Result{OK: true}
}

// typedReply renders an answer as the legacy typed reply: the chosen labels
// (FormatAnswer), the free text, or a dismissal's message.
func typedReply(f harnessproto.Form, a harnessproto.FormAnswer) string {
	if a.Action == harnessproto.FormActionCancel {
		return a.Message
	}
	qs := queue.LegacyQuestions(f)
	choices := make([][]string, len(f.Questions))
	text := ""
	for _, qa := range a.Answers {
		for i, q := range f.Questions {
			if q.ID != qa.ID {
				continue
			}
			for _, idx := range qa.Selected {
				choices[i] = append(choices[i], q.Options[idx].Label)
			}
			if qa.Other != nil {
				choices[i] = append(choices[i], strings.TrimSpace(*qa.Other))
				if len(f.Questions) == 1 && len(qa.Selected) == 0 {
					choices[i], text = nil, strings.TrimSpace(*qa.Other)
				}
			}
		}
	}
	return queue.FormatAnswer(qs, choices, text)
}

func (d *Daemon) queueItemState(ctx context.Context, e queue.Entry, verb, note string) core.Result {
	return d.handleItemAction(itemsvc.WithHost(ctx), core.Action{Action: core.ActionItemState, ID: items.GlobalInbox(), Fields: map[string]string{
		core.ItemIDField: e.Item, core.ItemStateField: verb, core.ItemNoteField: note,
	}})
}

// boundedOverview keeps an overview within the session RPC response bound by
// dropping the newest-ranked entries (counts and summary stay whole).
func boundedOverview(o queue.Overview) queue.Overview {
	fits := func() bool {
		b, err := json.Marshal(o)
		return err == nil && len(b) <= sessionrpc.MaxResponseBody-512
	}
	if !fits() {
		o.Deliveries = nil
	}
	// Closed items (history, uncounted) go first.
	if !fits() && len(o.Closed) > 0 {
		o.Closed, o.ClosedTruncated = nil, true
	}
	// Inbox items then lose their detail and suggestion (the counts and every
	// item's identity stay), then, only if still too large, the least recently
	// updated items go (the list is newest first), flagged so a reader never
	// takes the list for the whole inbox.
	omitted := 0
	if !fits() && len(o.Items) > 0 {
		o.Items = append([]queue.InboxItem(nil), o.Items...)
		for i := range o.Items {
			it := &o.Items[i]
			if it.Detail != "" || it.Suggest != "" || len(it.Links) > 0 {
				it.Detail, it.Suggest, it.Links, it.DetailOmitted = "", "", nil, true
				omitted++
			}
		}
	}
	notes := append([]string(nil), o.Errors...)
	if omitted > 0 {
		notes = append(notes, fmt.Sprintf("details of %d inbox item(s) omitted to fit the response bound (the host read carries them)", omitted))
	}
	for !fits() && len(o.Items) > 0 {
		o.Items = o.Items[:len(o.Items)*3/4]
		o.ItemsTruncated = true
	}
	if o.ItemsTruncated {
		notes = append(notes, fmt.Sprintf("inbox items truncated to the response bound: %d of %d listed (amux inbox items on a host terminal lists all)", len(o.Items), o.Inbox.Total()))
	}
	truncated := false
	for len(o.Entries) > 0 && !fits() {
		o.Entries = o.Entries[:len(o.Entries)*3/4]
		truncated = true
	}
	if truncated {
		notes = append(notes, "entries truncated to the response bound")
	}
	o.Errors = notes
	if len(o.Errors) == 0 {
		o.Errors = nil
	}
	return o
}

func boundRunes(s string, n int) string {
	s = strings.TrimSpace(s)
	if n <= 0 || utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func questionIdentity(s store.Session) string {
	if s.Created == 0 {
		return ""
	}
	return fmt.Sprint(s.Created)
}
