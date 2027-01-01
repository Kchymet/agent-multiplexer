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
	"strconv"
	"strings"

	"amux/internal/releasesign"
	"amux/internal/selfupdate"
)

func main() {
	if len(os.Args) == 4 && os.Args[1] == "pin" {
		key, err := base64.StdEncoding.DecodeString(os.Args[2])
		if err != nil || len(key) != ed25519.PublicKeySize || base64.StdEncoding.EncodeToString(key) != releasesign.PublicKey || os.Args[2] != releasesign.PublicKey || releasesign.KeyID(key) != os.Args[3] {
			log.Fatal("release signing pin mismatch")
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "keygen" {
		public, err := generate(os.Args[2])
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(public)
		return
	}
	if len(os.Args) != 8 {
		log.Fatal("usage: releasesign keygen NEW_SEED_FILE | pin PUBLIC_KEY_B64 KEY_ID | prepare|check|sign|verify DIST VERSION HEAD_SHA DAEMON_PROTOCOL MIN_SCHEMA MAX_SCHEMA")
	}
	m := selfupdate.Manifest{Version: os.Args[3], Commit: os.Args[4]}
	for i, n := range []*int{&m.DaemonProtocol, &m.DatabaseMinSchema, &m.DatabaseMaxSchema} {
		raw := os.Args[i+5]
		value, err := strconv.Atoi(raw)
		if err != nil || strconv.Itoa(value) != raw {
			log.Fatal("invalid contract number")
		}
		*n = value
	}
	if err := process(os.Args[1], os.Args[2], m, os.Stdin, releasesign.PublicKey); err != nil {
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

func sign(sums []byte, input io.Reader, public string) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(input, 1024))
	if err != nil {
		return nil, err
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("missing or invalid release signing seed")
	}
	signature := ed25519.Sign(ed25519.NewKeyFromSeed(seed), sums)
	return signature, releasesign.Verify(public, sums, signature)
}
