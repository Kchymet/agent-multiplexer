package panespec

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
			for name, mark := range map[string]string{
				".zshenv": "E", ".zprofile": "P", ".zshrc": "R", ".zlogin": "L",
				".bash_profile": "B", ".profile": "wrong", ".bashrc": "I", "bash env": "N",
			} {
				dir := home
				if strings.HasPrefix(name, ".z") {
					dir = zdot
				}
				body := `[[ "$HOME" = ` + shellLiteral(home) + ` ]] || exit 40
seen="${seen-}` + mark + `"
export PATH="/user bin:/usr/bin:$PATH"
`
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
"$SHELL" -lic "$check" probe "$1" B "$2"
/bin/zsh -lc 'bash -lic "$1" nested "$2" B "$3"' outer "$check" "$1" "$2"
bash -lic 'bash -lc "$1" nested "$2" "B$4" "$3"' outer "$check" "$1" "$2" "$3"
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
			} else {
				if _, err = publishNativeTool(s); err == nil {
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
