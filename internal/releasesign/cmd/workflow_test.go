package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"amux/internal/releasesign"
)

// Exercise the template's actual shell steps with the public synthetic vector.
// No real GitHub token, release endpoint or protected environment is used.
func TestSignedWorkflow(t *testing.T) {
	read := func(path string) string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	root := t.TempDir()
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, path), []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	template := read("../../../docs/workflows/signed-release.yml")
	var wf struct {
		Jobs map[string]struct {
			Environment string
			Permissions map[string]string
			Steps       []struct {
				Run       string
				Env, With map[string]string
			}
		}
	}
	if err := yaml.Unmarshal([]byte(template), &wf); err != nil {
		t.Fatal(err)
	}
	signer := wf.Jobs["sign"]

	if signer.Environment != "release-signing" || strings.Count(template, "secrets.") != 1 || strings.Contains(template, "contents: write") || len(wf.Jobs) != 2 || !strings.Contains(template, `go run ./tools/releasebootstrap generate "$VERSION" "$PUBLIC_KEY_B64" "$DIST"`) {
		t.Fatal("signing secret or publication permissions are not isolated")
	}
	var signSteps []string
	for _, step := range signer.Steps {
		if step.Env["RELEASE_SIGNING_KEY"] == "${{ secrets.RELEASE_SIGNING_KEY }}" && strings.Contains(step.Run, "signed-release.sh sign") {
			signSteps = append(signSteps, step.Run)
		} else if strings.Contains(step.Run, "signed-release.sh check") || strings.Contains(step.Run, "signed-release.sh verify") {
			signSteps = append(signSteps, step.Run)
		}
	}
	if len(signSteps) != 3 {
		t.Fatal("expected check, sign, verify")
	}
	for _, dir := range []string{"scripts", "dist"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("scripts/signed-release.sh", read("../../../scripts/signed-release.sh"))
	var vector struct {
		PublicKey, KeyID, SHA256SUMS string
		Assets                       map[string]string
		Signature                    []byte
	}
	if err := json.Unmarshal([]byte(read("../../../docs/testdata/option-a-v1.json")), &vector); err != nil {
		t.Fatal(err)
	}
	seed := sha256.Sum256([]byte("GSR-060/061 Option A v1 PUBLIC TEST ONLY"))
	key := ed25519.NewKeyFromSeed(seed[:]).Public().(ed25519.PublicKey)
	public := base64.StdEncoding.EncodeToString(key)
	if public != vector.PublicKey || releasesign.KeyID(key) != vector.KeyID {
		t.Fatal("vector key mismatch")
	}
	// Build the real CLI with a test-only trust anchor without editing the checkout.
	source, err := filepath.Abs("../sign.go")
	if err != nil {
		t.Fatal(err)
	}
	write("anchor.go", strings.Replace(read(source), fmt.Sprintf("const PublicKey = %q", releasesign.PublicKey), fmt.Sprintf("const PublicKey = %q", public), 1))
	overlay, err := json.Marshal(map[string]any{"Replace": map[string]string{source: filepath.Join(root, "anchor.go")}})
	if err != nil {
		t.Fatal(err)
	}
	write("overlay.json", string(overlay))
	build := exec.Command("go", "build", "-overlay", filepath.Join(root, "overlay.json"), "-o", filepath.Join(root, "releasesign"), ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	run := func(script, seed string, success bool) {
		t.Helper()
		cmd := exec.Command("bash", "-euo", "pipefail", "-c", script)
		cmd.Dir = root
		cmd.Env = []string{"PATH=" + root + ":" + os.Getenv("PATH"), "VERSION=0.1.42", "HEAD_SHA=" + strings.Repeat("a", 40), "DAEMON_PROTOCOL=2", "MIN_SCHEMA=1", "MAX_SCHEMA=3", "RUNNER_TEMP=" + root, "RELEASE_SIGNING_KEY=" + seed}
		if out, err := cmd.CombinedOutput(); (err == nil) != success {
			t.Fatalf("expected success=%v, got %v: %s", success, err, out)
		}
	}
	names := strings.Fields("amux-darwin-amd64 amux-darwin-arm64 amux-linux-amd64 amux-linux-arm64 amux-release.json gwyn-darwin-amd64 gwyn-darwin-arm64 gwyn-linux-amd64 gwyn-linux-arm64 amux.sh install.sh gwyn.rb")
	buildSteps := wf.Jobs["build"].Steps
	paths := strings.Fields(buildSteps[len(buildSteps)-1].With["path"])
	var wantPaths []string
	for _, name := range append(names, "SHA256SUMS") {
		wantPaths = append(wantPaths, "dist/"+name)
	}
	if !slices.Equal(paths, wantPaths) || signer.Steps[len(signer.Steps)-1].With["path"] != "dist/SHA256SUMS.sig" {
		t.Fatal("unexpected artifact list")
	}
	for _, name := range names {
		write("dist/"+name, vector.Assets[name])
	}
	manifest := vector.Assets["amux-release.json"]
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, []byte(manifest), "", "  "); err != nil {
		t.Fatal(err)
	}
	write("dist/amux-release.json", pretty.String())
	write("dist/SHA256SUMS", "legacy")
	run(signSteps[0], "", false)
	run("bash scripts/signed-release.sh prepare", "", true)
	if read(filepath.Join(root, "dist/SHA256SUMS")) != vector.SHA256SUMS || read(filepath.Join(root, "dist/amux-release.json")) != manifest {
		t.Fatal("noncanonical output")
	}
	run(`"$RUNNER_TEMP/releasesign" pin `+public+" "+vector.KeyID, "", true)
	run(`"$RUNNER_TEMP/releasesign" pin `+public+" sha256:bad", "", false)
	check := signSteps[0]
	run(check, "", true)
	for _, override := range []string{"VERSION=0.1.43", "HEAD_SHA=" + strings.Repeat("b", 40), "DAEMON_PROTOCOL=3", "MIN_SCHEMA=0", "MAX_SCHEMA=4"} {
		run(override+" "+check, "", false)
	}
	write("dist/SHA256SUMS", vector.SHA256SUMS+"extra\n")
	run(check, "", false)
	write("dist/SHA256SUMS", vector.SHA256SUMS)
	run(signSteps[1], "", false)
	run(signSteps[1], base64.StdEncoding.EncodeToString(seed[:]), true)
	verify := signSteps[2]
	run(verify, "", true)
	if read(filepath.Join(root, "dist/SHA256SUMS.sig")) != string(vector.Signature) {
		t.Fatal("wrong signature")
	}
	for _, name := range append(names, "SHA256SUMS", "SHA256SUMS.sig") {
		path := "dist/" + name
		old := read(filepath.Join(root, path))
		write(path, "!"+old[1:])
		run(verify, "", false)
		write(path, old)
	}
	for _, name := range []string{"install.sh", "gwyn-linux-arm64", "SHA256SUMS.sig"} {
		path := filepath.Join(root, "dist", name)
		old := read(path)
		for _, size := range []int64{0, 1<<20 + 1} {
			if name == "gwyn-linux-arm64" && size > 0 {
				size = 512<<20 + 1
			}
			if err := os.Truncate(path, size); err != nil {
				t.Fatal(err)
			}
			run(verify, "", false)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		run(verify, "", false)
		if err := os.Symlink("amux.sh", path); err != nil {
			t.Fatal(err)
		}
		run(verify, "", false)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		write("dist/"+name, old)
	}
	write("dist/.extra", "unexpected")
	run(verify, "", false)
}
