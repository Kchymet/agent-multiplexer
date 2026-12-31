package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPaneHealth(t *testing.T) {
	for _, test := range []struct {
		name, shadow, body, want string
		success                  bool
	}{
		{"managed", "", "exit 0", "authenticated", true},
		{"401", "", "echo 'private (HTTP 401)' >&2; exit 1", "HTTP 401", false},
		{"offline", "", "echo private >&2; exit 1", "check network", false},
		{"wrong git", "git", "exit 0", "git missing or outside", false},
		{"wrong gh", "gh", "exit 0", "gh missing or outside", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir, other := t.TempDir(), t.TempDir()
			t.Setenv("PATH", other+":"+dir)
			marker := filepath.Join(other, "called")
			t.Setenv("MARKER", marker)
			for path, body := range map[string]string{
				filepath.Join(dir, "git"):         "exit 0",
				filepath.Join(dir, "gh"):          "test \"$*\" = 'api user --silent' || exit 88\necho private\n" + test.body,
				filepath.Join(other, "untrusted"): ": > \"$MARKER\"",
			} {
				if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if test.shadow != "" {
				if err := os.Symlink("untrusted", filepath.Join(other, test.shadow)); err != nil {
					t.Fatal(err)
				}
			}
			out, err := captureOutput(t, func() error { return checkPaneTools(t.Context(), dir) })
			if (err == nil) != test.success || !strings.Contains(out, test.want) || strings.Contains(out, "private") || err != nil && !strings.Contains(err.Error(), paneRemedy) {
				t.Fatalf("got %q %v", out, err)
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatal("ran shadowing tool")
			}
		})
	}
}
