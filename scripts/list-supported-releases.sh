#!/usr/bin/env bash
#
# Prints the release tags the weekly re-verification covers, one per line.
# Part of kairos-io/kairos#215, item 5.2.
#
# Supported releases are the three highest final vX.Y.Z releases, plus the
# final releases that an open pull request against a release/<tag> branch is
# backporting to. The release/* branches are never deleted, so "the branch
# exists" would select every release back to the ones that predate
# attestations; an open backport is what makes an old line supported.
#
# Environment: REPO (default kairos-io/kairos), KEEP (default 3). Needs `gh`.

set -euo pipefail

REPO="${REPO:-kairos-io/kairos}"
KEEP="${KEEP:-3}"
final='^v[0-9]+\.[0-9]+\.[0-9]+$'

mapfile -t published < <(gh release list --repo "$REPO" --exclude-drafts --exclude-pre-releases \
  --limit 200 --json tagName --jq '.[].tagName' | grep -E "$final" | sort -V)

{
  printf '%s\n' "${published[@]}" | tail -n "$KEEP"
  gh pr list --repo "$REPO" --state open --limit 200 --json baseRefName --jq '.[].baseRefName' |
    sed -n 's#^release/##p' | { grep -E "$final" || true; } | while read -r tag; do
      printf '%s\n' "${published[@]}" | grep -Fx "$tag" || true
    done
} | sort -uV
