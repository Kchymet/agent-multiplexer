package procstat

import (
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
	first, err := s.darwinSnapshot([]byte(rows), dirs, now)
	if err != nil || first.WindowMS != 0 || first.Total.CPUPercent != 0 {
		t.Fatal(first, err)
	}
	rows = strings.Replace(rows, "0:01.01", "0:04.01", 1)
	rows = strings.Replace(rows, "0:00.01 Fri Jan  1 11:00:00", "1:00.00 Fri Jan  1 11:00:03", 1)
	snap, err := s.darwinSnapshot([]byte(rows), dirs, now.Add(2*time.Second))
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
	if _, err := s.darwinSnapshot([]byte("invalid"), nil, now); err == nil {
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
