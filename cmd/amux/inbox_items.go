package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"amux/internal/core"
	"amux/internal/items"
	"amux/internal/queue"
)

// amux inbox items / resolve / dismiss <item> / close-archived — the global
// inbox's items as the user sees them (queue.InboxItem, the same model the
// TUI's inbox section draws). Every action is an item state change by the
// host acting as the global inbox owner, so none of it needs an overseer
// session to exist.

// inboxItemState is one host item state change; tests replace it.
var inboxItemState = func(id, verb, note string) error {
	return sendAction(core.Action{Action: core.ActionItemState, ID: items.GlobalInbox(), Fields: map[string]string{
		core.ItemIDField: id, core.ItemStateField: verb, core.ItemNoteField: note,
	}})
}

// inboxItemsCmd prints `amux inbox items`.
func inboxItemsCmd(args []string, w io.Writer) error {
	all, asJSON := false, false
	for _, a := range args {
		switch a {
		case "--all", "-a":
			all = true
		case "--json", "-j":
			asJSON = true
		default:
			return usagef("unknown argument %q", a)
		}
	}
	o, err := readQueue(all)
	if err != nil {
		return err
	}
	if asJSON {
		out := struct {
			Counts          queue.InboxCounts  `json:"counts"`
			Groups          []queue.InboxGroup `json:"groups"`
			Truncated       bool               `json:"truncated,omitempty"`
			Closed          []queue.InboxItem  `json:"closed,omitempty"`
			ClosedTruncated bool               `json:"closedTruncated,omitempty"`
			Errors          []string           `json:"errors,omitempty"`
		}{o.Inbox, queue.InboxGroups(o.Items, false), o.ItemsTruncated, o.Closed, o.ClosedTruncated, o.Errors}
		if out.Groups == nil {
			out.Groups = []queue.InboxGroup{}
		}
		b, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(w, string(b))
		return nil
	}
	renderInboxItems(w, o, time.Now())
	return nil
}

// renderInboxItems prints `amux inbox items`: the counts and every counted
// item grouped by kind, decisions included.
func renderInboxItems(w io.Writer, o queue.Overview, now time.Time) {
	c := o.Inbox
	fmt.Fprintf(w, "global inbox: %d open · %d acknowledged", c.Open, c.Acknowledged)
	if c.ArchivedOrigin > 0 {
		fmt.Fprintf(w, " · %d from archived workgroups", c.ArchivedOrigin)
	}
	fmt.Fprintln(w)
	if len(o.Items) == 0 {
		fmt.Fprintln(w, "\nno items")
	}
	renderInboxSection(w, o, now, false)
	for _, e := range o.Errors {
		fmt.Fprintf(w, "\n(partial: %s)\n", e)
	}
}

// renderInboxSection prints the inbox items grouped by kind (decisions left
// out when skipDecisions: the caller listed them as questions), any recently
// closed items, and the item and bulk-close hints. Text comes from agents and
// is flattened to plain one-line text.
func renderInboxSection(w io.Writer, o queue.Overview, now time.Time, skipDecisions bool) {
	c := o.Inbox
	groups := queue.InboxGroups(o.Items, skipDecisions)
	for _, g := range groups {
		fmt.Fprintf(w, "\n%s (%d)\n", g.Kind, len(g.Items))
		for _, it := range g.Items {
			printInboxItem(w, it, now)
		}
	}
	if o.ItemsTruncated {
		fmt.Fprintf(w, "\n(%d of %d inbox items listed: the read was truncated)\n", len(o.Items), c.Total())
	}
	if len(o.Closed) > 0 {
		more := ""
		if o.ClosedTruncated {
			more = "+"
		}
		fmt.Fprintf(w, "\nrecently closed (%d%s)\n", len(o.Closed), more)
		for _, it := range o.Closed {
			printInboxItem(w, it, now)
		}
	}
	if len(groups) > 0 {
		fmt.Fprintln(w, "\nitems: amux inbox ack|resolve|dismiss <item>...")
	}
	if c.ArchivedOrigin > 0 {
		fmt.Fprintf(w, "%d orphaned: amux inbox orphans (bulk close: amux inbox close-archived)\n", c.ArchivedOrigin)
	}
}

func printInboxItem(w io.Writer, it queue.InboxItem, now time.Time) {
	state := ""
	if it.State != items.StateOpen {
		state = " [" + it.State + "]"
	}
	fmt.Fprintf(w, "  %s  %s  %s%s\n", it.ID, queue.Age(now, it.Updated), oneLine(it.From(), 60), state)
	fmt.Fprintf(w, "      %s\n", oneLine(it.Title, 160))
	renderDecision(w, it.Decision)
	if it.Detail != "" {
		fmt.Fprintf(w, "      %s\n", oneLine(it.Detail, 200))
		if len([]rune(strings.TrimSpace(it.Detail))) > 200 || strings.Contains(strings.TrimSpace(it.Detail), "\n") {
			fmt.Fprintf(w, "      (all of it: amux inbox show %s)\n", it.ID)
		}
	}
	if it.DetailOmitted {
		fmt.Fprintln(w, "      (detail omitted from this read)")
	}
	if it.Suggest != "" {
		fmt.Fprintf(w, "      suggested: %s\n", oneLine(it.Suggest, 160))
	}
	for _, pr := range it.PRs {
		fmt.Fprintf(w, "      pr: %s\n", oneLine(pr, 80))
	}
	for _, l := range it.Links {
		fmt.Fprintf(w, "      link: %s\n", oneLine(l, 200))
	}
	if !it.Orphaned && it.Entry != "" && items.Active(it.State) {
		fmt.Fprintf(w, "      answer: amux inbox answer %s <text>\n", it.Entry)
	}
}

// inboxItemShow is `amux inbox show <item>`: one global inbox item in full
// (the whole validated detail and suggestion, every reference), from the
// same overview the listings use; closed items are found too.
func inboxItemShow(args []string, w io.Writer) error {
	asJSON := len(args) > 1 && (args[1] == "--json" || args[1] == "-j")
	o, err := readQueue(true)
	if err != nil {
		return err
	}
	it, ok := findInboxItem(o, args[0])
	if !ok {
		return fmt.Errorf("no global inbox item %s (amux inbox items --all lists them)", args[0])
	}
	if !sessionContextRestricted() {
		if delivery, found, err := deliveryByID(it.ID); err != nil {
			return err
		} else if found && delivery.Answer != "" {
			it.Detail += fmt.Sprintf("\nSaved answer %q", delivery.Answer)
		}
	}
	if asJSON {
		b, err := json.MarshalIndent(it, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(w, string(b))
		return nil
	}
	renderInboxItemFull(w, it, time.Now())
	if !it.Orphaned && it.Entry != "" && items.Active(it.State) && interactiveDecision(o) {
		return answerDecision(it, w)
	}
	return nil
}

func findInboxItem(o queue.Overview, id string) (queue.InboxItem, bool) {
	for _, list := range [][]queue.InboxItem{o.Items, o.Closed} {
		for _, it := range list {
			if it.ID == id || (it.Entry != "" && it.Entry == id) {
				return it, true
			}
		}
	}
	return queue.InboxItem{}, false
}

// renderInboxItemFull prints one item without cutting anything. Agent text
// keeps its line breaks but loses every other control character.
func renderInboxItemFull(w io.Writer, it queue.InboxItem, now time.Time) {
	fmt.Fprintf(w, "%s  %s  %s\n", it.ID, it.Kind, it.State)
	fmt.Fprintf(w, "from: %s · updated %s ago\n", oneLine(it.From(), 120), queue.Age(now, it.Updated))
	fmt.Fprintf(w, "\n%s\n", oneLine(it.Title, items.MaxTitleRunes))
	block := func(label, s string) {
		if s == "" {
			return
		}
		fmt.Fprintf(w, "\n%s\n", label)
		for _, line := range strings.Split(s, "\n") {
			fmt.Fprintf(w, "  %s\n", oneLine(line, items.MaxDetailRunes))
		}
	}
	renderDecision(w, it.Decision)
	block("detail:", it.Detail)
	if it.DetailOmitted {
		fmt.Fprintln(w, "\n(detail omitted from this read)")
	}
	block("suggested:", it.Suggest)
	if len(it.PRs)+len(it.Links) > 0 {
		fmt.Fprintln(w)
	}
	for _, pr := range it.PRs {
		fmt.Fprintf(w, "pr: %s\n", oneLine(pr, items.MaxRefBytes))
	}
	for _, l := range it.Links {
		fmt.Fprintf(w, "link: %s\n", oneLine(l, items.MaxRefBytes))
	}
	if items.Active(it.State) {
		fmt.Fprintf(w, "\nact: amux inbox ack|resolve|dismiss %s", it.ID)
		if !it.Orphaned && it.Entry != "" {
			fmt.Fprintf(w, " · answer: amux inbox answer %s <text>", it.Entry)
		}
		fmt.Fprintln(w)
	}
}

// inboxItemVerb moves each item with verb (resolve, dismiss, ack).
func inboxItemVerb(verb, past string, args []string) error {
	ids, note, err := itemArgs(args)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return usagef("name at least one item id (amux inbox items)")
	}
	if sessionContextRestricted() {
		return errors.New("only the user triages the global inbox: run `amux inbox` in your own terminal (or press i in the TUI)")
	}
	var failed []string
	for _, id := range ids {
		if err := inboxItemState(id, verb, note); err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", id, err))
			continue
		}
		fmt.Println(past + " " + id)
	}
	if len(failed) > 0 {
		return errors.New(strings.Join(failed, "; "))
	}
	return nil
}

func itemArgs(args []string) (ids []string, note string, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--note" || a == "-m":
			if i+1 >= len(args) {
				return nil, "", fmt.Errorf("%s needs text", a)
			}
			i++
			note = args[i]
		case strings.HasPrefix(a, "--note="):
			note = strings.TrimPrefix(a, "--note=")
		case strings.HasPrefix(a, "-"):
			return nil, "", usagef("unknown flag %q", a)
		default:
			ids = append(ids, a)
		}
	}
	return ids, note, nil
}

// closeArchivedCmd is `amux inbox close-archived`: the confirmed bulk close of
// items whose origin is archived or gone.
func closeArchivedCmd(args []string, in io.Reader, w io.Writer, interactive bool) error {
	var kinds []string
	yes, dry := false, false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--yes" || a == "-y":
			yes = true
		case a == "--dry-run" || a == "-n":
			dry = true
		case a == "--kind":
			if i+1 >= len(args) {
				return usagef("--kind needs a kind (%s)", strings.Join(items.Kinds(), ", "))
			}
			i++
			kinds = append(kinds, args[i])
		case strings.HasPrefix(a, "--kind="):
			kinds = append(kinds, strings.TrimPrefix(a, "--kind="))
		default:
			return usagef("unknown argument %q", a)
		}
	}
	for _, k := range kinds {
		if !items.KnownKind(k) {
			return usagef("unknown kind %q (want one of %s)", k, strings.Join(items.Kinds(), ", "))
		}
	}
	if sessionContextRestricted() && !dry {
		return errors.New("only the user triages the global inbox: run `amux inbox close-archived` in your own terminal")
	}
	o, err := readQueue(false)
	if err != nil {
		return err
	}
	return closeArchived(o, kinds, yes, dry, in, w, interactive)
}

func closeArchived(o queue.Overview, kinds []string, yes, dry bool, in io.Reader, w io.Writer, interactive bool) error {
	sel := queue.Flatten(queue.InboxGroups(queue.ArchivedBacklog(o.Items, kinds...), false))
	if len(sel) == 0 {
		fmt.Fprintln(w, "no active items from archived workgroups")
		return nil
	}
	now := time.Now()
	fmt.Fprintf(w, "%d item(s) from archived workgroups (%s):\n", len(sel), queue.KindSummary(sel))
	for _, it := range sel {
		fmt.Fprintf(w, "  %s  %-15s %4s  %s  %s\n", it.ID, it.Kind, queue.Age(now, it.Updated), oneLine(it.From(), 40), oneLine(it.Title, 80))
	}
	if o.ItemsTruncated {
		fmt.Fprintln(w, "(the inbox read was truncated: run again afterwards for the rest)")
	}
	if dry {
		return nil
	}
	if !yes {
		if !interactive {
			return errors.New("refusing to close without confirmation: pass --yes (or run on a terminal)")
		}
		fmt.Fprintf(w, "close these %d item(s)? [y/N] ", len(sel))
		line, _ := bufio.NewReader(in).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			fmt.Fprintln(w, "nothing closed")
			return nil
		}
	}
	closed := 0
	var failed []string
	for _, it := range sel {
		if err := inboxItemState(it.ID, queue.ItemVerbResolve, queue.BulkCloseNote); err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", it.ID, err))
			continue
		}
		closed++
	}
	fmt.Fprintf(w, "closed %d of %d item(s)\n", closed, len(sel))
	if len(failed) > 0 {
		return errors.New(strings.Join(failed, "; "))
	}
	return nil
}

// isItemID reports whether an inbox argument names an item rather than a
// question entry.
func isItemID(s string) bool { return items.ValidID(s) }

func stdinInteractive() bool { return isTerminal(os.Stdin) }

func renderOrphans(w io.Writer, o queue.Overview) {
	count := 0
	for _, it := range o.Items {
		if !it.Orphaned {
			continue
		}
		count++
		fmt.Fprintf(w, "%s  %s  %s  %s\n", it.ID, it.Kind, oneLine(it.From(), 100), oneLine(it.Title, 200))
		if it.Suggest != "" {
			fmt.Fprintf(w, "  suggested: %s\n", oneLine(it.Suggest, 200))
		}
		fmt.Fprintf(w, "  continuing work: amux inbox orphans %s --handoff <id>\n  no longer needed: amux inbox orphans %s --withdraw\n", it.ID, it.ID)
	}
	fmt.Fprintf(w, "%d orphaned item(s)\n", count)
}

// Listing is read-only. Cleanup also requires the item still to be orphaned
// at commit. Dispose supports mixed outcomes before retiring a live owner.
func dispositionCmd(args []string, orphans bool, w io.Writer) error {
	if sessionContextRestricted() {
		return errors.New("inbox disposition requires host control")
	}
	if orphans && len(args) == 0 {
		o, err := readQueue(false)
		if err != nil {
			return err
		}
		renderOrphans(w, o)
		if o.ItemsTruncated || len(o.Errors) > 0 {
			return fmt.Errorf("partial inbox read: %v", o.Errors)
		}
		return nil
	}
	id, fields, err := retirementArgs(args, false)
	if err != nil {
		return err
	}
	if !items.ValidID(id) || len(fields) == 0 {
		return usagef("expected <item> --handoff <id> or <item> --withdraw")
	}
	c, err := dial()
	if err != nil {
		return err
	}
	defer c.Close()
	raw, err := c.QueryFields(core.QueryItems, map[string]string{core.ItemIDField: id})
	if err != nil {
		return err
	}
	var list items.List
	if err := json.Unmarshal(raw, &list); err != nil {
		return err
	}
	if len(list.Items) != 1 || list.Items[0].ID != id || !list.Items[0].Active() {
		return errors.New("active item required")
	}
	it := list.Items[0]
	fields[core.ItemIDField], fields[core.ItemStateField] = id, "dispose"
	fields["source"], fields["revision"] = it.Source, fmt.Sprint(it.Revision)
	if orphans {
		fields["orphan"] = "true"
	}
	if err := sendAction(core.Action{Action: core.ActionItemState, ID: items.GlobalInbox(), Fields: fields}); err != nil {
		return err
	}
	if fields["handoff"] != "" {
		fmt.Fprintf(w, "%s handed off to %s\n", id, fields["handoff"])
	} else {
		fmt.Fprintf(w, "%s withdrawn\n", id)
	}
	return nil
}
