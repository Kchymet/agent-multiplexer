package scripts_test

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Exercise the shipped standalone installer against a local release, including
// upgrade from an existing amux config and conflicting inherited aliases.
func TestInstallGwynAndAmuxAlias(t *testing.T) {
	for _, layout := range []string{"fresh", "legacy"} {
		t.Run(layout, func(t *testing.T) {
			home, err := filepath.Abs(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			bindir := filepath.Join(home, "bin")
			config := filepath.Join(home, "config")
			selected := "gwyn"
			if layout == "legacy" {
				selected = "amux"
				if err := os.MkdirAll(filepath.Join(config, selected), 0700); err != nil {
					t.Fatal(err)
				}
			}
			binary := []byte("#!/bin/sh\nif [ \"$1\" = version ]; then echo 0.1.999; else exit 2; fi\n")
			shim := []byte("# test shim\n")
			asset := "amux-" + runtime.GOOS + "-" + runtime.GOARCH
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch filepath.Base(r.URL.Path) {
				case "amux-release.json":
					fmt.Fprint(w, `{"version":"0.1.999"}`)
				case "SHA256SUMS":
					fmt.Fprintf(w, "%x  %s\n%x  amux.sh\n", sha256.Sum256(binary), asset, sha256.Sum256(shim))
				case asset:
					w.Write(binary)
				case "amux.sh":
					w.Write(shim)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			for i := 0; i < 2; i++ {
				cmd := exec.Command("sh", "install.sh")
				cmd.Env = append(os.Environ(), "HOME="+home, "XDG_CONFIG_HOME="+config, "TMPDIR="+home,
					"GWYN_UPDATE_REPO_URL="+server.URL, "AMUX_UPDATE_REPO_URL=http://invalid.invalid",
					"GWYN_BINDIR="+bindir, "AMUX_BINDIR="+filepath.Join(home, "wrong"),
					"GWYN_NO_HARNESS_AUTO_UPDATE=1", "AMUX_NO_HARNESS_AUTO_UPDATE=0")
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("install: %v\n%s", err, out)
				}
			}
			if link, err := os.Readlink(filepath.Join(bindir, "amux")); err != nil || link != "gwyn" {
				t.Fatalf("alias: %s %v", link, err)
			}
			for _, name := range []string{"amux", "gwyn"} {
				if b, err := os.ReadFile(filepath.Join(bindir, name)); err != nil || string(b) != string(binary) {
					t.Fatalf("%s: %v", name, err)
				}
			}
			if _, err := os.Stat(filepath.Join(config, selected, "amux.sh")); err != nil {
				t.Fatal(err)
			}
			if layout == "legacy" {
				if _, err := os.Stat(filepath.Join(config, "gwyn")); !os.IsNotExist(err) {
					t.Fatal("created a competing config directory")
				}
			}
		})
	}
}

func TestInstallerEmptyGwynOverrideDoesNotUseAmux(t *testing.T) {
	cmd := exec.Command("sh", "install.sh")
	cmd.Env = append(os.Environ(), "GWYN_BINDIR=", "AMUX_BINDIR=/must-not-install")
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "empty install directory") {
		t.Fatalf("%v %s", err, out)
	}
}

func TestInstallerLegacyEmptyDefaultsAndExplicitGwynEmpty(t *testing.T) {
	source, err := os.ReadFile("install.sh")
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the installer's real assignments without contacting the default
	// release server. An empty Gwyn URL must remain empty, not use the old URL.
	setup, _, ok := strings.Cut(string(source), "say()")
	if !ok {
		t.Fatal("installer setup boundary missing")
	}
	for _, tc := range []struct {
		name    string
		env     []string
		wantURL string
	}{
		{"legacy empty", []string{"AMUX_BINDIR=", "AMUX_UPDATE_REPO_URL="}, "https://github.com/Kchymet/agent-multiplexer"},
		{"Gwyn URL empty", []string{"AMUX_BINDIR=", "AMUX_UPDATE_REPO_URL=https://legacy.invalid", "GWYN_UPDATE_REPO_URL="}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			var env []string
			for _, entry := range os.Environ() {
				key, _, _ := strings.Cut(entry, "=")
				switch key {
				case "GWYN_BINDIR", "AMUX_BINDIR", "GWYN_UPDATE_REPO_URL", "AMUX_UPDATE_REPO_URL", "HOME":
					continue
				}
				env = append(env, entry)
			}
			cmd := exec.Command("sh", "-c", setup+"printf '%s\\n%s\\n' \"$REPO_URL\" \"$BINDIR\"\n")
			cmd.Env = append(append(env, "HOME="+home), tc.env...)
			out, err := cmd.CombinedOutput()
			want := tc.wantURL + "\n" + filepath.Join(home, ".local", "bin") + "\n"
			if err != nil || string(out) != want {
				t.Fatalf("got %q (%v), want %q", out, err, want)
			}
		})
	}
}
