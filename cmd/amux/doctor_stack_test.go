package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"amux/internal/core"
)

func TestStackSupport(t *testing.T) {
	for _, tc := range []struct {
		slug          string
		stacks, pulls int
		want          string
	}{
		{"o/r", 200, 0, "enabled"},
		{"o/r", 404, 200, "disabled"},
		{"o/r", 404, 404, "unknown"},
		{"o/r", 404, 403, "unknown"},
		{"o/r", 403, 200, "unknown"},
		{"o/r", 0, 0, "unknown"},
		{"", 200, 200, "unknown"},
	} {
		got := stackSupport(tc.slug, func(path string) int {
			switch path {
			case "repos/o/r/stacks?per_page=1":
				return tc.stacks
			case "repos/o/r/pulls?per_page=1":
				return tc.pulls
			default:
				t.Fatalf("unexpected path %s", path)
				return 0
			}
		})
		if !strings.HasPrefix(got, tc.want) {
			t.Errorf("%+v got %s", tc, got)
		}
	}
}

func TestStackRequirements(t *testing.T) {
	for _, tc := range []struct {
		out  string
		min  int
		want bool
	}{
		{"gh version 2.90.0", 90, true},
		{"gh version 2.103.2", 90, true},
		{"gh version 2.89.9", 90, false},
		{"git version 2.36.0 (Apple Git)", 36, true},
		{"git version 2.35.0", 36, false},
		{"", 36, false},
	} {
		if stackVersionOK(tc.out, tc.min) != tc.want {
			t.Errorf("bad detection %+v", tc)
		}
	}
}

func TestStackDoctorInventory(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	script := `#!/bin/sh
case "$*" in
 --version) echo "gh version 2.103.2";;
 "stack --help") exit 1;;
 "api --hostname github.com --include repos/o/enabled/stacks?per_page=1") echo "HTTP/2.0 200 OK";;
 "api --hostname github.com --include repos/o/disabled/pulls?per_page=1") echo "HTTP/2.0 200 OK";;
 *) echo "HTTP/2.0 404 Not Found"; exit 1;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	out := captureStdout(t, func() {
		reportStacks(t.Context(), []core.RepoRow{
			{Name: "a", Source: "git@github.com:o/enabled.git"},
			{Name: "b", Source: "https://github.com/o/disabled"},
			{Name: "c", Source: "o/private"},
		}, true)
	})
	for _, want := range []string{"gh extension install github/gh-stack", "a: enabled", "b: disabled", "c: unknown"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
}
