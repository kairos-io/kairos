#!/usr/bin/env bash
#
# Runs scripts/prepare-kairos-init-binaries.sh in a scratch copy of the tree
# with a fake curl and checks that the edgevpn download is verified against the
# pinned sha256.
# Usage: prepare-kairos-init-binaries_test.sh

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

failed=0
passed=0

# setup: a scratch tree, a fake BIN_SOURCE and a fake curl that serves
# $work/served.tar.gz for any URL.
mkdir -p "$work/tree/scripts" "$work/tree/kairos-init" "$work/bin" "$work/src"
cp "$ROOT/scripts/prepare-kairos-init-binaries.sh" "$work/tree/scripts/"
echo v9.9.9 > "$work/tree/kairos-init/EDGEVPN_VERSION"
for f in kairos kairos-installer provider-kairos; do echo x > "$work/src/$f"; done
cat > "$work/bin/curl" <<'CURL'
#!/usr/bin/env bash
while [ $# -gt 0 ]; do
  [ "$1" = "-o" ] && out=$2
  url=$1
  shift
done
echo "$url" >> "$FAKE_CURL_LOG"
cp "$FAKE_TARBALL" "$out"
CURL
chmod +x "$work/bin/curl"

make_tarball() {
  local dir="$work/tb"
  rm -rf "$dir"; mkdir -p "$dir"
  printf '#!/bin/sh\necho %s\n' "$1" > "$dir/edgevpn"
  chmod +x "$dir/edgevpn"
  tar -czf "$work/served.tar.gz" -C "$dir" edgevpn
}

run() {
  rm -rf "$work/tree/kairos-init/pkg"
  PATH="$work/bin:$PATH" ARCH=amd64 BIN_SOURCE="$work/src" FIPS_STUBS=1 \
    FAKE_TARBALL="$work/served.tar.gz" FAKE_CURL_LOG="$work/curl.log" \
    "$work/tree/scripts/prepare-kairos-init-binaries.sh" >"$work/out" 2>&1
}

# check <name> <want: pass|fail> [output pattern]
check() {
  local rc=0
  run || rc=$?
  local got=pass
  [ "$rc" -ne 0 ] && got=fail
  if [[ "$got" == "$2" ]] && { [[ -z "${3:-}" ]] || grep -q "$3" "$work/out"; }; then
    passed=$((passed + 1)); echo "ok   $1"
  else
    failed=$((failed + 1)); echo "FAIL $1 (got $got, want $2)"; cat "$work/out"
  fi
}

make_tarball good
sum="$(sha256sum "$work/served.tar.gz" | awk '{print $1}')"
echo "$sum  edgevpn-v9.9.9-Linux-x86_64.tar.gz" > "$work/tree/kairos-init/EDGEVPN_SHA256SUMS"
check "matching checksum is accepted" pass

make_tarball tampered
check "tampered tarball is refused" fail "sha256 mismatch"
[ ! -e "$work/tree/kairos-init/pkg/bundled/binaries/edgevpn" ] || { failed=$((failed + 1)); echo "FAIL tampered binary was installed"; }

echo "$sum  edgevpn-v0.0.1-Linux-x86_64.tar.gz" > "$work/tree/kairos-init/EDGEVPN_SHA256SUMS"
make_tarball good
check "version with no pinned checksum is refused" fail "no pinned sha256"

rm -f "$work/tree/kairos-init/EDGEVPN_SHA256SUMS"
check "missing checksum file is refused" fail "no pinned sha256"

# The committed pins must cover every architecture the script downloads.
version="$(tr -d '[:space:]' < "$ROOT/kairos-init/EDGEVPN_VERSION")"
for arch in x86_64 arm64 riscv64; do
  if grep -q "  edgevpn-${version}-Linux-${arch}.tar.gz\$" "$ROOT/kairos-init/EDGEVPN_SHA256SUMS"; then
    passed=$((passed + 1)); echo "ok   committed pin for $arch"
  else
    failed=$((failed + 1)); echo "FAIL no committed pin for $version $arch"
  fi
done

echo "passed: $passed failed: $failed"
[ "$failed" -eq 0 ]
