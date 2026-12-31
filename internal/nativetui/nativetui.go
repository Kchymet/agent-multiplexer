// Package nativetui is amux's native Bubble Tea front-end: a sidebar switcher
// (workspaces / repos / detached) on the left and the selected agent's screen on
// the right. Agents run in the daemon's engine, not in this process; the TUI
// opens a pane on the daemon and mirrors the streamed output through a vterm.
// Switching agents keeps the others running; quitting (or restarting) the TUI
// leaves every agent running in the daemon — reopening reattaches and replays.
package nativetui

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"amux/internal/clipboard"
	"amux/internal/console"
	"amux/internal/core"
	"amux/internal/daemon"
	"amux/internal/hostbackend"
	"amux/internal/keymap"
	"amux/internal/overseer"
	"amux/internal/queue"
	"amux/internal/store"
	"amux/internal/vterm"
)

// sidebarWidth is the rail at full width; see railWidthFor for the compact rail.
const sidebarWidth = 26

// Run starts the native TUI and blocks until the user quits. Quitting only tears
// down this process's mirror terminals; the agents keep running in the daemon's
// engine (the socket closing just detaches the panes).
//
// focusID, when non-empty, is a workgroup or agent id to open on: it is queued as
// a pending attach, so the first snapshot that carries the id selects it and
// launches its pane — the same path a freshly created session takes. An id that
// never lands (or has nothing runnable) simply leaves the dashboard as it is.
func Run(focusID string) error {
	// A broken keys section falls back to the defaults for the bad entries —
	// never lock the user out of navigation — and surfaces on the status line.
	keys, keysErr := keymap.Load()
	out := &clipboard.SerialFile{File: os.Stdout}
	hw := newCursorOut(out)
	m := &model{
		hw:      hw,
		clip:    clipboard.New(out).Copy,
		keys:    keys,
		terms:   map[paneKey]*vterm.Terminal{},
		byPane:  map[string]paneKey{},
		dataCh:  make(chan struct{}, 1),
		status:  "connecting…",
		load:    loadConnecting,
		pending: focusID,
	}
	m.frames.enabled = true
	if keysErr != nil {
		m.status = "keybindings: " + keysErr.Error()
	}
	m.openRailState(railStatePath())
	initAppearance()
	_, err := newProgram(m, tea.WithOutput(hw)).Run()
	m.flushRailState()
	if m.accounts != nil {
		m.accounts.dispose()
	}
	for _, t := range m.terms {
		_ = t.Close()
	}
	return err
}

// newProgram keeps terminal input modes shared by the interactive entry point
// and PTY integration tests. Input/output overrides do not replace key decoding.
func newProgram(m tea.Model, options ...tea.ProgramOption) *tea.Program {
	options = append([]tea.ProgramOption{tea.WithAltScreen(), tea.WithMouseCellMotion()}, options...)
	return tea.NewProgram(m, options...)
}

// Each agent owns a row of tabs, switched with Alt+1/2/3: the agent itself, an
// editor (nvim by default, $AMUX_EDITOR), and a shell — the latter two run in the
// agent's worktree dir. paneKey identifies one tab of one agent.
const (
	tabAgent = iota
	tabEditor
	tabTerminal
	tabCount
)

var tabNames = [tabCount]string{"agent", "editor", "term"}

type paneKey struct {
	id  string
	tab int
}

// daemonClient is the connection used by the dashboard and its pane callbacks.
type daemonClient interface {
	Next() (daemon.Frame, error)
	Send(core.Action) error
	PaneOpen(string, string, int, int, int) error
	PaneInput(string, []byte) error
	PaneResize(string, int, int) error
	Close() error
}

type model struct {
	// hw drives the outer terminal's cursor for the focused pane (hwcursor.go);
	// lastView is the previous frame, to spot cursor-only changes. hw is nil in
	// tests that render without a program.
	hw             *cursorOut
	lastView       string
	selection      *paneSelection
	gesture        *paneGesture
	client         daemonClient
	reconnectPanes bool      // rebuild connection-bound mirrors after the next inventory
	load           loadState // whether a daemon snapshot has arrived (loading.go)
	loadErr        string    // the last connection error while loading or stale
	sessions       []core.Session
	keys           keymap.Keymap      // global hotkeys; zero value = built-in defaults
	cursor         int                // index into the full snapshot when a session is selected
	sectionCursor  string             // selected section header, or empty for a session
	collapsed      map[railGroup]bool // local to this TUI; survives snapshot refreshes and restarts (state)
	state          *railStateStore    // persisted rail view (railstate.go); nil disables
	// railScroll is the sidebar's vertical scroll offset in rendered lines, kept
	// so the selected row stays visible when the rail overflows its height.
	railScroll int
	focus      focus                       // sidebar or agent pane
	terms      map[paneKey]*vterm.Terminal // mirror terminals, keyed by (agent id, tab)
	byPane     map[string]paneKey          // daemon pane id -> the term it feeds
	attached   string                      // agent id currently shown in the main pane
	tab        int                         // which tab of the attached agent is shown
	pending    string                      // id of a just-created session to auto-attach once it lands in a snapshot
	confirm    *confirmState               // a pending confirmation modal, or nil
	form       *formState                  // a pending form modal, or nil
	picker     *pickerState                // a pending fuzzy repo picker, or nil
	// pendingPicker holds a picker parked while its "track a new repo" form is up,
	// reopened once the repo is tracked.
	pendingPicker         *pickerState
	dataCh                chan struct{}
	w, h                  int
	status                string
	archiveSearch         *archiveSearchState
	accountOverview       *accountSnapshot
	accountOverviewStale  bool
	accountOverviewSerial uint64
	accounts              *accountsState
	accountCall           accountCaller  // nil uses the authenticated host account service
	res                   resourcesState // daemon resource samples and the top panel (resources.go)
	qp                    queuePanel     // the question queue and its panel (queue.go)
	qf                    *questionForm  // an open question form (question_form.go), or nil
	prPanel               prPanelState   // the PR list in the main pane (prs.go)

	// clip queues local selections and pane OSC 52 writes through one Copier.
	// Nil disables copying.
	// Only the pane on screen may copy: a selection is made in the visible
	// pane, and a hidden agent must not silently replace the clipboard. shown
	// is that pane, published by renderMain because clipboard callbacks run on
	// each terminal's parsing goroutine, not the Update goroutine.
	clip  func([]byte)
	shown atomic.Pointer[vterm.Terminal]

	frames frameCache // frame.go
}

// confirmState is a pending yes/no confirmation modal: the question shown, and
// the daemon action to dispatch if the user confirms.
type confirmState struct {
	archivedOnly bool // restore must never toggle a concurrently restored session back to archived
	message      string
	action       core.Action
}

type focus int

const (
	focusSidebar focus = iota
	focusAgent
)

// ---- messages ----
type connectedMsg struct{ c daemonClient }
type frameMsg struct{ f daemon.Frame }
type disconnectedMsg struct{ err error }
type termDataMsg struct{}
type actionSentMsg struct{ err error }

func (m *model) Init() tea.Cmd { return tea.Batch(connectCmd, waitData(m.dataCh)) }

func connectCmd() tea.Msg {
	c, err := hostbackend.New().Connect()
	if err != nil {
		return disconnectedMsg{err}
	}
	return connectedMsg{c}
}

func readCmd(c daemonClient) tea.Cmd {
	return func() tea.Msg {
		f, err := c.Next()
		if err != nil {
			return disconnectedMsg{err}
		}
		return frameMsg{f}
	}
}

func waitData(ch chan struct{}) tea.Cmd {
	return func() tea.Msg { <-ch; return termDataMsg{} }
}

// cur returns the terminal for the currently shown agent+tab, or nil.
func (m *model) cur() *vterm.Terminal { return m.terms[paneKey{m.attached, m.tab}] }

// Update handles msg, then schedules a debounced save of the rail view if the
// message changed it (folds, selection, or a refresh that pruned rows).
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if t, ok := msg.(railStateTickMsg); ok {
		if m.state != nil && t.serial == m.state.serial {
			m.flushRailState()
		}
		return m, nil
	}
	switch {
	case frameDataOnly(msg), msg == tea.Msg(termDataMsg{}):
		before := m.layoutMark()
		next, cmd := m.update(msg)
		if m.layoutMark() != before {
			m.invalidateRail()
		} else if _, data := msg.(termDataMsg); data && m.frames.shownData.Swap(false) {
			m.invalidateView()
		}
		if save := m.persistRailState(); save != nil {
			cmd = tea.Batch(cmd, save)
		}
		return next, cmd
	default:
		m.invalidateRail()
	}
	next, cmd := m.update(msg)
	if save := m.persistRailState(); save != nil {
		cmd = tea.Batch(cmd, save)
	}
	if rel := m.releaseFocusedQuestion(); rel != nil {
		cmd = tea.Batch(cmd, rel)
	}
	return next, cmd
}

func (m *model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	defer m.validateSelection()
	switch msg := msg.(type) {
	case clipboardQueuedMsg:
		m.status = "copy queued"
		return m, nil
	case accountOverviewReplyMsg:
		return m, m.updateAccountOverview(msg)
	case accountOverviewTickMsg:
		if msg.serial == m.accountOverviewSerial && m.accounts == nil && m.client != nil {
			return m, m.refreshAccountOverview()
		}
		return m, nil
	case queueTickMsg:
		if msg.serial == m.qp.serial {
			return m, m.pollQueue()
		}
		return m, nil
	case resourcesTickMsg:
		if msg.serial == m.res.serial {
			return m, m.pollResources()
		}
		return m, nil
	case accountsReplyMsg:
		return m, m.updateAccounts(msg)
	case accountsExpiredMsg:
		if s := m.accounts; s != nil && s == msg.owner && s.attempt.id == msg.attempt && s.pending == "" {
			s.dispose()
			s.stale = true
			s.notice = "Login expired. Refresh before starting again."
		}
		return m, nil
	case accountsPollMsg:
		if s := m.accounts; s != nil && s == msg.owner && s.serial == msg.serial && s.pending == "" && s.attempt.active() {
			return m, m.requestAccounts(accountRequest{op: "progress", harness: s.harness, profile: s.selected, attempt: s.attempt.id})
		}
		return m, nil
	case tea.WindowSizeMsg:
		m.clearSelection()
		m.w, m.h = msg.Width, msg.Height
		for _, t := range m.terms {
			t.Resize(m.mainWidth(), m.paneRows())
		}
		return m, nil

	case connectedMsg:
		m.client = msg.c
		m.reconnectPanes = len(m.terms) > 0
		m.status = ""
		m.onConnected()
		return m, tea.Batch(readCmd(msg.c), m.refreshAccountOverview(), m.startResources(), m.startQueue())

	case disconnectedMsg:
		m.clearSelection()
		m.onDisconnected(msg.err)
		m.accountOverviewSerial++
		m.accountOverviewStale = true
		m.res.serial++ // stop the resources poll chain until reconnected
		m.qp.serial++
		if s := m.accounts; s != nil {
			s.dispose()
			s.serial++ // fence callbacks from the retired connection
			s.pending, s.confirm = "", nil
			s.stale = true
			s.notice = "Machine disconnected. Login cancelled; refresh to reconnect."
		}
		if m.client != nil {
			_ = m.client.Close()
		}
		m.client = nil
		m.status = "daemon offline — reconnecting…"
		return m, tea.Tick(time.Second, func(time.Time) tea.Msg { return connectCmd() })

	case frameMsg:
		var cmds []tea.Cmd
		// An action result for a create action carries the new session's id; queue
		// it for auto-attach so creating an agent immediately opens (and starts) it.
		if r := msg.f.Result; r != nil {
			if m.qp.open && r.OK {
				cmds = append(cmds, m.refreshQueue())
			}
			switch {
			case r.Error != "":
				m.status = "action failed: " + r.Error
			case r.RestartedID != "":
				key := paneKey{r.RestartedID, tabAgent}
				if term := m.terms[key]; term != nil {
					_ = term.Close()
					delete(m.terms, key)
				}
				delete(m.byPane, paneIDOf(key.id, key.tab))
				m.pending = r.RestartedID
			case r.NewID != "":
				m.pending = r.NewID
			}
		}
		if s := msg.f.Snapshot; s != nil {
			m.onSnapshot()
			m.refreshSessions(s.Sessions)
			m.applyRailRestore()
			if m.reconnectPanes {
				m.reconnectPanes = false
				cmds = append(cmds, m.restorePanes()...)
			}
		}
		if p := msg.f.Pane; p != nil {
			m.handlePaneFrame(p)
		}
		if d := msg.f.Data; d != nil && d.Query == core.QueryQueue {
			m.applyQueue(d)
		}
		if d := msg.f.Data; d != nil && d.Query == core.QueryResources {
			m.applyResources(d)
		}
		if cmd := m.tryPendingAttach(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if m.client != nil {
			cmds = append(cmds, readCmd(m.client))
		}
		return m, tea.Batch(cmds...)

	case termDataMsg:
		m.reapClosed()
		return m, waitData(m.dataCh)

	case actionSentMsg:
		if msg.err != nil {
			m.status = "action failed: " + msg.err.Error()
		}
		return m, nil

	case tea.MouseMsg:
		return m.handleMouse(msg)

	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

// handleMouse routes events by their screen coordinates. Wheel over the rail
// moves its selection; pane wheel uses history unless the child requests mouse
// reporting. Shift always forces local handling, including for reporting apps.
// Borders/help and modal events never reach the child.
func (m *model) handleMouse(ev tea.MouseMsg) (tea.Model, tea.Cmd) {
	if handled, cmd := m.selectionMouse(ev); handled {
		return m, cmd
	}
	defer m.validateSelection()
	if m.accounts != nil {
		if ev.Button == tea.MouseButtonWheelUp {
			m.accounts.scroll = max(0, m.accounts.scroll-3)
		} else if ev.Button == tea.MouseButtonWheelDown {
			m.accounts.scroll += 3
		}
		return m, nil
	}
	if m.archiveSearch != nil || m.form != nil || m.confirm != nil || m.picker != nil {
		return m, nil
	}
	// Layout helpers have startup/tiny-window fallback sizes. Only actual
	// visible body coordinates can start a gesture or route a wheel. Captured
	// outside motion/release was already handled by selectionMouse above.
	if ev.X < 0 || ev.X >= m.w || ev.Y < 1 || ev.Y > min(m.paneRows(), max(0, m.h-3)) {
		return m, nil
	}
	if m.qp.open && m.qp.ov != nil && m.qp.ov.ActionableDecisions && m.qf == nil &&
		ev.X > m.railWidth() && m.qp.confirm == nil && ev.Action == tea.MouseActionPress && ev.Button == tea.MouseButtonLeft {
		l := m.queueLayout(m.mainWidth(), m.paneRows())
		row := ev.Y - 1 - len(l.head)
		if row >= 0 && row < l.avail {
			row += l.top(m.qp.scroll, m.qp.sel)
			for i, span := range l.spans {
				if row >= span[0] && row < span[1] && i < len(m.qp.ov.Entries) && m.qp.ov.Entries[i].Kind == queue.KindDecision {
					m.queueSelect(i)
					return m.handleQueueKey(tea.KeyMsg{Type: tea.KeyEnter})
				}
			}
		}
		return m, nil
	}
	if ev.Action == tea.MouseActionPress && ev.Button == tea.MouseButtonLeft && ev.X >= 0 && ev.X < m.railWidth() {
		barY := 1 + max(1, m.paneRows()-len(m.accountOverviewLines())-len(m.railHints()))
		if ev.Y >= barY && ev.Y < barY+len(m.accountOverviewLines()) {
			return m, m.openAccounts()
		}
		if ev.Y == m.paneRows() {
			m.focus = focusSidebar
			m.archiveSearch = &archiveSearchState{}
			return m, nil
		}
	}
	if tea.MouseEvent(ev).IsWheel() && ev.X >= 0 && ev.X < m.railWidth() && ev.Y >= 1 && ev.Y <= m.paneRows() {
		switch ev.Button {
		case tea.MouseButtonWheelUp:
			m.move(-1)
		case tea.MouseButtonWheelDown:
			m.move(1)
		}
		return m, nil
	}
	t := m.cur()
	if t == nil {
		return m, nil
	}
	// Strip the sidebar+divider (left) and the top border (above) to get the
	// agent pane's own 0-based coordinates.
	x, y := ev.X-(m.railWidth()+1), ev.Y-1
	if x < 0 || y < 0 || x >= m.mainWidth() || y >= m.paneRows() {
		return m, nil
	}
	if ev.Action == tea.MouseActionPress && !tea.MouseEvent(ev).IsWheel() {
		m.focus = focusAgent
	}
	t.MouseEvent(mouseToVT(ev, x, y))
	return m, nil
}

// reapClosed drops any pane whose process has exited. If the pane currently
// shown died, fall back to the agent tab, else detach to the sidebar.
func (m *model) reapClosed() {
	for k, t := range m.terms {
		if t.Closed() {
			_ = t.Close()
			delete(m.terms, k)
			delete(m.byPane, paneIDOf(k.id, k.tab))
		}
	}
	if m.attached == "" || m.cur() != nil {
		return
	}
	if t := m.terms[paneKey{m.attached, tabAgent}]; t != nil && !t.Closed() {
		m.tab = tabAgent
		return
	}
	m.attached = ""
	m.tab = tabAgent
	m.focus = focusSidebar
}

func (m *model) handleKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	// Keyboard input/navigation cancels local selection but leaves a capture
	// fence until release, so a drag cannot spill into a newly selected pane.
	m.clearSelection()
	if m.archiveSearch != nil {
		return m.handleArchiveSearch(k)
	}
	if m.accounts != nil {
		return m.handleAccounts(k)
	}
	// The fuzzy repo picker is the top modal: it captures every key while open.
	if m.picker != nil {
		return m.handlePicker(k)
	}
	// A form modal captures every key until submitted or cancelled.
	if m.form != nil {
		return m.handleForm(k)
	}
	// A confirmation modal is modal: it captures every key until answered.
	if m.confirm != nil {
		switch k.String() {
		case "y", "enter":
			a := m.confirm.action
			if m.confirm.archivedOnly {
				s := m.sessionByID(a.ID)
				if s == nil || !archivedSession(*s) {
					m.confirm = nil
					m.status = "Session changed. Search again before restoring."
					return m, nil
				}
			}
			m.confirm = nil
			m.status = ""
			return m, m.sendCmd(a)
		case "n", "esc", "q", "ctrl+c":
			m.confirm = nil
			m.status = "cancelled"
		}
		return m, nil
	}
	// The resources panel captures every key while open.
	if m.res.open {
		return m.handleResourcesKey(k)
	}
	// So does an open question form, then the question queue panel.
	if m.qf != nil {
		return m.handleQuestionFormKey(k)
	}
	if m.qp.open {
		return m.handleQueueKey(k)
	}
	// So does the PR list.
	if m.prPanel.open {
		return m.handlePRKey(k)
	}

	// Global jumps work everywhere — even with the agent focused — so you can
	// always move between the rail and the agent without a prefix. The chords
	// default to Alt/Option and are rebindable via `amux config set keys.<action>`.
	switch m.keys.Action(k.String()) {
	case keymap.FocusRail:
		m.focus = focusSidebar
		return m, nil
	case keymap.FocusAgent:
		m.focusAgent()
		return m, nil
	case keymap.ToggleFocus:
		m.toggleFocus()
		return m, nil
	case keymap.Quit:
		return m, tea.Quit
	case keymap.TabAgent:
		return m, m.switchTab(tabAgent)
	case keymap.TabEditor:
		return m, m.switchTab(tabEditor)
	case keymap.TabTerm:
		return m, m.switchTab(tabTerminal)
	case keymap.ScrollHalfUp, keymap.ScrollHalfDown:
		older := m.keys.Action(k.String()) == keymap.ScrollHalfUp
		if m.focus == focusSidebar {
			step := m.halfPage()
			if older {
				step = -step
			}
			m.page(step)
		} else if t := m.cur(); t != nil {
			delta := -1
			if older {
				delta = 1
			}
			t.ScrollHalfPages(delta)
		}
		return m, nil
	case keymap.ScrollUp, keymap.ScrollDown, keymap.ScrollLive:
		if t := m.cur(); t != nil {
			switch m.keys.Action(k.String()) {
			case keymap.ScrollUp:
				t.ScrollPages(1)
			case keymap.ScrollDown:
				t.ScrollPages(-1)
			case keymap.ScrollLive:
				t.ReturnLive()
			}
		}
		return m, nil
	case keymap.RestartAgent:
		s := m.selected()
		if m.focus == focusAgent {
			s = m.sessionByID(m.attached)
		}
		if s == nil || !attachable(s) || s.Archived || s.Section == core.SectionArchived {
			m.status = "select an active agent to restart"
			return m, nil
		}
		m.confirm = &confirmState{
			message: "Restart " + s.Title + "?\nIts current turn will stop, then its saved conversation will resume.",
			action:  core.Action{Action: core.ActionRestart, ID: s.ID},
		}
		return m, nil
	}

	// Agent focused: forward every other key straight to the agent.
	if m.focus == focusAgent && m.cur() != nil {
		if b := keyToBytes(k); len(b) > 0 {
			_, _ = m.cur().Write(b)
		}
		return m, nil
	}

	// Sidebar focus.
	switch k.String() {
	case "/":
		m.archiveSearch = &archiveSearchState{}
		return m, nil
	case "s":
		return m, m.openAccounts()
	case "t": // top-style resources panel
		m.toggleResources()
		return m, nil
	case "i": // the question queue: everything waiting on the user
		return m, m.toggleQueue()
	case "p": // the selected row's pull requests, in the main pane
		m.togglePRs()
		return m, nil
	case "o": // open the selected row's most relevant pull request in the browser
		m.openSelectedPR()
		return m, nil
	case "q", "ctrl+c":
		return m, tea.Quit
	case "up", "k":
		m.move(-1)
	case "down", "j":
		m.move(1)
	case "pgup", "ctrl+b": // full page up
		m.page(-m.pageStep())
	case "pgdown", "ctrl+f": // full page down
		m.page(m.pageStep())
	case "home", "g": // jump to the first row
		m.railEdge(false)
	case "end", "G": // jump to the last row
		m.railEdge(true)
	case " ":
		m.toggleRailGroup()
	case "left", "h":
		m.railLeft()
	case "right", "l":
		m.railRight()
	case "enter":
		if m.sectionCursor != "" {
			m.toggleRailGroup()
			return m, nil
		}
		return m, m.attachSelected()
	case "a": // create a workgroup on a repo header, or add a member to a workgroup
		s := m.selected()
		switch {
		case s == nil:
			m.status = "select a repo or workgroup to add an agent"
		case s.Kind == "repo":
			m.openNewRepoWorkgroupForm(s.ID, s.Title)
		case s.Section == core.SectionWorkgroups:
			if root := m.rootOf(s); root != nil {
				m.openAddAgentForm(root.ID, root.Title)
			}
		default:
			m.status = "select a repo or workgroup to add an agent"
		}
		return m, nil
	case "w": // new workgroup (opens a settings form)
		m.openNewWorkgroupForm()
		return m, nil
	case "R": // track a new repository (opens a one-field form)
		m.openAddRepoForm()
		return m, nil
	case "ctrl+r": // force a state refresh (the daemon also auto-polls)
		return m, tea.Batch(m.sendCmd(core.Action{Action: core.ActionRefresh}), m.refreshAccountOverview())
	case "m": // move the selected agent into a new workgroup of its own (confirm first)
		if s := m.selected(); s != nil && isAgent(s) && s.Section != core.SectionArchived {
			m.confirm = &confirmState{
				message: "Move " + s.Title + " into a new workgroup of its own?\n(limited to its repos; `amux move` targets an existing one)",
				action:  core.Action{Action: core.ActionMove, ID: s.ID},
			}
			return m, nil
		}
		m.status = "select an agent to move"
	case "x": // mark the selected agent done/archived (or restore an archived one)
		if s := m.selected(); s != nil && !builtinRow(s) && s.Kind != "repo" && (attachable(s) || s.IsRoot) {
			if s.Section == core.SectionArchived {
				m.status = "restoring " + s.Title + "…"
			} else {
				m.status = "archiving " + s.Title + "…"
			}
			return m, m.sendCmd(core.Action{Action: core.ActionArchive, ID: s.ID})
		}
		m.status = "select an agent to archive"
	case "D": // permanently delete the selected agent/workgroup (worktrees + branch), with a confirm
		if s := m.selected(); s != nil && !builtinRow(s) && s.Kind != "repo" && (attachable(s) || s.IsRoot) {
			what := "agent"
			if s.IsRoot {
				what = "workgroup"
			}
			m.confirm = &confirmState{
				message: "Permanently delete " + what + " " + s.Title + "?\nThis removes its worktrees and branch — it can't be undone.",
				action:  core.Action{Action: core.ActionDelete, ID: s.ID},
			}
			return m, nil
		}
		m.status = "select an agent or workgroup to delete"
	case "r": // rename the selected agent/workgroup (set a display name; id is unchanged)
		if s := m.selected(); s != nil && !builtinRow(s) && s.Kind != "repo" && (attachable(s) || s.IsRoot) {
			m.openRenameForm(s.ID, s.Title)
			return m, nil
		}
		m.status = "select a workgroup or agent to rename"
	case "e": // edit which repos an agent works on (fuzzy-select; adds/removes worktrees)
		if s := m.selected(); s != nil && isAgent(s) {
			p := newRepoPicker("Repos · "+s.Title, m.sessions, agentRepos(s))
			p.action, p.id = core.ActionAgentSetRepos, s.ID
			m.openRepoPicker(p)
			return m, nil
		}
		m.status = "select an agent to edit its repos"
	case "tab":
		m.focusAgent()
	}
	return m, nil
}

// agentRepos returns the repos a rail agent row currently works on, parsed from
// its snapshot Repos field (comma-joined).
func agentRepos(s *core.Session) []string {
	var out []string
	for _, r := range strings.Split(s.Repos, ",") {
		if r = strings.TrimSpace(r); r != "" {
			out = append(out, r)
		}
	}
	return out
}

// sendCmd dispatches a daemon action (create/move/…). Writes are serialized on
// the client; the result returns as a frame the read loop already handles, and
// the resulting poll refreshes the rail.
func (m *model) sendCmd(a core.Action) tea.Cmd {
	c := m.client
	return func() tea.Msg {
		if c == nil {
			return actionSentMsg{fmt.Errorf("not connected")}
		}
		return actionSentMsg{c.Send(a)}
	}
}

// focusAgent moves focus to the agent pane if one is embedded.
func (m *model) focusAgent() {
	if m.cur() != nil {
		m.focus = focusAgent
	}
}

// toggleFocus flips between the sidebar and the agent pane.
func (m *model) toggleFocus() {
	if m.focus == focusAgent {
		m.focus = focusSidebar
		return
	}
	m.focusAgent()
}

func (m *model) move(d int) {
	entries := m.railEntries()
	n := len(entries)
	if n == 0 {
		return
	}
	i := (m.railPosition(entries) + d%n + n) % n
	m.selectEntry(entries[i])
}

// page moves by visible rows, including section headers, without wrapping.
func (m *model) page(d int) {
	entries := m.railEntries()
	if len(entries) == 0 {
		return
	}
	i := m.railPosition(entries) + d
	if i < 0 {
		i = 0
	} else if i >= len(entries) {
		i = len(entries) - 1
	}
	m.selectEntry(entries[i])
}

// halfPage is the row step for ctrl-u/ctrl-d — half the visible pane height, at
// least one row.
func (m *model) halfPage() int {
	if p := m.paneRows() / 2; p > 1 {
		return p
	}
	return 1
}

// pageStep is the row step for PgUp/PgDn — a full pane height less one row of
// overlap for context, at least one row.
func (m *model) pageStep() int {
	if p := m.paneRows() - 1; p > 1 {
		return p
	}
	return 1
}

func (m *model) selected() *core.Session {
	if m.sectionCursor != "" || m.cursor < 0 || m.cursor >= len(m.sessions) {
		return nil
	}
	return &m.sessions[m.cursor]
}

// rootOf returns the workgroup root row for a selected workgroup-section row:
// the row itself if it is the root, otherwise the root its RootID points at.
// Returns nil if no matching root is in the snapshot.
func (m *model) rootOf(s *core.Session) *core.Session {
	if s.IsRoot {
		return s
	}
	if s.RootID == "" {
		return nil
	}
	for i := range m.sessions {
		if m.sessions[i].ID == s.RootID {
			return &m.sessions[i]
		}
	}
	return nil
}

// firstChild returns the first sub-agent belonging to the given root, or nil if
// it has none. Subs always follow their root in the emitted session order.
func (m *model) firstChild(rootID string) *core.Session {
	for i := range m.sessions {
		if m.sessions[i].RootID == rootID {
			return &m.sessions[i]
		}
	}
	return nil
}

// attachSelected shows the selected agent in the main pane. If it's already
// running in the background it just refocuses it; otherwise it resolves the
// launch spec off-thread and embeds a fresh terminal when ready.
func (m *model) attachSelected() tea.Cmd {
	defer m.validateSelection()
	s := m.selected()
	if s == nil {
		return nil
	}
	// A container row that hosts a default session (the console, a workgroup's
	// coordinator, a repo's home — Role set) opens that session itself. A bare
	// workgroup root from a daemon that predates coordinators falls back to its
	// first agent.
	if s.Role == "" && s.IsRoot {
		if sub := m.firstChild(s.ID); sub != nil {
			s = sub
		}
	}
	if !attachable(s) {
		m.status = "select an agent"
		return nil
	}
	m.attached = s.ID
	m.tab = tabAgent
	if t := m.terms[paneKey{s.ID, tabAgent}]; t != nil && !t.Closed() { // already running
		m.focus = focusAgent
		m.status = ""
		return nil
	}
	m.status = "launching " + s.Title + "…"
	return m.launchPane(s.ID, tabAgent)
}

// tryPendingAttach attaches to a freshly created session once it shows up in a
// snapshot, so creating an agent immediately opens and starts it instead of
// leaving it initialized-but-never-run. A bare workgroup root resolves to its
// first agent; anything with nothing runnable (e.g. an empty new
// workgroup) just clears the pending attach. It's a no-op until the id lands.
func (m *model) tryPendingAttach() tea.Cmd {
	defer m.validateSelection()
	if m.pending == "" {
		return nil
	}
	s := m.sessionByID(m.pending)
	if s == nil {
		return nil // not in this snapshot yet — wait for the next one
	}
	if s.Role == "" && s.IsRoot {
		s = m.firstChild(s.ID)
	}
	if s == nil || !attachable(s) {
		m.pending = ""
		return nil
	}
	m.pending = ""
	m.selectByID(s.ID)
	m.attached = s.ID
	m.tab = tabAgent
	if t := m.terms[paneKey{s.ID, tabAgent}]; t != nil && !t.Closed() { // already running
		m.focus = focusAgent
		m.status = ""
		return nil
	}
	m.status = "launching " + s.Title + "…"
	return m.launchPane(s.ID, tabAgent)
}

// sessionByID returns the snapshot row with the given id, or nil.
func (m *model) sessionByID(id string) *core.Session {
	for i := range m.sessions {
		if m.sessions[i].ID == id {
			return &m.sessions[i]
		}
	}
	return nil
}

// selectByID moves the sidebar cursor onto the row with the given id (no-op if
// it isn't present), so the auto-attached agent is also highlighted in the rail.
func (m *model) selectByID(id string) {
	for i := range m.sessions {
		if m.sessions[i].ID == id {
			m.cursor = i
			m.sectionCursor = ""
			m.reveal(&m.sessions[i])
			return
		}
	}
}

// switchTab shows tab t of the attached agent, launching its pane (editor/term)
// on first use. Works even while the agent is focused (Alt+1/2/3).
func (m *model) switchTab(t int) tea.Cmd {
	defer m.validateSelection()
	if m.attached == "" {
		m.status = "open an agent first"
		return nil
	}
	m.tab = t
	m.focus = focusAgent
	if term := m.terms[paneKey{m.attached, t}]; term != nil && !term.Closed() {
		m.status = ""
		return nil
	}
	m.status = "opening " + tabNames[t] + "…"
	return m.launchPane(m.attached, t)
}

// restorePanes recreates the mirrors whose input/resize callbacks captured the
// disconnected client and registers their streams on the new connection. Wait
// for its inventory so deleted sessions are not relaunched from stale rows.
// Closing a remote mirror does not stop its daemon-owned process.
func (m *model) restorePanes() []tea.Cmd {
	m.clearSelection()
	attached, tab, focused := m.attached, m.tab, m.focus
	previous := m.terms
	m.terms = map[paneKey]*vterm.Terminal{}
	m.byPane = map[string]paneKey{}
	var cmds []tea.Cmd
	for key, term := range previous {
		s := m.sessionByID(key.id)
		reopen := !term.Closed() && s != nil && attachable(s)
		_ = term.Close()
		if reopen {
			cmds = append(cmds, m.launchPane(key.id, key.tab))
		}
	}
	m.attached, m.tab, m.focus = attached, tab, focused
	m.reapClosed()
	return cmds
}

// launchPane opens a tab of an agent on the daemon and mirrors its streamed
// output in a fresh vterm. The agent process is started (or reattached to) by
// the daemon's engine — not here — so it outlives this TUI. Input, the
// emulator's query replies, and resizes route back to the daemon via the pane
// id. The pane.open is sent off the UI goroutine so a socket write can't block
// rendering.
func (m *model) launchPane(id string, tab int) tea.Cmd {
	m.clearSelection()
	if m.terms == nil {
		m.terms = map[paneKey]*vterm.Terminal{}
	}
	if m.byPane == nil {
		m.byPane = map[string]paneKey{}
	}
	c := m.client
	cols, rows := m.mainWidth(), m.paneRows()
	pid := paneIDOf(id, tab)
	t := vterm.NewRemote(cols, rows,
		func(b []byte) {
			if c != nil {
				_ = c.PaneInput(pid, b)
			}
		},
		func(cols, rows int) {
			if c != nil {
				_ = c.PaneResize(pid, cols, rows)
			}
		},
	)
	t.OnData(func() {
		if m.shown.Load() == t {
			m.frames.shownData.Store(true)
		}
		select {
		case m.dataCh <- struct{}{}:
		default:
		}
	})
	m.bindClipboard(t)
	key := paneKey{id, tab}
	m.terms[key] = t
	m.byPane[pid] = key
	m.attached = id
	m.tab = tab
	m.focus = focusAgent
	m.status = ""
	return func() tea.Msg {
		if c == nil {
			return actionSentMsg{fmt.Errorf("daemon offline")}
		}
		return actionSentMsg{c.PaneOpen(pid, id, tab, cols, rows)}
	}
}

// handlePaneFrame applies a streamed pane frame to its mirror terminal: output
// bytes feed the emulator; an exit marks the term closed and forgets the pane,
// then reaps it (falling focus back to the agent tab or the sidebar).
func (m *model) handlePaneFrame(p *core.PaneFrame) {
	key, ok := m.byPane[p.PaneID]
	if !ok {
		return
	}
	t := m.terms[key]
	switch p.Type {
	case core.FramePaneOutput:
		if t != nil {
			if m.selection != nil && m.selection.term == t && len(p.Data) > 0 {
				m.clearSelection()
			}
			t.Feed(p.Data)
		}
	case core.FramePaneReset:
		if m.selection != nil && m.selection.term == t {
			m.clearSelection()
		}
		// The daemon fell too far behind to stream losslessly and is about to
		// replay a fresh repaint; clear the emulator first so stale cells the
		// repaint doesn't overwrite don't ghost through.
		if t != nil {
			t.Reset()
		}
	case core.FramePaneExit:
		if p.Error != "" {
			m.status = "pane exited: " + p.Error
		}
		if t != nil {
			t.MarkClosed()
		}
		delete(m.byPane, p.PaneID)
		m.reapClosed()
	}
}

// isAgent reports whether a row is an ordinary (non-container) agent: the rows
// that can be moved between workgroups or re-scoped to other repos. The console
// and the container sessions (a coordinator, a repo home) are pinned to their
// containers and can be neither.
// builtinRow reports whether a row is a built-in synthetic session (the
// console or the overseer): never archived, renamed, moved or deleted.
func builtinRow(s *core.Session) bool {
	return s.ID == console.ID || s.ID == overseer.ID || s.Role == store.RoleConsole || s.Role == store.RoleOverseer
}

func isAgent(s *core.Session) bool {
	return attachable(s) && !builtinRow(s) && s.Role == "" && !s.IsRoot && s.Kind != "repo"
}

// paneIDOf is the per-(agent,tab) stream id the daemon echoes on pane frames.
// It's stable, so reopening a tab reuses the same id (the daemon replaces the
// prior subscription).
func paneIDOf(id string, tab int) string { return id + "\x1f" + strconv.Itoa(tab) }

// attachable reports whether a row hosts an agent we can embed: the console, a
// workgroup's agent, or a container row that is itself a default session (a
// workgroup's coordinator, a repo's home — Role set) — but not a bare container
// or a detached row. (An agent nested under a repo header, as a daemon from
// before workgroups-only publishes, still opens.)
func attachable(s *core.Session) bool {
	if builtinRow(s) || s.Role != "" {
		return true
	}
	if s.Section == core.SectionArchived {
		return true // archived agents can still be opened to review or resume
	}
	return !s.IsRoot && s.RootID != "" && s.Kind != "repo"
}

// compactBelow is the terminal width under which the rail gives columns back
// to the pane. An 80-column terminal keeps the full rail. It is a variable so
// tests of pane mechanics in deliberately tiny terminals can pin the full rail.
var compactBelow = 72

const compactRailWidth = 18

// railWidthFor is the rail's width in a w-column terminal. Every coordinate
// that crosses the divider (pane size, mouse, hardware cursor) derives from
// it, so the layout has one source of truth.
func railWidthFor(w int) int {
	if w > 0 && w < compactBelow {
		return compactRailWidth
	}
	return sidebarWidth
}

func (m *model) railWidth() int    { return railWidthFor(m.w) }
func (m *model) compactRail() bool { return m.railWidth() < sidebarWidth }

// mainIsPane reports that the main area is showing an embedded terminal
// rather than amux's own chrome (see renderMain's precedence).
func (m *model) mainIsPane() bool {
	return m.archiveSearch == nil && m.picker == nil && m.form == nil && m.confirm == nil &&
		!m.res.open && !m.prPanel.open && m.cur() != nil
}

func (m *model) mainWidth() int {
	w := m.w - m.railWidth() - 1
	if w < 1 {
		return 1
	}
	return w
}

// paneRows is the height of the body (sidebar / agent pane), leaving room for
// the top header bar (1) and the footer rule + help (2).
func (m *model) paneRows() int {
	if r := m.h - 3; r > 1 {
		return r
	}
	return 24
}
