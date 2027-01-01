#!/usr/bin/env bash
# Used only by the inactive signed release template. Never execute artifacts.
set -euo pipefail
cd dist
assets=(amux-{darwin,linux}-{amd64,arm64} amux-release.json
        gwyn-{darwin,linux}-{amd64,arm64} amux.sh)
case "$1" in
  check) ;;
  publish) "$RUNNER_TEMP/releasesign" verify . ;;
  *) exit 2 ;;
esac

# Recompute a closed list in Makefile order. Never interpret paths from
# an untrusted checksum table, even before signing.
for file in "${assets[@]}" SHA256SUMS; do
  [[ -f "$file" && ! -L "$file" ]]
done
shasum -a 256 "${assets[@]}" | cmp - SHA256SUMS
jq -e --arg version "$VERSION" --arg sha "$HEAD_SHA" \
  '.version == $version and .commit == $sha' amux-release.json >/dev/null
[[ "$1" == publish ]] || exit 0

latest=true
current=$(gh release view --repo "$GITHUB_REPOSITORY" --json tagName -q .tagName 2>/dev/null || true)
if [[ -n "$current" ]]; then
  newest=$(printf '%s\n%s\n' "${current#v}" "$VERSION" | sort -V | tail -n 1)
  if [[ "$newest" != "$VERSION" ]]; then latest=false; fi
fi
gh release create "v$VERSION" "${assets[@]}" SHA256SUMS SHA256SUMS.sig \
  --repo "$GITHUB_REPOSITORY" --target "$HEAD_SHA" --title "Gwyn $VERSION" \
  --notes "Gwyn $VERSION — built from $HEAD_SHA. See docs/versioning.md for update instructions." \
  --latest="$latest"
