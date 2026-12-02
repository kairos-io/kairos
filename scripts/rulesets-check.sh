#!/bin/sh
#
# Checks the ruleset files in .github/rulesets against the review policy: every
# pull request rule requires an approval, code owner review, and a fresh
# approval after each push, and the default branch has such a rule in the
# repository's own ruleset.

set -eu

dir=${1:-"$(cd "$(dirname "$0")/.." && pwd)/.github/rulesets"}

failures=0

fail() {
	echo "FAIL: $*" >&2
	failures=$((failures + 1))
}

for file in "$dir"/*.json; do
	name=$(basename "$file")

	if ! jq -e . "$file" >/dev/null 2>&1; then
		fail "$name is not valid JSON"
		continue
	fi

	bad=$(jq -r '
		.rules[]
		| select(.type == "pull_request")
		| .parameters
		| select(
			(.required_approving_review_count // 0) < 1
			or .require_code_owner_review != true
			or .dismiss_stale_reviews_on_push != true
			or .require_last_push_approval != true
		)
		| "pull request rule is too weak"
	' "$file")
	[ -z "$bad" ] || fail "$name: $bad"
done

for required in main.json main-merge-queue.json; do
	if [ ! -f "$dir/$required" ]; then
		fail "$required is missing"
	elif [ "$(jq '[.rules[] | select(.type == "pull_request")] | length' "$dir/$required")" -lt 1 ]; then
		fail "$required has no pull request rule"
	fi
done

[ -f "$dir/org-main.json" ] || fail "org-main.json is missing"

if [ "$failures" -ne 0 ]; then
	exit 1
fi
echo "ok: rulesets"
