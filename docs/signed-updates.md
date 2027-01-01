# GSR-060 / GSR-061 signed distribution and bridge

**Inactive.** Merging this change leaves the GitHub release workflow, unsigned
clients, installer, mirror overrides and Makefile outputs unchanged. The
[template](workflows/signed-release.yml) lives outside Actions, has empty
approval inputs and stops at a verified signature. It cannot publish. Hold
activation until signing decision `d-uuktsjgeyi`, protected custody, independent
bootstrap and isolated publisher reviews, rehearsal and bridge approval are
complete. Never use the test key for a release.

## Option A v1 wire contract

The sole origin is `https://releases.gwynlith.com`. Require HTTPS, exact
host and paths, no redirects (including same-origin), no query or fragment,
no credentials and no environment overrides. Enforcing clients ignore both
`GWYN_UPDATE_REPO_URL` and `AMUX_UPDATE_REPO_URL`. Public reads expose only
release artifacts. Keep source private after transfer and the private tap
authenticated. Never publish GitHub source releases after transfer.

Each immutable `/releases/download/vX.Y.Z/<asset>` set has exactly 14 regular
files. The first 12 appear in this exact order in `SHA256SUMS`.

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

Each row has 64 lowercase SHA-256 hex digits, two ASCII spaces, the basename
and one LF. No headers, blank lines or self-entries. Object 13 is this table.
Object 14 is `SHA256SUMS.sig`, the raw 64-byte Ed25519 signature of the exact
table bytes. Require nonempty files, binaries at most 512 MiB each and other
objects at most 1 MiB. Each gwyn binary must be byte-identical to its amux
counterpart. Reject missing, unexpected or linked entries.

The manifest is compact UTF-8 JSON with precisely these fields in order and
one trailing LF. Reject duplicate keys, escapes that change the canonical
encoding, whitespace variants and extra data.

```json
{"version":"0.1.42","commit":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","daemonProtocol":2,"databaseMinSchema":1,"databaseMaxSchema":3}
```

Bind the bare version to the approved version and its v-prefixed path, commit
to the approved nonzero 40-character lowercase hex producer Git SHA, and
the three integers to the reviewed build's protocol and schema bounds.
Version components and integers use unsigned canonical decimal 0 through
2147483647 without leading zeros. Protocol must be positive and min ≤ max.

Only `/releases/latest/download/amux-release.json` is mutable. Parse its
untrusted version solely to locate the immutable release. Fetch the immutable
manifest, table and signature, verify the signature with the embedded pin,
check the exact table and manifest hash, require canonical metadata and
byte equality to discovery before using it. Fail closed on a pointer race.
Clients verify selected payloads before use and recheck saved proofs on
restart. Only install strictly newer versions, even with force. A signature
alone cannot detect a stale latest pointer or prove producer provenance.

## Offline producer and verifier

Build `go build -o releasesign ./internal/releasesign/cmd` from independently
reviewed source. The protected release-signing role supplies the approved
standard base64 encoding of the raw 32-byte Ed25519 public key and key ID
`sha256:<lowercase SHA256 hex of raw key>` through an independent channel.
Never take the pin from the publisher, artifact bucket or discovery. Review
the embedded PublicKey and Enforce constants separately. Keep the seed off
the command line and out of source, logs, build jobs and publisher access.
The offline keygen helper creates a new mode 0600 seed file. Provisioning
and custody remain undecided.

After the independent bootstrap PR lands, the trusted producer builds both
binary names for all four targets with the reviewed release build. Start
with the Makefile output including its legacy table. In a private quiescent
directory, after independently approving all inputs, use this sequence.

```bash
set -euo pipefail
DIST=dist
./releasesign pin "$PUBLIC_KEY_B64" "$KEY_ID"
go run ./tools/releasebootstrap generate "$VERSION" "$PUBLIC_KEY_B64" "$DIST"
args=("$DIST" "$VERSION" "$HEAD_SHA" "$DAEMON_PROTOCOL" "$MIN_SCHEMA" "$MAX_SCHEMA")
./releasesign prepare "${args[@]}"
./releasesign check "${args[@]}"
```

Only prepare converts the actual two-space indented `version --manifest`
output plus LF to canonical bytes and regenerates the table. Check and sign
require exactly 13 canonical inputs. In the separate signing environment
rebuild the trusted tool, confirm the pin and approved inputs independently,
review the producer revision, workflow revision and artifact identity even on
reruns, then run `releasesign sign "${args[@]}"` with the base64 seed on
protected stdin. Only the detached signature leaves that job. Independently
run `releasesign verify "${args[@]}"` over the 14 assembled objects before
any handoff. The verifier checks bytes and approved metadata. Build review
and provenance must establish which source actually produced the executables.
No downloaded script, formula or binary runs during verification.

Run `GOPROXY=off go test -race ./internal/releasesign/... ./internal/selfupdate`
with dependencies cached. The [synthetic vector](testdata/option-a-v1.json)
contains exact UTF-8 asset and table strings including LF, standard base64
public key and signature, and key ID. Its public test seed is SHA-256 of the
ASCII string `GSR-060/061 Option A v1 PUBLIC TEST ONLY` without LF. Tests use
inert payloads, reproduce the signature and reject tampering. They do not
exercise the pending generator or publication integration.

## Bridge before privacy cutover

1. Inventory supported existing releases, both names, platforms, automatic
   and manual installs, staged restarts, disabled auto-update, offline users,
   old installer links and tap users. Record owners, support window, outreach,
   migration evidence and hold criteria. Recheck actual GitHub latest and
   tags immediately before planning. The observed baseline was v0.1.397 at
   eb8f7937b. The legacy workflow emits unsigned releases on green master
   pushes using first-parent count. **Separately review and freeze or replace
   that publication before or at the bridge**, drain queued runs and reruns,
   and prove another green merge cannot supersede the bridge or diverge tags.
2. Rehearse in isolated fixtures first. Build a strictly newer compatible
   bridge embedding the independently checked pin and enforcing origin.
   Exercise old → bridge → newer signed build for every supported cohort,
   checking protocol/schema gates, daemon restart, CLI aliases, shim,
   pending stages and offline recovery. Reject modified manifests, aliases,
   signatures, installer and formula, redirects, missing objects, replay,
   conflicting writers and partial uploads. Preserve evidence of failure
   before replacement and of successful recovery. Hold for any unsupported
   path until a separately verified reinstall is available.
3. Only after separate activation approval, the isolated publisher must
   create immutable objects without overwrite, list the exact set, read
   back all 14 and verify against the approved identity and pin. Advance
   discovery **last** by generation compare-and-swap against the verified
   prior pointer. Require a strictly newer version. On a lost race, failed
   readback or conflicting identity, stop and investigate. Never downgrade,
   reuse a version or substitute bytes. Retry an existing set only after
   proving complete identity. Recover with a higher signed fix.
4. While the legacy repository is still public, serve that same bridge to
   supported legacy clients at their existing release paths through the
   separately reviewed bridge process. Keep both channels available during
   overlap. Record tag target, producer SHA, canonical manifest, exact table,
   signature and per-object digest equality across channels for the same
   version. Verify both latest manifests resolve to those bytes. Do not rely
   on a transfer redirect or silently redirect clients to another host.
   Legacy updaters still trust unsigned GitHub delivery and checksums on
   this first hop. A signature alongside them cannot retrofit authentication.
5. Offer independent bootstrap before cutover and keep it available after.
   Obtain a trusted verifier, pin and approved release identity out of band.
   Download the exact immutable set as data without redirects and run pin
   and verify as above. Only then install verified bytes. Check the private
   tap formula against verified gwyn.rb **before** Homebrew evaluates it.
   Never pipe a download to a shell. Stale clients that miss overlap may
   lose automatic updates entirely. Discard unsigned stages and re-fetch
   verified releases. Communicate manual recovery directly to those users.
6. Hold privacy transfer until adoption evidence covers supported clients,
   fallback has been rehearsed, and maintainers sign off on remaining risks.
   After separately authorized activation, check anonymous HTTPS readback,
   no redirects, exact object and pointer identity, old-client migration,
   enforced next update, private tap auth and denied anonymous source access.
   Confirm legacy publication stays frozen. Record results before proceeding.

No automatic key rotation. For planned rotation, review an old-key-signed
transition build embedding the new pin and prove adoption before switching
the producer. If compromise is suspected, freeze publication and updates,
revoke access, investigate and rebootstrap independently with a fresh trust
anchor. Never trust an old-key transition after compromise.
