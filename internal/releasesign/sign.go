// Package releasesign authenticates the exact bytes of a release checksum table.
package releasesign

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
)

// Enable only in a reviewed rollout with a provisioned signer. An empty or
// malformed key with enforcement on must fail closed.
const Enforce = false
const PublicKey = ""

const SignatureAsset = "SHA256SUMS.sig"

func Verify(public string, sums, signature []byte) error {
	key, err := base64.StdEncoding.DecodeString(public)
	if err != nil || len(key) != ed25519.PublicKeySize || base64.StdEncoding.EncodeToString(key) != public {
		return errors.New("invalid embedded update public key")
	}
	if !ed25519.Verify(key, sums, signature) {
		return errors.New("invalid SHA256SUMS signature")
	}
	return nil
}

// KeyID identifies the independently pinned raw Ed25519 key.
func KeyID(key ed25519.PublicKey) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(key)) }
