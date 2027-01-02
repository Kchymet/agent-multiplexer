package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"

	"amux/internal/core"
	"amux/internal/items"
	"amux/internal/queue"
)

func renderDecision(w io.Writer, d *items.Decision) {
	if d == nil {
		return
	}
	fmt.Fprintln(w, "Question:", d.Question)
	for i, opt := range d.Options {
		fmt.Fprintf(w, "  %d. %s", i+1, opt.Label)
		if opt.Label == d.Recommend {
			fmt.Fprint(w, " (recommended)")
		}
		if opt.Description != "" {
			fmt.Fprint(w, " — ", opt.Description)
		}
		fmt.Fprintln(w)
	}
}

func decisionPrompt(in io.Reader, w io.Writer, d *items.Decision) (string, error) {
	if d != nil && len(d.Options) > 0 {
		fmt.Fprint(w, "Choose a number or type another answer")
		if d.Recommend != "" {
			fmt.Fprintf(w, " [%s]", d.Recommend)
		}
	} else {
		fmt.Fprint(w, "Type your answer")
	}
	fmt.Fprint(w, " (Ctrl-D cancels): ")
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil {
		return "", err
	}
	text := strings.TrimSpace(line)
	if d != nil {
		if text == "" {
			text = d.Recommend
		} else {
			for i, opt := range d.Options {
				if text == fmt.Sprint(i+1) {
					return opt.Label, nil
				}
			}
		}
	}
	if text == "" {
		return "", fmt.Errorf("answer cannot be empty")
	}
	return text, nil
}

func interactiveDecision(o queue.Overview) bool {
	return o.ActionableDecisions && !sessionContextRestricted() && stdioIsTerminal()
}

// Bind the prompt to the entry revision displayed, even when opened by item ID.
func answerDecision(it queue.InboxItem, w io.Writer) error {
	for _, pr := range it.PRs {
		if full := queue.ReviewPR(pr); full != pr {
			fmt.Fprintln(w, full)
		}
	}
	text, err := decisionPrompt(os.Stdin, w, it.Decision)
	if err == io.EOF {
		return nil
	}
	if err != nil {
		return err
	}
	return questionHostResult(core.Action{Action: core.ActionQueueAnswer, Fields: map[string]string{core.QueueEntryField: it.Entry, core.QueueTextField: text}}, "answer saved "+it.Entry)
}

func openDecision(o queue.Overview, id string) (queue.InboxItem, error) {
	if !o.ActionableDecisions {
		return queue.InboxItem{}, fmt.Errorf("use amux inbox answer <entry> <text>")
	}
	it, ok := findInboxItem(o, id)
	if ok && it.Orphaned {
		return queue.InboxItem{}, fmt.Errorf("decision %s is orphaned, use amux inbox orphans", it.ID)
	}
	if !ok || it.Entry == "" || !items.Active(it.State) {
		return queue.InboxItem{}, fmt.Errorf("no open decision %s", id)
	}
	return it, nil
}
