#!/usr/bin/env bash
#
# Runs scripts/rulesets-check.sh over the fixtures in
# scripts/rulesets-check-fixtures and over variants of them, and checks that
# the review policy applies to main.json and main-merge-queue.json and not to
# org-main.json, which records the live organization ruleset.
# Usage: rulesets-check_test.sh

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
CHECK="$ROOT/scripts/rulesets-check.sh"
FIX="$ROOT/scripts/rulesets-check-fixtures"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
failed=0
passed=0

# check <name> <want pass|fail> <dir> [message pattern]
check() {
  local rc=0
  "$CHECK" "$3" > "$work/out" 2>&1 || rc=$?
  local got=pass
  [[ $rc -ne 0 ]] && got=fail
  if [[ "$got" == "$2" ]] && { [[ -z "${4:-}" ]] || grep -qF -- "$4" "$work/out"; }; then
    passed=$((passed + 1)); echo "ok   $1"
  else
    failed=$((failed + 1)); echo "FAIL $1 (got $got, want $2)"; cat "$work/out"
  fi
}

# variant <name> <source dir> <file> <jq filter>: a copy of a fixture with one change
variant() {
  rm -rf "${work:?}/$1"; cp -r "$2" "$work/$1"
  jq "$4" "$2/$3" > "$work/$1/$3"
}

check "org-main.json with the three flags off passes" pass "$FIX/pass"
check "main.json with a flag off fails" fail "$FIX/fail-main" "main.json: pull request rule is too weak"
for flag in dismiss_stale_reviews_on_push require_code_owner_review require_last_push_approval; do
  variant "main-$flag" "$FIX/pass" main.json "(.rules[] | select(.type == \"pull_request\") | .parameters.$flag) = false"
  check "main.json with $flag off fails" fail "$work/main-$flag" "main.json: pull request rule is too weak"
  variant "queue-$flag" "$FIX/pass" main-merge-queue.json "(.rules[] | select(.type == \"pull_request\") | .parameters.$flag) = false"
  check "main-merge-queue.json with $flag off fails" fail "$work/queue-$flag" "main-merge-queue.json: pull request rule is too weak"
done
variant "main-approvals" "$FIX/pass" main.json '(.rules[] | select(.type == "pull_request") | .parameters.required_approving_review_count) = 0'
check "main.json without an approval fails" fail "$work/main-approvals" "main.json: pull request rule is too weak"

rm -rf "${work:?}/no-pr-rule"; cp -r "$FIX/pass" "$work/no-pr-rule"
jq '.rules = []' "$FIX/pass/main.json" > "$work/no-pr-rule/main.json"
check "main.json without a pull request rule fails" fail "$work/no-pr-rule" "main.json has no pull request rule"
rm -rf "${work:?}/bad-json"; cp -r "$FIX/pass" "$work/bad-json"; echo '{' > "$work/bad-json/org-main.json"
check "invalid JSON in org-main.json fails" fail "$work/bad-json" "org-main.json is not valid JSON"
rm -rf "${work:?}/no-org"; cp -r "$FIX/pass" "$work/no-org"; rm "$work/no-org/org-main.json"
check "a missing org-main.json fails" fail "$work/no-org" "org-main.json is missing"
rm -rf "${work:?}/no-main"; cp -r "$FIX/pass" "$work/no-main"; rm "$work/no-main/main.json"
check "a missing main.json fails" fail "$work/no-main" "main.json is missing"

check "the rulesets of the repository pass" pass "$ROOT/.github/rulesets"

echo "passed: $passed failed: $failed"
[ "$failed" -eq 0 ]
