# GSR-060 / GSR-061 · Option A v1 bootstrap

Dormant proposal for the direct install and private Homebrew paths. This adds
no release job, active pin, public source, tap content or update behavior.
The producer owns the contract and shared vector. Reconcile the vector with
this implementation before activation. The existing unsigned installer and
updater cannot establish trust for this migration.

## Producer order

In a fresh private staging directory build the four platform binaries, copy
each under both names, and stage the reviewed manifest and shim. From an
authenticated checkout run this **offline**, with bare version and the
independently protected release-signing role's public pin.

```sh
go run ./tools/releasebootstrap generate "$VERSION" "$PUBLIC_KEY_B64" "$DIST"
```

The generator reads only the four gwyn binaries, embeds their SHA-256 hashes,
version and pin in deterministic install.sh and gwyn.rb, and refuses to replace
outputs. Discard partial staging on failure. Then the separate producer runs
`releasesign` with each of `prepare`, `check`, `sign`, `verify` in order,
each followed by `DIST VERSION HEAD_SHA DAEMON_PROTOCOL MIN_SCHEMA MAX_SCHEMA`.
Prepare normalizes the manifest and rebuilds sums. Neither generated file
contains the final table digest or signature.

Exactly 14 immutable public objects under
`https://releases.gwynlith.com/releases/download/vX.Y.Z/`. SHA256SUMS has
these twelve basenames in order, each preceded by 64 lowercase SHA-256 hex
digits and two ASCII spaces and followed by LF.

```text
amux-darwin-amd64
amux-darwin-arm64
amux-linux-amd64
amux-linux-arm64
amux-release.json
gwyn-darwin-amd64
gwyn-darwin-arm64
gwyn-linux-amd64
gwyn-linux-arm64
amux.sh
install.sh
gwyn.rb
```

SHA256SUMS.sig is the raw 64-byte Ed25519 signature of those exact table
bytes. All objects are nonempty. Each binary is at most 512 MiB and aliases
must be byte-identical per target. The verifier checks both against the same
hash. Other objects are at most 1 MiB with the stricter signature size above.
The approved manifest is compact UTF-8 JSON with exactly one trailing LF,
in this order (synthetic example).

```json
{"version":"1.2.3","commit":"1234567890123456789012345678901234567890","daemonProtocol":1,"databaseMinSchema":0,"databaseMaxSchema":2}
```

No duplicate or extra keys. Version components and the three numeric fields
are canonical decimal integers from 0 through 2147483647. Protocol is positive
and minimum schema cannot exceed maximum. Bind the nonzero lowercase 40-hex
commit to the approved producer Git SHA and all fields to the reviewed build.

Only after verifying the complete immutable set and its exact listing,
advance `/releases/latest/download/amux-release.json` last by compare-and-swap
against the prior pointer generation. Abort on stale generation, rollback,
same-version replacement or any difference in bytes. This single discovery
object must equal the immutable manifest. No other latest files. Keep sources,
tap and signing material private. The publisher cannot choose the trust root.

## Independent verification on clean macOS and Linux

Obtain this verifier from an independently authenticated, reviewed private
checkout or an independently provisioned trusted executable. On a clean Mac
use trusted Command Line Tools and Go, on Linux use trusted distribution
packages for Go, /bin/sh, coreutils and CA certificates. macOS can use shasum.
Build with the repository Go toolchain from that checkout. No Go dependencies
outside the standard library are needed.

```sh
GOTOOLCHAIN=local GOPROXY=off go build -o ./releasebootstrap ./tools/releasebootstrap
```

Users without source access need the verifier through their trusted provisioning
channel. Stop if unavailable. Never pipe a download to a shell, run downloaded
verification code, evaluate Ruby to inspect a formula, or use a release-hosted
key. Comments in the outputs are informational. Obtain these inputs separately
from the protected release-signing role over an authenticated channel.

* PUBLIC_KEY_B64 is canonical padded standard base64 of the pinned raw 32-byte
  Ed25519 public key. KEY_ID is `sha256:` plus lowercase SHA-256 hex of those
  raw bytes. Check both against the independently provisioned pin.
* VERSION is the explicitly approved current bare version, and APPROVED_MANIFEST
  is a file containing the exact reviewed bytes. SUMS_HASH is the independently
  approved lowercase SHA-256 hex of the final signed table, binding even a
  same-version rebuild. Never derive these approvals from the download.
* Keep a protected high-water record of version and table hash. Require a
  newer approved version or exact repair of the recorded build. Reject an older
  approval and any changed hash at the same version. A stateless verifier
  cannot detect replay of the entire trusted approval bundle. Refresh it
  independently on clean machines and before each upgrade.

Run as the intended user in a trusted environment with a private working
directory, absolute HOME and a fresh output path. Budget for downloads of all
eight binaries and disk space for four. In each example stop on any error.

```sh
set -eu
# Optional offline check of a complete local copy, including for legacy clients.
./releasebootstrap verify "$VERSION" "$PUBLIC_KEY_B64" "$KEY_ID" "$SUMS_HASH" "$APPROVED_MANIFEST" "$DIST"
```

This offline command never executes downloaded code. For legacy unsigned
clients stop the old daemon and disable unsigned updates before migration.
Use the independently provisioned tool even for recovery. Discard unsigned
downloads and stop if a signed approved release is unavailable. Do not start
the installed binary until signed update enforcement is activated separately.

For a direct installation after activation use the following command.

```sh
set -eu
./releasebootstrap install "$VERSION" "$PUBLIC_KEY_B64" "$KEY_ID" "$SUMS_HASH" "$APPROVED_MANIFEST" "$PWD/verified-direct"
```

The client constructs immutable paths only from the approval, rejects every
redirect and ignores repository overrides. It verifies the signature, table,
manifest, pointer equality, regenerated files and payloads before invoking
/bin/sh. The installer rechecks the selected local binary, installs it at
~/.local/bin/gwyn and links amux. It leaves shell startup, shim sourcing,
daemon startup and harness adoption to the operator. Preserve the approved
record after success.

## Authenticated private tap only

The tap is empty today. After separate activation, require a reviewed tap PR
and authenticated SSH checkout of the approved private tap revision with
verified GitHub host keys. No anonymous tap, direct commit, public fallback
or automatic tap update. Use a clean trusted Homebrew installation with no
external taps or plugins. Stage independently **before any brew operation
that could load the formula**.

```sh
set -eu
./releasebootstrap stage "$VERSION" "$PUBLIC_KEY_B64" "$KEY_ID" "$SUMS_HASH" "$APPROVED_MANIFEST" "$PWD/verified-brew"
tap="$(brew --repository)/Library/Taps/gwynlith/homebrew-tap"
git clone --no-checkout git@github.com:gwynlith/homebrew-tap.git "$tap"
git -C "$tap" checkout --detach "$APPROVED_TAP_SHA"
test "$(git -C "$tap" rev-parse HEAD)" = "$APPROVED_TAP_SHA"
test ! -L "$tap/Formula/gwyn.rb"
cmp "$PWD/verified-brew/gwyn.rb" "$tap/Formula/gwyn.rb"
```

Use the separately authenticated full tap commit ID. Require a clean,
reviewed tree and keep it private and unchanged. **Disconnect network access**
before the next block. Homebrew can otherwise follow redirects or consult
mirrors. Use a prepared offline Homebrew environment, native 64-bit CPU,
and seed its cache with the already verified binary. Abort on cache misses
or unresolved dependencies. Never retry online.

```sh
set -eu
export HOMEBREW_NO_AUTO_UPDATE=1 HOMEBREW_NO_ANALYTICS=1
case "$(uname -s)-$(uname -m)" in
  Darwin-arm64) target=darwin-arm64 ;;
  Darwin-x86_64) target=darwin-amd64 ;;
  Linux-aarch64|Linux-arm64) target=linux-arm64 ;;
  Linux-x86_64) target=linux-amd64 ;;
  *) exit 1 ;;
esac
formula=gwynlith/tap/gwyn
cache=$(brew --cache --build-from-source "$formula")
mkdir -p "$(dirname "$cache")"
test ! -e "$cache" && test ! -L "$cache" || exit 1
cp "$PWD/verified-brew/gwyn-$target" "$cache"
brew install --build-from-source "$formula"
```

## Gates and recovery

Run `go test -race ./tools/releasebootstrap` offline with disposable keys.
Before rollout require producer vector agreement, independently authenticated
approvals, signed-only clients and review of the offline Homebrew cache flow.
After separate activation check the exact 14 immutable objects, pointer CAS
and byte equality, no redirects, clean Mac/Linux installs and authenticated
offline tap installs on both architectures. Check installed hashes and aliases,
anonymous tap denial, and rejection without execution for changed approvals,
replays, redirected requests and corrupted downloads on disposable copies.

No automatic key rotation. A separately reviewed transition build signed by
the old key embeds the new pin. Prove adoption before switching producer keys.
On compromise freeze publication and updates and independently rebootstrap.
