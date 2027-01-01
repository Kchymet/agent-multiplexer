package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"amux/internal/releasesign"
)

func TestOfflineSigning(t *testing.T) {
	dir := t.TempDir()
	seed := filepath.Join(dir, "seed")
	public, err := generate(seed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := generate(seed); err == nil {
		t.Fatal("overwrote seed")
	}
	info, err := os.Stat(seed)
	if err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatal("unsafe key permissions", err)
	}
	raw, err := os.ReadFile(seed)
	if err != nil {
		t.Fatal(err)
	}
	sums := []byte("exact bytes\n")
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), sums, 0600); err != nil {
		t.Fatal(err)
	}
	other, err := generate(filepath.Join(dir, "other"))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"", "bad", other} {
		if _, err := sign(sums, bytes.NewReader(raw), key); err == nil {
			t.Fatal("accepted wrong anchor")
		}
	}
	if _, err := sign(sums, bytes.NewReader(nil), public); err == nil {
		t.Fatal("accepted absent seed")
	}
	sig, err := sign(sums, bytes.NewReader(raw), public)
	if err != nil {
		t.Fatal(err)
	}
	if releasesign.Verify(public, bytes.TrimSpace(sums), sig) == nil {
		t.Fatal("accepted modified table")
	}
}
