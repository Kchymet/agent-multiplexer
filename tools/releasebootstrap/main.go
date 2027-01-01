// Command releasebootstrap is a standalone, standard-library-only verifier.
// Build it from independently authenticated source, never from a release asset.
package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	origin       = "https://releases.gwynlith.com/releases/"
	base         = origin + "download/v"
	manifestName = "amux-release.json"
	sums         = "SHA256SUMS"
	signature    = sums + ".sig"
	small        = 1 << 20
	binaryLimit  = 512 << 20
)

type manifest struct {
	Version  string `json:"version"`
	Commit   string `json:"commit"`
	Protocol int32  `json:"daemonProtocol"`
	Min      int32  `json:"databaseMinSchema"`
	Max      int32  `json:"databaseMaxSchema"`
}

func validVersion(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		n, err := strconv.ParseUint(p, 10, 31)
		if err != nil || strconv.FormatUint(n, 10) != p {
			return false
		}
	}
	return true
}

func validManifest(data []byte, version string) bool {
	var m manifest
	if json.Unmarshal(data, &m) != nil || m.Version != version ||
		!regexp.MustCompile("^[0-9a-f]{40}$").MatchString(m.Commit) || m.Commit == strings.Repeat("0", 40) ||
		m.Protocol < 1 || m.Min < 0 || m.Max < m.Min {
		return false
	}
	canonical, _ := json.Marshal(m)
	return bytes.Equal(data, append(canonical, '\n'))
}

func publicKey(pin string) (ed25519.PublicKey, error) {
	key, err := base64.StdEncoding.DecodeString(pin)
	if err != nil || len(key) != ed25519.PublicKeySize || base64.StdEncoding.EncodeToString(key) != pin ||
		bytes.Equal(key, make([]byte, 32)) {
		return nil, errors.New("expected canonical base64 public key")
	}
	return key, nil
}

func writeNew(path string, r io.Reader, limit int64) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(r, limit+1))
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if n == 0 || n > limit {
		return fmt.Errorf("invalid size for %s", path)
	}
	return closeErr
}

type source func(string) (io.ReadCloser, error)

func remote(version string, transport http.RoundTripper) source {
	client := http.Client{
		Transport:     transport,
		Timeout:       10 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return func(name string) (io.ReadCloser, error) {
		url := base + version + "/" + name
		if name == "latest" {
			url = origin + "latest/download/" + manifestName
		}
		resp, err := client.Get(url)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK || resp.Uncompressed {
			resp.Body.Close()
			return nil, fmt.Errorf("unexpected response for %s: %s", name, resp.Status)
		}
		return resp.Body, nil
	}
}

func read(src source, name string, limit int64) ([]byte, error) {
	f, err := src(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if len(b) == 0 || int64(len(b)) > limit {
		return nil, fmt.Errorf("invalid size for %s", name)
	}
	return b, nil
}

func table(data []byte) (map[string]string, error) {
	names := []string{}
	for _, prefix := range []string{"amux-", "gwyn-"} {
		for _, t := range targets {
			names = append(names, prefix+t)
		}
		if prefix == "amux-" {
			names = append(names, manifestName)
		}
	}
	names = append(names, "amux.sh", "install.sh", "gwyn.rb")
	lines := strings.Split(string(data), "\n")
	if len(lines) != len(names)+1 || lines[len(names)] != "" {
		return nil, errors.New("expected exactly twelve LF-terminated rows")
	}
	hex := regexp.MustCompile("^[0-9a-f]{64}$")
	h := map[string]string{}
	for i, name := range names {
		row := lines[i]
		if len(row) < 66 || row[64:] != "  "+name || !hex.MatchString(row[:64]) {
			return nil, fmt.Errorf("invalid row for %s", name)
		}
		h[name] = row[:64]
	}
	for _, t := range targets {
		if h["gwyn-"+t] != h["amux-"+t] {
			return nil, fmt.Errorf("alias mismatch for %s", t)
		}
	}
	return h, nil
}

type approval struct {
	version, pin, keyID, tableHash string
	reviewed                       []byte
}

// verify authenticates the table before using any row. Both names are
// streamed against each approved binary hash, but only gwyn is staged.
func (a approval) verify(src source, dir string, latest bool) error {
	key, err := publicKey(a.pin)
	if err != nil || fmt.Sprintf("sha256:%x", sha256.Sum256(key)) != a.keyID {
		return errors.New("invalid independent key pin or ID")
	}
	if !validVersion(a.version) || !validManifest(a.reviewed, a.version) {
		return errors.New("invalid approved build")
	}
	data, err := read(src, sums, small)
	if err != nil {
		return err
	}
	sig, err := read(src, signature, ed25519.SignatureSize)
	if err != nil {
		return err
	}
	if !ed25519.Verify(key, data, sig) || fmt.Sprintf("%x", sha256.Sum256(data)) != a.tableHash {
		return errors.New("unsigned or unapproved table")
	}
	h, err := table(data)
	if err != nil {
		return err
	}
	generated := render(a.version, a.pin, h)
	for _, name := range []string{manifestName, "install.sh", "gwyn.rb", "amux.sh"} {
		b, err := read(src, name, small)
		if err != nil {
			return err
		}
		if fmt.Sprintf("%x", sha256.Sum256(b)) != h[name] {
			return fmt.Errorf("bad digest for %s", name)
		}
		if want, ok := generated[name]; ok && !bytes.Equal(b, want) {
			return fmt.Errorf("unexpected generated %s", name)
		}
		if name == manifestName {
			if !bytes.Equal(b, a.reviewed) {
				return errors.New("unapproved manifest")
			}
			if latest {
				pointer, err := read(src, "latest", small)
				if err != nil {
					return err
				}
				if !bytes.Equal(pointer, b) {
					return errors.New("latest differs from approved immutable manifest")
				}
			}
		}
		if err := writeNew(filepath.Join(dir, name), bytes.NewReader(b), small); err != nil {
			return err
		}
	}
	for _, t := range targets {
		for _, prefix := range []string{"amux-", "gwyn-"} {
			name := prefix + t
			f, err := src(name)
			if err != nil {
				return err
			}
			var got string
			if prefix == "gwyn-" {
				path := filepath.Join(dir, name)
				err = writeNew(path, f, binaryLimit)
				if err == nil {
					got, err = binaryHash(path)
				}
			} else {
				got, err = digest(f, binaryLimit)
			}
			f.Close()
			if err != nil {
				return err
			}
			if got != h[name] {
				return fmt.Errorf("bad digest for %s", name)
			}
		}
	}
	return nil
}

func local(dir string) source {
	return func(name string) (io.ReadCloser, error) { return os.Open(filepath.Join(dir, name)) }
}

func run(args []string, transport http.RoundTripper) error {
	if len(args) == 4 && args[0] == "generate" {
		if !validVersion(args[1]) {
			return errors.New("invalid version")
		}
		if _, err := publicKey(args[2]); err != nil {
			return err
		}
		return generate(args[1], args[2], args[3])
	}
	if len(args) != 7 || (args[0] != "verify" && args[0] != "install" && args[0] != "stage") {
		return errors.New("usage: generate VERSION PIN DIST | verify VERSION PIN KEY_ID SUMS_HASH APPROVED_MANIFEST DIST | (install|stage) VERSION PIN KEY_ID SUMS_HASH APPROVED_MANIFEST NEW_DIR")
	}
	a := approval{version: args[1], pin: args[2], keyID: args[3], tableHash: args[4]}
	var err error
	a.reviewed, err = read(local(filepath.Dir(args[5])), filepath.Base(args[5]), small)
	if err != nil {
		return err
	}
	if args[0] == "verify" {
		entries, err := os.ReadDir(args[6])
		if err != nil {
			return err
		}
		if len(entries) != 14 {
			return errors.New("expected exactly 14 release objects")
		}
		for _, e := range entries {
			if !e.Type().IsRegular() {
				return fmt.Errorf("unexpected file type: %s", e.Name())
			}
		}
		dir, err := os.MkdirTemp("", "gwyn-verify-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		return a.verify(local(args[6]), dir, false)
	}
	dir, err := filepath.Abs(args[6])
	if err != nil {
		return err
	}
	if err = os.Mkdir(dir, 0700); err != nil {
		return err
	}
	if err = a.verify(remote(a.version, transport), dir, true); err != nil {
		os.RemoveAll(dir)
		return err
	}
	if args[0] == "install" {
		cmd := exec.Command("/bin/sh", filepath.Join(dir, "install.sh"))
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + os.Getenv("HOME")}
		return cmd.Run()
	}
	return nil
}

func main() {
	if err := run(os.Args[1:], &http.Transport{DisableCompression: true}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
