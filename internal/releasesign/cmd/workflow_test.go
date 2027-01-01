package main

import (
	"crypto/sha256"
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

// Exercise the template's actual shell steps with an ephemeral signing pair.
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
	publisher := wf.Jobs["publish"]
	if signer.Environment != "release-signing" || strings.Count(template, "secrets.") != 1 || strings.Count(template, "contents: write") != 1 || publisher.Permissions["contents"] != "write" {
		t.Fatal("signing secret or publication permissions are not isolated")
	}
	var signSteps []string
	for _, step := range signer.Steps {
		if step.Env["RELEASE_SIGNING_KEY"] == "${{ secrets.RELEASE_SIGNING_KEY }}" && strings.Contains(step.Run, " sign dist") {
			signSteps = append(signSteps, step.Run)
		} else if strings.Contains(step.Run, "signed-release.sh check") || strings.Contains(step.Run, " verify dist") {
			signSteps = append(signSteps, step.Run)
		}
	}
	if len(signSteps) != 3 {
		t.Fatal("expected check, sign, verify")
	}
	publish := publisher.Steps[len(publisher.Steps)-1].Run
	for _, dir := range []string{"scripts", "dist", "signature"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("scripts/signed-release.sh", read("../../../scripts/signed-release.sh"))
	write("gh", "#!/bin/sh\n[ \"$2\" = view ] && exit 1\nprintf '%s\\n' \"$@\" > ../upload\n")
	public, err := generate(filepath.Join(root, "seed"))
	if err != nil {
		t.Fatal(err)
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
		cmd.Env = []string{"PATH=" + root + ":" + os.Getenv("PATH"), "VERSION=0.1.42", "HEAD_SHA=abc", "GITHUB_REPOSITORY=example/test", "RUNNER_TEMP=" + root, "RELEASE_SIGNING_KEY=" + seed}
		if out, err := cmd.CombinedOutput(); (err == nil) != success {
			t.Fatalf("expected success=%v, got %v: %s", success, err, out)
		}
	}
	names := strings.Fields("amux-darwin-amd64 amux-darwin-arm64 amux-linux-amd64 amux-linux-arm64 amux-release.json gwyn-darwin-amd64 gwyn-darwin-arm64 gwyn-linux-amd64 gwyn-linux-arm64 amux.sh")
	buildSteps := wf.Jobs["build"].Steps
	paths := strings.Fields(buildSteps[len(buildSteps)-1].With["path"])
	var wantPaths []string
	for _, name := range append(names, "SHA256SUMS") {
		wantPaths = append(wantPaths, "dist/"+name)
	}
	if !slices.Equal(paths, wantPaths) || signer.Steps[len(signer.Steps)-1].With["path"] != "dist/SHA256SUMS.sig" {
		t.Fatal("unexpected artifact list")
	}
	var sums string
	for _, name := range names {
		data := name
		if name == "amux-release.json" {
			data = `{"version":"0.1.42","commit":"abc"}`
		}
		write("dist/"+name, data)
		sums += fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(data)), name)
	}
	write("dist/extra", "excluded")
	write("dist/SHA256SUMS", sums+"extra\n")
	run(signSteps[0], "", false)
	write("dist/SHA256SUMS", sums)
	run(signSteps[0], "", true)
	run(signSteps[1], "", false)
	run(signSteps[1], read(filepath.Join(root, "seed")), true)
	run(signSteps[2], "", true)
	sig := read(filepath.Join(root, "dist/SHA256SUMS.sig"))
	write("signature/SHA256SUMS.sig", "invalid")
	run(publish, "", false)
	write("signature/SHA256SUMS.sig", sig)
	write("dist/amux.sh", "modified")
	run(publish, "", false)
	if _, err := os.Stat(filepath.Join(root, "upload")); !os.IsNotExist(err) {
		t.Fatal("published unverified assets")
	}
	write("dist/amux.sh", "amux.sh")
	run(publish, "", true)
	args := strings.Split(read(filepath.Join(root, "upload")), "\n")
	end := slices.Index(args, "--repo")
	if end < 3 || !slices.Equal(args[3:end], append(names, "SHA256SUMS", "SHA256SUMS.sig")) {
		t.Fatalf("unexpected upload: %q", args)
	}
}
