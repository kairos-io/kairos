#!/usr/bin/env bash
#
# Runs scripts/list-supported-releases.sh against a fake `gh` and checks the
# releases it selects.
# Usage: list-supported-releases_test.sh

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SCRIPT="$ROOT/scripts/list-supported-releases.sh"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
failed=0
passed=0

# The fake answers `release list` with $FAKE_RELEASES and `pr list` with
# $FAKE_BASES, one name per line, applying the --jq expression as plain lines.
mkdir -p "$work/bin"
cat > "$work/bin/gh" <<'GH'
#!/usr/bin/env bash
case "$1 $2" in
  "release list") printf '%s\n' $FAKE_RELEASES ;;
  "pr list") printf '%s\n' $FAKE_BASES ;;
esac
GH
chmod +x "$work/bin/gh"

# check <name> <releases> <pr bases> <expected, space separated>
check() {
  local got
  got="$(PATH="$work/bin:$PATH" FAKE_RELEASES="$2" FAKE_BASES="$3" MIN_VERSION="${MIN_VERSION:-}" "$SCRIPT" | tr '\n' ' ' | sed 's/ $//')"
  if [[ "$got" == "$4" ]]; then
    passed=$((passed + 1)); echo "ok   $1"
  else
    failed=$((failed + 1)); echo "FAIL $1: got '$got', want '$4'"
  fi
}

RELEASES="v4.9.1 v4.8.0 v4.9.2-rc1 v4.10.0 v4.9.0 v4.3.2 v3.0.0 weekly"
check "the three highest final releases, in version order" "$RELEASES" "master" "v4.9.0 v4.9.1 v4.10.0"
check "an open backport adds its release" "$RELEASES" "master release/v4.3.2" "v4.3.2 v4.9.0 v4.9.1 v4.10.0"
check "a backport already in the top three is listed once" "$RELEASES" "release/v4.9.1" "v4.9.0 v4.9.1 v4.10.0"
check "a backport branch without a published release is left out" "$RELEASES" "release/v4.3.3" "v4.9.0 v4.9.1 v4.10.0"
check "a branch that is not a release tag is left out" "$RELEASES" "release/1.6.1 release/next" "v4.9.0 v4.9.1 v4.10.0"
check "fewer than three releases" "v1.0.0" "master" "v1.0.0"

MIN_VERSION=v4.9.1 check "a release below the minimum is not one of the highest" "v4.7.0 v4.8.0 v4.9.1" "master" "v4.9.1"
MIN_VERSION=v4.9.1 check "the highest three are counted at or above the minimum" "v4.7.0 v4.9.1 v4.9.2 v4.10.0 v4.11.0" "master" "v4.9.2 v4.10.0 v4.11.0"
MIN_VERSION=v4.9.1 check "an open backport below the minimum is left out" "$RELEASES" "release/v4.3.2 release/v4.9.1" "v4.9.1 v4.10.0"
MIN_VERSION=v4.9.1 check "nothing at or above the minimum selects nothing" "v4.7.0 v4.8.0" "release/v4.8.0" ""
MIN_VERSION=v4.10.0 check "the minimum itself is included" "v4.9.1 v4.10.0" "master" "v4.10.0"

echo "passed: $passed failed: $failed"
[ "$failed" -eq 0 ]
