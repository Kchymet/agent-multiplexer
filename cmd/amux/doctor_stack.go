package main

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"amux/internal/core"
	"amux/internal/prwatch"
)

// Stacks are optional for independent PRs. Bound the whole inventory probe
// so an offline GitHub host cannot stall doctor once per tracked repository.
func reportStacks(ctx context.Context, repos []core.RepoRow, known bool) {
	fmt.Println("\nStacked pull requests")
	for _, dep := range []struct {
		name  string
		minor int
	}{{"gh", 90}, {"git", 36}} {
		if !stackVersionOK(binVersion(dep.name, "--version"), dep.minor) {
			fmt.Printf("  · install or upgrade %s to >= 2.%d for gh stack\n", dep.name, dep.minor)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "gh", "stack", "--help").Run(); err != nil {
		fmt.Println("  · gh stack unavailable — in a host terminal run gh extension install github/gh-stack, then reopen panes")
	} else {
		fmt.Println("  ✓ gh stack --help")
	}
	if !known {
		fmt.Println("  · repository support unknown (tracked inventory unavailable)")
		return
	}
	for _, r := range repos {
		fmt.Printf("  · %s: %s\n", r.Name, stackSupport(prwatch.RepoSlug(r.Source), func(path string) int {
			out, _ := exec.CommandContext(ctx, "gh", "api", "--hostname", "github.com", "--include", path).Output()
			var status int
			var protocol string
			fmt.Sscanf(string(out), "HTTP/%s %d", &protocol, &status)
			return status
		}))
	}
}

func stackVersionOK(output string, minimumMinor int) bool {
	_, v, ok := strings.Cut(output, "version ")
	var major, minor int
	n, _ := fmt.Sscanf(v, "%d.%d", &major, &minor)
	return ok && n == 2 && (major > 2 || major == 2 && minor >= minimumMinor)
}

var stackSlug = regexp.MustCompile(`^[a-zA-Z0-9-]+/[a-zA-Z0-9_.-]+$`)

func stackSupport(slug string, status func(string) int) string {
	if !stackSlug.MatchString(slug) || strings.HasSuffix(slug, "/.") || strings.HasSuffix(slug, "/..") {
		return "unknown (no GitHub.com repository slug)"
	}
	repo := "repos/" + slug
	switch status(repo + "/stacks?per_page=1") {
	case 200:
		return "enabled"
	case 404:
		// Private or inaccessible repositories can also return 404. Confirm
		// the caller can actually read PRs before diagnosing a disabled feature.
		if status(repo+"/pulls?per_page=1") == 200 {
			return "disabled — ask a maintainer to enable stacked pull requests"
		}
	}
	return "unknown (check gh auth status, PR access and connectivity)"
}
