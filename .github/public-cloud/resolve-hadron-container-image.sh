#!/bin/bash

# Given a kairos release tag (e.g. "v4.1.0"), resolve the hadron container image
# that this release was actually built with, and print it by digest after
# checking that the release workflow signed it:
#
#   quay.io/kairos/hadron@sha256:<digest>
#
# The hadron version is NOT hardcoded: it is discovered from the published hadron
# tags on quay (whose names embed both versions), so the cloud upload jobs always
# use the image matching the release instead of a version we have to bump by hand.
#
# The image becomes the root filesystem of the disk image that is uploaded to the
# public clouds. A tag can be moved to other contents, so the tag is resolved to a
# digest once, the signature is verified for that digest, and the caller uses the
# digest.
#
# The signature must come from reusable-factory.yaml of the same kairos tag, run
# by GitHub Actions: that is the workflow that builds and signs the OS images of
# a release. cosign must be on the PATH.

set -e
set -o pipefail

image="quay.io/kairos/hadron"
signer="https://github.com/kairos-io/kairos/.github/workflows/reusable-factory.yaml"
issuer="https://token.actions.githubusercontent.com"

if [ "$#" -ne 1 ]; then
  echo "usage: $0 <kairos-tag>   (e.g. $0 v4.1.0)" >&2
  exit 1
fi

latestTag="$1"
if [[ ! "$latestTag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]]; then
  echo "'${latestTag}' is not a release tag" >&2
  exit 1
fi

suffix="-core-amd64-generic-${latestTag}"
hadronVersion=$(curl -fsSL "https://quay.io/api/v1/repository/kairos/hadron/tag/?onlyActiveTags=true&limit=100&filter_tag_name=like:core-amd64-generic-${latestTag}" \
  | jq -r --arg suf "$suffix" '.tags[].name | select(endswith($suf)) | rtrimstr($suf)' \
  | sort -Vu | tail -n1)

if [ -z "$hadronVersion" ]; then
  echo "Could not resolve hadron version for ${latestTag} from quay.io/kairos/hadron tags" >&2
  exit 1
fi

echo "Resolved hadron version for ${latestTag}: ${hadronVersion}" >&2
ref="${image}:${hadronVersion}${suffix}"

# The digest of an image is the sha256 of its manifest, byte for byte, so the
# manifest goes through a file: command substitution would drop a trailing newline.
manifest="$(mktemp)"
trap 'rm -f "$manifest"' EXIT

docker buildx imagetools inspect --raw "$ref" > "$manifest"
if [ ! -s "$manifest" ]; then
  echo "The registry returned no manifest for ${ref}" >&2
  exit 1
fi
digest="sha256:$(sha256sum < "$manifest" | cut -d' ' -f1)"

echo "Resolved ${ref} to ${digest}" >&2
# cosign prints the verified signatures on stdout. Only the image reference
# belongs there for the caller.
cosign verify "${image}@${digest}" \
  --certificate-identity "${signer}@refs/tags/${latestTag}" \
  --certificate-oidc-issuer "${issuer}" >&2

echo "${image}@${digest}"
