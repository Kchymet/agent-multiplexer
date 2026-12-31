package daemon

import (
	"encoding/json"
	"regexp"
	"strings"

	"amux/internal/continuation"
	hp "github.com/kchymet/agent-multiplexer/harnessproto"
)

// Only a small, closed set of endings can authorize a new turn. In particular,
// never take instructions from tool output, quoted material or a screen.
var genericEnding = regexp.MustCompile(`(?i)^(?:(?:should|shall|can|may) i (?:proceed|continue|resume)|(?:would you like|do you want) me to (?:proceed|continue|resume)|continue|resume|paused|waiting for permission to continue)[.?!…]*$`)
var explicitPause = regexp.MustCompile(`(?i)^(?:please )?(?:/goal (?:pause|clear)|/stop|pause|stop|hold off|wait|do not continue|don.t continue)(?:[ .,!]|$)`)
var sleepingCommand = regexp.MustCompile(`(?i)^\s*(?:sleep|/bin/sleep)\s+\d`)

// Only the final assistant response can be asking the human. A subsequent
// tool call supersedes interim commentary, including plans and questions.
var decision = regexp.MustCompile(`(?i)[?？]|\b(choose|choice|which|select|consent|authorize|decision|approval|permission|confirm|blocked|options?|prefer|waiting for|waiting on|awaiting|need your|let me know|please (?:provide|decide|review)|ready (?:for|to) (?:review|merge)|handed off|all done|task (?:complete|finished)|paused (?:by|until|at)|do not proceed)\b|(?:^|[.!]\s+)(?:done|complete|finished|merged|stopped)\b`)
var sensitiveProposal = regexp.MustCompile(`(?i)\b(or|approve|delete|deploy|publish|charge|production|destructive|overwrite|push|merge|review|risk|instead|alternative|unless)\b`)
var wakeNotification = regexp.MustCompile(`(?i)^(?:<(?:scheduled[-_]?wakeup|wakeup|scheduled[-_]?task|cron-trigger)\b|\[scheduled wakeup\])`)

func ending(text string) string {
	text = strings.TrimSpace(text)
	i := strings.LastIndexAny(strings.TrimRight(text, ".?!…"), "\n.!?")
	tail := strings.TrimSpace(text[i+1:])
	if !genericEnding.MatchString(tail) || decision.MatchString(text[:i+1]) || sensitiveProposal.MatchString(text[:i+1]) {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(tail), "paused") {
		return continuation.Paused
	}
	return continuation.Continue
}

type recoveryEvidence struct {
	// Ordinals correlate observations across restarts. Neither receipt of our
	// own prompt nor a new turn_start demonstrates work.
	assignment, progress, last int64
	running, held, ended       bool
	reason                     string
}

func recoveryHistory(page hp.RuntimeEventHistory, thread string) recoveryEvidence {
	var e recoveryEvidence
	var text strings.Builder
	var scheduled, question, foreign, paused bool
	sleeps := map[string]bool{}
	var stop string
	tools := map[string]string{}
	open := map[string]bool{}
	for i, ev := range page.Events {
		seq := page.Seq - int64(len(page.Events)-1-i)
		var p struct {
			Text, Title, Status, Input string
			RawInput                   json.RawMessage `json:"raw_input"`
			Thread                     string          `json:"thread_id"`
			Stop                       string          `json:"stop_reason"`
			Request                    string          `json:"request_id"`
		}
		switch ev.Type {
		case hp.TypeTurnStart, hp.TypeTurnEnd, hp.TypePrompt, hp.TypeText, hp.TypeToolCall, hp.TypeToolResult, hp.TypePermissionRequest, hp.TypePermissionResolved, hp.TypeQuestionRequest, hp.TypeQuestionResolved:
		default:
			continue
		}
		if len(ev.Payload) > 0 && json.Unmarshal(ev.Payload, &p) != nil {
			return recoveryEvidence{held: true}
		}
		switch ev.Type {
		case hp.TypePermissionRequest, hp.TypeQuestionRequest:
			open[p.Request] = true
			continue
		case hp.TypePermissionResolved, hp.TypeQuestionResolved:
			delete(open, p.Request)
			continue
		}
		e.last = seq
		if p.Thread != "" {
			foreign = p.Thread != thread
		}
		switch ev.Type {
		case hp.TypeTurnStart:
			e.ended = false
			e.running = true
			text.Reset()
			stop = ""
		case hp.TypePrompt:
			v := strings.TrimSpace(p.Text)
			if wakeNotification.MatchString(v) {
				scheduled = false
				continue
			}
			if v == "[Request interrupted by user]" || v == "[Request interrupted by user for tool use]" {
				stop = "interrupted"
				e.running = false
				continue
			}
			if !continuation.IsPrompt(v) && v != "" && !strings.HasPrefix(v, "[amux") && !strings.HasPrefix(v, "<") {
				e.assignment = seq
				paused = explicitPause.MatchString(v)
				scheduled = false
				clear(sleeps)
				question = false
			}
		case hp.TypeText:
			text.WriteString(p.Text)
		case hp.TypeToolCall:
			text.Reset()
			tools[ev.ItemID] = p.Title
			var args struct{ Command string }
			_ = json.Unmarshal(p.RawInput, &args)
			if sleepingCommand.MatchString(args.Command) || sleepingCommand.MatchString(p.Input) {
				sleeps[ev.ItemID] = true
			}
			switch strings.ToLower(p.Title) {
			case "schedulewakeup", "schedule_wakeup", "croncreate":
				scheduled = true
			case "sleep":
				sleeps[ev.ItemID] = true
			case "askuserquestion", "request_user_input":
				question = true
			}
		case hp.TypeToolResult:
			if sleeps[ev.ItemID] {
				delete(sleeps, ev.ItemID)
				continue
			}
			if p.Status == "error" && (tools[ev.ItemID] == "ScheduleWakeup" || tools[ev.ItemID] == "CronCreate") {
				scheduled = false
			}
			if p.Status == "success" && tools[ev.ItemID] != "" {
				switch strings.ToLower(tools[ev.ItemID]) {
				case "askuserquestion", "request_user_input":
					question = false
				case "schedulewakeup", "schedule_wakeup", "sleep", "croncreate":
				default:
					e.progress = seq
				}
			}
		case hp.TypeTurnEnd:
			e.ended = true
			stop = p.Stop
			e.running = false
		}
	}
	e.held = paused || scheduled || len(sleeps) > 0 || question || foreign || len(open) > 0
	if e.held {
		return e
	}
	msg := strings.TrimSpace(text.String())
	if r := ending(msg); r != "" && !e.running {
		e.reason = r
		return e
	}
	if decision.MatchString(msg) {
		e.held = true
		return e
	}
	switch strings.ToLower(stop) {
	case "cancel", "cancelled", "canceled", "interrupted", "aborted":
		e.reason = continuation.Cancel
	case "pause_turn", "paused":
		e.reason = continuation.Paused
	case "sigkill", "killed":
		e.reason = continuation.Killed
	}
	return e
}
