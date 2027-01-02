package procstat

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDarwinSampleTree(t *testing.T) {
	s := New(Config{Owners: func() []Owner { return []Owner{{Dir: "/old path", Session: "m", Workgroup: "g"}} }})
	dirs := darwinDirs([]byte("p10\x00\nfcwd\x00n/old path/src\x00\n"))
	now := time.Unix(2e9, 0)
	rows := `garbage
10 1 100 0:00.01 Fri Jan  1 11:00:00 2027 /usr/bin/shell
11 10 200 0:01.01 Fri Jan  1 11:00:01 2027 /bin/tool --token SECRET
12 11 300 0:00.00 Fri Jan  1 11:00:02 2027 child
13 1 400 0:00.00 Fri Jan  1 11:00:02 2027 /bin/amux daemon
14 1 500 0:00.00 Fri Jan  1 11:00:02 2027 other`
	first, err := s.darwinSnapshot([]byte(rows), dirs, nil, false, now)
	if err != nil || first.WindowMS != 0 || first.Total.CPUPercent != 0 {
		t.Fatal(first, err)
	}
	rows = strings.Replace(rows, "0:01.01", "0:04.01", 1)
	rows = strings.Replace(rows, "0:00.01 Fri Jan  1 11:00:00", "1:00.00 Fri Jan  1 11:00:03", 1)
	snap, err := s.darwinSnapshot([]byte(rows), dirs, nil, false, now.Add(2*time.Second))
	if err != nil || len(snap.Sessions) != 1 || len(snap.Workgroups) != 1 || snap.Self.Processes != 1 || snap.Unattributed.Processes != 1 {
		t.Fatal(snap, err)
	}
	m := snap.Sessions[0]
	if m.ID != "m" || snap.Workgroups[0].ID != "g" || m.Processes != 3 || m.RSSBytes != 600*1024 || m.CPUPercent != 150 || m.Top[0].PID != 11 || m.Top[0].PPID != 10 {
		t.Fatal(m)
	}
	b, err := json.Marshal(snap)
	if err != nil || strings.Contains(string(b), "SECRET") || strings.Contains(string(b), "old path") {
		t.Fatal(string(b), err)
	}
	if _, err := s.darwinSnapshot([]byte("invalid"), nil, nil, false, now); err == nil {
		t.Fatal("accepted malformed sample")
	}
}

func TestDarwinLiveSampler(t *testing.T) {
	s := New(Config{SelfNames: []string{filepath.Base(os.Args[0])}})
	for i := 0; i < 2; i++ {
		snap, err := s.Sample()
		if err != nil {
			if os.Getenv("CI") == "" && errors.Is(err, os.ErrPermission) {
				t.Skipf("sandbox denied ps: %v", err)
			}
			t.Fatal(err)
		}
		found := false
		for _, p := range snap.Self.Procs {
			if p.PID == os.Getpid() && p.PPID == os.Getppid() && p.RSSBytes > 0 {
				found = true
			}
		}
		if !found || (i == 1 && snap.WindowMS <= 0) {
			t.Fatalf("own process missing or invalid window, scanned %d processes, window %dms", snap.Total.Processes, snap.WindowMS)
		}
	}
}

func TestDarwinCWDTimeout(t *testing.T) {
	const row = "10 1 100 0:00.01 Fri Jan  1 11:00:00 2027 /bin/tool --token SECRET"
	for _, scenario := range []string{"expiry", "PID reuse within second", "missing identity", "owner changed", "cwd changed", "successful omission", "exec", "disappeared"} {
		t.Run(scenario, func(t *testing.T) {
			owners := []Owner{{Dir: "/first", Session: "m", Workgroup: "g"}, {Dir: "/second", Session: "n", Workgroup: "h"}}
			s := New(Config{Owners: func() []Owner { return owners }})
			at := time.Unix(2e9, 0)
			starts := map[int]uint64{10: 1234567}
			sample := func(sec int, listing, cwd string, timeout bool, want string) {
				t.Helper()
				got, err := s.darwinSnapshot([]byte(listing), map[int]string{10: cwd}, starts, timeout, at.Add(time.Duration(sec)*time.Second))
				if err != nil {
					t.Fatal(err)
				}
				if want == "" && len(got.Sessions) != 0 || want != "" && (len(got.Sessions) != 1 || got.Sessions[0].ID != want) {
					t.Fatalf("at %d want %q, got %+v", sec, want, got.Sessions)
				}
				for _, m := range s.meta {
					if m.cwd != "" || len(m.argv) > 0 {
						t.Fatal("raw process data retained")
					}
				}
				b, _ := json.Marshal(got)
				if strings.Contains(string(b), "SECRET") || strings.Contains(string(b), "/first") {
					t.Fatal("process data leaked")
				}
			}
			sample(0, row, "/first/src", false, "m")
			sample(3, row, "", true, "m")
			switch scenario {
			case "expiry":
				sample(9, row, "", true, "m")
				sample(10, row, "", true, "")
			case "PID reuse within second":
				starts[10]++
			case "missing identity":
				delete(starts, 10)
			case "owner changed":
				owners[0].Workgroup = "other"
			case "cwd changed":
				sample(4, row, "/second", false, "n")
				sample(5, row, "", true, "n")
				sample(6, row, "/outside", false, "")
			case "successful omission":
				sample(4, row, "", false, "")
			case "exec":
				sample(4, strings.Replace(row, "tool", "other", 1), "", true, "")
			case "disappeared":
				sample(4, strings.Replace(row, "10 1", "11 1", 1), "", true, "")
			}
			if scenario != "expiry" {
				sample(7, row, "", true, "")
			}
		})
	}
}

// The random directory is absent from argv. The first observation must
// come from real lsof. Only the second cwd query is replaced.
func TestDarwinLiveCWDTimeout(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	s := New(Config{Owners: func() []Owner { return []Owner{{Dir: dir, Session: "cwd-only"}} }})
	for _, timeout := range []bool{false, true} {
		injected := false
		snap, err := s.sampleDarwin(func(path string, args ...string) ([]byte, error) {
			if timeout && path == "/usr/sbin/lsof" {
				injected = true
				return nil, context.DeadlineExceeded
			}
			return darwinOutput(path, args...)
		})
		if err != nil {
			if os.Getenv("CI") == "" && errors.Is(err, os.ErrPermission) {
				t.Skipf("sandbox denied ps: %v", err)
			}
			t.Fatal(err)
		}
		found := false
		for _, session := range snap.Sessions {
			for _, p := range session.Top {
				if session.ID == "cwd-only" && p.PID == os.Getpid() {
					found = true
				}
			}
		}
		if !found || injected != timeout {
			t.Fatalf("cwd-only attribution missing, timeout=%t, injected=%t, cached=%d", timeout, injected, len(s.meta))
		}
	}
}
