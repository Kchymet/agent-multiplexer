package providercfg

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLegacyServiceMigration(t *testing.T) {
	for _, backend := range []string{"systemd", "launchd"} {
		t.Run(backend, func(t *testing.T) {
			dir := t.TempDir()
			r := &fakeRunner{}
			var m Manager
			old := filepath.Join(dir, LegacyUnitName)
			stop := "systemctl --user disable --now " + LegacyUnitName
			start := "systemctl --user enable --now " + UnitName
			if backend == "systemd" {
				m = newSystemd(dir, r.run)
			} else {
				l := newLaunchd(dir, r.run)
				m = l
				old = filepath.Join(dir, LegacyLaunchdLabel+".plist")
				stop = "launchctl bootout " + l.domain() + "/" + LegacyLaunchdLabel
				start = "launchctl bootstrap "
			}
			if err := os.WriteFile(old, []byte("legacy"), 0600); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				if err := m.Install(testUnit(dir)); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(old); !os.IsNotExist(err) {
					t.Fatalf("legacy file remains: %v", err)
				}
			}
			calls := strings.Join(r.calls, "\n")
			if strings.Index(calls, stop) < 0 || strings.Index(calls, stop) > strings.Index(calls, start) {
				t.Fatal(calls)
			}
			for i := 0; i < 2; i++ {
				if err := m.Uninstall(); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := os.Stat(m.Path()); !os.IsNotExist(err) {
				t.Fatal("current service remains")
			}
		})
	}
}

func TestMigrationFailurePreservesLegacyAndDoesNotStartNew(t *testing.T) {
	for _, backend := range []string{"systemd", "launchd"} {
		t.Run(backend, func(t *testing.T) {
			dir := t.TempDir()
			r := &fakeRunner{fail: map[string]bool{}, reply: map[string]string{}}
			var m Manager
			old := filepath.Join(dir, LegacyUnitName)
			commands := []string{"systemctl --user disable --now " + LegacyUnitName}
			if backend == "systemd" {
				m = newSystemd(dir, r.run)
			} else {
				l := newLaunchd(dir, r.run)
				m = l
				old = filepath.Join(dir, LegacyLaunchdLabel+".plist")
				commands = []string{"launchctl bootout " + l.domain() + "/" + LegacyLaunchdLabel, "launchctl unload -w " + old}
			}
			for _, c := range commands {
				r.fail[c] = true
				r.reply[c] = "Permission denied"
			}
			if err := os.WriteFile(old, []byte("legacy"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := m.Install(testUnit(dir)); err == nil {
				t.Fatal("ignored unload failure")
			}
			if _, err := os.Stat(old); err != nil {
				t.Fatal("removed legacy despite failure")
			}
			if _, err := os.Stat(m.Path()); !os.IsNotExist(err) {
				t.Fatal("new service installed despite failure")
			}
			for _, c := range commands {
				r.reply[c] = "service does not exist"
			}
			if err := m.Install(testUnit(dir)); err != nil {
				t.Fatalf("absent service not idempotent: %v", err)
			}
		})
	}
}

func TestProbeRecognizesLegacyServices(t *testing.T) {
	dir := t.TempDir()
	r := &fakeRunner{reply: map[string]string{"systemctl --user is-active " + LegacyUnitName: "active", "systemctl --user is-enabled " + LegacyUnitName: "enabled"}}
	if err := os.WriteFile(filepath.Join(dir, LegacyUnitName), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got := newSystemd(dir, r.run).Probe(); !got.Installed || !got.Active || !got.Enabled || !strings.Contains(got.Detail, "legacy") {
		t.Fatal(got)
	}
	l := newLaunchd(dir, r.run)
	r.reply["launchctl print "+l.domain()+"/"+LegacyLaunchdLabel] = "state = running"
	if err := os.WriteFile(filepath.Join(dir, LegacyLaunchdLabel+".plist"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got := l.Probe(); !got.Installed || !got.Active || !got.Enabled || !strings.Contains(got.Detail, "legacy") {
		t.Fatal(got)
	}
}
