#!/usr/bin/env bash
#
# Runs scripts/check-workflow-slsa.py over the fixtures in
# scripts/check-workflow-slsa-fixtures and checks the result and the message.
# Each rule has a directory that must fail (a stand-in for a pull request that
# breaks the rule) and one that must pass. The last check runs the checker on
# the real workflows with the real allowlist.
# Usage: check-workflow-slsa_test.sh

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
CHECK="$ROOT/scripts/check-workflow-slsa.py"
FIX="$ROOT/scripts/check-workflow-slsa-fixtures"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
failed=0
passed=0

# check <name> <want pass|fail> <dir> <allowlist or ""> <message pattern, for failures>...
check() {
  local name=$1 want=$2 dir=$3 allow=$4 rc=0
  shift 4
  "$CHECK" "$dir" ${allow:+"$allow"} > "$work/out" 2>&1 || rc=$?
  local got=pass
  [[ $rc -ne 0 ]] && got=fail
  local ok=1
  [[ "$got" == "$want" ]] || ok=0
  for pattern in "$@"; do
    grep -qF -- "$pattern" "$work/out" || ok=0
  done
  if [[ $ok -eq 1 ]]; then
    passed=$((passed + 1)); echo "ok   $name"
  else
    failed=$((failed + 1)); echo "FAIL $name (got $got, want $want)"; cat "$work/out"
  fi
}

check "rule 1: provenance: false" fail "$FIX/rule1-fail" "" \
  "with-false.yaml: job 'build' (rule 1, no-provenance-false)" "sets provenance to false"
check "rule 1: provenance: \"false\"" fail "$FIX/rule1-fail" "" "with-string-false.yaml: job 'build' (rule 1"
check "rule 1: --provenance=false in a run block" fail "$FIX/rule1-fail" "" "run-flag.yaml: job 'build' (rule 1" "passes provenance=false"
check "rule 1: provenance set otherwise" pass "$FIX/rule1-pass" ""

check "rule 2: push: true without provenance" fail "$FIX/rule2-fail" "" \
  "push-true.yaml: job 'build' (rule 2, push-needs-provenance)" "Add provenance: mode=max"
check "rule 2: push: expression without provenance" fail "$FIX/rule2-fail" "" "push-expression.yaml: job 'build' (rule 2"
check "rule 2: push=true in outputs without provenance" fail "$FIX/rule2-fail" "" "push-output.yaml: job 'build' (rule 2"
check "rule 2: type=registry in outputs without provenance" fail "$FIX/rule2-fail" "" "push-registry-output.yaml: job 'build' (rule 2"
check "rule 2: pushing with provenance, and not pushing" pass "$FIX/rule2-pass" ""

check "rule 3: id-token on a job that does not sign" fail "$FIX/rule3-fail" "" \
  "build-job.yaml: job 'build' (rule 3, id-token-only-for-signing)" "add the job with a reason to the allowlist"
check "rule 3: id-token inherited from the workflow" fail "$FIX/rule3-inherited-fail" "" \
  "inherited.yaml: job 'build' (rule 3"
check "rule 3: signing, calling, no token and allowlisted jobs" pass "$FIX/rule3-pass" "$FIX/rule3-pass/allowlist.yml"
check "rule 3: the same jobs without the allowlist" fail "$FIX/rule3-pass" "" "job 'token-with-reason' (rule 3"
rc=0; "$CHECK" "$FIX/rule3-pass" > "$work/out" 2>&1 || rc=$?
for ok_job in sign-with-cosign attest attest-generic caller no-token; do
  if grep -q "job '$ok_job'" "$work/out"; then
    failed=$((failed + 1)); echo "FAIL job $ok_job was reported"
  else
    passed=$((passed + 1)); echo "ok   job $ok_job is not reported"
  fi
done
check "rule 3: an allowlist entry without a reason" fail "$FIX/allowlist-no-reason" "$FIX/allowlist-no-reason/allowlist.yml" \
  "entry 1 has no reason"
check "rule 3: an allowlist entry that matches no job" fail "$FIX/allowlist-stale" "$FIX/allowlist-stale/allowlist.yml" \
  "matches no job that holds id-token: write without signing"

check "rule 3: cosign verify and cosign-installer do not count as signing" fail "$FIX/rule3-verify-fail" "" \
  "verify.yaml: job 'verify-only' (rule 3"

check "rule 3: a commented-out cosign sign does not count" fail "$FIX/rule3-commented-fail" "" "commented.yaml: job 'build' (rule 3"
check "rule 3: an allowlist entry with an empty reason value" fail "$FIX/allowlist-null-reason" "$FIX/allowlist-null-reason/allowlist.yml" \
  "entry 1 has no reason"
check "rule 4: -v with an attached argument" fail "$FIX/rule4-fail" "" "attached-short-option.yaml: job 'build-and-sign' (rule 4"
check "rule 4: --volume with a backslash-newline" fail "$FIX/rule4-fail" "" "continuation.yaml: job 'build-and-sign' (rule 4"

check "rule 5: a reusable workflow without permissions" fail "$FIX/rule5-fail" "" \
  "no-permissions.yaml: (rule 5, reusable-needs-permissions)" "Add permissions: {}"
check "rule 5: a reusable workflow with permissions, and a plain one" pass "$FIX/rule5-pass" ""

check "rule 4: docker.sock in a run block with id-token" fail "$FIX/rule4-fail" "" \
  "socket.yaml: job 'build-and-sign' (rule 4, no-socket-with-id-token)" "sign in a separate job"
check "rule 4: docker.sock in container volumes with id-token" fail "$FIX/rule4-fail" "" "container-volume.yaml: job 'build-and-sign' (rule 4"
check "rule 4: socket without a token, token without a socket" pass "$FIX/rule4-pass" ""

check "the real workflows pass" pass "$ROOT/.github/workflows" "$ROOT/.github/slsa-id-token-allowlist.yml"

echo "passed: $passed failed: $failed"
[ "$failed" -eq 0 ]
