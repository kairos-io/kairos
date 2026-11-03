#!/usr/bin/env bash
#
# Runs scripts/list-release-images.sh against a fake `curl` that serves quay.io
# tag lists, and checks which tags become images and that an unlistable
# release fails.
# Usage: list-release-images_test.sh

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SCRIPT="$ROOT/scripts/list-release-images.sh"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
failed=0
passed=0

d() { printf 'sha256:%064d' "$1"; }

# The fake reads $FAKE_DIR/<repo>.<page>.json for the repository and page in
# the URL, and fails when the file is missing.
mkdir -p "$work/bin"
cat > "$work/bin/curl" <<'CURL'
#!/usr/bin/env bash
url="${*: -1}"
repo="${url#*/repository/kairos/}"; repo="${repo%%/*}"
page="${url#*page=}"; page="${page%%&*}"
cat "$FAKE_DIR/$repo.$page.json"
CURL
chmod +x "$work/bin/curl"

# tagfile <repo> <page> <more> <name digest-number>...
tagfile() {
  local repo=$1 page=$2 more=$3; shift 3
  local items=() a
  for a in "$@"; do items+=("{\"name\":\"${a%% *}\",\"manifest_digest\":\"$(d "${a##* }")\"}"); done
  local IFS=,
  echo "{\"tags\":[${items[*]:-}],\"has_additional\":$more,\"page\":$page}" > "$work/fake/$repo.$page.json"
}

run() { PATH="$work/bin:$PATH" FAKE_DIR="$work/fake" "$SCRIPT" "$1" > "$work/out" 2> "$work/err"; }

# check <name> <want pass|fail> <tag> <expected output substring or empty> [absent substring]
check() {
  local rc=0
  run "$3" || rc=$?
  local got=pass; [ "$rc" -ne 0 ] && got=fail
  if [[ "$got" == "$2" ]] && { [[ -z "$4" ]] || grep -qF -- "$4" "$work/out" "$work/err"; } \
     && { [[ -z "${5:-}" ]] || ! grep -qF -- "$5" "$work/out"; }; then
    passed=$((passed + 1)); echo "ok   $1"
  else
    failed=$((failed + 1)); echo "FAIL $1 (got $got, want $2)"; cat "$work/out" "$work/err"
  fi
}

mkdir -p "$work/fake"
for r in kairos-init kcrypt-challenger auroraboot; do tagfile $r 1 false "v4.9.1 1"; done
tagfile ubuntu 1 false
tagfile hadron 1 true \
  "v0.6.3-core-amd64-generic-v4.9.1 2" "v0.6.3-core-arm64-rpi4-v4.9.1-img 3" "v0.6.3-core-arm64-rpi4-v4.9.1 4" \
  "v0.6.3-standard-amd64-generic-v4.9.1-k3s-v1.35.11-k3s1 5" "v0.6.3-core-amd64-generic-v4.9.10 6" \
  "v0.6.3-core-amd64-generic-v4.9.1-rc1 7" "v0.6.3-core-amd64-generic-v4.9.1x 8" "sha256-abc.sig 9"
tagfile hadron 2 false "v0.6.3-standard-amd64-generic-v4.9.1-k0s-v1.35.11-k0s.0 10" "v0.6.3-core-amd64-generic-v4.9.1-uki 11"

check "lists the OS images, the init images and follows pages" pass v4.9.1 "hadron@$(d 10) reusable-factory.yaml"
check "lists a plain tag image with the attest workflow" pass v4.9.1 "kairos-init@$(d 1) _attest-image.yaml"
check "lists an -img image" pass v4.9.1 "hadron@$(d 3) reusable-factory.yaml"
check "lists a Kubernetes image" pass v4.9.1 "hadron@$(d 5) reusable-factory.yaml"
check "lists an -uki image" pass v4.9.1 "hadron@$(d 11) reusable-factory.yaml"
check "leaves out v4.9.10, a release candidate, a longer suffix and a signature tag" pass v4.9.1 "" "@$(d 6)"
check "leaves out the release candidate" pass v4.9.1 "" "@$(d 7)"
check "leaves out an unknown suffix" pass v4.9.1 "" "@$(d 8)"
check "leaves out a signature tag" pass v4.9.1 "" "@$(d 9)"

# A release without ubuntu images is fine. Ubuntu images are listed when present.
tagfile ubuntu 1 false
check "a repository that is not required may have no image" pass v4.9.1 "hadron@$(d 10)"
tagfile ubuntu 1 false "v24.04-core-arm64-jetson-agx-orin-v4.9.1 12" "v24.04-core-arm64-jetson-orin-nx-v4.9.1 13"
check "lists the ubuntu images" pass v4.9.1 "ubuntu@$(d 12) reusable-factory.yaml"
check "lists every ubuntu image" pass v4.9.1 "ubuntu@$(d 13) reusable-factory.yaml"
tagfile ubuntu 1 false
# Bad quay.io answers fail the listing, for a repository that is required
# (hadron, second page) and for one that may have no image (ubuntu).
good_ubuntu="$(cat "$work/fake/ubuntu.1.json")"
good_hadron2="$(cat "$work/fake/hadron.2.json")"
echo '{"tags":[{"name":"v0.6.3-core-amd64-generic-v4.9.1-uki"' > "$work/fake/hadron.2.json"
check "a malformed second page fails" fail v4.9.1 "unreadable"
echo '{"tags":[]}' > "$work/fake/hadron.2.json"
check "a page without has_additional fails" fail v4.9.1 "unreadable"
echo '{"has_additional":false}' > "$work/fake/hadron.2.json"
check "a page without tags fails" fail v4.9.1 "unreadable"
echo '{"tags":null,"has_additional":false}' > "$work/fake/hadron.2.json"
check "a null tags value fails" fail v4.9.1 "unreadable"
echo '{"tags":[],"has_additional":false}' > "$work/fake/hadron.2.json"
check "an empty valid page is not an error" pass v4.9.1 "hadron@$(d 2)"
echo "$good_hadron2" > "$work/fake/hadron.2.json"
echo 'not json' > "$work/fake/ubuntu.1.json"
check "a malformed answer for a repository that may have no image fails" fail v4.9.1 "unreadable"
echo '{"tags":[],"has_additional":false}' > "$work/fake/ubuntu.1.json"
check "an empty ubuntu answer is not an error" pass v4.9.1 "hadron@$(d 10)"
echo "$good_ubuntu" > "$work/fake/ubuntu.1.json"

check "a release with no OS image fails" fail v4.9.2 "has no image for v4.9.2"
tagfile hadron 1 false "v0.6.3-core-amd64-generic-v4.9.1 2"
rm "$work/fake/auroraboot.1.json"; check "an unreadable answer fails" fail v4.9.1 "could not list"
tagfile auroraboot 1 false "v4.9.0 1"; check "a missing init image tag fails" fail v4.9.1 "has no tag v4.9.1"

echo "passed: $passed failed: $failed"
[ "$failed" -eq 0 ]
