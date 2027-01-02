package queue

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"amux/internal/items"
)

// The global inbox view (docs/items.md, "Global inbox"): every active item in
// the global inbox — every kind, open or acknowledged — as the user sees it.
// The overview's InboxCounts are counted from exactly this list, so whatever
// is counted is listed, and every surface (amux inbox items, the TUI panel,
// direct clients) groups and acts on it through the helpers here.
//
// decision_needed items are in the list too; they are also question entries
// (KindDecision), so the TUI shows them once, as questions, and the other
// kinds below the questions (InboxGroups with SkipDecisions).

// InboxItem is one active global inbox item. Text fields come from agents:
// render them as plain text.
type InboxItem struct {
	Owner          string          `json:"owner,omitempty"`
	OriginalSource string          `json:"originalSource,omitempty"`
	Orphaned       bool            `json:"orphaned,omitempty"`
	Revision       int             `json:"revision,omitempty"`
	Decision       *items.Decision `json:"decision,omitempty"`
	ID             string          `json:"id"`
	Kind           string          `json:"kind"`
	State          string          `json:"state"`
	Title          string          `json:"title"`
	Detail         string          `json:"detail,omitempty"`
	Suggest        string          `json:"suggestedAction,omitempty"`
	PRs            []string        `json:"prs,omitempty"`
	Links          []string        `json:"links,omitempty"`
	// Source raised the item; Workgroup is its coordinator when raised ("" for
	// a session outside a workgroup). The titles are display names when known.
	Source         string `json:"source"`
	SourceTitle    string `json:"sourceTitle,omitempty"`
	Workgroup      string `json:"workgroup,omitempty"`
	WorkgroupTitle string `json:"workgroupTitle,omitempty"`
	// OriginArchived marks an item whose origin — its workgroup, else its
	// source — is archived; OriginGone one whose origin no longer exists.
	OriginArchived bool  `json:"originArchived,omitempty"`
	OriginGone     bool  `json:"originGone,omitempty"`
	Created        int64 `json:"created,omitempty"`
	Updated        int64 `json:"updated,omitempty"`
	// Entry is the question entry of a decision_needed item ("" otherwise).
	Entry string `json:"entry,omitempty"`
	// DetailOmitted marks an item whose detail, suggestion and links a
	// bounded read left out to fit its response bound.
	DetailOmitted bool `json:"detailOmitted,omitempty"`
}

// ItemByID indexes a list by item id.
func ItemByID(list []InboxItem) map[string]InboxItem {
	out := make(map[string]InboxItem, len(list))
	for _, it := range list {
		out[it.ID] = it
	}
	return out
}

// Archived reports whether the item's origin is archived or gone: nobody is
// left upstream of it to act, so it is backlog only the user can clear.
func (it InboxItem) Archived() bool { return it.Orphaned || it.OriginArchived || it.OriginGone }

// Origin is the session whose lifecycle labels the item: its workgroup, else
// its source.
func (it InboxItem) Origin() string {
	if it.Workgroup != "" {
		return it.Workgroup
	}
	return it.Source
}

// From is a one-line "workgroup/source" label, with display names when known
// and an archived marker.
func (it InboxItem) From() string {
	name := func(id, title string) string {
		if title != "" && title != id {
			return title
		}
		return id
	}
	who := name(it.Source, it.SourceTitle)
	if it.Workgroup != "" && it.Workgroup != it.Source {
		who = name(it.Workgroup, it.WorkgroupTitle) + "/" + who
	}
	switch {
	case it.OriginGone:
		who += " [gone]"
	case it.OriginArchived:
		who += " [archived]"
	}
	if it.OriginalSource != "" {
		who = "owner " + it.Source + " (from " + it.OriginalSource + ")"
	}
	if it.Orphaned {
		who = "[orphaned] " + who
	}
	return who
}

// NewInboxItem projects a stored item (Detail bounded to maxDetail runes when
// maxDetail > 0).
func NewInboxItem(it items.Item, maxDetail int) InboxItem {
	detail := strings.TrimSpace(it.Detail)
	if r := []rune(detail); maxDetail > 0 && len(r) > maxDetail {
		detail = string(r[:maxDetail]) + "…"
	}
	out := InboxItem{Owner: it.Source, OriginalSource: it.OriginalSource, Revision: it.Revision, Orphaned: it.Orphaned,
		Decision: it.Decision, ID: it.ID, Kind: it.Kind, State: it.State, Title: it.Title, Detail: detail, Suggest: it.Suggest,
		PRs: it.PRs, Links: it.Links, Source: it.Source, Workgroup: it.Workgroup,
		Created: it.Created, Updated: it.Updated,
	}
	if it.Kind == items.KindDecisionNeeded {
		out.Entry = DecisionID(it)
	}
	return out
}

// CountInbox counts an inbox list. Counting the list itself is what keeps
// every count equal to what is listed.
func CountInbox(list []InboxItem) InboxCounts {
	c := InboxCounts{ByKind: map[string]int{}}
	for _, it := range list {
		switch it.State {
		case items.StateOpen:
			c.Open++
		case items.StateAcknowledged:
			c.Acknowledged++
		default:
			continue
		}
		c.ByKind[it.Kind]++
		if it.Archived() {
			c.ArchivedOrigin++
		}
	}
	return c
}

// Total is every counted (active) item.
func (c InboxCounts) Total() int { return c.Open + c.Acknowledged }

// InboxGroup is one kind's items.
type InboxGroup struct {
	Kind  string      `json:"kind"`
	Items []InboxItem `json:"items"`
}

// InboxGroups groups a list by kind in items.Kinds() order, newest change
// first within a kind; an unknown kind sorts last. SkipDecisions leaves
// decision_needed out (the TUI lists those as questions).
func InboxGroups(list []InboxItem, skipDecisions bool) []InboxGroup {
	rank := map[string]int{}
	for i, k := range items.Kinds() {
		rank[k] = i + 1
	}
	byKind := map[string][]InboxItem{}
	var kinds []string
	for _, it := range list {
		if skipDecisions && it.Kind == items.KindDecisionNeeded {
			continue
		}
		if _, ok := byKind[it.Kind]; !ok {
			kinds = append(kinds, it.Kind)
		}
		byKind[it.Kind] = append(byKind[it.Kind], it)
	}
	sort.SliceStable(kinds, func(i, j int) bool {
		ri, rj := rank[kinds[i]], rank[kinds[j]]
		if ri == 0 {
			ri = len(rank) + 1
		}
		if rj == 0 {
			rj = len(rank) + 1
		}
		if ri != rj {
			return ri < rj
		}
		return kinds[i] < kinds[j]
	})
	out := make([]InboxGroup, 0, len(kinds))
	for _, k := range kinds {
		g := byKind[k]
		sort.SliceStable(g, func(i, j int) bool {
			if g[i].Updated != g[j].Updated {
				return g[i].Updated > g[j].Updated
			}
			return g[i].ID < g[j].ID
		})
		out = append(out, InboxGroup{Kind: k, Items: g})
	}
	return out
}

// Flatten lists groups' items in display order.
func Flatten(groups []InboxGroup) []InboxItem {
	var out []InboxItem
	for _, g := range groups {
		out = append(out, g.Items...)
	}
	return out
}

// ArchivedBacklog is the bulk close's selection: the active items whose
// origin is archived or gone, restricted to kinds when any are given.
func ArchivedBacklog(list []InboxItem, kinds ...string) []InboxItem {
	want := map[string]bool{}
	for _, k := range kinds {
		want[k] = true
	}
	var out []InboxItem
	for _, it := range list {
		if it.Archived() && items.Active(it.State) && (len(want) == 0 || want[it.Kind]) {
			out = append(out, it)
		}
	}
	return out
}

// KindSummary is "3 fyi, 1 risk" for a selection, in kind order.
func KindSummary(list []InboxItem) string {
	var parts []string
	for _, g := range InboxGroups(list, false) {
		parts = append(parts, fmt.Sprintf("%d %s", len(g.Items), g.Kind))
	}
	return strings.Join(parts, ", ")
}

// BulkCloseNote is the history note of an item closed by the bulk close.
const BulkCloseNote = "closed in bulk: its workgroup is archived"

// Age renders how long ago ms was ("now", "5m", "3h", "2d").
func Age(now time.Time, ms int64) string {
	if ms <= 0 {
		return "?"
	}
	d := now.Sub(time.UnixMilli(ms))
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	default:
		return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
	}
}

// Item action verbs the inbox offers (each an items state change by the host
// acting as the global inbox owner).
const (
	ItemVerbAck     = items.VerbAck
	ItemVerbResolve = items.VerbDone    // resolve / close: the item is dealt with
	ItemVerbDismiss = items.VerbDismiss // dismiss: not worth acting on
)

// DecisionID changes on re-raise or reopen so stale forms cannot answer a new ask.
func DecisionID(it items.Item) string {
	if it.Revision == 0 && it.Raised <= 1 {
		return EntryID(KindDecision, it.ID)
	}
	return EntryID(KindDecision, it.ID, fmt.Sprint(it.Revision), fmt.Sprint(it.Raised))
}

// ReviewPR adds a terminal-friendly URL only for a fully qualified reference.
func ReviewPR(ref string) string {
	repo, number, ok := strings.Cut(ref, "#")
	if !ok || !strings.Contains(repo, "/") {
		return ref
	}
	return ref + " https://github.com/" + repo + "/pull/" + number
}
