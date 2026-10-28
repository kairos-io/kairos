#!/usr/bin/env bash
#
# Runs scripts/verify-release-attestations.sh against a fake `gh` and checks
# that it passes when every artifact verifies and fails when one does not,
# when a release asset has a type nothing attests, and when nothing is
# listed to verify.
# Usage: verify-release-attestations_test.sh

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SCRIPT="$ROOT/scripts/verify-release-attestations.sh"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

failed=0
passed=0

mkdir -p "$work/bin"
# The fake serves the assets named in $FAKE_ASSETS and fails
# `attestation verify` for any subject listed in $FAKE_UNATTESTED. Every
# verify call is appended to $FAKE_LOG.
cat > "$work/bin/gh" <<'GH'
#!/usr/bin/env bash
case "$1 $2" in
  "release view") printf '%s\n' $FAKE_ASSETS ;;
  "release download")
    while [ $# -gt 0 ]; do
      case "$1" in --pattern) name=$2 ;; --dir) dir=$2 ;; esac
      shift
    done
    echo "content of $name" > "$dir/$name" ;;
  "attestation verify")
    subject=$3
    echo "$*" >> "$FAKE_LOG"
    for bad in $FAKE_UNATTESTED; do
      [[ "$subject" == *"$bad" ]] && { echo "no attestations found for $subject" >&2; exit 1; }
    done
    exit 0 ;;
esac
GH
chmod +x "$work/bin/gh"

printf '%s\n' \
  "quay.io/kairos/hadron@sha256:1111111111111111111111111111111111111111111111111111111111111111 reusable-factory.yaml" \
  "quay.io/kairos/kairos-init@sha256:2222222222222222222222222222222222222222222222222222222222222222 _attest-image.yaml" \
  > "$work/images.txt"
: > "$work/no-images.txt"

GOOD_ASSETS="kairos-core.iso kairos-core.iso.sha256 kairos-core.iso.sha256.sigstore.json kairos-core.provenance.sigstore.json kairos-linux-amd64.tar.gz checksums.txt checksums.txt.sigstore.json"

# check <name> <want: pass|fail> <assets> <unattested> <images file> [output pattern]
check() {
  local rc=0
  : > "$work/log"
  PATH="$work/bin:$PATH" FAKE_ASSETS="$3" FAKE_UNATTESTED="$4" FAKE_LOG="$work/log" \
    TAG=v1.2.3 REPO=kairos-io/kairos IMAGES_FILE="$5" \
    "$SCRIPT" >"$work/out" 2>&1 || rc=$?
  local got=pass
  [ "$rc" -ne 0 ] && got=fail
  if [[ "$got" == "$2" ]] && { [[ -z "${6:-}" ]] || grep -q -- "$6" "$work/out"; }; then
    passed=$((passed + 1)); echo "ok   $1"
  else
    failed=$((failed + 1)); echo "FAIL $1 (got $got, want $2)"; cat "$work/out"
  fi
}

check "every artifact verifies" pass "$GOOD_ASSETS" "" "$work/images.txt"

# The pinned arguments of each check.
for want in "--repo kairos-io/kairos" "--source-ref refs/tags/v1.2.3" \
  "--signer-workflow kairos-io/kairos/.github/workflows/reusable-factory.yaml" \
  "--signer-workflow kairos-io/kairos/.github/workflows/_attest-image.yaml" \
  "--signer-workflow kairos-io/kairos/.github/workflows/_upload-release.yaml"; do
  if grep -q -- "$want" "$work/log"; then
    passed=$((passed + 1)); echo "ok   verify call carries $want"
  else
    failed=$((failed + 1)); echo "FAIL no verify call carries $want"
  fi
done
for subject in kairos-core.iso kairos-linux-amd64.tar.gz oci://quay.io/kairos/hadron@sha256 oci://quay.io/kairos/kairos-init@sha256; do
  if grep -q -- "verify $subject\|verify .*$subject" "$work/log"; then
    passed=$((passed + 1)); echo "ok   $subject was verified"
  else
    failed=$((failed + 1)); echo "FAIL $subject was not verified"
  fi
done

check "an image without attestation fails" fail "$GOOD_ASSETS" "kairos-init@sha256:2222222222222222222222222222222222222222222222222222222222222222" "$work/images.txt" "kairos-init@sha256"
check "an ISO without attestation fails" fail "$GOOD_ASSETS" "kairos-core.iso" "$work/images.txt" "kairos-core.iso"
check "a tarball without attestation fails" fail "$GOOD_ASSETS" "kairos-linux-amd64.tar.gz" "$work/images.txt" "kairos-linux-amd64.tar.gz"
check "an asset of a type nothing attests fails" fail "$GOOD_ASSETS new-thing.zip" "" "$work/images.txt" "new-thing.zip"
check "a release without an ISO fails" fail "kairos-linux-amd64.tar.gz checksums.txt" "" "$work/images.txt" "no ISO"
check "a release without a tarball fails" fail "kairos-core.iso" "" "$work/images.txt" "no release tarball"
check "an empty image list fails" fail "$GOOD_ASSETS" "" "$work/no-images.txt" "no images"

# FAILURES_FILE gets one line per failure, and nothing when all verify.
: > "$work/failures"
FAILURES_FILE="$work/failures" check "failures are written to FAILURES_FILE" fail "$GOOD_ASSETS" "kairos-core.iso" "$work/images.txt"
if [[ "$(cat "$work/failures")" == *kairos-core.iso* && "$(wc -l < "$work/failures")" -eq 1 ]]; then
  passed=$((passed + 1)); echo "ok   FAILURES_FILE names the failing ISO"
else
  failed=$((failed + 1)); echo "FAIL FAILURES_FILE content: $(cat "$work/failures")"
fi
: > "$work/failures"
FAILURES_FILE="$work/failures" check "nothing is written when all verify" pass "$GOOD_ASSETS" "" "$work/images.txt"
if [[ ! -s "$work/failures" ]]; then
  passed=$((passed + 1)); echo "ok   FAILURES_FILE stays empty"
else
  failed=$((failed + 1)); echo "FAIL FAILURES_FILE content: $(cat "$work/failures")"
fi

echo "passed: $passed failed: $failed"
[ "$failed" -eq 0 ]
