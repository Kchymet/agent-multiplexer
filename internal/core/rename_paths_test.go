package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDirectoryFallback(t *testing.T) {
	for _, kind := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR"} {
		for _, layout := range []string{"fresh", "legacy", "both"} {
			t.Run(kind+"/"+layout, func(t *testing.T) {
				root := t.TempDir()
				t.Setenv("HOME", t.TempDir())
				t.Setenv(kind, root)
				want := filepath.Join(root, "gwyn")
				if layout != "fresh" {
					if err := os.Mkdir(filepath.Join(root, "amux"), 0700); err != nil {
						t.Fatal(err)
					}
					want = filepath.Join(root, "amux")
				}
				if layout == "both" {
					want = filepath.Join(root, "gwyn")
					if err := os.Mkdir(want, 0700); err != nil {
						t.Fatal(err)
					}
				}
				get := map[string]func() string{"XDG_CONFIG_HOME": ConfigDir, "XDG_DATA_HOME": DataDir, "XDG_STATE_HOME": StateDir, "XDG_RUNTIME_DIR": runtimeDir}[kind]
				if got := get(); got != want {
					t.Fatalf("got %s want %s", got, want)
				}
				// A live process must not switch stores after a directory is created or removed.
				if err := os.MkdirAll(filepath.Join(root, "gwyn"), 0700); err != nil {
					t.Fatal(err)
				}
				if got := get(); got != want {
					t.Fatalf("live directory changed to %s", got)
				}
			})
		}
	}
}

func TestLegacyFlatRuntimeSocket(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", root)
	path := filepath.Join(root, "amux.sock")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got := runtimeDir(); got != root {
		t.Fatal(got)
	}
}

func TestStateFallbackWhenLegacyIgnoredXDG(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", root)
	old := filepath.Join(home, ".local", "state", "amux")
	if err := os.MkdirAll(old, 0700); err != nil {
		t.Fatal(err)
	}
	if got := StateDir(); got != old {
		t.Fatalf("legacy store lost: %s", got)
	}
	// A different root with a pre-existing Gwyn directory takes precedence.
	root = t.TempDir()
	t.Setenv("XDG_STATE_HOME", root)
	next := filepath.Join(root, "gwyn")
	if err := os.Mkdir(next, 0700); err != nil {
		t.Fatal(err)
	}
	if got := StateDir(); got != next {
		t.Fatalf("new store ignored: %s", got)
	}
}
