package panespec

import (
	"fmt"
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
	bashEnv := startupPath("BASH_ENV", home)
	if tab == TabAgent || tab == TabTerminal {
		policy.grantShellStartup(home, zdot, bashEnv)
	}
	tools := shellLiteral(parent)
	hook := shellLiteral(filepath.Join(parent, "bash_env"))
	restore := fmt.Sprintf(restoreBashEnv, hook) + restorePath + tools + "\nunset -f _amux_restore_path\n"
	repair := "builtin source " + shellLiteral(filepath.Join(parent, "restore_path"))
	launcher := fmt.Sprintf("#!/bin/bash -p\n_amux_tools=%s\n_amux_bash=%s\n_amux_restore=%s\n", tools, shellLiteral(bash), shellLiteral(repair))
	files := map[string]string{
		"bash":         launcher + bashLauncher,
		"restore_path": restore,
		"bash_rc":      `if [[ -r "$HOME/.bashrc" ]]; then source "$HOME/.bashrc"; fi` + restore,
		"bash_env":     fmt.Sprintf(bashForward, shellLiteral(bashEnv), hook) + restore,
	}
	for _, name := range zshStartup {
		files[name] = fmt.Sprintf(zshForward, tools, name) + restore
	}
	files[".zshenv"] = "_amux_zdotdir=" + shellLiteral(zdot) + "\n" + files[".zshenv"]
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

// A forwarded rc file may change or unset BASH_ENV. Retain that choice for
// nested Bash, but keep the protected hook as the entry point. The sandbox
// still decides whether a dynamically selected user file is readable.
const restoreBashEnv = `
if [[ ${BASH_ENV-} != %[1]s ]]; then
    export _amux_user_bash_env=${BASH_ENV-}
fi
export BASH_ENV=%[1]s
`

const bashForward = `BASH_ENV=${_amux_user_bash_env-%[1]s}
if [[ -f "$BASH_ENV" && -r "$BASH_ENV" && ! "$BASH_ENV" -ef %[2]s ]]; then
    # Apple's Bash 3.2 ignores a startup return status, but honors
    # errexit within source even in this conditional. Later Bash can
    # suppress errexit throughout a conditional source, so avoid it.
    if [[ $BASH_VERSION == 3.2.* ]]; then
        source "$BASH_ENV" || :
    else
        source "$BASH_ENV"
    fi
fi
`

// Keep the user's live choice (including an unset ZDOTDIR) across stages,
// but send zsh itself and nested shells back through our hooks.
const zshForward = `if [[ -n "${_amux_zdotdir-}" && ! "$_amux_zdotdir" -ef %[1]s ]]; then
    export ZDOTDIR=$_amux_zdotdir
else
    unset ZDOTDIR
fi
_amux_rc=${ZDOTDIR:-$HOME}/%[2]s
if [[ -r "$_amux_rc" && ! "$_amux_rc" -ef %[1]s/%[2]s ]]; then
    source "$_amux_rc"
fi
unset _amux_rc
_amux_zdotdir=${ZDOTDIR-}
export ZDOTDIR=%[1]s
`
