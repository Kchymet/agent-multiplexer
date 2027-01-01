package selfupdate

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
)

func TestSignedProfile(t *testing.T) {
	m := Manifest{"2147483647.0.1", strings.Repeat("b", 40), 1, 0, 2147483647}
	raw, err := SignedManifest(m)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Manifest{
		{"01.0.1", m.Commit, 1, 0, 0}, {"2147483648.0.1", m.Commit, 1, 0, 0},
		{m.Version, strings.Repeat("0", 40), 1, 0, 0}, {m.Version, strings.ToUpper(m.Commit), 1, 0, 0},
		{m.Version, "", 1, 0, 0}, {m.Version, m.Commit, 0, 0, 0}, {m.Version, m.Commit, 1, 2, 1},
		{m.Version, m.Commit, 1, -1, 1}, {m.Version, m.Commit, 2147483648, 0, 1}, {m.Version, m.Commit, 1, 0, 2147483648},
	} {
		if _, err := SignedManifest(bad); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	s := Source{requiredKey: base64.StdEncoding.EncodeToString(pub)}
	table := func(manifest string) string {
		var b strings.Builder
		for _, name := range CoveredAssets() {
			data := strings.Replace(name, "gwyn-", "amux-", 1)
			if name == ManifestAsset {
				data = manifest
			}
			fmt.Fprintf(&b, "%x  %s\n", sha256.Sum256([]byte(data)), name)
		}
		return b.String()
	}
	verify := func(manifest, sums string) error {
		p := &ReleaseProof{[]byte(manifest), []byte(sums), ed25519.Sign(priv, []byte(sums))}
		_, err := s.verify(p, m)
		return err
	}
	good := string(raw)
	sums := table(good)
	if err := verify(good, sums); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{strings.TrimSpace(good), " " + good, strings.Replace(good, "{", `{"extra":0,`, 1), strings.Replace(good, "{", `{"daemonProtocol":1,`, 1), strings.Replace(good, "1,", "1.0,", 1)} {
		if err := verify(bad, table(bad)); err == nil {
			t.Fatal("accepted signed malformed manifest", bad)
		}
	}
	rows := strings.SplitAfter(sums, "\n")
	for _, bad := range []string{
		strings.Join(rows[1:], ""), sums + rows[0], sums + "\n", strings.TrimSpace(sums),
		strings.ReplaceAll(sums, "\n", "\r\n"), strings.Replace(sums, "  ", " *", 1),
		strings.ToUpper(sums[:64]) + sums[64:], rows[1] + rows[0] + strings.Join(rows[2:], ""),
		strings.Replace(sums, rows[5], rows[1][:64]+rows[5][64:], 1),
		strings.Replace(sums, "install.sh", "../install.sh", 1),
	} {
		if err := verify(good, bad); err == nil {
			t.Fatal("accepted malformed signed table", bad)
		}
	}
}
