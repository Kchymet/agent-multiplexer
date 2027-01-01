# GSR-061 Option A — offline producer rehearsal

This is a manual test. It changes no workflow, repository settings or consumer.
The current owner is Kchymet. The future Go module name is
`github.com/gwynlith/agent-multiplexer/harnessproto`. A module name alone
says nothing about repository ownership or access.

## Reviewed inputs

* Producer master `eb8f7937b9157686b5e66f7073d908a2f5899f0b` has root
  `module amux`, a v0.0.0 requirement and local replacement. Its latest
  protocol change is #371. The legacy nested name is
  `github.com/kchymet/agent-multiplexer/harnessproto`.
* Harness `ee5a42ce4a3c751fe97870583e723a5264af9ea8` uses
  `v0.2.1-0.20261127200350-f60f0d5c6a90` at
  `f60f0d5c6a90cea525edc572245737721d9dc0c7`.
  Harness #324 (GSR-027) head `d6634f396035fe543e0f65443b7512337d190253`
  changes backend and ci/e2e/provider to legacy
  `v0.2.1-0.20261231225528-0f652b4700bd` at
  `0f652b4700bd29ce59a7a703718321b0b456481a`.
* Both e2e-provider workflows separately check out the host from
  `kchymet/agent-multiplexer` at `cb6b7b281bd9c6d3880c695054b7dd1ddc51f199`.
  Preserve that SHA unless the host reviewer approves a separate delta.
  The commented token example provides no evidence of private access.

## Reproduce the synthetic vector

Run at this PR revision from the producer root with Bash, Git, Perl, Python 3,
a local Go toolchain (measured with go1.27.3 darwin/arm64), both historical
tags and a trusted local Go download cache containing the public root
dependencies matching go.sum. Use an absolute path without URL metacharacters.
Missing artifacts fail closed. No downloads from public services are needed.

```sh
scripts/rehearse-private-module.sh /absolute/path/to/pkg/mod/cache/download
```

The script archives committed HEAD, rewrites only in scratch space, tests the
nested module, builds the root and tests license handling. It imports the two
existing tags via local bundle. The synthetic Git tree contains only the
rewritten harnessproto directory and root LICENSE. Recreate it with the
script's exact Git identity, message and timestamp. The parent is the peeled
`harnessproto/v0.2.0` commit `99f1a71cf65d6004bf132773c7d17a30e591c910`
(tag object `480ebad0696c4f8370919ea7cf5676e78ee103b9`), descended from
`harnessproto/v0.1.0` at `d2fe93e070b32fc217207bc0341f7b0d4ed72715`
(tag object `32568bae31a59a2885b58e9d7b1bffe2032a0f70`).

**Synthetic only. Never pin this in production.** Go resolved full fixture
commit `89f463b5373c94fb29988038a84c335475a6ecd2` at
`2026-12-31T23:00:00Z` to `v0.2.1-0.20261231230000-89f463b5373c`.
The native .info Origin records git, URL
`https://github.com/gwynlith/agent-multiplexer`, Subdir `harnessproto`
and that full hash. Git rewrites the URL to a local file transport.
The following are native cache files under the future module's
`@v/v0.2.1-0.20261231230000-89f463b5373c` stem.

| Suffix | Bytes | SHA-256 with measured toolchain |
| --- | ---: | --- |
| .info | 231 | `0a818b8781a302d1eecfe652097a3c9798df0915c9dbbafbae1b973a79fe97ad` |
| .mod | 521 | `6cf12386025abfeb23f98bafc7db6a9d572ccd5aadead109fd284e14df4b8ac2` |
| .zip | 95071 | `2b5316060bf08421270bc77701a27897f10a1e2418390b348aa327d3e8591fae` |

* Sum is `h1:okaIM70DnAH9NEx9Kj/1G+UDUqCh/lxHZmQP2TjcO9w=`.
* GoModSum is `h1:fDEALLoVyVyuAVf2vxC9F3BzOGpWw6ZEGFrfqFopuRU=`.

The script independently hashes the sorted ZIP entries including the
module@version/ prefix and inherited LICENSE, and separately hashes go.mod.
It verifies both consumer sum lines, absence of replacement and a readonly
build with the checkout mapping removed. Raw compression and metadata can
vary by toolchain. Compare the canonical Go identities across implementations.

## Separate reviewed cutover gates

1. Reinventory all pins with the consumer owner and coordinate a protected
   transition window. Preserve legacy resolution for #324 until migrated.
   Block transfer if old builds or rollback would lose access. In one producer
   change rewrite the nested declaration, every import including tests,
   first-party checks and notices, root requirement and local replace as in
   the script. Keep `module amux`. Tidy both modules and review all sums.
   The local replace contributes no root sum and the stdlib-only nested
   module currently needs none. Run both suites and notices-check.
2. Before transfer, obtain the **exact final approved commit** containing that
   change under the current owner. A squash or other rewrite requires a fresh
   derivation. Seal a complete local Git mirror with that reachable commit,
   full history and reviewed refs. Verify integrity, the tag objects and
   peeled ancestry above and check for intervening nested tags. Record the
   tree, commit time, module declaration and LICENSE. Stop on drift.
3. Independently repeat the script's isolated acquisition against that
   read-only mirror, substituting its path and full approved SHA for the
   fixture and omitting fixture creation and synthetic time/version assertions.
   Use clean caches, no workspace, credentials or network, file-only Git,
   exact repository URL mapping, GOPROXY=off and the scoped private settings.
   Run `go mod download -json "$mod@$sha"` and record Go's returned Version,
   Origin.Hash, Time, Sum and GoModSum plus native artifacts. Verify against
   the detached tree as above. Never construct a version by hand, use a
   moving ref or create a tag. Supply that record to the consumer reviewer.
4. After separately authorized transfer, repeat in a trusted clean job against
   the new owner directly with no rewrite. Restrict workflow permissions to
   contents read. Use a short-lived read-only installation token restricted
   to the producer for cross-repo checkout only, disable persisted credentials
   and pin checkout actions and source by reviewed full SHA. For direct Go
   acquisition scope authentication to the exact Git repository in that step,
   use GOPROXY=direct, GOPRIVATE/GONOPROXY/GONOSUMDB limited to
   `github.com/gwynlith/agent-multiplexer` and restrict GOVCS to Git there.
   Keep public checksum verification enabled. Never expose secrets to fork
   code, global config, logs, caches or later build steps. Verify detached
   HEAD for the independent host checkout. Require matching canonical
   identities and both hashes before release. Fail closed on mismatch.
5. The consumer owner separately reviews one atomic switch of imports,
   requirements, both sums in each module and CI checkout source/auth.
   Require clean readonly builds without consumer replaces, tidy and verify,
   protocol goldens, provider E2E, denied unauthenticated access and no public
   lookups for the private path. Keep activation blocked until these live
   checks pass. On failure hold rollout and restore the reviewed legacy
   set together while legacy access is still available.
