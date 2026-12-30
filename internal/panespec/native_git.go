package panespec

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"amux/internal/core"
	"amux/internal/hostprep"
)

// appleGitShim is the Command Line Tools stub macOS installs as git. It does
// not contain Git: each run asks xcrun for the selected developer directory,
// creating a lookup cache under the per-user temporary directory
// (confstr(_CS_DARWIN_USER_TEMP_DIR), not TMPDIR). Seatbelt denies that write,
// and on macOS 26 the uncached lookup inside the sandbox can outlast any
// caller's patience, so a pane must never run the shim.
const appleGitShim = "/usr/bin/git"

// Pin the host-selected Git even when it is already a real binary:
// path_helper can move /usr/bin ahead of Homebrew during login.
func nativeGitTarget() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	path, err := exec.LookPath("git")
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	target := path
	if path == appleGitShim {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "/usr/bin/xcrun", "--find", "git").Output()
		if err != nil {
			return ""
		}
		target = strings.TrimSpace(string(out))
		if resolved, err := filepath.EvalSymlinks(target); err == nil {
			target = resolved
		}
	}
	if !filepath.IsAbs(target) || target == appleGitShim || pathWithin(core.StateDir(), target) || pathWithin(core.DataDir(), target) {
		return ""
	}
	if info, err := os.Stat(target); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return target
}

// Remove a stale launcher when Git is no longer installed.
func publishNativeGit(parent, target string) error {
	if target != "" {
		// Apple's relocatable Git computes its runtime prefix from argv[0].
		// A symlink here can lose git-remote-https and the init templates.
		root, err := hostprep.OpenSession(parent)
		if err != nil {
			return err
		}
		defer root.Close()
		return root.AtomicWrite("git", []byte("#!/bin/sh\nexec "+shellLiteral(target)+" \"$@\"\n"), 0500)
	}
	if err := os.Remove(filepath.Join(parent, "git")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
