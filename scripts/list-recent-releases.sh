#!/usr/bin/env bash
#
# Prints the recent releases to re-check, one per line, for the weekly
# re-verification. Part of kairos-io/kairos#215, item 5.2.
#
# This is not the support policy. SECURITY.md says only the latest release
# receives fixes. The three highest final vX.Y.Z releases are a choice made for
# this check: a tag can be re-pushed after a newer release came out, and the
# few releases below the newest are where that is likely to go unseen. A final
# release that an open backport pull request against a release/<tag> branch
# targets is checked too, so that a backport line stays covered while work on
# it is open. The release/* branches are never deleted, so "the branch exists"
# would select every release back to the ones that predate attestations.
# Releases below MIN_VERSION, the first release that carries attestations, are
# never selected, whether they are among the highest or an open backport, and
# the "three highest" are counted among the releases at or above it.
#
# Environment: REPO (default kairos-io/kairos), KEEP (default 3), MIN_VERSION
# (default empty, meaning no minimum). Needs `gh`.

set -euo pipefail

REPO="${REPO:-kairos-io/kairos}"
KEEP="${KEEP:-3}"
MIN_VERSION="${MIN_VERSION:-}"
final='^v[0-9]+\.[0-9]+\.[0-9]+$'

at_least_min() {
  [[ -z "$MIN_VERSION" || "$(printf '%s\n%s\n' "$MIN_VERSION" "$1" | sort -V | head -n1)" == "$MIN_VERSION" ]]
}

mapfile -t all < <(gh release list --repo "$REPO" --exclude-drafts --exclude-pre-releases \
  --limit 200 --json tagName --jq '.[].tagName' | { grep -E "$final" || true; } | sort -V)
published=()
for tag in "${all[@]}"; do
  if at_least_min "$tag"; then published+=("$tag"); fi
done

{
  printf '%s\n' "${published[@]:-}" | tail -n "$KEEP"
  gh pr list --repo "$REPO" --state open --limit 200 --json baseRefName --jq '.[].baseRefName' |
    sed -n 's#^release/##p' | { grep -E "$final" || true; } | while read -r tag; do
      printf '%s\n' "${published[@]:-}" | grep -Fx "$tag" || true
    done
} | { grep -E "$final" || true; } | sort -uV
