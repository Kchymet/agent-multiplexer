package panespec

import (
	"os"
	"path/filepath"
	"strings"

	"amux/internal/core"
	"amux/internal/envcompat"
)

var zshStartup = []string{".zshenv", ".zprofile", ".zshrc", ".zlogin", ".zlogout"}
var bashStartup = []string{".bash_profile", ".bash_login", ".profile", ".bashrc", ".bash_logout"}

// Only use fixed host paths. Never evaluate shell code or resolve relative
// startup paths against the daemon's working directory.
func startupPath(key, home string) string {
	path := envcompat.Getenv(key)
	for _, prefix := range []string{"~/", "$HOME/", "${HOME}/"} {
		if rest, ok := strings.CutPrefix(path, prefix); ok {
			path = filepath.Join(home, rest)
			break
		}
	}
	if !filepath.IsAbs(path) {
		return ""
	}
	return filepath.Clean(path)
}

// Follow dotfile symlinks like other Seatbelt grants, but only authorize
// individual regular files. A symlink must never turn into a directory grant
// or make host authority or sibling sessions readable.
func (p *seatbeltPolicy) grantShellStartup(home, zdot, bashEnv string) {
	hidden := []string{core.DataDir(), core.StateDir(), core.ConfigDir()}
	if protected, err := core.ProtectedStateDir(); err == nil {
		hidden = append(hidden, protected)
	}
	grant := func(path string) {
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			return
		}
		if info, err := os.Stat(real); err != nil || !info.Mode().IsRegular() {
			return
		}
		p.grantResolved(path, real, "literal", false, hidden)
	}
	for _, name := range zshStartup {
		grant(filepath.Join(zdot, name))
	}
	for _, name := range bashStartup {
		grant(filepath.Join(home, name))
	}
	if bashEnv != "" {
		grant(bashEnv)
	}
}
