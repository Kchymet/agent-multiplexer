# Native GitHub stacks in amux

Use independent PRs for independent changes. For dependent changes, keep one
PR per coherent layer and batch pushes. The [shared instructions](../internal/skills/stack.md)
ship in both workspace guides and the create-pr and babysit-pr skills.

## Setup and diagnosis

On the host, use Git >= 2.36 and GitHub CLI >= 2.90, authenticate with
`gh auth login`, run `gh extension install github/gh-stack` and reopen panes.
Use `gh extension upgrade stack` for an older installation. Check `amux doctor`
on the host and `gh stack --help` inside the session. Doctor uses the daemon's tracked
inventory. For GitHub.com it reads `GET /repos/OWNER/REPO/stacks?per_page=1`.
An empty list still means enabled. On 404 it checks PR read access before
reporting disabled. Other hosts, missing inventory, timeouts, inaccessible
repos and ambiguous API failures are unknown. Resolve access before stacking.
Exit 9 means disabled. Stop and raise to the maintainer to enable stacked PRs.
There is no manual fallback.

## Coordinate writers

For isolated members, each private `.amux/git/<hash>.git/worktrees/checkout`
has independent tracking state. A local lock cannot serialize peers. Record
repo, stack number, order, member, PR number, base and head names, published
SHA, operator, draft state, diff verification, checks and review status in
`COORDINATION.md`. Dispatch children only once the predecessor is fetchable.
Each member pushes its own branch and opens a draft against the landing branch
with `gh pr create --draft --head "$HEAD" --base "$LANDING"` plus title and body.
Keep every isolated layer draft until linked. Let link set the chain.
The checkoutless coordinator or one delegate outside Git verifies the existing
PR numbers and links the complete ordered chain with e.g.
`GH_REPO=owner/repo gh stack link --base main 41 42`. Substitute the actual
landing branch. Use PR numbers only. Branch arguments can automatically push branches and
create PRs. Link can fix bases and add members. Verify every head, base and
intended layer diff after linking before marking any PR ready.
Linking neither proves local history nor removes members. Check for partial changes.

For one owner assigned the whole stack, use named branches under the owner's
[watched branch prefix](pr-watch.md#ownership). Run
`gh stack init --base "$LANDING" "$BOTTOM"`, commit, then `gh stack add "$NEXT"`
and commit each additional layer. Check existing branches before adoption.
Plain `gh stack submit` opens an editor in a TTY. Use
`gh stack submit --auto` to create drafts. Avoid `--open` and inspect generated PRs.
Use non-TTY input and output for automation. NEVER use TTY-only
`gh stack modify` or `gh stack switch`. Never eval `--print-path` output.

## After a lower PR changes or merges

1. Pause all writers. Record every local tip, remote head, base and merge
   result. Preserve uncommitted files and unpublished commits separately.
   Require clean worktrees and acknowledged published heads before any cascade.
2. One operator imports the native stack using `gh stack checkout <stack-number|pr>`.
   This discovers the remote stack and fetches missing branches even without
   a local catalog. Check the selected branch. Compare `gh stack view --json` with GitHub.
   For local changes `gh stack rebase` replays layers locally. Inspect the
   result before publishing. After a bottom merge GitHub rebases surviving
   branches and changes the next base. Inspect that result before running
   `gh stack sync`. It uses automatic `--onto` for merged parents and can
   push all active branches atomically with leases. Use
   `gh stack sync --accept-base-change` or `gh stack rebase --accept-base-change`
   only after verifying the new base and every removed commit when the old
   base did **not** merge. Never force-push, hand-retarget or disable atomicity.
3. Even exit 0 can mean divergence with no push. Compare local JSON to
   `gh api "repos/$REPO/stacks/$STACK"` and, for each survivor, inspect
   `gh pr view "$N" -R "$REPO" --json state,isDraft,baseRefName,headRefName,headRefOid,mergeable,statusCheckRollup,reviewDecision`,
   `gh pr diff "$N" -R "$REPO"` and `gh pr checks "$N" -R "$REPO"`.
   Verify ordered membership, fetched ancestry and only the intended changes.
   Stop and raise on drift. A checkoutless coordinator gets local evidence
   from the operator.
4. Before editing again, each owner fetches and compares its branch to the
   recorded pre-rewrite published SHA and new verified remote SHA. Require
   empty `git status --porcelain`, no operation in progress and no unique
   local work. Preserve a recovery ref at the old tip. Only then realign the
   assigned branch to the verified replacement (e.g. `git reset --keep "$NEW"`).
   If any check fails, preserve the checkout and raise. Never push a stale tip.
5. Keep member-base PRs draft until natively retargeted and verified. Mark
   the landing-base PR ready with `gh pr ready <n>` once complete and green.
   Keep babysitting. Maintainers alone merge bottom-up through the chosen PR.
   The operation is all-or-nothing, subject to base protections, reviews,
   CI and queues. Ejection affects higher layers as well. NEVER run
   `gh stack merge` or enable auto-merge.

## Recover without guessing

Exit 3 during a paused stack rebase requires resolving conflicts, staging and
`gh stack rebase --continue`. On 7 inspect the existing operation. On 8 check the lock owner. Retry at most twice
with backoff (2s then 4s) if no writer is active and heads are unchanged.
Escalate a persistent lock. On 6 raise the ambiguous stack IDs. Never
break a lock. A sync conflict normally rolls back. Verify refs instead of
assuming a rebase is still active.

With v0.3.0 a successful link of existing PRs can precede either failure below.
Stop all writers, preserve files and refs, and inspect `git status` and reflogs.
Use `gh stack rebase --abort` only for a confirmed active stack rebase after
preserving work. Verify restoration against saved tips.

- **Already merged trunk commits replay.** The owner compares the merged
  parent's recorded PR head and merge commit to the landing tip, checks
  `git merge-base --is-ancestor "$MERGE_COMMIT" "$LANDING_TIP"` and compares
  the intended child patch with the surviving PR diff. A squash changes SHAs.
  Stop on duplicate or unrelated changes.
- **Unknown previous base on an independently cut branch.** Recover the
  original fork from a saved ref or reflog. Validate its ancestry against the
  old child tip and use `git range-diff OLD_BASE..OLD_HEAD NEW_BASE..NEW_HEAD`
  only with known endpoints. A current PR base name alone proves no cutoff.

Raise both cases with stack/PR numbers, saved and observed SHAs, ancestry,
diffs, checks and errors. Keep the stack paused for the maintainer. Never guess cutoffs, retry a
failed replay, operate on history manually or force-push.

See GitHub's [CLI reference](https://docs.github.com/en/pull-requests/reference/stacked-prs-cli-commands),
[creating](https://docs.github.com/en/pull-requests/how-tos/create-pull-requests/creating-stacked-pull-requests),
[managing](https://docs.github.com/en/pull-requests/how-tos/create-pull-requests/managing-stacked-pull-requests)
and [troubleshooting](https://docs.github.com/en/pull-requests/how-tos/merge-and-close-pull-requests/troubleshooting-stacked-pull-requests)
guides.
