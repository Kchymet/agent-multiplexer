package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

var targets = []string{"darwin-amd64", "darwin-arm64", "linux-amd64", "linux-arm64"}

func digest(r io.Reader, limit int64) (string, error) {
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(r, limit+1))
	if err != nil {
		return "", err
	}
	if n == 0 || n > limit {
		return "", fmt.Errorf("invalid asset length %d", n)
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func binaryHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return digest(f, binaryLimit)
}

// Generate before signing. Neither output depends on the final table.
func generate(version, pin, dir string) error {
	hashes := map[string]string{}
	for _, t := range targets {
		h, err := binaryHash(filepath.Join(dir, "gwyn-"+t))
		if err != nil {
			return err
		}
		hashes["gwyn-"+t] = h
	}
	for name, data := range render(version, pin, hashes) {
		if err := writeNew(filepath.Join(dir, name), bytes.NewReader(data), small); err != nil {
			return err
		}
	}
	return nil
}

func render(version, pin string, h map[string]string) map[string][]byte {
	header := fmt.Sprintf("# Gwyn %s | Ed25519 %s\n# Use only after independent release verification.\n", version, pin)
	script := "#!/bin/sh\n" + header + fmt.Sprintf(`set -eu
cd -P "$(dirname "$0")"
case "$(uname -s)-$(uname -m)" in
  Darwin-x86_64) asset=gwyn-darwin-amd64; want=%s ;;
  Darwin-arm64) asset=gwyn-darwin-arm64; want=%s ;;
  Linux-x86_64) asset=gwyn-linux-amd64; want=%s ;;
  Linux-aarch64|Linux-arm64) asset=gwyn-linux-arm64; want=%s ;;
  *) echo "Unsupported platform" >&2; exit 1 ;;
esac
: "${HOME:?missing home}"
dest="$HOME/.local/bin"
mkdir -p "$dest"
tmp=$(mktemp -d "$dest/.gwyn.XXXXXXXX")
trap 'rm -rf "$tmp"' EXIT
cp "$asset" "$tmp/gwyn"
if command -v sha256sum >/dev/null; then
  sum=$(sha256sum < "$tmp/gwyn")
else
  sum=$(shasum -a 256 < "$tmp/gwyn")
fi
[ "${sum%%%% *}" = "$want" ] || exit 1
chmod 755 "$tmp/gwyn"
ln -s gwyn "$tmp/amux"
[ ! -d "$dest/gwyn" ] && [ ! -d "$dest/amux" ] || exit 1
mv -f "$tmp/gwyn" "$dest/gwyn"
mv -f "$tmp/amux" "$dest/amux"
`, h["gwyn-darwin-amd64"], h["gwyn-darwin-arm64"], h["gwyn-linux-amd64"], h["gwyn-linux-arm64"])
	var rb bytes.Buffer
	fmt.Fprintf(&rb, `%sclass Gwyn < Formula
  desc "Gwyn agent multiplexer"
  homepage "https://gwynlith.com"
  version "%s"
`, header, version)
	for _, platform := range []struct{ os, block string }{{"darwin", "macos"}, {"linux", "linux"}} {
		fmt.Fprintf(&rb, "\n  on_%s do\n", platform.block)
		for _, cpu := range []struct{ arch, block string }{{"amd64", "intel"}, {"arm64", "arm"}} {
			name := "gwyn-" + platform.os + "-" + cpu.arch
			fmt.Fprintf(&rb, `    on_%s do
      url "%s/%s"
      sha256 "%s"
    end
`, cpu.block, base+version, name, h[name])
		}
		rb.WriteString("  end\n")
	}
	rb.WriteString(`
  def install
    bin.install File.basename(stable.url) => "gwyn"
    chmod 0755, bin/"gwyn"
    bin.install_symlink "gwyn" => "amux"
  end
end
`)
	return map[string][]byte{"install.sh": []byte(script), "gwyn.rb": rb.Bytes()}
}
