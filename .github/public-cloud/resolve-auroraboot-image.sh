#!/bin/bash

# Given a kairos release tag (e.g. "v4.1.0"), print the AuroraBoot image of that
# release by digest, after checking that the release workflow signed it:
#
#   quay.io/kairos/auroraboot@sha256:<digest>
#
# The cloud upload jobs run this image privileged, with the docker socket, in a
# job that holds cloud credentials. A tag can be moved to other contents, so the
# tag is resolved to a digest once, the signature is verified for that digest,
# and the caller runs the digest.
#
# The signature must come from _attest-image.yaml of the same tag, run by
# GitHub Actions. cosign must be on the PATH.

set -e
set -o pipefail

image="quay.io/kairos/auroraboot"
signer="https://github.com/kairos-io/kairos/.github/workflows/_attest-image.yaml"
issuer="https://token.actions.githubusercontent.com"

if [ "$#" -ne 1 ]; then
  echo "usage: $0 <kairos-tag>   (e.g. $0 v4.1.0)" >&2
  exit 1
fi

tag="$1"
if [[ ! "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]]; then
  echo "'${tag}' is not a release tag" >&2
  exit 1
fi

# The digest of an image is the sha256 of its manifest, byte for byte, so the
# manifest goes through a file: command substitution would drop a trailing newline.
manifest="$(mktemp)"
trap 'rm -f "$manifest"' EXIT

docker buildx imagetools inspect --raw "${image}:${tag}" > "$manifest"
if [ ! -s "$manifest" ]; then
  echo "The registry returned no manifest for ${image}:${tag}" >&2
  exit 1
fi
digest="sha256:$(sha256sum < "$manifest" | cut -d' ' -f1)"

echo "Resolved ${image}:${tag} to ${digest}" >&2
# cosign prints the verified signatures on stdout. Only the image reference
# belongs there for the caller.
cosign verify "${image}@${digest}" \
  --certificate-identity "${signer}@refs/tags/${tag}" \
  --certificate-oidc-issuer "${issuer}" >&2

echo "${image}@${digest}"
