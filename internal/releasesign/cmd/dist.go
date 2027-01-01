package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"amux/internal/releasesign"
	"amux/internal/selfupdate"
)

// process always checks against trusted inputs supplied outside the artifact.
// Work in a private, quiescent staging directory. Never execute its contents.
func process(op, dir string, m selfupdate.Manifest, input io.Reader, public string) error {
	manifest, err := selfupdate.SignedManifest(m)
	if err != nil {
		return err
	}
	names := selfupdate.CoveredAssets()
	expected := append(names, selfupdate.SumsAsset)
	if op == "verify" {
		expected = append(expected, releasesign.SignatureAsset)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) != len(expected) {
		return fmt.Errorf("expected exactly %d files", len(expected))
	}
	path := func(name string) string { return filepath.Join(dir, name) }
	for _, entry := range entries {
		name := entry.Name()
		if !slices.Contains(expected, name) {
			return fmt.Errorf("unexpected release file %q", name)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		limit := int64(selfupdate.MaxSmallAsset)
		if selfupdate.IsBinary(name) {
			limit = selfupdate.MaxBinaryAsset
		}
		if !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > limit || (name == releasesign.SignatureAsset && info.Size() != ed25519.SignatureSize) {
			return fmt.Errorf("invalid file or size: %s", name)
		}
	}
	manifestPath := path(selfupdate.ManifestAsset)
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return err
	}
	pretty, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if !bytes.Equal(raw, manifest) && !(op == "prepare" && bytes.Equal(raw, append(pretty, '\n'))) {
		return fmt.Errorf("manifest differs from approved build")
	}
	var table bytes.Buffer
	for _, name := range names {
		digest := fmt.Sprintf("%x", sha256.Sum256(manifest))
		if name != selfupdate.ManifestAsset {
			digest, err = selfupdate.FileSHA256(path(name))
			if err != nil {
				return err
			}
		}
		fmt.Fprintf(&table, "%s  %s\n", digest, name)
	}
	if _, err := selfupdate.SignedSums(table.Bytes()); err != nil {
		return err
	}
	sumsPath := path(selfupdate.SumsAsset)
	if op == "prepare" {
		if err := selfupdate.WriteFileAtomic(manifestPath, manifest, 0644); err != nil {
			return err
		}
		return selfupdate.WriteFileAtomic(sumsPath, table.Bytes(), 0644)
	}
	sums, err := os.ReadFile(sumsPath)
	if err != nil {
		return err
	}
	if !bytes.Equal(sums, table.Bytes()) {
		return fmt.Errorf("SHA256SUMS differs from exact release")
	}
	sigPath := path(releasesign.SignatureAsset)
	switch op {
	case "check":
		return nil
	case "sign":
		sig, err := sign(sums, input, public)
		if err != nil {
			return err
		}
		return selfupdate.WriteFileAtomic(sigPath, sig, 0644)
	case "verify":
		sig, err := os.ReadFile(sigPath)
		if err != nil {
			return err
		}
		return releasesign.Verify(public, sums, sig)
	default:
		return fmt.Errorf("unknown command %q", op)
	}
}
