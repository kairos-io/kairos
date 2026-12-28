#!/usr/bin/env bash
#
# Verifies the build provenance of everything a release ships, before the
# release is published. Part of kairos-io/kairos#215, item 5.1.
#
# The artifacts are not listed here. The files come from the GitHub Release
# itself, so a new kind of asset that nothing attests fails the check instead
# of passing unseen. The images come from IMAGES_FILE, one
# "<image>@<digest> <signer workflow file>" per line, which the release
# workflow builds from the images its jobs pushed.
#
# Each check pins the repository, the signer workflow and the release tag as
# the source ref, so an artifact attested by another workflow or built from
# another ref is refused.
#
# Environment: TAG (release tag, required), IMAGES_FILE (required), REPO
# (default kairos-io/kairos). FAILURES_FILE, when set, receives one line per
# failure, so a caller can report them. Needs `gh` with a token in GH_TOKEN.

set -uo pipefail

: "${TAG:?TAG must be the release tag}"
: "${IMAGES_FILE:?IMAGES_FILE must list the pushed images}"
REPO="${REPO:-kairos-io/kairos}"
WORKFLOWS="$REPO/.github/workflows"

failures=0
verified=0
fail() {
  echo "FAIL $1" >&2
  [[ -z "${FAILURES_FILE:-}" ]] || echo "$1" >> "$FAILURES_FILE"
  failures=$((failures + 1))
}

# verify <subject: file or oci://ref> <signer workflow file>
verify() {
  if gh attestation verify "$1" --repo "$REPO" \
      --signer-workflow "$WORKFLOWS/$2" --source-ref "refs/tags/$TAG" > /dev/null; then
    verified=$((verified + 1))
    echo "ok   $1 ($2)"
  else
    fail "$1 has no valid attestation from $2 for refs/tags/$TAG"
  fi
}

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

mapfile -t assets < <(gh release view "$TAG" --repo "$REPO" --json assets --jq '.assets[].name')

isos=0
tarballs=0
for name in "${assets[@]}"; do
  case "$name" in
    # Checksums and signatures sit next to the artifacts they describe. The
    # archives and ISOs they list are verified below.
    checksums.txt | *.sha256 | *.sigstore.json) ;;
    *.iso | *.tar.gz)
      # One at a time, because ISOs are large.
      gh release download "$TAG" --repo "$REPO" --pattern "$name" --dir "$tmp" --clobber || { fail "could not download $name"; continue; }
      if [[ "$name" == *.iso ]]; then
        isos=$((isos + 1))
        verify "$tmp/$name" reusable-factory.yaml
      else
        tarballs=$((tarballs + 1))
        verify "$tmp/$name" _upload-release.yaml
      fi
      rm -f "$tmp/$name"
      ;;
    *) fail "release asset $name has a type that nothing attests; attest it or stop uploading it" ;;
  esac
done
[[ $isos -gt 0 ]] || fail "the release has no ISO"
[[ $tarballs -gt 0 ]] || fail "the release has no release tarball"

images=0
while read -r ref workflow; do
  [[ -n "$ref" ]] || continue
  images=$((images + 1))
  verify "oci://$ref" "$workflow"
done < "$IMAGES_FILE"
[[ $images -gt 0 ]] || fail "no images were listed to verify"

echo "verified: $verified, failures: $failures"
[[ $failures -eq 0 ]]
