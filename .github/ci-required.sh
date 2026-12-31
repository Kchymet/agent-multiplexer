#!/usr/bin/env bash
# Verdict for the single `required` check (GSR-058): one always-running job
# that branch protection can require on every PR, docs-only or not.
#
#   NEEDS_JSON='${{ toJSON(needs) }}' .github/ci-required.sh
#
# NEEDS_JSON is the `needs` context of the `required` job: every other job of
# ci.yml, keyed by job id, each with .result and .outputs. Exits 0 only when
#   - the classifier job `changes` succeeded and wrote code=true or code=false
#     (a failed, cancelled or skipped classifier, or a missing or unknown
#     verdict, fails: its own behaviour tests are part of the check), and
#   - every other job succeeded, except that a job may be `skipped` when the
#     classifier proved the change documentation only (code=false), the one
#     skip ci.yml's `if:` conditions produce on purpose.
# Anything else (failure, cancelled, an unexpected skip, an unknown result, no
# jobs to check, unreadable input) exits 1. The reasoning goes to stderr.
set -uo pipefail

die() { echo "required: FAIL: $*" >&2; exit 1; }

command -v jq >/dev/null 2>&1 || die "jq is not available"
[ -n "${NEEDS_JSON:-}" ] || die "NEEDS_JSON is empty"
printf '%s' "$NEEDS_JSON" | jq -e 'type == "object"' >/dev/null 2>&1 || die "NEEDS_JSON is not a JSON object"

field() { printf '%s' "$NEEDS_JSON" | jq -r "$1"; }

classifier=$(field '.changes.result // "absent"')
[ "$classifier" = success ] || die "classifier job 'changes' is $classifier"
code=$(field '.changes.outputs.code // ""')
case "$code" in
  true | false) ;;
  *) die "classifier wrote no valid verdict (code='$code')" ;;
esac
echo "required: classifier succeeded, code=$code" >&2

jobs=$(field 'keys_unsorted[] | select(. != "changes")')
[ -n "$jobs" ] || die "no jobs besides the classifier to check"

bad=0
for job in $jobs; do
  result=$(printf '%s' "$NEEDS_JSON" | jq -r --arg j "$job" '.[$j].result // "absent"')
  case "$result" in
    success) echo "required: ok   $job: success" >&2 ;;
    skipped)
      if [ "$code" = false ]; then
        echo "required: ok   $job: skipped (documentation-only change)" >&2
      else
        echo "required: FAIL $job: skipped although the change needs code CI" >&2
        bad=1
      fi
      ;;
    *) echo "required: FAIL $job: $result" >&2; bad=1 ;;
  esac
done
[ "$bad" = 0 ] || die "one or more jobs did not pass"
echo "required: all checks passed" >&2
