package nativetui

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"amux/internal/core"
	"amux/internal/items"
	"amux/internal/queue"
	"github.com/kchymet/agent-multiplexer/harnessproto"
)

// The question queue panel (i on the rail): every pending question for the
// user — permission requests, AskUserQuestion prompts, coordinators' goal
// asks, decision items in the overseer's inbox — plus the global inbox counts
// and the workgroup summary (internal/queue). It polls core.QueryQueue on the
// dashboard's stream like the resources panel; the counts also lead the rail
// footer. Answers go back as core.ActionQueueAnswer, which the daemon re-checks
// against fresh state before delivering to the asking session.

const (
	queuePollInterval = 5 * time.Second
	queueBackoff      = 30 * time.Second // the daemon predates the queue
)

type queueTickMsg struct{ serial uint64 }

// queuePanel is the TUI's cached queue view.
type queuePanel struct {
	serial      uint64
	ov          *queue.Overview
	unavailable bool
	reason      string

	open bool
	sel  int
	// scroll is the desired first body row; rendering clamps it so the
	// selected entry stays in view at the current width.
	scroll int
	// released are held questions this TUI handed back to their pane on
	// focus (question_form.go), so each is released once.
	released map[string]bool
	// detail shows the selected inbox item in full (Enter / v toggles).
	detail bool
	// confirm is a pending bulk close of archived workgroups' items, waiting
	// for y (any other key cancels).
	confirm []queue.InboxItem
}

// The selection runs over the question entries, then the global inbox items
// listed below them (inboxRows): every counted item that is not already a
// question (decisions are), grouped by kind.

// inboxRows is the inbox section's items in display order.
func (q *queuePanel) inboxRows() []queue.InboxItem {
	if q.ov == nil {
		return nil
	}
	return queue.Flatten(queue.InboxGroups(q.ov.Items, true))
}

// rows is how many rows the selection runs over.
func (q *queuePanel) rows() int {
	if q.ov == nil {
		return 0
	}
	return len(q.ov.Entries) + len(q.inboxRows())
}

// selectedItem is the highlighted inbox item, if the selection is on one.
func (q *queuePanel) selectedItem() (queue.InboxItem, bool) {
	if q.ov == nil || q.sel < len(q.ov.Entries) {
		return queue.InboxItem{}, false
	}
	list := q.inboxRows()
	if i := q.sel - len(q.ov.Entries); i < len(list) {
		return list[i], true
	}
	return queue.InboxItem{}, false
}

func (q *queuePanel) interval() time.Duration {
	if q.unavailable && q.ov == nil {
		return queueBackoff
	}
	return queuePollInterval
}

// startQueue begins a fresh poll chain on a new connection.
func (m *model) startQueue() tea.Cmd {
	m.qp.serial++
	return m.pollQueue()
}

// pollQueue sends one queue query and schedules the next.
func (m *model) pollQueue() tea.Cmd {
	c, serial := m.client, m.qp.serial
	if c == nil {
		return nil
	}
	send := func() tea.Msg {
		_ = c.Send(core.Action{Action: core.ActionQuery, Query: core.QueryQueue})
		return nil
	}
	tick := tea.Tick(m.qp.interval(), func(time.Time) tea.Msg { return queueTickMsg{serial} })
	return tea.Batch(send, tick)
}

// refreshQueue asks for the queue now (after an answer), outside the chain.
func (m *model) refreshQueue() tea.Cmd {
	c := m.client
	if c == nil {
		return nil
	}
	return func() tea.Msg {
		_ = c.Send(core.Action{Action: core.ActionQuery, Query: core.QueryQueue})
		return nil
	}
}

// applyQueue folds a QueryQueue reply into the panel.
func (m *model) applyQueue(d *core.Data) {
	q := &m.qp
	var ov queue.Overview
	switch {
	case !d.OK:
		q.unavailable, q.reason = true, d.Error
		return
	case json.Unmarshal(d.Rows, &ov) != nil:
		q.unavailable, q.reason = true, "unreadable queue"
		return
	}
	q.unavailable, q.reason = false, ""
	prev := q.selectedID()
	q.ov = &ov
	// Keep the selection on the same entry or item when the list moves under
	// it (a refresh after an action, a new question arriving above).
	if i := q.indexOf(prev); i >= 0 {
		q.sel = i
	} else if n := q.rows(); q.sel >= n {
		q.sel = max(0, n-1)
	}
}

// selectedID is the selected row's entry or item id ("" for none).
func (q *queuePanel) selectedID() string {
	if e, ok := q.selectedEntry(); ok {
		return e.ID
	}
	if it, ok := q.selectedItem(); ok {
		return it.ID
	}
	return ""
}

// indexOf is the row index of an entry or item id, or -1.
func (q *queuePanel) indexOf(id string) int {
	if id == "" || q.ov == nil {
		return -1
	}
	for i, e := range q.ov.Entries {
		if e.ID == id {
			return i
		}
	}
	for i, it := range q.inboxRows() {
		if it.ID == id {
			return len(q.ov.Entries) + i
		}
	}
	return -1
}

func (m *model) toggleQueue() tea.Cmd {
	m.qp.open = !m.qp.open
	if m.qp.open {
		return m.refreshQueue()
	}
	return nil
}

// selectedEntry is the highlighted entry, if any.
func (q *queuePanel) selectedEntry() (queue.Entry, bool) {
	if q.ov == nil || q.sel < 0 || q.sel >= len(q.ov.Entries) {
		return queue.Entry{}, false
	}
	return q.ov.Entries[q.sel], true
}

// queueAnswer sends one answer and re-reads the queue.
func (m *model) queueAnswer(e queue.Entry, fields map[string]string) tea.Cmd {
	fields[core.QueueEntryField] = e.ID
	m.status = "answering " + e.ID + "…"
	return tea.Batch(m.sendCmd(core.Action{Action: core.ActionQueueAnswer, Fields: fields}), m.refreshQueue())
}

// itemState moves one global inbox item as the user (the host acting as the
// global inbox owner; no overseer session is needed).
func (m *model) itemState(id, verb, note string) tea.Cmd {
	return m.sendCmd(core.Action{Action: core.ActionItemState, ID: items.GlobalInbox(), Fields: map[string]string{
		core.ItemIDField: id, core.ItemStateField: verb, core.ItemNoteField: note,
	}})
}

// confirmBulkClose runs the confirmed bulk close: exactly the items the
// prompt named (each re-checked by the daemon; one already closed is refused
// on its own).
func (m *model) confirmBulkClose(sel []queue.InboxItem) tea.Cmd {
	cmds := make([]tea.Cmd, 0, len(sel)+1)
	for _, it := range sel {
		cmds = append(cmds, m.itemState(it.ID, queue.ItemVerbResolve, queue.BulkCloseNote))
	}
	m.status = fmt.Sprintf("closing %d item(s) from archived workgroups…", len(sel))
	return tea.Batch(append(cmds, m.refreshQueue())...)
}

func (m *model) handleQueueKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	q := &m.qp
	n := q.rows()
	if sel := q.confirm; sel != nil {
		q.confirm = nil
		if k.String() == "y" {
			return m, m.confirmBulkClose(sel)
		}
		m.status = "bulk close cancelled"
		return m, nil
	}
	if it, ok := q.selectedItem(); ok {
		switch k.String() {
		case "enter", "v":
			q.detail = !q.detail
			return m, nil
		case "a":
			if it.State != items.StateOpen {
				m.status = "item " + it.ID + " is already acknowledged"
				return m, nil
			}
			m.status = "acknowledging item " + it.ID + "…"
			return m, tea.Batch(m.itemState(it.ID, queue.ItemVerbAck, ""), m.refreshQueue())
		case "x":
			m.status = "resolving item " + it.ID + "…"
			return m, tea.Batch(m.itemState(it.ID, queue.ItemVerbResolve, "resolved in the TUI"), m.refreshQueue())
		case "d":
			m.status = "dismissing item " + it.ID + "…"
			return m, tea.Batch(m.itemState(it.ID, queue.ItemVerbDismiss, "dismissed in the TUI"), m.refreshQueue())
		}
	}
	e, has := q.selectedEntry()
	switch key := k.String(); key {
	case "X":
		if q.ov != nil {
			if sel := queue.Flatten(queue.InboxGroups(queue.ArchivedBacklog(q.ov.Items), false)); len(sel) > 0 {
				q.confirm = sel
			} else {
				m.status = "no items from archived workgroups"
			}
		}
	case "i", "esc", "q", "ctrl+c":
		q.open = false
	case "up", "k":
		m.queueSelect(max(0, q.sel-1))
	case "down", "j":
		m.queueSelect(min(max(0, n-1), q.sel+1))
	case "home", "g":
		m.queueSelect(0)
	case "end", "G":
		m.queueSelect(max(0, n-1))
	case "pgdown", "ctrl+f":
		m.queuePage(1)
	case "pgup", "ctrl+b":
		m.queuePage(-1)
	case "y":
		if has && e.Kind == queue.KindPermission {
			return m, m.queueAnswer(e, map[string]string{core.SteerDecision: core.SteerAllow})
		}
	case "n":
		if has && e.Kind == queue.KindPermission {
			return m, m.queueAnswer(e, map[string]string{core.SteerDecision: core.SteerDeny})
		}
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		// A lone single-choice question answers on one key, like the phone's card.
		if has && e.Kind == queue.KindQuestion && len(e.Questions) == 1 && !e.Questions[0].MultiSelect {
			i := int(key[0] - '1')
			if opts := e.Questions[0].Options; i < len(opts) {
				return m, m.queueAnswer(e, map[string]string{core.QueueChoiceField: opts[i].Label})
			}
		}
	case "r", "enter":
		if has && q.ov.ActionableDecisions && e.Kind == queue.KindDecision && e.Decision != nil {
			m.openDecision(e)
		} else if has && e.Kind == queue.KindQuestion && e.Form != nil && e.Form.Version == harnessproto.FormVersion {
			m.openQuestionForm(e)
		} else if has && e.Kind != queue.KindPermission {
			m.openQueueReplyForm(e)
		}
	case "d":
		if has {
			m.status = "dismissing " + e.ID + "…"
			return m, tea.Batch(m.sendCmd(core.Action{Action: core.ActionQueueDismiss, Fields: map[string]string{core.QueueEntryField: e.ID}}), m.refreshQueue())
		}
	case "x":
		// Resolve a decision without answering it (it no longer needs one).
		if has && e.Kind == queue.KindDecision {
			m.status = "resolving item " + e.Item + "…"
			return m, tea.Batch(m.itemState(e.Item, queue.ItemVerbResolve, "resolved in the TUI"), m.refreshQueue())
		}
	case "a":
		if has && e.Kind == queue.KindDecision {
			m.status = "acknowledging item " + e.Item + "…"
			return m, tea.Batch(m.sendCmd(core.Action{Action: core.ActionItemState, ID: items.GlobalInbox(), Fields: map[string]string{
				core.ItemIDField: e.Item, core.ItemStateField: items.VerbAck,
			}}), m.refreshQueue())
		}
	}
	return m, nil
}

// openQueueReplyForm opens a one-field form that answers an entry with text.
func (m *model) openQueueReplyForm(e queue.Entry) {
	m.form = &formState{
		title:  "Answer · " + truncate(e.Title, 60),
		action: core.ActionQueueAnswer,
		submit: "Send answer",
		extra:  map[string]string{core.QueueEntryField: e.ID},
		fields: []*formField{{key: core.QueueTextField, label: "Answer"}},
	}
	m.form.context = queueReplyContext(e)
	if e.Kind == queue.KindDecision && m.qp.ov != nil && m.qp.ov.ActionableDecisions {
		m.form.context = strings.Join(decisionContext(e), "\n")
	}
}

// queueReplyContext is the text a reply answers: each question (with its
// header chip and numbered options), else the entry's body or title.
func queueReplyContext(e queue.Entry) string {
	if e.Kind != queue.KindQuestion || len(e.Questions) == 0 {
		return firstNonEmptyText(e.Body, e.Title)
	}
	var b strings.Builder
	for _, q := range e.Questions {
		b.WriteString(headerChip(q.Header) + cleanText(q.Question) + "\n")
		for i, o := range q.Options {
			fmt.Fprintf(&b, "%d. %s\n", i+1, flat(o.Label))
		}
	}
	return b.String()
}

func firstNonEmptyText(s ...string) string {
	for _, v := range s {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// queueSummaryLine is the rail footer's queue line ("" when there is nothing
// to say or the daemon cannot answer).
func (m *model) queueSummaryLine() string {
	ov := m.qp.ov
	// The inbox count is the items the panel lists below the questions:
	// every active global inbox item except the decisions, which are
	// counted (and listed) as questions.
	inbox := 0
	if ov != nil {
		inbox = ov.Inbox.Total() - ov.Inbox.ByKind[items.KindDecisionNeeded]
	}
	if ov == nil || (ov.Counts.Total == 0 && inbox == 0) {
		return ""
	}
	parts := []string{}
	if ov.Counts.Total > 0 {
		parts = append(parts, attnTextStyle.Render(fmt.Sprintf("%d %s", ov.Counts.Total, pluralWord(ov.Counts.Total, "question", "questions"))))
	}
	if inbox > 0 {
		parts = append(parts, dimStyle.Render(fmt.Sprintf("%d inbox", inbox)))
	}
	return " " + strings.Join(parts, dimStyle.Render(" · ")) + dimStyle.Render(" · ") + keyStyle.Render("i")
}

func pluralWord(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// renderQueue draws the panel into the main pane.
func (m *model) renderQueue() string {
	w, h := m.mainWidth(), m.paneRows()
	lines := m.queueLines(w, h)
	return lipgloss.NewStyle().Width(w).Height(h).MaxHeight(h).Render(strings.Join(lines, "\n"))
}

// queueLayout is the panel laid out at one width: the fixed header rows, the
// scrolling body, each entry's [start, end) span in the body, and the body
// rows available. It is rebuilt on every render and key, never cached, so a
// resize re-wraps everything.
type queueLayout struct {
	head  []string
	body  []string
	spans [][2]int
	avail int
}

// selSpan is the selected entry's body span ({0,0} when there is none).
func (l queueLayout) selSpan(sel int) (int, int) {
	if sel < 0 || sel >= len(l.spans) {
		return 0, 0
	}
	return l.spans[sel][0], l.spans[sel][1]
}

// top is the first body row shown for the desired scroll offset: the
// selected entry always stays in view (see scrollWindow).
func (l queueLayout) top(scroll, sel int) int {
	s, e := l.selSpan(sel)
	return scrollWindow(scroll, len(l.body), l.avail, s, e)
}

func (m *model) queueLayout(w, h int) queueLayout {
	q := &m.qp
	var l queueLayout
	l.head = []string{titleStyle.Render(" Questions for you") + dimStyle.Render(" · ") + keyStyle.Render("i") + dimStyle.Render(" close")}
	if q.ov == nil {
		msg := "loading the question queue…"
		if q.unavailable {
			msg = "the question queue is unavailable"
			if q.reason != "" {
				msg += ": " + q.reason
			}
		}
		l.head = append(l.head, "")
		l.head = append(l.head, hang(" ", msg, w, dimFn, true)...)
		return l
	}
	s := q.ov.Summary
	l.head = append(l.head, hang(" ", fmt.Sprintf("workgroups: %d need you · %d running · %d review/merge · %d done   global inbox: %d open · %d acknowledged",
		s.NeedsYou, s.Running, s.Review, s.Done, q.ov.Inbox.Open, q.ov.Inbox.Acknowledged), w, dimFn, true)...)
	if sel := q.confirm; sel != nil {
		l.head = append(l.head, "")
		l.head = append(l.head, hang(" ", fmt.Sprintf("Close %d item(s) from archived workgroups (%s)? History is kept; each can be reopened.",
			len(sel), queue.KindSummary(sel)), w, nil, true)...)
		l.head = append(l.head, fitLine(" "+keyStyle.Render("y")+dimStyle.Render(" close them  ")+keyStyle.Render("any other key")+dimStyle.Render(" cancel"), w))
	}
	inbox := queue.InboxGroups(q.ov.Items, true)
	if len(q.ov.Entries) == 0 && len(inbox) == 0 {
		l.head = append(l.head, "", dimStyle.Render(" nothing is waiting on you"))
		return l
	}
	l.head = append(l.head, "")
	if len(q.ov.Entries) == 0 {
		l.body = append(l.body, dimStyle.Render(" no questions"), "")
	}
	byID := queue.ItemByID(q.ov.Items)
	for i, e := range q.ov.Entries {
		start := len(l.body)
		var it *queue.InboxItem
		if v, ok := byID[e.Item]; ok && e.Kind == queue.KindDecision {
			it = &v
		}
		if !q.ov.ActionableDecisions {
			e.Decision = nil
		}
		l.body = append(l.body, decisionEntryLines(e, it, i == q.sel, w)...)
		l.spans = append(l.spans, [2]int{start, len(l.body)})
	}
	if len(inbox) > 0 {
		now := time.Now()
		listed := len(queue.Flatten(inbox))
		head := fmt.Sprintf(" Global inbox · %d %s", listed, pluralWord(listed, "item", "items"))
		if n := q.ov.Inbox.ByKind[items.KindDecisionNeeded]; n > 0 {
			head += fmt.Sprintf(" (+%d %s above)", n, pluralWord(n, "decision", "decisions"))
		}
		l.body = append(l.body, fitLine(titleStyle.Render(head), w))
		if q.ov.Inbox.ArchivedOrigin > 0 {
			l.body = append(l.body, fitLine(dimStyle.Render(fmt.Sprintf("   %d from archived workgroups · ", q.ov.Inbox.ArchivedOrigin))+keyStyle.Render("X")+dimStyle.Render(" close them all"), w))
		}
		if q.ov.ItemsTruncated {
			l.body = append(l.body, fitLine(attnTextStyle.Render(fmt.Sprintf("   %d of %d listed: the read was truncated", len(q.ov.Items), q.ov.Inbox.Total())), w))
		}
		row := len(q.ov.Entries)
		for _, g := range inbox {
			l.body = append(l.body, "", fitLine(" "+attnTextStyle.Render(g.Kind)+dimStyle.Render(fmt.Sprintf(" (%d)", len(g.Items))), w))
			for _, it := range g.Items {
				start := len(l.body)
				l.body = append(l.body, inboxItemLines(it, row == q.sel, q.detail, w, now)...)
				l.spans = append(l.spans, [2]int{start, len(l.body)})
				row++
			}
		}
	}
	l.avail = max(1, h-len(l.head))
	return l
}

// inboxItemLines renders one global inbox item: kind is the group heading,
// so a row is its title, source workgroup (with an archived marker), age and
// state. The selected item adds its detail (in full with detail on), the
// suggested action, references and its keys. Agent text is plain text.
func inboxItemLines(it queue.InboxItem, selected, detail bool, w int, now time.Time) []string {
	dim := dimFn
	meta := " · " + truncate(flat(it.From()), 48) + " · " + queue.Age(now, it.Updated)
	if it.State != items.StateOpen {
		meta += " · " + it.State
	}
	if !selected {
		return []string{truncate("   "+flat(it.Title)+dimStyle.Render(meta), w)}
	}
	out := hang(keyStyle.Render(" ▸ "), flat(it.Title), w, nil, true)
	out = append(out, hang("     ", strings.TrimPrefix(meta, " · ")+" · "+it.ID, w, dim, true)...)
	if it.Detail != "" {
		lines := hang("     ", it.Detail, w, dim, false)
		if !detail && len(lines) > 2 {
			lines = append(lines[:2:2], dim("     …"))
		}
		out = append(out, lines...)
	}
	if it.DetailOmitted {
		out = append(out, fitLine(dim("     (detail omitted from this read)"), w))
	}
	if it.Suggest != "" {
		out = append(out, hang(dim("     suggested: "), it.Suggest, w, dim, true)...)
	}
	for _, r := range it.PRs {
		out = append(out, fitLine(dim("     pr: "+flat(r)), w))
	}
	for _, r := range it.Links {
		out = append(out, fitLine(dim("     link: "+flat(r)), w))
	}
	hints := [][2]string{{"Enter", "detail"}}
	if it.State == items.StateOpen {
		hints = append(hints, [2]string{"a", "ack"})
	}
	hints = append(hints, [2]string{"x", "resolve"}, [2]string{"d", "dismiss"})
	out = append(out, keyHintLines("     ", hints, w)...)
	return append(out, "")
}

func (m *model) queueLines(w, h int) []string {
	l := m.queueLayout(w, h)
	if len(l.body) == 0 {
		return l.head
	}
	top := l.top(m.qp.scroll, m.qp.sel)
	end := min(len(l.body), top+l.avail)
	l.head[0] = cellPad(l.head[0]+scrollMark(top, end-top, len(l.body)), w)
	return append(l.head, l.body[top:end]...)
}

// queueSelect moves the selection to entry i and scrolls so its first rows
// (all of it, when it fits) are in view.
func (m *model) queueSelect(i int) {
	q := &m.qp
	if i != q.sel {
		q.detail = false
	}
	q.sel = i
	l := m.queueLayout(m.mainWidth(), m.paneRows())
	s, e := l.selSpan(q.sel)
	q.scroll = scrollWindow(l.top(q.scroll, q.sel), len(l.body), l.avail, s, min(e, s+l.avail))
}

// queuePage scrolls a page down (dir 1) or up (-1). Paging first walks
// through a selected entry taller than the panel; past its end the window
// moves on and the selection follows it to an entry in view, so the selected
// entry never leaves the screen.
func (m *model) queuePage(dir int) {
	q := &m.qp
	l := m.queueLayout(m.mainWidth(), m.paneRows())
	if len(l.body) == 0 {
		return
	}
	page := max(1, l.avail-1)
	top := l.top(q.scroll, q.sel)
	s, e := l.selSpan(q.sel)
	if e-s > l.avail { // a tall selection: page within it first
		if dir > 0 && top < e-l.avail {
			q.scroll = min(top+page, e-l.avail)
			return
		}
		if dir < 0 && top > s {
			q.scroll = max(top-page, s)
			return
		}
	}
	next := min(max(0, top+dir*page), max(0, len(l.body)-l.avail))
	if next == top { // already at the edge: step the selection instead
		m.queueSelect(min(max(0, q.sel+dir), len(l.spans)-1))
		return
	}
	// Select an entry wholly in the new window (the first going down, the
	// last going up), else the one at the window's leading edge.
	pick := -1
	for i, sp := range l.spans {
		if sp[0] >= next && sp[1] <= next+l.avail {
			pick = i
			if dir > 0 {
				break
			}
		}
	}
	if pick < 0 {
		edge := next
		if dir < 0 {
			edge = next + l.avail - 1
		}
		for i, sp := range l.spans {
			if sp[0] <= edge && edge < sp[1] {
				pick = i
				break
			}
		}
	}
	if pick >= 0 {
		q.sel = pick
	}
	q.scroll = next
}

// queueEntryLines renders one entry. Agent text is untrusted and drawn as
// plain text. An unselected entry is two lines, its title cut with an
// ellipsis; the selected entry wraps everything (full question text, header
// chips, options with descriptions) to the width, so the full text is always
// one keypress away.
func queueEntryLines(e queue.Entry, selected bool, w int) []string {
	return decisionEntryLines(e, nil, selected, w)
}

// decisionEntryLines is queueEntryLines with a decision entry's inbox item
// (nil for every other entry): the item labels the source with its workgroup
// name and archived marker, and adds the resolve key.
func decisionEntryLines(e queue.Entry, it *queue.InboxItem, selected bool, w int) []string {
	who := e.Session
	if e.SessionTitle != "" && e.SessionTitle != e.Session {
		who = e.SessionTitle
	}
	if e.Workgroup != "" && e.Workgroup != e.Session {
		who = e.Workgroup + "/" + who
	}
	if it != nil {
		who = it.From()
		if it.State != items.StateOpen {
			who += " · " + it.State
		}
	}
	if !selected {
		head := "  " + attnTextStyle.Render(e.Kind) + dimStyle.Render(" · "+truncate(flat(who), 40)+" · "+e.ID)
		return []string{truncate(head, w), "    " + truncate(flat(e.Title), w-4), ""}
	}
	dim := dimFn
	out := hang(keyStyle.Render("▸ ")+attnTextStyle.Render(e.Kind)+dim(" · "), flat(who)+" · "+e.ID, w, dim, true)
	if e.Kind != queue.KindQuestion || len(e.Questions) == 0 {
		out = append(out, hang("    ", e.Title, w, nil, true)...)
	}
	keys := func(s string) []string { return []string{fitLine("    "+s, w)} }
	switch e.Kind {
	case queue.KindPermission:
		if e.Body != "" {
			out = append(out, hang("    ", e.Body, w, dim, false)...)
		}
		out = append(out, keys(keyStyle.Render("y")+dim(" allow  ")+keyStyle.Render("n")+dim(" deny  ")+keyStyle.Render("d")+dim(" hide"))...)
	case queue.KindQuestion:
		for _, qq := range e.Questions {
			out = append(out, hang("    ", headerChip(qq.Header)+cleanText(qq.Question), w, nil, false)...)
			for oi, o := range qq.Options {
				out = append(out, optionLines(questionOption{Number: oi + 1, Label: o.Label, Description: o.Description}, 6, w, false)...)
			}
		}
		k := keyStyle.Render("r") + dim(" reply  ") + keyStyle.Render("d") + dim(" hide")
		if e.Form != nil && e.Form.Version == harnessproto.FormVersion {
			k = keyStyle.Render("Enter") + dim(" answer  ") + keyStyle.Render("d") + dim(" hide")
		}
		if len(e.Questions) == 1 && !e.Questions[0].MultiSelect && len(e.Questions[0].Options) > 0 {
			k = keyStyle.Render("1-9") + dim(" choose  ") + k
		}
		out = append(out, keys(k)...)
	case queue.KindGoalInput:
		if e.Body != "" && e.Body != e.Title {
			out = append(out, hang("    ", e.Body, w, dim, false)...)
		}
		out = append(out, keys(keyStyle.Render("r")+dim(" reply  ")+keyStyle.Render("d")+dim(" hide"))...)
	case queue.KindDecision:
		if e.Decision != nil {
			out = append(out, hang("    ", e.Decision.Question, w, attnFn, false)...)
		}
		if e.Body != "" {
			out = append(out, hang("    ", e.Body, w, dim, false)...)
		}
		if e.Suggest != "" {
			out = append(out, hang(dim("    suggested: "), e.Suggest, w, dim, true)...)
		}
		key := "r"
		if e.Decision != nil {
			key = "Enter/r"
		}
		hints := [][2]string{{key, "answer"}}
		if it == nil || it.State == items.StateOpen {
			hints = append(hints, [2]string{"a", "acknowledge"})
		}
		hints = append(hints, [2]string{"x", "resolve"}, [2]string{"d", "dismiss"})
		out = append(out, keyHintLines("    ", hints, w)...)
	}
	return append(out, "")
}

// keyHintLines lays key hints (key, label) out after indent, as many per
// line as fit the width, so a narrow pane wraps them instead of cutting one
// off.
func keyHintLines(indent string, hints [][2]string, w int) []string {
	var out []string
	line, width := indent, len(indent)
	for i, h := range hints {
		n := len(h[0]) + 1 + len(h[1])
		sep := ""
		if width > len(indent) {
			sep = "  "
		}
		if width > len(indent) && width+len(sep)+n > w {
			out = append(out, fitLine(line, w))
			line, width, sep = indent, len(indent), ""
		}
		line += dimStyle.Render(sep) + keyStyle.Render(h[0]) + dimStyle.Render(" "+h[1])
		width += len(sep) + n
		if i == len(hints)-1 {
			out = append(out, fitLine(line, w))
		}
	}
	return out
}

// flat flattens agent text to one display line with no control characters.
func flat(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			return ' '
		case r < 0x20 || r == 0x7f:
			return -1
		}
		return r
	}, s))
}
