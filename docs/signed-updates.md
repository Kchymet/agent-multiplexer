# Rolling out signed updates

The default build still accepts unsigned releases and mirror overrides.
Publication requires no new asset or secret. This stage adds tooling and
verification code only. The shell installer and existing clients retain their
current trust model. Bootstrap an enforcing client from a trusted build.

## Provision offline

Build the tool from reviewed source with `go build -o releasesign ./internal/releasesign/cmd`.
On an offline machine with a private directory outside the checkout, run
`./releasesign keygen /secure/offline/release.seed`. It creates a new mode
0600 file and prints only the base64 Ed25519 public key. Back up the seed
securely. Never put the seed in source, logs, arguments or release assets.

## Publish signatures first

Before enabling enforcement, provision the seed in a protected release
environment with approval and branch restrictions. Independently confirm
the public key. In a reviewed change set `PublicKey` in
`internal/releasesign/sign.go` and integrate signing into
`.github/workflows/release.yml`. Leave `Enforce` false for this stage.

Use a trusted signer built from reviewed source, isolated from untrusted
build steps. After checking the manifest version and checksums, sign the
exact checked table for each new release. Supply the seed on stdin only
to the signing process. With a protected mounted file the commands are

```sh
set -eu
releasesign sign dist < /protected/release.seed
releasesign verify dist
```

The signer checks the key pair before writing the detached binary
`SHA256SUMS.sig`. Require success before publishing. Upload the signature
alongside the unchanged assets via the existing `dist/*` upload.
A missing or mismatched key must block publication once signing is enabled.

## Verify and enforce

On an isolated copy of the published assets, use the independently built
verifier containing the reviewed public key. Run `releasesign verify dist`
then `(cd dist && sha256sum -c SHA256SUMS)`. Check coverage of
`amux-release.json`, both binary names on every platform and `amux.sh`.
No downloaded code needs to run. Confirm a modified table and a missing
signature both fail verification on disposable copies.

Only after confirming signed publication, switch `Enforce` to true in a
reviewed build change. Adapt any unsigned HTTP test fixtures to the signed
TLS test setup before changing the default. Keep signing all later releases,
including fixes and rollbacks. An enforcing client ignores both
`GWYN_UPDATE_REPO_URL` and `AMUX_UPDATE_REPO_URL`, requires HTTPS through
redirects and authenticates release metadata before installation decisions.
It rechecks saved stages offline. Refetch a legacy unsigned stage with a
signed release before restarting. There is no runtime switch to accept
unsigned releases. Signatures alone do not establish freshness.
