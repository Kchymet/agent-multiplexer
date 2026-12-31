package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"amux/internal/agent"
	"amux/internal/claudegoal"
	"amux/internal/core"
	"amux/internal/hostprep"
	"amux/internal/prwatch"
	"amux/internal/queue"
	"amux/internal/store"
	w "amux/internal/workload"

	hp "github.com/kchymet/agent-multiplexer/harnessproto"
)

// Read only complete lines from a bounded tail. The callback's narrow
// structs deliberately have no fields for prompts, messages or tool data.
func metadataTail(f *os.File, visit func([]byte)) {
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	start := max(0, info.Size()-(1<<20))
	b, err := io.ReadAll(io.NewSectionReader(f, start, info.Size()-start))
	if err != nil {
		return
	}
	if start > 0 {
		_, b, _ = bytes.Cut(b, []byte{'\n'})
	}
	for range 4096 {
		line, rest, ok := bytes.Cut(b, []byte{'\n'})
		if !ok {
			return
		}
		b = rest
		if len(line) <= 65536 {
			visit(line)
		}
	}
}

func transcriptFacts(ctx context.Context, s store.Session, cut, now int64) []w.Fact {
	if s.ClaudeID == "" || s.Dir == "" {
		return nil
	}
	runtime := agent.Canonical(s.Agent)
	if runtime != "claude" && runtime != "codex" {
		return nil
	}
	spec, ok := agent.HarnessFor(s.Agent).Config(s)
	if !ok {
		return nil
	}
	root, err := hostprep.OpenSession(s.Dir)
	if err != nil {
		return nil
	}
	defer root.Close()
	base := filepath.Join(spec.Dir, "projects")
	if runtime == "codex" {
		base = filepath.Join(spec.Dir, "sessions")
	}
	var path string
	err = root.WalkFilesBounded(ctx, base, 512, func(name string, _ fs.FileInfo) error {
		b := filepath.Base(name)
		if runtime == "claude" && b == s.ClaudeID+".jsonl" || runtime == "codex" && strings.HasPrefix(b, "rollout-") && strings.HasSuffix(b, "-"+s.ClaudeID+".jsonl") {
			path = filepath.Join(base, name)
			return fs.SkipAll
		}
		return nil
	})
	if path == "" || err != nil && err != fs.SkipAll {
		return nil
	}
	f, err := root.OpenFile(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	return usageFacts(f, runtime, s.ClaudeID, cut, now)
}

func usageFacts(f *os.File, runtime, thread string, cut, now int64) []w.Fact {
	var out []w.Fact
	metadataTail(f, func(line []byte) {
		var m struct {
			Type, Timestamp string
			CostUSD         *float64
			Price           *float64 `json:"cost_usd"`
			Message         struct {
				ID    string
				Usage struct {
					Price  *float64 `json:"cost_usd"`
					Input  int64    `json:"input_tokens"`
					Output int64    `json:"output_tokens"`
					Read   int64    `json:"cache_read_input_tokens"`
					Create int64    `json:"cache_creation_input_tokens"`
				}
			}
			Payload struct {
				Type string
				Info struct {
					Last struct {
						Price *float64 `json:"cost_usd"`
					} `json:"last_token_usage"`
					Total struct {
						N int64 `json:"total_tokens"`
					} `json:"total_token_usage"`
				}
			}
		}
		if json.Unmarshal(line, &m) != nil {
			return
		}
		t, err := time.Parse(time.RFC3339, m.Timestamp)
		at := t.UnixMilli()
		if err != nil || at < cut || at > now {
			return
		}
		addCost := func(id int64, price *float64) {
			if price != nil && *price >= 0 && *price <= 1e6 {
				out = append(out, w.Fact{Kind: w.CostUSDMicros, At: at, Entity: id, Value: int64(math.Round(*price * 1e6))})
			}
		}
		switch {
		case runtime == "claude" && m.Type == "assistant" && m.Message.ID != "":
			u := m.Message.Usage
			// Only explicit per-message USD. Never add a cumulative session
			// total, price a token, or mix ambiguous currencies.
			price := u.Price
			if price == nil {
				price = m.Price
			}
			if price == nil {
				price = m.CostUSD
			}
			addCost(w.Key(thread, m.Message.ID), price)
			if min(u.Input, u.Output, u.Read, u.Create) < 0 || max(u.Input, u.Output, u.Read, u.Create) > 1e9 {
				return
			}
			if n := u.Input + u.Output + u.Read + u.Create; n > 0 {
				out = append(out, w.Fact{Kind: w.Tokens, At: at, Entity: w.Key(thread, m.Message.ID), Value: n})
			}
		case runtime == "codex" && m.Type == "event_msg" && m.Payload.Type == "token_count":
			if n := m.Payload.Info.Total.N; n > 0 && n < 1e12 {
				addCost(w.Key(thread, n), m.Payload.Info.Last.Price)
				out = append(out, w.Fact{Kind: w.Cumulative, At: at, Entity: w.Key(thread), Value: n})
			}
		}
	})
	return out
}

func (d *Daemon) metricHistory(ctx context.Context, db *store.DB, s store.MetricSession, cut int64) []w.Fact {
	now := store.Now()
	cut = max(s.Created, cut)
	facts := db.MetricHistory(s, cut)
	if s.Role() == store.RoleCoordinator {
		facts = append(facts, d.goalFacts(s.Session, now)...)
	}
	// Persisted watcher entries and typed journal changes share the same
	// repository/number key. Ignore the journal's human-readable summary.
	windows := map[int64]pushWindow{}
	remember := func(p hp.SessionPR, observed int64) {
		win := pushScope(p, observed)
		if win.repo != "" && prwatch.Owns(s.Branch, p.Branch) && (len(windows) < 16 || windows[win.key].repo != "") && win.through > windows[win.key].through {
			windows[win.key] = win
		}
	}
	for _, p := range d.sessionPRs(s.ID) {
		if p.Updated >= cut && p.Updated <= now {
			remember(p, p.Updated)
			facts = append(facts, prFacts(p, "", p.Updated)...)
		}
	}
	if root, err := hostprep.OpenAbsolute(core.JournalDir()); err == nil {
		defer root.Close()
		if f, err := root.OpenFile(filepath.Base(core.JournalPath(s.ID))); err == nil {
			defer f.Close()
			metadataTail(f, func(line []byte) {
				var e struct {
					At      int64
					Type    string
					Payload struct {
						Session   string
						RequestID string `json:"request_id"`
						PR        struct {
							Repo, Branch, State, Checks, CreatedAt, MergedAt, ClosedAt string
							Number                                                     int
						}
					}
				}
				if json.Unmarshal(line, &e) != nil || e.At < cut || e.At > now {
					return
				}
				if e.Payload.RequestID != "" && (e.Type == hp.TypeQuestionRequest || e.Type == hp.TypeQuestionResolved) {
					kind := w.Ask
					if e.Type == hp.TypeQuestionResolved {
						kind = w.Withdrawn
					}
					facts = append(facts, w.Fact{Kind: kind, At: e.At, Entity: w.Key(queue.KindQuestion, e.Payload.RequestID)})
					return
				}
				if e.Type != hp.TypePRState || e.Payload.Session != s.ID {
					return
				}
				p := e.Payload.PR
				pr := hp.SessionPR{Repo: p.Repo, Branch: p.Branch, Number: p.Number, State: p.State, Checks: p.Checks, CreatedAt: p.CreatedAt, MergedAt: p.MergedAt, ClosedAt: p.ClosedAt}
				remember(pr, e.At)
				facts = append(facts, prFacts(pr, "", e.At)...)
			})
		}
	}
	for _, win := range windows {
		if ctx.Err() != nil {
			break
		}
		facts = append(facts, win.facts(db, s)...)
	}
	return append(facts, transcriptFacts(ctx, s.Session, cut, now)...)
}

// Read only the state clock and status. A goal file is writable by its session.
func metricHookGoal(s store.Session) (int64, bool) {
	root, err := hostprep.OpenSession(s.Dir)
	if err != nil {
		return 0, false
	}
	defer root.Close()
	f, err := root.OpenFile(claudegoal.StateRel)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 65537))
	var g struct {
		Created int64
		Status  string
	}
	if err != nil || len(b) > 65536 || json.Unmarshal(b, &g) != nil || g.Status == "" {
		return 0, false
	}
	return g.Created, g.Status == claudegoal.StatusComplete
}
