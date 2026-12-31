package daemon

import (
	"bytes"
	"encoding/hex"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"amux/internal/hostprep"
	"amux/internal/prwatch"
	"amux/internal/store"
	w "amux/internal/workload"
	"amux/internal/wsops"

	hp "github.com/kchymet/agent-multiplexer/harnessproto"
)

// An open PR is covered only through the observation, never through
// replay time. Refuse missing clocks and unrelated or unsafe branch paths.
type pushWindow struct {
	repo, branch       string
	key, from, through int64
}

func pushScope(p hp.SessionPR, observed int64) pushWindow {
	if p.Number <= 0 || p.Repo == "" || !fs.ValidPath(p.Branch) || p.Branch == "." || strings.ContainsAny(p.Branch, "\\\x00") {
		return pushWindow{}
	}
	start, err := time.Parse(time.RFC3339, p.CreatedAt)
	if err != nil || start.UnixMilli() <= 0 {
		return pushWindow{}
	}
	var stamp string
	switch p.State {
	case "open":
	case "merged":
		stamp = p.MergedAt
	case "closed":
		stamp = p.ClosedAt
	default:
		return pushWindow{}
	}
	if p.State != "open" {
		end, err := time.Parse(time.RFC3339, stamp)
		if err != nil || end.UnixMilli() > observed {
			return pushWindow{}
		}
		observed = end.UnixMilli()
	}
	if observed < start.UnixMilli() {
		return pushWindow{}
	}
	return pushWindow{p.Repo, p.Branch, w.Key(strings.ToLower(p.Repo), p.Number), start.UnixMilli(), observed}
}

func (p pushWindow) facts(db *store.DB, s store.MetricSession) []w.Fact {
	if p.repo == "" || s.IsRoot() || !prwatch.Owns(s.Branch, p.branch) || validateStoredAgentDir(s.Dir) != nil {
		return nil
	}
	names := store.SplitRepos(s.Repo)
	for _, name := range names[:min(len(names), 32)] {
		repo, found, err := db.Repo(name)
		if err != nil || !found || !strings.EqualFold(prwatch.RepoSlug(repo.Source), p.repo) {
			continue
		}
		root, err := hostprep.OpenAbsolute(s.Dir)
		if err != nil {
			return nil
		}
		defer root.Close()
		return p.read(root, wsops.PrivateGitKey(repo))
	}
	return nil
}

// Never invoke Git or follow checkout pointers or Git config.
// The fixed private common directory uses the same source key as checkout.
func (p pushWindow) read(root *hostprep.Root, key string) []w.Fact {
	if len(key) != 64 || !fs.ValidPath(p.branch) || p.branch == "." {
		return nil
	}
	if _, err := hex.DecodeString(key); err != nil {
		return nil
	}
	path := filepath.Join(".amux", "git", key+".git", "logs", "refs", "remotes", "origin", p.branch)
	f, err := root.OpenFile(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var facts []w.Fact
	metadataTail(f, func(line []byte) {
		prefix, action, ok := bytes.Cut(line, []byte{'\t'})
		if !ok || !bytes.Equal(action, []byte("update by push")) {
			return
		}
		fields := bytes.Fields(prefix)
		if len(fields) < 6 {
			return
		}
		old, next := fields[0], fields[1]
		if len(old) != len(next) || len(old) != 40 && len(old) != 64 || bytes.Equal(old, next) || len(bytes.Trim(next, "0")) == 0 {
			return
		}
		if _, err := hex.DecodeString(string(old)); err != nil {
			return
		}
		if _, err := hex.DecodeString(string(next)); err != nil {
			return
		}
		sec, err := strconv.ParseInt(string(fields[len(fields)-2]), 10, 64)
		if err != nil || sec <= 0 || sec > p.through/1000 || sec*1000 < p.from {
			return
		}
		facts = append(facts, w.Fact{Kind: w.Push, At: sec * 1000, Entity: p.key, Value: w.Key(p.key, sec, string(old), string(next))})
	})
	return facts
}
