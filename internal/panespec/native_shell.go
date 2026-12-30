package panespec

import (
	"os"
	"path/filepath"
	"strings"

	"amux/internal/hostprep"
)

func shellLiteral(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

// path_helper and user rc files can both move the protected tools behind
// system executables. Move the directory back even if it is still present.
// Consume PATH component by component without globbing or splitting spaces.
const restorePath = `
_amux_restore_path() {
    local tools="$1" rest="${PATH-}:" entry result="$1"
    while [ -n "$rest" ]; do
        entry=${rest%%:*}
        rest=${rest#*:}
        if [ "$entry" != "$tools" ]; then result="$result:$entry"; fi
    done
    export PATH="$result"
}
_amux_restore_path `

func publishShellStartup(parent, bash, home string, tab int, policy *seatbeltPolicy) error {
	root, err := hostprep.OpenSession(parent)
	if err != nil {
		return err
	}
	defer root.Close()
	zdot := startupPath("ZDOTDIR", home)
	if zdot == "" {
		zdot = home
	}
	bashEnv := startupPath("BASH_ENV", home)
	if tab == TabAgent || tab == TabTerminal {
		policy.grantShellStartup(home, zdot, bashEnv)
	}
	tools := shellLiteral(parent)
	restore := restorePath + tools + "\nunset -f _amux_restore_path\n"
	files := map[string]string{
		"bash":       "#!/bin/bash -p\ntools=" + tools + "\nbash=" + shellLiteral(bash) + "\n" + bashLauncher,
		"bash_login": bashLogin + restore,
		"bash_rc":    `if [[ -r "$HOME/.bashrc" ]]; then source "$HOME/.bashrc"; fi` + restore,
		"bash_env":   restore,
	}
	if bashEnv != "" {
		files["bash_env"] = "BASH_ENV=" + shellLiteral(bashEnv) + "\n" + `if [[ -r "$BASH_ENV" ]]; then source "$BASH_ENV"; fi
export BASH_ENV=` + shellLiteral(filepath.Join(parent, "bash_env")) + restore
	}
	for _, name := range zshStartup {
		files[name] = "ZDOTDIR=" + shellLiteral(zdot) + "\n" + `if [[ -r "$ZDOTDIR/` + name + `" ]]; then source "$ZDOTDIR/` + name + `"; fi
export ZDOTDIR=` + tools + restore
	}
	for name, body := range files {
		mode := os.FileMode(0400)
		if name == "bash" {
			mode = 0500
		}
		if err := root.AtomicWrite(name, []byte(body), mode); err != nil {
			return err
		}
		if err := policy.grant(filepath.Join(parent, name), false, false); err != nil {
			return err
		}
	}
	return nil
}
