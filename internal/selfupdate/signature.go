package selfupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"amux/internal/releasesign"
)

// ReleaseProof travels with a staged update so even an offline restart can
// authenticate the manifest, executable and shim against the current key.
type ReleaseProof struct {
	Manifest  []byte
	Sums      []byte
	Signature []byte
}

func (s Source) enforced() bool { return releasesign.Enforce || s.requiredKey != "" }

func (s Source) verify(p *ReleaseProof, m Manifest) (map[string]string, error) {
	if p == nil {
		return nil, errors.New("missing signed release proof")
	}
	key := releasesign.PublicKey
	if !releasesign.Enforce {
		key = s.requiredKey
	}
	if err := releasesign.Verify(key, p.Sums, p.Signature); err != nil {
		return nil, err
	}
	sums, err := SignedSums(p.Sums)
	if err != nil {
		return nil, err
	}
	if err := verifyBytes(ManifestAsset, p.Manifest, sums); err != nil {
		return nil, err
	}
	canonical, err := SignedManifest(m)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(canonical, p.Manifest) {
		return nil, errors.New("release does not match signed manifest")
	}
	return sums, nil
}

func verifyBytes(name string, b []byte, sums map[string]string) error {
	digest := sha256.Sum256(b)
	return VerifySHA256(name, hex.EncodeToString(digest[:]), sums[name])
}

func (s Source) release(ctx context.Context, m Manifest, manifest []byte) (map[string]string, *ReleaseProof, error) {
	sums, err := s.Asset(ctx, m.Version, SumsAsset)
	if err != nil {
		return nil, nil, err
	}
	if !s.enforced() {
		table, err := ParseSums(sums)
		return table, nil, err
	}
	sig, err := s.Asset(ctx, m.Version, releasesign.SignatureAsset)
	if err != nil {
		return nil, nil, err
	}
	immutable, err := s.Asset(ctx, m.Version, ManifestAsset)
	if err != nil {
		return nil, nil, err
	}
	if manifest != nil && !bytes.Equal(manifest, immutable) {
		return nil, nil, errors.New("latest differs from immutable manifest")
	}
	proof := &ReleaseProof{immutable, sums, sig}
	table, err := s.verify(proof, m)
	return table, proof, err
}
