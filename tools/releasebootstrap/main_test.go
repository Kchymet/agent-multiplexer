package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const reviewed = `{"version":"1.2.3","commit":"1234567890123456789012345678901234567890","daemonProtocol":1,"databaseMinSchema":0,"databaseMaxSchema":2}` + "\n"

var order = strings.Fields("amux-darwin-amd64 amux-darwin-arm64 amux-linux-amd64 amux-linux-arm64 amux-release.json gwyn-darwin-amd64 gwyn-darwin-arm64 gwyn-linux-amd64 gwyn-linux-arm64 amux.sh install.sh gwyn.rb")

type fixture struct {
	files    map[string][]byte
	args     []string
	signing  ed25519.PrivateKey
	redirect string
}

func (f *fixture) sign() {
	var b bytes.Buffer
	for _, name := range order {
		fmt.Fprintf(&b, "%x  %s\n", sha256.Sum256(f.files[name]), name)
	}
	f.files[sums] = b.Bytes()
	f.files[signature] = ed25519.Sign(f.signing, b.Bytes())
	f.args[4] = fmt.Sprintf("%x", sha256.Sum256(b.Bytes()))
}

func (f *fixture) RoundTrip(r *http.Request) (*http.Response, error) {
	const root = "https://releases.gwynlith.com/releases/"
	url := r.URL.String()
	name := strings.TrimPrefix(url, root+"download/v1.2.3/")
	if url == root+"latest/download/amux-release.json" {
		name = "latest"
	}
	b, ok := f.files[name]
	if !ok {
		return nil, fmt.Errorf("unexpected request %s", url)
	}
	resp := &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(b))}
	if f.redirect != "" {
		resp.StatusCode = 302
		resp.Header.Set("Location", f.redirect)
		f.redirect = ""
	}
	return resp, nil
}

func put(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func setup(t *testing.T) *fixture {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	pin := base64.StdEncoding.EncodeToString(pub)
	approved := filepath.Join(root, "approved")
	put(t, approved, []byte(reviewed))
	f := &fixture{files: map[string][]byte{manifestName: []byte(reviewed), "latest": []byte(reviewed), "amux.sh": []byte("exit 1")}, signing: key,
		args: []string{"install", "1.2.3", pin, fmt.Sprintf("sha256:%x", sha256.Sum256(pub)), "", approved, filepath.Join(root, "stage")}}
	for range 2 {
		dir := t.TempDir()
		for _, target := range targets {
			data := []byte("#!/bin/sh\ntouch \"$HOME/ran\"\n# " + target)
			put(t, filepath.Join(dir, "gwyn-"+target), data)
			f.files["amux-"+target] = data
			f.files["gwyn-"+target] = data
		}
		if err := run([]string{"generate", "1.2.3", pin, dir}, nil); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"install.sh", "gwyn.rb"} {
			data, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			if prev := f.files[name]; prev != nil && !bytes.Equal(data, prev) {
				t.Fatal("nondeterministic", name)
			}
			f.files[name] = data
		}
	}
	f.sign()
	return f
}

func TestVerifiedInstall(t *testing.T) {
	f := setup(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GWYN_UPDATE_REPO_URL", "http://example.invalid")
	t.Setenv("AMUX_UPDATE_REPO_URL", "http://example.invalid")
	if err := run(f.args, f); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(home, ".local/bin/amux"))
	if err != nil || !bytes.Equal(got, f.files["gwyn-"+runtime.GOOS+"-"+runtime.GOARCH]) {
		t.Fatal("incorrect installed alias", err)
	}
	if _, err := os.Stat(filepath.Join(home, "ran")); !os.IsNotExist(err) {
		t.Fatal("binary executed")
	}
	rb := string(f.files["gwyn.rb"])
	for _, target := range targets {
		name := "gwyn-" + target
		if !strings.Contains(rb, fmt.Sprintf("url \"%s1.2.3/%s\"\n      sha256 \"%x\"", base, name, sha256.Sum256(f.files[name]))) {
			t.Fatal("missing pin", name)
		}
	}
	if ruby, err := exec.LookPath("ruby"); err == nil {
		cmd := exec.Command(ruby, "--disable-gems", "-c", filepath.Join(f.args[6], "gwyn.rb"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v", out, err)
		}
	}
	dir := t.TempDir()
	for name, data := range f.files {
		if name != "latest" {
			put(t, filepath.Join(dir, name), data)
		}
	}
	f.args[0], f.args[6] = "verify", dir
	if err := run(f.args, nil); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(dir, "extra"), nil)
	if run(f.args, nil) == nil {
		t.Fatal("extra object")
	}
}

func TestRejectBeforeExecution(t *testing.T) {
	cases := map[string]func(*fixture){
		"same origin":                func(f *fixture) { f.redirect = base + "1.2.3/" + sums },
		"cross origin":               func(f *fixture) { f.redirect = "https://example.invalid/" },
		"downgrade":                  func(f *fixture) { f.redirect = "http://releases.gwynlith.com/" },
		"key ID":                     func(f *fixture) { f.args[3] += "0" },
		"pin":                        func(f *fixture) { f.args[2] += "\n" },
		"different approved version": func(f *fixture) { f.args[1] = "1.2.4" },
		"signed substitution":        func(f *fixture) { old := f.args[4]; f.files["amux.sh"] = []byte("other"); f.sign(); f.args[4] = old },
		"signed script":              func(f *fixture) { f.files["install.sh"] = []byte("touch \"$HOME/ran\""); f.sign() },
		"signed formula":             func(f *fixture) { f.files["gwyn.rb"] = []byte("abort"); f.sign() },
		"alias":                      func(f *fixture) { f.files["amux-linux-arm64"] = []byte("other"); f.sign() },
		"signed build": func(f *fixture) {
			b := bytes.ReplaceAll([]byte(reviewed), []byte("Protocol\":1"), []byte("Protocol\":2"))
			f.files[manifestName], f.files["latest"] = b, b
			f.sign()
		},
		"wrong signer": func(f *fixture) {
			_, other, _ := ed25519.GenerateKey(nil)
			f.files[signature] = ed25519.Sign(other, f.files[sums])
		},
		"short signature": func(f *fixture) { f.files[signature] = f.files[signature][:63] },
	}
	for _, name := range append(order, sums, signature, "latest") {
		cases[name] = func(f *fixture) { f.files[name] = append(f.files[name], '!') }
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			home := t.TempDir()
			t.Setenv("HOME", home)
			mutate(f)
			if err := run(f.args, f); err == nil {
				t.Fatal("accepted")
			}
			for _, path := range []string{filepath.Join(home, "ran"), filepath.Join(home, ".local"), f.args[6]} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatal("execution or residue", path)
				}
			}
		})
	}
}

func TestCanonical(t *testing.T) {
	if !validVersion("0.2147483647.0") {
		t.Fatal("boundary")
	}
	for _, s := range []string{"1.2", "01.2.3", "v1.2.3", "2147483648.0.0", "1.2.-1", "1.2.3/.."} {
		if validVersion(s) {
			t.Fatal(s)
		}
	}
	for _, s := range []string{
		strings.TrimSpace(reviewed), reviewed + "\n",
		strings.Replace(reviewed, "{", "{ ", 1),
		strings.Replace(reviewed, "{", `{"version":"1.2.3",`, 1),
		strings.Replace(reviewed, "{", `{"other":1,`, 1),
		strings.Replace(reviewed, "Protocol\":1", "Protocol\":0", 1),
		strings.Replace(reviewed, "MinSchema\":0", "MinSchema\":3", 1),
		strings.Replace(reviewed, "MaxSchema\":2", "MaxSchema\":2147483648", 1),
		strings.Replace(reviewed, strings.Repeat("1234567890", 4),
			strings.Repeat("0", 40), 1),
	} {
		if validManifest([]byte(s), "1.2.3") {
			t.Fatal(s)
		}
	}
	f := setup(t)
	s := string(f.files[sums])
	for _, bad := range []string{
		s + s,
		strings.ToUpper(s), s + "\n",
		strings.TrimSpace(s),
		strings.Replace(s, "  ", " ", 1),
		strings.ReplaceAll(s, "\n", "\r\n"),
		strings.Replace(s, "amux-darwin-arm64", "amux-darwin-amd64", 1),
	} {
		if _, err := table([]byte(bad)); err == nil {
			t.Fatal("accepted malformed table")
		}
	}
	for _, s := range []string{"", "12345"} {
		if _, err := digest(strings.NewReader(s), 4); err == nil {
			t.Fatal("size")
		}
	}
}

func TestStageAndLocalTamper(t *testing.T) {
	f := setup(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	f.args[0] = "stage"
	if err := run(f.args, f); err != nil {
		t.Fatal(err)
	}
	dir := f.args[6]
	if _, err := os.Stat(filepath.Join(home, ".local")); !os.IsNotExist(err) {
		t.Fatal("stage ran installer")
	}
	put(t, filepath.Join(dir, "gwyn-"+runtime.GOOS+"-"+runtime.GOARCH), []byte("changed"))
	cmd := exec.Command("/bin/sh", filepath.Join(dir, "install.sh"))
	if err := cmd.Run(); err == nil {
		t.Fatal("accepted changed staged binary")
	}
	if _, err := os.Stat(filepath.Join(home, ".local/bin/gwyn")); !os.IsNotExist(err) {
		t.Fatal("installed altered binary")
	}
}

func TestGenerateRejectsInvalidInputs(t *testing.T) {
	f := setup(t)
	dir := t.TempDir()
	for _, target := range targets {
		put(t, filepath.Join(dir, "gwyn-"+target), []byte(target))
	}
	for _, args := range [][]string{
		{"generate", "1.2.3", f.args[2] + "\n", dir},
		{"generate", "1.2.3", "AA==", dir},
		{"generate", "1.2.3/..", f.args[2], dir},
		{"generate", "1.2.3", f.args[2], t.TempDir()},
	} {
		if err := run(args, nil); err == nil {
			t.Fatal("accepted invalid input")
		}
	}
	if err := run([]string{"generate", "1.2.3", f.args[2], dir}, nil); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"generate", "1.2.3", f.args[2], dir}, nil); err == nil {
		t.Fatal("overwrote outputs")
	}
}
