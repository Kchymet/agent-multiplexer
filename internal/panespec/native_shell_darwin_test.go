package panespec

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"amux/internal/centralauth"
	"amux/internal/core"
	"amux/internal/launchenv"
	"amux/internal/store"
)

func TestNativeShellStartup(t *testing.T)          { testShellStartup(t, false) }
func TestSeatbeltRuntimeShellStartup(t *testing.T) { testShellStartup(t, true) }

func testShellStartup(t *testing.T, protected bool) {
	for _, runtime := range []string{"claude", "codex"} {
		t.Run(runtime, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("AMUX_JAIL", "on")
			t.Setenv("XDG_STATE_HOME", filepath.Join(home, "user's state"))
			t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
			t.Setenv("SHELL", "/bin/bash")
			t.Setenv("PATH", "/usr/bin:/bin:"+home)
			if err := os.Symlink("/usr/bin/true", filepath.Join(home, "gh")); err != nil {
				t.Fatal(err)
			}
			zdot := home
			t.Setenv("ZDOTDIR", "")
			t.Setenv("BASH_ENV", "")
			envMark := ""
			if runtime == "codex" {
				zdot = filepath.Join(home, "user's zsh")
				if err := os.Mkdir(zdot, 0700); err != nil {
					t.Fatal(err)
				}
				t.Setenv("ZDOTDIR", zdot)
				t.Setenv("BASH_ENV", "$HOME/bash env")
				envMark = "N"
			}
			if runtime == "claude" {
				zdot = filepath.Join(home, ".config", "zsh")
				if err := os.MkdirAll(zdot, 0700); err != nil {
					t.Fatal(err)
				}
			}
			for name, mark := range map[string]string{
				".zshenv": "E", ".zprofile": "P", ".zshrc": "R", ".zlogin": "L",
				".bash_profile": "B", ".profile": "U", ".bashrc": "I", "bash env": "N",
			} {
				dir := home
				if strings.HasPrefix(name, ".z") {
					dir = zdot
				}
				body := `[[ "$HOME" = ` + shellLiteral(home) + ` ]] || exit 40
seen="${seen-}` + mark + `"
export PATH="/user bin:/usr/bin:$PATH"
`
				if name == ".zshenv" && runtime == "claude" {
					dir = home
					body += "export ZDOTDIR=\"${ZDOTDIR:-$HOME/.config/zsh}\"\n"
				}
				if name == "bash env" {
					body += "set -e; return 7\n"
				}
				if name == ".bash_profile" {
					body = "shopt -q login_shell || exit 48\n" + body
					body += "if [[ $- == *i* || -n ${drop_hook-} ]]; then unset BASH_ENV; fi\n"
				}
				if name == ".bashrc" {
					body += "export BASH_ENV=\"$HOME/.profile\"\n"
				}
				if name == ".zshrc" {
					body += "[[ $ZDOTDIR = " + shellLiteral(zdot) + " ]] || exit 49\n"
				}
				path := filepath.Join(dir, name)
				if name == ".bashrc" || name == ".zshrc" || name == "bash env" {
					if err := os.Symlink(path+".real", path); err != nil {
						t.Fatal(err)
					}
					path += ".real"
				}
				if err := os.WriteFile(path, []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			for link, dir := range map[string]string{".bash_login": core.StateDir(), ".bash_logout": filepath.Join(core.SessionsDir(), "sibling")} {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(dir, "secret")
				if err := os.WriteFile(path, []byte(":"), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(path, filepath.Join(home, link)); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(zdot, "secret"), []byte("private"), 0600); err != nil {
				t.Fatal(err)
			}
			s := store.Session{ID: "startup", Agent: runtime, Dir: filepath.Join(home, "own")}
			spec := testLaunchSpec(t, s)
			tools := filepath.Dir(core.SessionBinPath(s.ID))
			// Keep the command and positional arguments intact. Nested bash
			// must work even when launched by zsh instead of via $SHELL.
			script := `set -eu
check='
set -eu
echo "$0 $seen"
case "$0" in probe|nested) ;; *) exit 47 ;; esac
test "$BASH_ENV" = "$3/bash_env"
test "$HOME" = "$1"
test "$seen" = "$2"
test "${PATH%%:*}" = "$3"
case ":$PATH:" in *":/user bin:"*) ;; *) exit 41 ;; esac
case ":${PATH#*:}:" in *":$3:"*) exit 42 ;; esac
for name in git gh security amux gwyn bash; do
    test "$(command -v "$name")" = "$3/$name"
done
test -x "$(git --exec-path)/git-remote-https"
'
test "$SHELL" = "$2/bash"
/bin/zsh -lc "$check" probe "$1" EPL "$2"
/bin/zsh -ic "$check" probe "$1" ER "$2"
/bin/zsh -lic "$check" probe "$1" EPRL "$2"
/bin/bash -lc "$check" probe "$1" "B$3" "$2"
bash -lc "$check" probe "$1" "B$3" "$2"
bash -ic "$check" probe "$1" I "$2"
bash -o pipefail -lic "$check" probe "$1" B "$2"
bash -lico pipefail "$check" probe "$1" B "$2"
bash -lo pipefail -ic "$check" probe "$1" B "$2"
bash -liO extglob -c "$check" probe "$1" B "$2"
bash -lic - "$check" probe "$1" B "$2"
command=a login=b tools=c bash=d args=e restore=f interactive=g bash -lic '
test "$command:$login:$tools:$bash:$args:$restore:$interactive" = a:b:c:d:e:f:g'
if [ "$3" = N ]; then
    bash -c 'case $- in *e*) exit 0 ;; *) exit 54 ;; esac'
fi
bash -ic -l "$check" probe "$1" B "$2"
drop_hook=1 bash -lc "$check" probe "$1" B "$2"
rc=0
bash -ic -l -- 'shopt -q login_shell && test "$0" = "-name" && test "$1" = "a b" && exit 37' -name "a b" || rc=$?
test "$rc" = 37
printf '%s\n' 'shopt -q login_shell && test "${PATH%%:*}" = "$expected" && test "$seen" = B && exit 0' 'exit 52' | expected="$2" bash -il
printf '%s\n' 'test "$ticks" = 1 || exit 53' 'test "$ticks" = 2 && exit 0' 'exit 54' |
    PROMPT_COMMAND='ticks=$((${ticks:-0}+1))' bash -il
bash -o pipefail -i -l -c "$check" probe "$1" B "$2"
bash --login -ic "$check" probe "$1" B "$2"
"$SHELL" -lic "$check" probe "$1" B "$2"
/bin/zsh -lc 'bash -lic "$1" nested "$2" B "$3"' outer "$check" "$1" "$2"
bash -lic 'bash -lc "$1" nested "$2" B "$3"' outer "$check" "$1" "$2"
bash -ic 'bash -lc "$1" nested "$2" BU "$3"' outer "$check" "$1" "$2"
bash -ic 'bash -ic "$1" nested "$2" I "$3"' outer "$check" "$1" "$2"
`
			if protected {
				script += `
for denied in "$4/secret" "$HOME/.bash_login" "$HOME/.bash_logout"; do
    if cat "$denied" 2>/dev/null; then exit 43; fi
done
if echo bad > "$HOME/.bashrc" 2>/dev/null; then exit 44; fi
if echo bad > "$2/.zprofile" 2>/dev/null; then exit 45; fi
`
			}
			argv := []string{"/bin/sh", "-c", script, "driver", home, tools, envMark, zdot}
			var err error
			if protected {
				argv, err = scope(s.Dir, TabAgent, s, spec.Access, nil, argv)
				// This fixture runs a shell probe without a daemon. Retain
				// the actual agent policy and clean-exec trampoline but skip
				// the Claude-only mailbox handshake before the probe.
				if i := slices.Index(argv, centralauth.LauncherArg); runtime == "claude" && i >= 0 {
					argv = slices.Delete(argv, i, i+2)
				}
			} else {
				if _, err = publishNativeTool(s, nativeGitTarget()); err == nil {
					err = publishShellStartup(tools, "/bin/bash", home, TabAgent, &seatbeltPolicy{})
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
			cmd.Dir = s.Dir
			cmd.Env, err = launchenv.Build([]string{"HOME=" + home, "TERM=dumb"}, platformLaunchEnv(spec), launchenv.ForRuntime(runtime))
			if err != nil {
				t.Fatal(err)
			}
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
		})
	}
}

func TestNativeGitUpgrade(t *testing.T) {
	t.Setenv("PATH", "/usr/bin:/bin")
	parent := t.TempDir()
	old := filepath.Join(parent, "git")
	canary := filepath.Join(parent, "original")
	if err := os.WriteFile(canary, []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(canary, old); err != nil {
		t.Fatal(err)
	}
	if err := publishNativeGit(parent, nativeGitTarget()); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(old); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("old git alias not replaced: %v %v", info, err)
	}
	if data, err := os.ReadFile(canary); err != nil || string(data) != "unchanged" {
		t.Fatalf("old alias target changed: %q %v", data, err)
	}
	want, err := exec.Command(nativeGitTarget(), "--exec-path").Output()
	if err != nil {
		t.Fatal(err)
	}
	got, err := exec.Command(old, "--exec-path").Output()
	if err != nil || string(got) != string(want) {
		t.Fatalf("Git helper path = %q (%v), want %q", got, err, want)
	}
}

func TestShellStartupInheritedHooks(t *testing.T) {
	home, tools := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	other := filepath.Dir(core.SessionBinPath("other"))
	if err := os.MkdirAll(other, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".zshenv", "bash_env"} {
		if err := os.WriteFile(filepath.Join(other, name), []byte("exit 72\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(other, filepath.Join(home, "alias")); err != nil {
		t.Fatal(err)
	}
	for _, inherited := range []string{tools, filepath.Join(home, "alias")} {
		t.Run(filepath.Base(inherited), func(t *testing.T) {
			t.Setenv("ZDOTDIR", inherited)
			t.Setenv("BASH_ENV", filepath.Join(inherited, "bash_env"))
			if err := os.WriteFile(filepath.Join(home, ".zshenv"), []byte("export from_home=yes\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := publishShellStartup(tools, "/bin/bash", home, TabAgent, &seatbeltPolicy{}); err != nil {
				t.Fatal(err)
			}
			for _, shell := range []string{"/bin/zsh", "/bin/bash"} {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, shell, "-lc", `test "${PATH%%:*}" = "$1" || exit 1
if [ -n "${ZSH_VERSION-}" ]; then test "$from_home" = yes; fi`, "probe", tools)
				cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "ZDOTDIR=" + tools, "BASH_ENV=" + filepath.Join(tools, "bash_env")}
				if out, err := cmd.CombinedOutput(); err != nil || len(out) > 0 {
					t.Errorf("%s: %v: %.512s", shell, err, out)
				}
			}
		})
	}
}

func TestNativeGitOutsideSystemPath(t *testing.T) {
	home, tools := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", home+":/usr/bin:/bin")
	real := filepath.Join(home, "git")
	if err := os.WriteFile(real, []byte("#!/bin/sh\nprintf '%s' \"$0:$1\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := publishNativeGit(tools, nativeGitTarget()); err != nil {
		t.Fatal(err)
	}
	if err := publishShellStartup(tools, "/bin/bash", home, TabAgent, &seatbeltPolicy{}); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/zsh", "-lc", `git "two words"`)
	cmd.Env = []string{"PATH=" + tools + ":/usr/bin:/bin:" + home, "HOME=" + home, "ZDOTDIR=" + tools}
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != real+":two words" {
		t.Fatalf("selected Git: %q %v", out, err)
	}
}

func TestNativeBashEnvErrexit(t *testing.T) {
	// Use the same home at publication and execution. The outer daemon's
	// own tools directory (possibly including TMPDIR) is never forwarded.
	home, tools := t.TempDir(), t.TempDir()
	user := filepath.Join(home, "userenv")
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("BASH_ENV", user)
	t.Setenv("ZDOTDIR", "")
	if err := publishShellStartup(tools, "/bin/bash", home, TabAgent, &seatbeltPolicy{}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		body   string
		status int
		output string
	}{
		{"set -e; return 7", 0, "startup:command"},
		{"set -e; false", 1, "startup:"},
		{"trap 'printf err' ERR; set -e; false; echo continued", 1, "startup:err"},
	} {
		if err := os.WriteFile(user, []byte("printf startup:; "+tc.body+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		for _, flags := range []string{"-c", "-lc"} {
			for _, env := range []string{user, filepath.Join(tools, "bash_env")} {
				cmd := exec.Command("/bin/bash", flags, "printf command")
				cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "BASH_ENV=" + env}
				out, err := cmd.CombinedOutput()
				if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.status || string(out) != tc.output {
					t.Errorf("%q %s %s: %v, output=%q, want exit %d and %q", tc.body, flags, filepath.Base(env), err, out, tc.status, tc.output)
				}
			}
		}
	}
}
