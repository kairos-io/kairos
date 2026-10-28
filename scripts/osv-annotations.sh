#!/usr/bin/env bash
#
# Prints one GitHub Actions error annotation per finding that stops a release,
# so the advisory ids appear in the job log and on the run page.
#
#   osv-annotations.sh <findings.json> <high|any>
#
# <findings.json> is the output of osv-findings.sh. With "high" only the
# findings marked blocking are printed. With any other value every finding is.

set -euo pipefail

if [ "$#" -ne 2 ]; then
  echo "usage: $0 <findings.json> <high|any>" >&2
  exit 2
fi

jq -r --arg block_on "$2" '
  .[]
  | select($block_on != "high" or .blocking)
  | (if .severity == "UNKNOWN" then "severity unknown" else "severity \(.severity)" end) as $label
  | "::error title=\(.id) (\($label))::\(.id) in \(.module) "
    + (if .severity == "UNKNOWN"
       then "has no severity in the advisory data, which counts as blocking."
       else "has severity \(.severity)." end)
    + " See https://osv.dev/\(.id)"' "$1"
