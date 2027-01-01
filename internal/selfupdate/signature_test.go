package selfupdate

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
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
	if defaultSource(true).RepoURL != SignedOrigin {
		t.Fatal("enforcement honored mirror")
	}
	for _, url := range []string{"http://releases.gwynlith.com", DefaultRepoURL, SignedOrigin + ":443", SignedOrigin + ".evil", SignedOrigin + "/..", "https://user@releases.gwynlith.com"} {
		s := Source{RepoURL: url, Client: offlineClient(func(*http.Request) *http.Response { t.Fatal("contacted wrong origin"); return nil }), requiredKey: "invalid"}
		if _, err := s.Latest(t.Context()); err == nil {
			t.Fatal(url)
		}
	}
	for _, location := range []string{SignedOrigin + "/releases/latest/download/amux-release.json", "https://other.invalid/", "http://other.invalid/"} {
		calls := 0
		s := Source{RepoURL: SignedOrigin, requiredKey: "invalid", Client: offlineClient(func(*http.Request) *http.Response {
			calls++
			return &http.Response{StatusCode: 302, Header: http.Header{"Location": {location}}, Body: http.NoBody}
		})}
		if _, err := s.Latest(t.Context()); err == nil || calls != 1 {
			t.Fatal("followed redirect", location)
		}
	}
}

type offlineTransport func(*http.Request) *http.Response

func (f offlineTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r), nil }
func offlineClient(f offlineTransport) *http.Client                          { return &http.Client{Transport: f} }

func TestSignedRelease(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	m := Manifest{Version: "0.1.123", Commit: strings.Repeat("a", 40), DaemonProtocol: 1}
	manifest, err := SignedManifest(m)
	if err != nil {
		t.Fatal(err)
	}
	const binary = "gwyn-linux-arm64"
	files := map[string][]byte{ManifestAsset: manifest}
	var sums []byte
	for _, name := range CoveredAssets() {
		if name != ManifestAsset {
			files[name] = []byte(strings.Replace(name, "gwyn-", "amux-", 1))
		}
		sums = fmt.Appendf(sums, "%x  %s\n", sha256.Sum256(files[name]), name)
	}
	files[SumsAsset] = sums
	files[releasesign.SignatureAsset] = ed25519.Sign(private, sums)
	latestBytes := manifest
	client := offlineClient(func(r *http.Request) *http.Response {
		var b []byte
		if r.URL.Path == "/releases/latest/download/"+ManifestAsset {
			b = latestBytes
		} else {
			name, ok := strings.CutPrefix(r.URL.Path, "/releases/download/v"+m.Version+"/")
			if !ok {
				t.Fatal(r.URL)
			}
			b = files[name]
		}
		if b == nil {
			return &http.Response{StatusCode: 404, Body: http.NoBody}
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(b))}
	})
	dir := t.TempDir()
	probes := 0
	u := Updater{
		Source:  Source{RepoURL: SignedOrigin, Client: client, requiredKey: base64.StdEncoding.EncodeToString(public)},
		Running: Manifest{Version: "0.1.122"}, Target: filepath.Join(dir, "gwyn"), ShimPath: filepath.Join(dir, "shim"), Store: Store{Dir: dir},
		BinaryName: "gwyn", GOOS: "linux", GOARCH: "arm64",
		Probe: func(_ context.Context, binaryPath string) (string, error) {
			if binaryPath == filepath.Join(dir, "gwyn") {
				return "0.1.122", nil
			}
			probes++
			return m.Version, nil
		},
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
	latestBytes = append([]byte(" "), manifest...)
	if _, err := u.Source.Latest(ctx); err == nil {
		t.Fatal("accepted different pointer bytes")
	}
	latestBytes = manifest
	altered := m
	altered.DaemonProtocol++
	if _, err := u.Fetch(ctx, altered); err == nil || probes != 0 {
		t.Fatal("accepted mismatched compatibility data")
	}
	latest, err := u.Source.Latest(ctx)
	if err != nil || latest != m {
		t.Fatal(latest, err)
	}
	for _, version := range []string{m.Version, "0.1.124"} {
		u.Running.Version = version
		if _, err := u.Fetch(ctx, m); err == nil || probes != 0 {
			t.Fatal("accepted replay", version)
		}
	}
	u.Running.Version = "0.1.122"
	staged, err := u.Fetch(ctx, m)
	if err != nil || probes != 1 {
		t.Fatal(probes, err)
	}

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
	state.Installed = m.Version
	if u.Apply(&state, state.Staged) == nil {
		t.Fatal("same version substitution")
	}
	state.Installed = ""
	if err := u.Apply(&state, state.Staged); err != nil {
		t.Fatal(err)
	}
}
