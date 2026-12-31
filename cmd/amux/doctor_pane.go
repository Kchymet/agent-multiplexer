package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"amux/internal/core"
	"amux/internal/envcompat"
)

const paneRemedy = "Save work, run amux daemon restart on the host, then reopen affected panes."

// Never run a session's startup scripts or tools with host privileges.
func checkPublishedTools(id string) {
	dir := filepath.Dir(core.SessionBinPath(id))
	if _, err := os.Stat(filepath.Join(dir, "amux")); err != nil {
		return
	}
	for _, name := range []string{"git", ".zprofile", "bash_env", "gh"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			if name == "gh" {
				if _, err := exec.LookPath("gh"); err != nil {
					return
				}
			}
			fmt.Printf("  ⚠ session %s missing managed %s. %s\n", id, name, paneRemedy)
			return
		}
	}
}

func paneHealth() error {
	if runtime.GOOS != "darwin" {
		return fmt.Errorf("managed pane tool checks require macOS")
	}
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("cannot locate session tools")
	}
	return checkPaneTools(context.Background(), filepath.Dir(self))
}

func checkPaneTools(ctx context.Context, dir string) error {
	failed := false
	for _, name := range []string{"git", "gh"} {
		want := filepath.Join(dir, name)
		path, err := exec.LookPath(name)
		if err != nil || path != want {
			fmt.Printf("  ✗ %s missing or outside amux tools\n", name)
			failed = true
			continue
		}
		fmt.Printf("  ✓ %s resolves to amux tools\n", name)
		if name == "gh" {
			status, ok := githubHealth(ctx, want)
			fmt.Println("    ", status)
			failed = failed || !ok
		}
	}
	if failed {
		return fmt.Errorf("pane health check failed. %s", paneRemedy)
	}
	return nil
}

// gh --silent omits the response body. Output bounds diagnostic stderr on
// failure. Only fixed messages reach the caller, even if gh emits secrets.
func githubHealth(ctx context.Context, path string) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "api", "user", "--silent")
	cmd.Env = append(envcompat.Remove(os.Environ(), "GH_DEBUG", "GH_PROMPT_DISABLED", "GH_NO_UPDATE_NOTIFIER"), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1")
	cmd.WaitDelay = time.Second
	_, err := cmd.Output()
	if err == nil {
		return "authenticated", true
	}
	if ctx.Err() != nil {
		return "GitHub check timed out", false
	}
	if exit, ok := err.(*exec.ExitError); ok && strings.Contains(string(exit.Stderr), "HTTP 401") {
		return "GitHub HTTP 401 — check gh auth status on the host", false
	}
	return "GitHub check failed — check network and host gh auth status", false
}
