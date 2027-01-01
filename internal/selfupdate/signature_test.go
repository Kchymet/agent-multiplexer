package selfupdate

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"amux/internal/releasesign"
)

func TestUpdateSourcePolicy(t *testing.T) {
	t.Setenv(RepoURLEnv, "http://legacy.invalid")
	t.Setenv("GWYN_UPDATE_REPO_URL", "http://mirror.invalid/")
	if DefaultSource().RepoURL != "http://mirror.invalid" {
		t.Fatal("default mirror behavior changed")
	}
	if defaultSource(true).RepoURL != DefaultRepoURL {
		t.Fatal("enforcement honored mirror")
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://example.invalid/", http.StatusFound)
	}))
	defer server.Close()
	for _, url := range []string{"http://example.invalid", server.URL} {
		s := Source{RepoURL: url, Client: server.Client(), requiredKey: "invalid"}
		if _, err := s.Latest(t.Context()); err == nil || !strings.Contains(err.Error(), "requires HTTPS") {
			t.Fatalf("%s: %v", url, err)
		}
	}
}

func TestSignedRelease(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	m := Manifest{Version: "0.1.123", DaemonProtocol: 1}
	manifest, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	const binary = "gwyn-linux-arm64"
	files := map[string][]byte{ManifestAsset: manifest, binary: []byte("executable"), ShimAsset: []byte("shim")}
	var sums []byte
	for name, data := range files {
		sums = fmt.Appendf(sums, "%x  %s\n", sha256.Sum256(data), name)
	}
	files[SumsAsset] = sums
	files[releasesign.SignatureAsset] = ed25519.Sign(private, sums)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := files[filepath.Base(r.URL.Path)]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	defer server.Close()
	dir := t.TempDir()
	probes := 0
	u := Updater{
		Source: Source{RepoURL: server.URL, Client: server.Client(), requiredKey: base64.StdEncoding.EncodeToString(public)},
		Target: filepath.Join(dir, "gwyn"), ShimPath: filepath.Join(dir, "shim"), Store: Store{Dir: dir},
		BinaryName: "gwyn", GOOS: "linux", GOARCH: "arm64",
		Probe: func(context.Context, string) (string, error) { probes++; return m.Version, nil },
	}
	ctx := t.Context()
	for _, name := range []string{releasesign.SignatureAsset, SumsAsset, ManifestAsset, binary} {
		t.Run(name, func(t *testing.T) {
			old := files[name]
			defer func() { files[name] = old }()
			if name == releasesign.SignatureAsset {
				delete(files, name)
			} else {
				files[name] = append([]byte(" "), old...)
			}
			if name != binary {
				if _, err := u.Source.Latest(ctx); err == nil {
					t.Fatal("trusted modified metadata")
				}
			}
			if _, err := u.Fetch(ctx, m); err == nil || probes != 0 {
				t.Fatal("unsafe binary reached probe")
			}
		})
	}
	altered := m
	altered.DaemonProtocol++
	if _, err := u.Fetch(ctx, altered); err == nil || probes != 0 {
		t.Fatal("accepted mismatched compatibility data")
	}
	latest, err := u.Source.Latest(ctx)
	if err != nil || latest != m {
		t.Fatal(latest, err)
	}
	staged, err := u.Fetch(ctx, m)
	if err != nil || probes != 1 {
		t.Fatal(probes, err)
	}
	server.Close()
	if err := u.Store.Save(State{Staged: staged}); err != nil {
		t.Fatal(err)
	}
	state, err := u.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	unsigned := *state.Staged
	unsigned.Proof = nil
	if u.Apply(&state, &unsigned) == nil {
		t.Fatal("installed unsigned stage")
	}
	if err := os.WriteFile(staged.Shim, []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if u.Apply(&state, state.Staged) == nil {
		t.Fatal("installed corrupt shim")
	}
	if _, err := os.Stat(u.Target); !os.IsNotExist(err) {
		t.Fatal("replaced target before verification")
	}
	if err := os.WriteFile(staged.Shim, files[ShimAsset], 0600); err != nil {
		t.Fatal(err)
	}
	if err := u.Apply(&state, state.Staged); err != nil {
		t.Fatal(err)
	}
}
