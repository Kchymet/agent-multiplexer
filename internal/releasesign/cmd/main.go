// Command releasesign generates an offline key or signs a checked release.
// Only the public key is ever printed. Signing reads the seed from stdin.
package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"

	"amux/internal/releasesign"
)

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: releasesign keygen NEW_SEED_FILE | sign DIST | verify DIST")
	}
	var err error
	switch os.Args[1] {
	case "keygen":
		var public string
		public, err = generate(os.Args[2])
		if err == nil {
			fmt.Println(public)
		}
	case "sign":
		err = sign(os.Args[2], os.Stdin, releasesign.PublicKey)
	case "verify":
		err = verify(os.Args[2], releasesign.PublicKey)
	default:
		log.Fatal("expected keygen, sign or verify")
	}
	if err != nil {
		log.Fatal(err)
	}
}

func generate(path string) (string, error) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	_, err = fmt.Fprintln(f, base64.StdEncoding.EncodeToString(private.Seed()))
	closeErr := f.Close()
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(public), closeErr
}

func sign(dir string, input io.Reader, public string) error {
	raw, err := io.ReadAll(input)
	if err != nil {
		return err
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return errors.New("missing or invalid release signing seed")
	}
	sums, err := os.ReadFile(filepath.Join(dir, "SHA256SUMS"))
	if err != nil {
		return err
	}
	signature := ed25519.Sign(ed25519.NewKeyFromSeed(seed), sums)
	if err := releasesign.Verify(public, sums, signature); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, releasesign.SignatureAsset), signature, 0644)
}

func verify(dir, public string) error {
	sums, err := os.ReadFile(filepath.Join(dir, "SHA256SUMS"))
	if err != nil {
		return err
	}
	sig, err := os.ReadFile(filepath.Join(dir, releasesign.SignatureAsset))
	if err != nil {
		return err
	}
	return releasesign.Verify(public, sums, sig)
}
