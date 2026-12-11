#!/usr/bin/env bash
#
# Prints the images of a published release, one "<image>@<digest> <signer
# workflow file>" per line, which is the format scripts/verify-release-
# attestations.sh reads as IMAGES_FILE. Part of kairos-io/kairos#215, item 5.2.
#
# The release gate gets this list from workflow artifacts that expire after a
# day. A past release is read from quay.io instead:
#   - kairos-init, kcrypt-challenger and auroraboot have a tag equal to the
#     release tag, and all three must exist.
#   - the OS images are the tags of the repositories in OS_REPOS (default
#     "hadron ubuntu") that are the release version followed by nothing, a
#     Kubernetes suffix (-k3s-..., -k0s-...), -uki or -img, which is the shape
#     the release workflow pushes. At least one must exist in each repository
#     of OS_REQUIRED (default hadron); a release can have no ubuntu image.
# An image that was deleted from quay.io is invisible to this script. So is an
# OS image in a repository other than hadron and ubuntu, such as a flavor
# repository added later: add it to OS_REPOS. A release whose images cannot be
# listed makes the script fail, and so does a quay.io answer it cannot read.
#
# Usage: list-release-images.sh <tag>
# Environment: OS_REPOS, OS_REQUIRED, QUAY_NAMESPACE (default kairos), QUAY_API.

set -euo pipefail

TAG="${1:?usage: list-release-images.sh <release tag>}"
OS_REPOS="${OS_REPOS:-hadron ubuntu}"
OS_REQUIRED="${OS_REQUIRED:-hadron}"
NAMESPACE="${QUAY_NAMESPACE:-kairos}"
API="${QUAY_API:-https://quay.io/api/v1}"

# tags <repository> <name filter>: prints "<tag name> <manifest digest>"
# for every active tag whose name contains the filter.
tags() {
  local page=1 body
  while :; do
    body="$(curl -fsS --retry 3 --retry-all-errors \
      "$API/repository/$NAMESPACE/$1/tag/?limit=100&page=$page&onlyActiveTags=true&filter_tag_name=like:$2")" || return 1
    # An empty tags array is a valid answer. Anything that is not an object
    # with a tags array and a boolean has_additional is an error, so a bad
    # page cannot cut the list short.
    jq -e '(.tags | type == "array") and (.has_additional | type == "boolean")' <<< "$body" > /dev/null || {
      echo "unreadable quay.io answer for $1 (page $page)" >&2
      return 1
    }
    jq -r '.tags[] | "\(.name) \(.manifest_digest)"' <<< "$body"
    [[ "$(jq -r '.has_additional' <<< "$body")" == "true" ]] || break
    page=$((page + 1))
  done
}

escaped="${TAG//./\\.}"
os_regex="-${escaped}(-k3s-.*|-k0s-.*)?(-uki)?(-img)?\$"
digest_regex='^sha256:[0-9a-f]{64}$'
status=0

for repo in kairos-init kcrypt-challenger auroraboot; do
  line="$(tags "$repo" "$TAG" | awk -v t="$TAG" '$1 == t')" || { echo "could not list the tags of $NAMESPACE/$repo" >&2; exit 1; }
  digest="${line#* }"
  if [[ -z "$line" || ! "$digest" =~ $digest_regex ]]; then
    echo "quay.io/$NAMESPACE/$repo has no tag $TAG" >&2
    status=1
    continue
  fi
  echo "quay.io/$NAMESPACE/$repo@$digest _attest-image.yaml"
done

for repo in $OS_REPOS; do
  found=0
  list="$(tags "$repo" "$TAG")" || { echo "could not list the tags of $NAMESPACE/$repo" >&2; exit 1; }
  while read -r name digest; do
    [[ -n "$name" && "$name" =~ $os_regex ]] || continue
    if [[ ! "$digest" =~ $digest_regex ]]; then
      echo "quay.io/$NAMESPACE/$repo:$name has no usable digest" >&2
      status=1
      continue
    fi
    found=$((found + 1))
    echo "quay.io/$NAMESPACE/$repo@$digest reusable-factory.yaml"
  done <<< "$list"
  if [[ $found -eq 0 && " $OS_REQUIRED " == *" $repo "* ]]; then
    echo "quay.io/$NAMESPACE/$repo has no image for $TAG" >&2
    status=1
  fi
done
exit $status
