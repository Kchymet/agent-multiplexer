## Native stacked PRs (overrides ordinary branch, refresh, push and ready steps)

Keep independent changes independent. Use one PR per coherent layer and batch
pushes. Require gh >= 2.90, Git >= 2.36 and `gh stack --help` (host install
`gh extension install github/gh-stack`). Check repository support with
`amux doctor` on the host or `gh api "repos/$REPO/stacks?per_page=1"`.
Unknown access or missing support blocks stacking. Exit 9 means disabled.
Stop and raise to the maintainer with `amux agent raise --kind decision_needed --title "Enable stacks for $REPO"`.
No manual fallback. NEVER run `gh stack merge` or enable auto-merge.
Avoid interactive `gh stack modify` and `gh stack switch`. Never eval
`--print-path` output. Use explicit targets and non-TTY stdin/stdout.

### Choose one ownership model

- **Isolated members** own one branch and PR each. Each has a separate
  `.amux/git/<hash>.git/worktrees/checkout` and no shared catalog or lock.
  Dispatch bottom-up once each predecessor is pushed and fetchable. For a
  new child, fetch its named predecessor from origin and build on that tip
  inside your own worktree. Never read a sibling checkout. Push your assigned
  head normally. Open with `gh pr create --draft --head "$HEAD" --base "$BASE"`
  plus title/body, where BASE is the predecessor head or the landing branch
  for the bottom. Report the PR number and published SHA.
- **One linker** (checkoutless coordinator or designated member outside Git)
  verifies all numbers are existing open PRs in the same repo, intended order,
  heads, bases and existing stack membership. Run from outside a checkout to
  avoid numeric branch collisions. Use PR numbers only, bottom to top,
  `GH_REPO="$REPO" gh stack link --base "$LANDING" 41 42`. Linking is
  additive and can fix bases. It cannot reorder or remove layers, prove
  ancestry or create local tracking. Verify immediately, even after warnings.
- **Assigned single owner** controls all assigned layer branches in one
  checkout. Start with `gh stack init --base "$LANDING" "$BOTTOM"`, commit
  the layer, then `gh stack add "$NEXT"` and commit each next layer.
  Use the assigned branch and its watched suffixes for all layers.
  Named branches can be adopted, so check names and ancestry first.
  `gh stack submit --auto` pushes the stack and creates drafts. Omit
  `--open`. Check generated titles and bodies and update them as needed.

### Serialize and verify every cascade

The coordinator records one operator per stack. Pause all affected writers,
confirm clean worktrees and no unpublished commits, and record remote heads
and bases before proceeding. A member needing a rebase imports the linked
stack with `gh stack checkout <stack-number|pr>` (e.g. `gh stack checkout 42`)
in its own checkout. Check
the selected branch before editing. Only the operator may cascade. Use
`gh stack rebase` for local replay, inspect the result before `gh stack push`, or
`gh stack sync` to fetch, rebase and push active branches atomically with
leases. This can rewrite peers. Never force-push or disable atomicity.

After the bottom merges GitHub automatically rebases survivors and retargets
the next PR. Inspect the remote first. The operator runs `gh stack sync`
(automatic `--onto` for merged parents) once the cutoff is proven. Only use
`--accept-base-change` for a verified retarget from an unmerged base after
checking exactly which commits would be dropped. Never hand-retarget.
A diverged noninteractive sync can exit 0 without pushing. Always compare
`gh stack view --json` in the tracked checkout with `gh api "repos/$REPO/stacks/$STACK"`
and each `gh pr view "$N" -R "$REPO" --json state,isDraft,baseRefName,headRefName,headRefOid,statusCheckRollup,reviewDecision`.
The coordinator gets local JSON from the operator. Check fetched ancestry,
 `gh pr diff "$N" -R "$REPO"` against the intended
layer and CI on the new head. On drift stop and raise with
`amux agent raise --kind risk --title "Stack $STACK drift" --detail "$EVIDENCE"`. Before resuming,
each owner fetches again. Check `git status --porcelain` and `git rev-parse HEAD`.
Realign only a clean checkout with no unique local
commits (local tip equals the recorded published SHA and the replacement
matches the verified remote). Save a recovery ref before using
`git reset --keep "$NEW"` to realign your own branch. Never push stale history.

Keep layers based on member branches draft until natively retargeted and
verified. Only a verified landing-base PR with green CI and complete work
gets `gh pr ready <n>`. Continue babysitting every layer. Maintainers alone
merge bottom-up through the chosen PR, all-or-nothing subject to protections,
reviews, checks and merge queues. Queue ejection also affects layers above.

### Stop safely

- Exit 3 during an active stack rebase means resolve, stage with `git add`,
  then `gh stack rebase --continue`. Exit 7 means inspect the in-progress
  operation first. Exit 8 means back off and check the lock owner. Exit 6
  means multiple stacks, raise for disambiguation. Never break locks.
- A successful link does not guarantee sync. If sync replays already merged
  trunk history, stop. Preserve local work, check `git status` and reflogs.
  Sync normally rolls back conflicts. Verify all tips. Only for a confirmed
  active stack rebase use `gh stack rebase --abort`. Compare the merged PR
  head, merge commit and surviving patches against the remote landing tip.
- If an independently cut branch has no known previous base, its owner must
  recover the original fork from saved refs or reflogs and prove the intended
  range with `git merge-base --is-ancestor` and `git range-diff`. Never guess
  a boundary. For either failure freeze pushes, retain backups and raise the
  SHAs, diffs, CI and error for maintainer recovery. No retry loops.
