package procstat

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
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
		return nil, err
	}
	return b, nil
}

func (s *Sampler) sample() (Snapshot, error) {
	if s.cfg.Root != "" { // explicit procfs fixture
		return s.sampleProcfs()
	}
	b, err := darwinOutput("/bin/ps", "-axww", "-o", "pid=,ppid=,rss=,time=,lstart=,command=")
	if err != nil {
		return Snapshot{}, fmt.Errorf("macOS ps: %w", err)
	}
	now := s.cfg.Now()
	if s.memTotal == 0 {
		s.memTotal, _ = unix.SysctlUint64("hw.memsize")
	}
	// One best-effort pass for this user's working directories. Processes
	// outside that set can still match by argument or inherit a parent.
	dirs, _ := darwinOutput("/usr/sbin/lsof", "-nP", "-a", "-u", strconv.Itoa(os.Getuid()), "-d", "cwd", "-F0pn")
	return s.darwinSnapshot(b, darwinDirs(dirs), now)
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
func (s *Sampler) darwinSnapshot(b []byte, dirs map[int]string, now time.Time) (Snapshot, error) {
	s.refreshOwners(now)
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
		if prev, ok := s.prevTicks[key]; ok && ticks[key] >= prev && window > 0 {
			p.cpu = time.Duration(ticks[key]-prev).Seconds() / window * 100
		}
		procs[pid] = p
	}
	if len(procs) == 0 {
		return Snapshot{}, errors.New("macOS ps returned no usable processes")
	}
	snap := s.aggregate(procs, now, window)
	s.prevTicks = ticks
	s.prevAt = now
	return snap, nil
}
