package selfupdate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"

	"amux/internal/buildinfo"
	"amux/internal/releasesign"
)

const SignedOrigin = "https://releases.gwynlith.com"
const MaxSmallAsset = 1 << 20
const MaxBinaryAsset = 512 << 20

// CoveredAssets defines the wire order of Option A v1.
func CoveredAssets() []string {
	return []string{
		"amux-darwin-amd64", "amux-darwin-arm64", "amux-linux-amd64", "amux-linux-arm64",
		ManifestAsset,
		"gwyn-darwin-amd64", "gwyn-darwin-arm64", "gwyn-linux-amd64", "gwyn-linux-arm64",
		ShimAsset, "install.sh", "gwyn.rb",
	}
}

func IsBinary(name string) bool {
	return strings.HasPrefix(name, "gwyn-") || (strings.HasPrefix(name, "amux-") && name != ManifestAsset)
}

var commitPattern = regexp.MustCompile("^[0-9a-f]{40}$")

func signedVersion(version string) bool {
	v, err := ParseVersion(version)
	return buildinfo.IsRelease(version) && err == nil && v.Major <= math.MaxInt32 && v.Minor <= math.MaxInt32 && v.Patch <= math.MaxInt32
}

// SignedManifest returns the sole accepted serialization, including its LF.
func SignedManifest(m Manifest) ([]byte, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	if !signedVersion(m.Version) || !commitPattern.MatchString(m.Commit) || m.Commit == strings.Repeat("0", 40) ||
		m.DaemonProtocol > math.MaxInt32 || m.DatabaseMaxSchema > math.MaxInt32 {
		return nil, fmt.Errorf("invalid signed release identity or contracts")
	}
	b, err := json.Marshal(m)
	return append(b, '\n'), err
}

func SignedSums(b []byte) (map[string]string, error) {
	sums, err := ParseSums(b)
	if err != nil {
		return nil, err
	}
	var canonical bytes.Buffer
	for _, name := range CoveredAssets() {
		digest := sums[name]
		if digest == "" {
			return nil, fmt.Errorf("missing checksum for %s", name)
		}
		if strings.HasPrefix(name, "gwyn-") && digest != sums["amux-"+strings.TrimPrefix(name, "gwyn-")] {
			return nil, fmt.Errorf("binary alias mismatch for %s", name)
		}
		fmt.Fprintf(&canonical, "%s  %s\n", digest, name)
	}
	if !bytes.Equal(b, canonical.Bytes()) {
		return nil, fmt.Errorf("noncanonical signed checksum table")
	}
	return sums, nil
}

func validSignedURL(raw string) bool {
	if raw == SignedOrigin+"/releases/latest/download/"+ManifestAsset {
		return true
	}
	rest, ok := strings.CutPrefix(raw, SignedOrigin+"/releases/download/v")
	if !ok {
		return false
	}
	version, name, ok := strings.Cut(rest, "/")
	return ok && signedVersion(version) && (name == SumsAsset || name == releasesign.SignatureAsset || slices.Contains(CoveredAssets(), name))
}
