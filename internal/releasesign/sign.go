// Package releasesign authenticates the exact bytes of a release checksum table.
package releasesign

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
)

// Enable only in a reviewed rollout with a provisioned signer. An empty or
// malformed key with enforcement on must fail closed.
const Enforce = false
const PublicKey = ""

const SignatureAsset = "SHA256SUMS.sig"

func Verify(public string, sums, signature []byte) error {
	key, err := base64.StdEncoding.DecodeString(public)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return errors.New("invalid embedded update public key")
	}
	if !ed25519.Verify(key, sums, signature) {
		return errors.New("invalid SHA256SUMS signature")
	}
	return nil
}
