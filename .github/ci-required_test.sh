#!/usr/bin/env bash
# Offline behaviour tests for the `required` check (GSR-058):
#   bash .github/ci-required_test.sh
# 1. .github/ci-required.sh against synthetic `needs` contexts: docs-only,
#    code (affected paths) and every failure shape it must reject.
# 2. The shape of .github/workflows/ci.yml: `required` always runs, needs every
#    other job, is the only job or workflow emitting that check name, and the
#    workflow has no path filter that could leave it unreported on a PR.
set -euo pipefail

dir="$(cd "$(dirname "$0")" && pwd)"
script="$dir/ci-required.sh"
workflow="$dir/workflows/ci.yml"
fail=0

ok() { echo "ok   $1"; }
bad() { echo "FAIL $1"; fail=1; }

# needs <changes-result> <code> <build-test> <namespace-runtime> <seatbelt-runtime>
# builds a needs context; "-" leaves the code output out.
needs() {
  local out=''
  [ "$2" = - ] || out="\"code\":\"$2\""
  printf '{"changes":{"result":"%s","outputs":{%s}},"build-test":{"result":"%s","outputs":{}},"namespace-runtime":{"result":"%s","outputs":{}},"seatbelt-runtime":{"result":"%s","outputs":{}}}' \
    "$1" "$out" "$3" "$4" "$5"
}

# expect <name> <pass|fail> <json>
expect() {
  local name=$1 want=$2 json=$3 got
  if NEEDS_JSON="$json" bash "$script" 2>/dev/null; then got=pass; else got=fail; fi
  if [ "$got" = "$want" ]; then ok "$name"; else bad "$name: got $got want $want"; fi
}

# Passing shapes.
expect "docs-only: heavy jobs skipped"        pass "$(needs success false skipped skipped skipped)"
expect "docs-only: jobs ran anyway and passed" pass "$(needs success false success success success)"
expect "code change: all jobs succeed"        pass "$(needs success true success success success)"

# Failures with code paths affected.
expect "code change: build-test failed"       fail "$(needs success true failure success success)"
expect "code change: namespace cancelled"     fail "$(needs success true success cancelled success)"
expect "code change: seatbelt skipped"        fail "$(needs success true success success skipped)"
expect "code change: everything skipped"      fail "$(needs success true skipped skipped skipped)"
expect "all heavy jobs cancelled"             fail "$(needs success true cancelled cancelled cancelled)"
expect "all needs cancelled"                  fail "$(needs cancelled - cancelled cancelled cancelled)"
expect "unknown job result"                   fail "$(needs success true success success neutral)"

# Failures on a docs-only change: a skip is the only allowance.
expect "docs-only: a job failed"              fail "$(needs success false skipped failure skipped)"
expect "docs-only: a job cancelled"           fail "$(needs success false cancelled skipped skipped)"

# Classifier failures fail the check, even when every other job passed.
expect "classifier failed"                    fail "$(needs failure - success success success)"
expect "classifier failed after verdict"      fail "$(needs failure true success success success)"
expect "classifier cancelled"                 fail "$(needs cancelled - skipped skipped skipped)"
expect "classifier skipped"                   fail "$(needs skipped - skipped skipped skipped)"
expect "classifier wrote no verdict"          fail "$(needs success - success success success)"
expect "classifier wrote garbage verdict"     fail "$(needs success maybe success success success)"
expect "classifier missing from needs"        fail '{"build-test":{"result":"success","outputs":{}}}'

# Malformed input.
expect "only the classifier"                  fail '{"changes":{"result":"success","outputs":{"code":"true"}}}'
expect "empty object"                         fail '{}'
expect "not an object"                        fail '[]'
expect "not JSON"                             fail 'not json'
expect "empty input"                          fail ''

# --- Workflow shape -------------------------------------------------------

# GSR-058: even a PR+SHA group can evict a pending duplicate run with
# cancel-in-progress disabled. Check the workflow and every job, and require
# extending this check to any reusable workflow before introducing one.
ruby --disable-gems -ryaml - "$workflow" <<'RUBY'
ci = YAML.safe_load(File.read(ARGV.fetch(0)))
abort "FAIL workflow concurrency can cancel duplicate PR runs" if ci.key?("concurrency")
ci.fetch("jobs").each do |id, job|
  abort "FAIL job #{id} has concurrency" if job.key?("concurrency")
  abort "FAIL check called workflow for concurrency in #{id}" if job.key?("uses")
end
RUBY
ok "duplicate PR runs have no shared concurrency group"

# Job ids: two-space-indented keys under the top-level `jobs:`.
job_ids=$(awk '/^jobs:/{j=1; next} /^[^ #]/{j=0} j && /^  [A-Za-z0-9_-]+:[[:space:]]*$/{sub(/^  /,""); sub(/:.*/,""); print}' "$workflow")

# The body of the `required` job.
required_body=$(awk '/^  required:[[:space:]]*$/{r=1; next} r && /^  [A-Za-z0-9_-]+:/{r=0} r && /^[^ #]/{r=0} r' "$workflow")
[ -n "$required_body" ] && ok "workflow has a required job" || bad "workflow has no required job"

printf '%s\n' "$required_body" | grep -qx '    name: required' &&
  ok "required job emits the check name 'required'" || bad "required job is not named 'required'"
printf '%s\n' "$required_body" | grep -qx '    if: \${{ always() }}' &&
  ok "required job always runs" || bad "required job does not use if: always()"
printf '%s\n' "$required_body" | grep -q 'ci-required.sh' &&
  ok "required job runs ci-required.sh" || bad "required job does not run ci-required.sh"
printf '%s\n' "$required_body" | grep -q 'NEEDS_JSON: \${{ toJSON(needs) }}' &&
  ok "required job passes the whole needs context" || bad "required job does not pass toJSON(needs)"
printf '%s\n' "$required_body" | grep -q 'strategy:' &&
  bad "required job has a matrix (its check name would change)" || ok "required job has no matrix"

needs_line=$(printf '%s\n' "$required_body" | grep -E '^    needs: \[' || true)
needs_list=$(printf '%s' "$needs_line" | sed -e 's/^    needs: \[//' -e 's/\].*//' | tr ',' '\n' | tr -d ' ')
for id in $job_ids; do
  [ "$id" = required ] && continue
  printf '%s\n' "$needs_list" | grep -qx "$id" && ok "required needs $id" || bad "required does not need job $id"
done
printf '%s\n' "$needs_list" | grep -qx changes || bad "required does not need the classifier"

# No other job, in this or any workflow, may emit a check called "required".
wf_files=$(ls "$dir"/workflows/*.yml "$dir"/workflows/*.yaml 2>/dev/null || true)
name_re="^[[:space:]]+name:[[:space:]]*[\"']?required[\"']?[[:space:]]*\$"
dupes=$( (grep -hE "$name_re" $wf_files || true) | wc -l | tr -d ' ')
[ "$dupes" = 1 ] && ok "check name 'required' is unique" || bad "check name 'required' appears $dupes times"
others=$(for f in $wf_files; do
  [ "$f" != "$workflow" ] && awk '/^jobs:/{j=1; next} /^[^ #]/{j=0} j && /^  required:/' "$f"
done; true)
[ -z "$others" ] && ok "no other workflow has a required job id" || bad "another workflow defines a required job"

# The trigger block: pull_request with no path filter, so it reports on every PR.
on_block=$(awk '/^on:/{o=1; next} o && /^[^ #]/{o=0} o' "$workflow")
printf '%s\n' "$on_block" | grep -qE '^  pull_request:' && ok "runs on pull_request" || bad "no pull_request trigger"
printf '%s\n' "$on_block" | grep -qE 'paths(-ignore)?:' && bad "workflow trigger has a path filter" || ok "no workflow path filter"
pr_block=$(printf '%s\n' "$on_block" | awk '/^  pull_request:/{p=1; next} /^  [a-z_]+:/{p=0} p')
[ -z "$(printf '%s' "$pr_block" | tr -d '[:space:]')" ] &&
  ok "pull_request trigger is unfiltered" || bad "pull_request trigger has filters: $pr_block"

exit $fail
