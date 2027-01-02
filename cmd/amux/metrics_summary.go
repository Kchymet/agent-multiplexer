package main

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"amux/internal/workload"
	"github.com/charmbracelet/x/ansi"
)

func metricDuration(ms *int64) string {
	if ms == nil {
		return "?"
	}
	return (time.Duration(*ms) * time.Millisecond).Round(time.Second).String()
}

func metricCounts(s workload.Summary) (open, unknown int, failures string) {
	n, missing := 0, false
	for _, pr := range s.PRs {
		switch pr.State {
		case "open":
			open++
		case "merged", "closed":
		default:
			unknown++
		}
		if pr.CIFailures == nil {
			missing = true
		} else {
			n += *pr.CIFailures
		}
	}
	if missing || len(s.PRs) == 0 {
		if n == 0 {
			return open, unknown, "?"
		}
		return open, unknown, fmt.Sprintf("%d+", n)
	}
	return open, unknown, strconv.Itoa(n)
}

func metricLabel(s string) string {
	if s == "" {
		return "-"
	}
	q := strconv.Quote(s)
	return ansi.Truncate(q[1:len(q)-1], 28, "…")
}

func printMetricSummary(out io.Writer, r workload.Report, names map[string]string, all bool) {
	d := r.Domain
	open, unknown, ci := metricCounts(d)
	fmt.Fprintf(out, "Local metrics · %s to %s UTC · partial observations · ? unknown · + incomplete\n", time.UnixMilli(r.FromMS).UTC().Format("2006-01-02 15:04"), time.UnixMilli(r.ThroughMS).UTC().Format("2006-01-02 15:04"))
	fmt.Fprintf(out, "%d workgroups · %d agents · %d PRs · %d opened · %d merged · %d abandoned · %d open · %d unknown · %s CI failures\n", len(r.Workgroups), len(r.Agents), len(d.PRs), d.Opened, d.Merged, d.Abandoned, open, unknown, ci)
	fmt.Fprintf(out, "Inbox   %d outstanding · %d resolved\n\n", d.Outstanding, d.Resolved)
	times := []*int64{d.RunningMS, d.IdleMS, d.BlockedOnMaintainerMS}
	var total float64
	for _, v := range times {
		if v != nil {
			total += float64(*v)
		}
	}
	for i, label := range []string{"Running", "Idle", "Waiting on maintainer"} {
		v := times[i]
		width := 0
		if v != nil && *v > 0 && total > 0 {
			width = max(1, int(24*float64(*v)/total+0.5))
		}
		fmt.Fprintf(out, "%-21s  %-24s %s\n", label, strings.Repeat("█", width), metricDuration(v))
	}
	ids := slices.Collect(maps.Keys(r.Workgroups))
	slices.SortFunc(ids, func(a, b string) int {
		return cmp.Or(cmp.Compare(len(r.Workgroups[b].PRs), len(r.Workgroups[a].PRs)), cmp.Compare(a, b))
	})
	if len(ids) == 0 {
		fmt.Fprintln(out, "No retained observations")
		return
	}
	fmt.Fprintln(out, "\nWorkgroups by PRs")
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tName\tPRs\tOpened\tMerged\tOpen\tUnknown\tCI failures\tWaiting on maintainer")
	limit := len(ids)
	if !all {
		limit = min(limit, 12)
	}
	for _, id := range ids[:limit] {
		s := r.Workgroups[id]
		o, u, c := metricCounts(s)
		fmt.Fprintf(w, "%s\t%s\t%d\t%d\t%d\t%d\t%d\t%s\t%s\n", metricLabel(id), metricLabel(names[id]), len(s.PRs), s.Opened, s.Merged, o, u, c, metricDuration(s.BlockedOnMaintainerMS))
	}
	w.Flush()
	if limit < len(ids) {
		fmt.Fprintf(out, "… %d more (use --all)\n", len(ids)-limit)
	}
}
