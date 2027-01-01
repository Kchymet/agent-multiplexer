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

The [workflow template](workflows/signed-release.yml) is inactive. Test its
shell steps offline with `go test ./internal/releasesign/cmd -run TestSignedWorkflow`.
The test uses a disposable key and a local stand-in for the GitHub CLI.

Provision the base64 seed as the `RELEASE_SIGNING_KEY` environment secret
in the protected `release-signing` environment. Restrict access to approved
releases from master. Independently confirm the public key. In a separate
reviewed change set `PublicKey` in `internal/releasesign/sign.go` and replace
`.github/workflows/release.yml` with the reviewed template. Leave `Enforce`
false for this stage. Review the workflow revision and the triggering build
commit before approving a signing job, including any reruns.

The build job has read access and uploads eleven named files. The isolated
signing job builds its tool from the workflow revision with caches disabled.
It checks the version, commit and exact checksum table without running
downloaded code. Only the signing step receives the secret. The tool checks
the key pair before writing the detached binary `SHA256SUMS.sig`. A missing
or mismatched key blocks publication. Only the signature leaves this job
as an artifact. The publish job independently verifies the signature and
all ten covered files before uploading those files, the table and signature.
Only this job has contents write access.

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
