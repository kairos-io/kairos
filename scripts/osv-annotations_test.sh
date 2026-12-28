#!/usr/bin/env bash
#
# Runs scripts/osv-annotations.sh against small findings lists and checks the
# workflow commands it prints.

set -euo pipefail

SCRIPT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/osv-annotations.sh"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

failed=0
passed=0

# check <name> <findings> <block-on> <want output>
check() {
  local name="$1" findings="$2" block_on="$3" want="$4" got
  printf '%s' "$findings" > "$TMP/findings.json"
  got="$("$SCRIPT" "$TMP/findings.json" "$block_on")"
  if [ "$got" = "$want" ]; then
    passed=$((passed + 1))
  else
    echo "FAIL: $name" >&2
    echo "want:" >&2
    echo "$want" >&2
    echo "got:" >&2
    echo "$got" >&2
    failed=$((failed + 1))
  fi
}

FINDINGS='[
  {"id":"GO-2026-0001","module":"stdlib@1.27.4","severity":"UNKNOWN","blocking":true},
  {"id":"GHSA-aaaa","module":"example.com/mod@v1.0.0","severity":"HIGH","blocking":true},
  {"id":"GHSA-bbbb","module":"example.com/mod@v1.0.0","severity":"MEDIUM","blocking":false}
]'

check 'block-on high prints the blocking findings only' "$FINDINGS" high \
'::error title=GO-2026-0001 (severity unknown)::GO-2026-0001 in stdlib@1.27.4 has no severity in the advisory data, which counts as blocking. See https://osv.dev/GO-2026-0001
::error title=GHSA-aaaa (severity HIGH)::GHSA-aaaa in example.com/mod@v1.0.0 has severity HIGH. See https://osv.dev/GHSA-aaaa'

check 'block-on any prints every finding' "$FINDINGS" any \
'::error title=GO-2026-0001 (severity unknown)::GO-2026-0001 in stdlib@1.27.4 has no severity in the advisory data, which counts as blocking. See https://osv.dev/GO-2026-0001
::error title=GHSA-aaaa (severity HIGH)::GHSA-aaaa in example.com/mod@v1.0.0 has severity HIGH. See https://osv.dev/GHSA-aaaa
::error title=GHSA-bbbb (severity MEDIUM)::GHSA-bbbb in example.com/mod@v1.0.0 has severity MEDIUM. See https://osv.dev/GHSA-bbbb'

check 'no findings prints nothing' '[]' high ''

echo "passed: $passed, failed: $failed"
[ "$failed" -eq 0 ]
