package procstat

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Only the background sampler runs these commands. Bound both their lifetime
// and stdout, and never include process data or stderr in snapshot errors.
func darwinOutput(path string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = []string{"LC_ALL=C", "TZ=UTC"}
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	const limit = 16 << 20
	b, err := io.ReadAll(io.LimitReader(pipe, limit+1))
	if err != nil || len(b) > limit {
		cancel()
		_ = cmd.Wait()
		return nil, errors.New("incomplete process listing")
	}
	if err = cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	return b, nil
}

func (s *Sampler) sample() (Snapshot, error) {
	if s.cfg.Root != "" { // explicit procfs fixture
		return s.sampleProcfs()
	}
	return s.sampleDarwin(darwinOutput)
}

// ps only resolves lstart to a second. Require the same kernel start
// timestamp on both sides of collection before caching or reusing a claim.
func darwinStarts() map[int]uint64 {
	rows, err := unix.SysctlKinfoProcSlice("kern.proc.uid", os.Getuid())
	if err != nil {
		return nil
	}
	starts := make(map[int]uint64, len(rows))
	for _, row := range rows {
		if start := row.Proc.P_starttime.Nano(); start > 0 {
			starts[int(row.Proc.P_pid)] = uint64(start)
		}
	}
	return starts
}

func (s *Sampler) sampleDarwin(run func(string, ...string) ([]byte, error)) (Snapshot, error) {
	starts := darwinStarts()
	b, err := run("/bin/ps", "-axww", "-o", "pid=,ppid=,rss=,time=,lstart=,command=")
	if err != nil {
		return Snapshot{}, fmt.Errorf("macOS ps: %w", err)
	}
	now := s.cfg.Now()
	if s.memTotal == 0 {
		s.memTotal, _ = unix.SysctlUint64("hw.memsize")
	}
	// One best-effort pass for this user's working directories. Processes
	// outside that set can still match by argument or inherit a parent.
	dirs, dirErr := run("/usr/sbin/lsof", "-nP", "-a", "-u", strconv.Itoa(os.Getuid()), "-d", "cwd", "-F0pn")
	after := darwinStarts()
	for pid, start := range starts {
		if after[pid] != start {
			delete(starts, pid)
		}
	}
	if dirErr != nil {
		dirs = nil
	}
	return s.darwinSnapshot(b, darwinDirs(dirs), starts, errors.Is(dirErr, context.DeadlineExceeded), now)
}

func darwinDirs(b []byte) map[int]string {
	dirs := map[int]string{}
	pid := 0
	for field := range bytes.SplitSeq(b, []byte{0}) {
		field = bytes.TrimPrefix(field, []byte{'\n'})
		if len(field) < 2 {
			continue
		}
		switch field[0] {
		case 'p':
			pid, _ = strconv.Atoi(string(field[1:]))
		case 'n':
			if pid > 0 && field[1] == '/' {
				dirs[pid] = string(field[1:])
			}
		}
	}
	return dirs
}

// BSD ps reports cumulative minutes:seconds.hundredths and RSS in KiB.
// Retain only the basename for display. Flattened arguments cannot be
// reliably reconstructed or redacted, so use them solely for attribution.
func (s *Sampler) darwinSnapshot(b []byte, dirs map[int]string, starts map[int]uint64, timedOut bool, now time.Time) (Snapshot, error) {
	// On timeout recheck the stored owners before considering any fallback.
	// A changed binding invalidates old claims, even for a reused directory.
	if s.cfg.Owners != nil && (timedOut || s.ownersAt.IsZero() || now.Sub(s.ownersAt) >= ownersTTL) {
		next := s.attr.withOwners(s.cfg.Owners())
		if !maps.Equal(next.owners, s.attr.owners) {
			s.meta = nil
		}
		s.attr, s.ownersAt = next, now
	}
	nextMeta := make(map[procKey]*procMeta)
	window := 0.0
	if !s.prevAt.IsZero() {
		window = now.Sub(s.prevAt).Seconds()
	}
	procs := map[int]*live{}
	ticks := map[procKey]uint64{}
	for line := range bytes.SplitSeq(b, []byte{'\n'}) {
		f := strings.Fields(string(line))
		if len(f) < 10 {
			continue
		}
		pid, e1 := strconv.Atoi(f[0])
		ppid, e2 := strconv.Atoi(f[1])
		rss, e3 := strconv.ParseUint(f[2], 10, 54)
		start, e4 := time.Parse("Mon Jan 2 15:04:05 2006", strings.Join(f[4:9], " "))
		cpu, e5 := time.ParseDuration(strings.Replace(f[3], ":", "m", 1) + "s")
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil || e5 != nil || pid <= 0 || ppid < 0 || cpu < 0 || !strings.Contains(f[3], ":") {
			continue
		}
		key := procKey{pid: pid, start: uint64(start.Unix())}
		ticks[key] = uint64(cpu)
		comm := shortCmd([]string{filepath.Base(f[9])})
		comm = strings.Map(func(r rune) rune {
			if strconv.IsPrint(r) {
				return r
			}
			return '?'
		}, comm)
		p := &live{key: key, st: procStat{pid: pid, ppid: ppid, comm: comm, rssPages: rss}, meta: &procMeta{}}
		p.claim = s.attr.direct(comm, dirs[pid], f[9:])
		// Never retain cwd or argv. A successful scan (even a missing PID)
		// replaces the cache. Timeouts never advance the original timestamp.
		if birth := starts[pid]; birth != 0 {
			identity := procKey{pid: pid, start: birth}
			if timedOut {
				old := s.meta[identity]
				if old != nil && old.comm == comm && now.Sub(old.readAt) >= 0 && now.Sub(old.readAt) < ownersTTL && p.claim.kind == claimNone {
					p.claim = old.claim
					nextMeta[identity] = old
				}
			} else if owner, ok := s.attr.ownerOf(dirs[pid]); ok && owner == p.claim {
				nextMeta[identity] = &procMeta{comm: comm, claim: owner, readAt: now}
			}
		}
		if prev, ok := s.prevTicks[key]; ok && ticks[key] >= prev && window > 0 {
			p.cpu = time.Duration(ticks[key]-prev).Seconds() / window * 100
		}
		procs[pid] = p
	}
	if len(procs) == 0 {
		return Snapshot{}, errors.New("macOS ps returned no usable processes")
	}
	snap := s.aggregate(procs, now, window)
	s.meta = nextMeta
	s.prevTicks = ticks
	s.prevAt = now
	return snap, nil
}
