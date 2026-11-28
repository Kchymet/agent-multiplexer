//go:build darwin

package daemon

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"amux/internal/access"
	"amux/internal/core"
	"amux/internal/launchenv"
	"amux/internal/panespec"
	"amux/internal/store"
)

// Real CLI + Seatbelt + daemon mailbox dispatch, without a model account or a
// host daemon. This verifies that native path locators cannot grant host access
// when a child clears or forges its environment.
func TestAgentSeatbeltCommandSurface(t *testing.T) {
	for _, layout := range []string{"amux", "gwyn"} {
		t.Run(layout, func(t *testing.T) { testAgentSeatbeltCommandSurface(t, layout) })
	}
}

func testAgentSeatbeltCommandSurface(t *testing.T, layout string) {
	candidate := filepath.Join(t.TempDir(), "amux")
	build := exec.Command("go", "build", "-buildvcs=false", "-o", candidate, "../../cmd/amux")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v\n%s", err, out)
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	dataDir := filepath.Join(home, "data", layout)
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		t.Fatal(err)
	}
	if got := core.DataDir(); got != dataDir {
		t.Fatalf("data directory = %s, want %s", got, dataDir)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("AMUX_JAIL", "on")
	t.Setenv("SHELL", "/bin/sh")
	own := store.Session{ID: "own", RootID: "root", Agent: "claude", Dir: filepath.Join(core.SessionsDir(), "root", "own"), ClaudeID: "11111111-1111-4111-8111-111111111111"}
	peer := store.Session{ID: "peer", RootID: "other", Agent: "claude", Dir: filepath.Join(core.SessionsDir(), "other", "peer")}
	db, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, s := range []store.Session{own, peer} {
		if err := os.MkdirAll(s.Dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := db.PutSession(s); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(peer.Dir, "peer-marker"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	d := New("", nil, time.Hour)
	d.authority, err = access.Open(filepath.Join(core.StateDir(), "access", "v1"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.authority.Close()
	publishTestRuntime(t, d, own.ID)
	grant, err := d.authority.EnsureSession(context.Background(), own.ID, own.Dir)
	if err != nil {
		t.Fatal(err)
	}
	peerGrant, err := d.authority.EnsureSession(context.Background(), peer.ID, peer.Dir)
	if err != nil {
		t.Fatal(err)
	}
	r := newSessionRuntime(d)
	ctx, cancel := context.WithCancel(context.Background())
	if err := r.open(ctx, own); err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); r.run(ctx) }()
	defer func() { cancel(); <-done; r.close() }()
	dir, env, argv, err := panespec.Resolve(panespec.LaunchSpec{Session: own, Access: grant}, panespec.TabTerminal)
	if err != nil {
		t.Fatal(err)
	}
	// Resolve publishes the running test image. Replace only that fixture with
	// the compiled production CLI, at the exact path admitted by Seatbelt.
	if err := os.Rename(candidate, core.SessionBinPath(own.ID)); err != nil {
		t.Fatal(err)
	}
	script := `set -eu
test "$AMUX_SESSION_ACCESS" = "$GWYN_SESSION_ACCESS"
for cli in amux gwyn; do
"$cli" agent name Native Name
"$cli" agent status ready
printf '{}' | "$cli" agent hook ready
# Both names can use either spelling of their own grant and their own directory.
env -u GWYN_SESSION_ACCESS "$cli" agent name Legacy Grant
env -u AMUX_SESSION_ACCESS "$cli" agent name Gwyn Grant
printf own > "$PWD/$cli-own-marker"
test "$(cat "$PWD/$cli-own-marker")" = own
if cat "$2/peer-marker"; then exit 26; fi
if printf forged > "$2/$cli-forged"; then exit 27; fi
AMUX_WORKGROUP=peer AMUX_WORKSPACE=peer "$cli" agent name Still Own
GWYN_WORKGROUP=peer GWYN_WORKSPACE=peer "$cli" agent name Still Own
if "$cli" do rename peer -f name=forged; then exit 20; fi
# A legacy override cannot replace the inherited Gwyn locator for our own grant.
AMUX_SESSION_ACCESS="$1" "$cli" agent name Modern Wins
# Exercise actual peer locators through each spelling and both together.
if env -u GWYN_SESSION_ACCESS AMUX_SESSION_ACCESS="$1" "$cli" agent name Stolen; then exit 21; fi
if GWYN_SESSION_ACCESS="$1" "$cli" agent name Stolen; then exit 24; fi
if GWYN_SESSION_ACCESS="$1" AMUX_SESSION_ACCESS="$1" "$cli" agent name Stolen; then exit 25; fi
if env -u GWYN_SESSION_ACCESS -u AMUX_SESSION_ACCESS -u GWYN_WORKGROUP -u AMUX_WORKGROUP -u GWYN_WORKSPACE -u AMUX_WORKSPACE "$cli" daemon start; then exit 22; fi
if env -u GWYN_SESSION_ACCESS -u AMUX_SESSION_ACCESS -u GWYN_WORKGROUP -u AMUX_WORKGROUP -u GWYN_WORKSPACE -u AMUX_WORKSPACE "$cli" do rename peer -f name=forged; then exit 23; fi
"$cli" agent name Verified
done
echo native-surface-ok
`
	argv = append(argv, "-c", script, "probe", peerGrant.CredentialHostDir, peer.Dir)
	launchCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
	defer stop()
	cmd := exec.CommandContext(launchCtx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env, err = launchenv.Build(os.Environ(), env, launchenv.ForRuntime(own.Agent))
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("native command surface: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "native-surface-ok") {
		t.Fatalf("unexpected output: %s", out)
	}
	got, _, err := db.GetSession(own.ID)
	if err != nil || got.Name != "Verified" {
		t.Fatalf("own session = %+v: %v", got, err)
	}
	got, _, err = db.GetSession(peer.ID)
	if err != nil || got.Name != "" {
		t.Fatalf("peer session mutated: %+v: %v", got, err)
	}
}
