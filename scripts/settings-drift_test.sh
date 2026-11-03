#!/usr/bin/env bash
#
# Runs scripts/settings-drift.py on recorded API answers (no network) and
# checks each kind of difference. The fixtures in scripts/settings-drift-fixtures
# are the answers of the public API for kairos-io/kairos (live/) and the
# expected files (git/). The baseline drops the disabled ruleset that has no
# file, and adds the answers only an administrator gets, so that it matches.
# Usage: settings-drift_test.sh

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
CHECK="$ROOT/scripts/settings-drift.py"
FIX="$ROOT/scripts/settings-drift-fixtures"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
failed=0
passed=0

ids() { # ids <name> <source_type>: the id of a live ruleset
  jq -r --arg n "$1" --arg s "$2" '.body[] | select(.name == $n and .source_type == $s) | .id' "$work/live/rulesets.json"
}
edit() { # edit <live file name> <jq filter on .body>
  jq "$2" "$work/live/$1.json" > "$work/tmp" && mv "$work/tmp" "$work/live/$1.json"
}
reset() {
  rm -rf "${work:?}/live" "${work:?}/git"
  cp -r "$FIX/live" "$work/live"; cp -r "$FIX/git" "$work/git"
  edit rulesets '.body |= map(select(.name != "lock-master-merges"))'
}
admin() { # the answers only an administrator gets
  for name in main main-merge-queue releases release-tags-immutable; do
    local id; id="$(ids "$name" Repository)"
    jq --slurpfile want "$work/git/rulesets/$name.json" '.body.bypass_actors = $want[0].bypass_actors' "$work/live/rulesets__$id.json" > "$work/tmp" && mv "$work/tmp" "$work/live/rulesets__$id.json"
  done
  printf '{"status":200,"body":{"enabled":true,"allowed_actions":"all","sha_pinning_required":false}}' > "$work/live/actions__permissions.json"
  printf '{"status":200,"body":{"default_workflow_permissions":"write","can_approve_pull_request_reviews":true}}' > "$work/live/actions__permissions__workflow.json"
  printf '{"status":200,"body":{"approval_policy":"first_time_contributors"}}' > "$work/live/actions__permissions__fork-pr-contributor-approval.json"
}

# check <name> <want pass|fail> <pattern>...: runs the checker on the current work dirs
check() {
  local name=$1 want=$2 rc=0
  shift 2
  "$CHECK" kairos-io/kairos "$work/git" --api-dir "$work/live" > "$work/out" 2>&1 || rc=$?
  local got=pass ok=1
  [[ $rc -ne 0 ]] && got=fail
  [[ "$got" == "$want" ]] || ok=0
  for pattern in "$@"; do grep -qF -- "$pattern" "$work/out" || ok=0; done
  if [[ $ok -eq 1 ]]; then passed=$((passed + 1)); echo "ok   $name"
  else failed=$((failed + 1)); echo "FAIL $name (got $got, want $want)"; cat "$work/out"; fi
}

MAIN="$(jq -r '.body[] | select(.name == "main" and .source_type == "Repository") | .id' "$FIX/live/rulesets.json")"
ORG="$(jq -r '.body[] | select(.source_type == "Organization") | .id' "$FIX/live/rulesets.json")"
LOCK="$(jq -r '.body[] | select(.name == "lock-master-merges") | .id' "$FIX/live/rulesets.json")"

reset
check "the recorded state has no drift, and says what was not compared" pass \
  "RESULT no drift in what was compared" "NOT COMPARED bypass actors of the rulesets" \
  "NOT COMPARED bypass actors of the organization rulesets" "NOT COMPARED Actions settings 'permissions'"
if grep -q "^RESULT no drift in kairos-io/kairos" "$work/out"; then failed=$((failed + 1)); echo "FAIL a partial comparison was reported as a full pass"; else passed=$((passed + 1)); echo "ok   a partial comparison is not reported as a full pass"; fi

reset; admin
check "with the administrator answers there is nothing left out except the organization bypass" pass \
  "NOT COMPARED bypass actors of the organization rulesets"
if grep -q "NOT COMPARED bypass actors of the rulesets\|NOT COMPARED Actions" "$work/out"; then failed=$((failed + 1)); echo "FAIL left out although it was readable"; else passed=$((passed + 1)); echo "ok   nothing readable is left out"; fi

# Rulesets
reset
cp "$FIX/live/rulesets__$LOCK.json" "$work/live/"
jq -s '.[0].body += [.[1].body | {id, name, target, source_type, source, enforcement}] | .[0]' "$FIX/live/rulesets.json" "$FIX/live/rulesets__$LOCK.json" > "$work/live/rulesets.json"
check "a live ruleset with no file" fail "DRIFT ruleset 'lock-master-merges': is live and has no file in git"
check "a disabled live ruleset" fail "DRIFT ruleset 'lock-master-merges': enforcement is 'disabled', want 'active'"

reset; rm "$work/git/rulesets/releases.json"
check "a live ruleset whose file is gone" fail "DRIFT ruleset 'releases': is live and has no file in git"
reset; cp "$work/git/rulesets/releases.json" "$work/git/rulesets/extra.json"; jq '.name = "extra"' "$work/git/rulesets/extra.json" > "$work/tmp" && mv "$work/tmp" "$work/git/rulesets/extra.json"
check "a file whose ruleset is not live" fail "DRIFT ruleset 'extra': extra.json has no live ruleset"

reset; edit "rulesets__$MAIN" '.body.enforcement = "evaluate"'
check "enforcement that is not active" fail "DRIFT ruleset 'main': enforcement is 'evaluate', want 'active'"

reset; edit "rulesets__$MAIN" '(.body.rules[] | select(.type == "pull_request") | .parameters.require_code_owner_review) = false'
check "a weaker review rule" fail "DRIFT ruleset 'main': main.json: rules.pull_request.require_code_owner_review: file true, live false"
reset; edit "rulesets__$MAIN" '(.body.rules[] | select(.type == "pull_request") | .parameters.brand_new_setting) = true'
check "a key only the live ruleset has" fail "rules.pull_request.brand_new_setting: file has none, live true"
reset; edit "rulesets__$MAIN" '.body.rules |= map(select(.type != "non_fast_forward"))'
check "a rule that is gone" fail "DRIFT ruleset 'main': main.json: rules.non_fast_forward: file {}, live has none"
reset; edit "rulesets__$MAIN" '(.body.rules[] | select(.type == "required_status_checks") | .parameters.required_status_checks) |= map(select(.context != "qa-gate"))'
check "a required check that is gone" fail "required_status_checks: only in file"
reset; edit "rulesets__$MAIN" '.body.conditions.ref_name.include = ["refs/heads/other"]'
check "a different condition" fail "DRIFT ruleset 'main': main.json: conditions.ref_name.include"
reset; edit "rulesets__$MAIN" '(.body.rules[] | select(.type == "pull_request") | .parameters.dismissal_restriction) = {"allowed_actors": [], "enabled": true}'
check "a dismissal restriction that is not GitHub's default" fail "dismissal_restriction"
reset; edit "rulesets__$MAIN" '.body.rules |= reverse | .body.conditions.ref_name.include |= reverse'
check "a different order is not a difference" pass "RESULT no drift"
reset; edit "rulesets__$ORG" '(.body.rules[] | select(.type == "pull_request") | .parameters.require_code_owner_review) = true'
check "the organization ruleset differs" fail "DRIFT organization ruleset 'main': org-main.json: rules.pull_request.require_code_owner_review: file false, live true"

# bypass actors
reset; admin; edit "rulesets__$MAIN" '.body.bypass_actors += [{"actor_id": 5, "actor_type": "RepositoryRole", "bypass_mode": "always"}]'
check "an added bypass actor" fail "DRIFT ruleset 'main': main.json: bypass_actors: only live"
reset; admin; edit "rulesets__$MAIN" '.body.bypass_actors = []'
check "a removed bypass actor" fail "DRIFT ruleset 'main': main.json: bypass_actors: only in file"
reset; admin; edit "rulesets__$MAIN" '.body.bypass_actors |= map(del(.actor_id))'
check "a null actor_id and a missing one are the same" pass "RESULT no drift"
reset; admin; edit "rulesets__$ORG" '.body.bypass_actors = [{"actor_id": 1, "actor_type": "RepositoryRole", "bypass_mode": "always"}]'
check "the bypass actors of the organization ruleset are not compared" pass "NOT COMPARED bypass actors of the organization rulesets"

# the release environment
reset; admin
edit environments__release '.body.protection_rules |= map(select(has("reviewers") | not))'
check "the required reviewers are removed" fail "DRIFT environment 'release': release.json: reviewers: only in file"
reset; admin
edit environments__release '(.body.protection_rules[] | select(has("reviewers")) | .prevent_self_review) = true'
check "prevent_self_review changes" fail "DRIFT environment 'release': release.json: prevent_self_review: file false, live true"
reset; admin
edit environments__release '.body.protection_rules += [{"type": "wait_timer", "wait_timer": 30}]'
check "a wait timer appears" fail "DRIFT environment 'release': release.json: wait_timer: file 0, live 30"
reset; admin
edit environments__release '.body.can_admins_bypass = false'
check "administrators can no longer bypass" fail "release.json: can_admins_bypass: file true, live false"
reset; admin
edit environments__release__deployment-branch-policies '.body.branch_policies = [{"name": "main", "type": "branch"}]'
check "the deployment policy changes" fail "DRIFT environment 'release': release.json: deployment_policies"
reset; admin
edit environments__release '.body.deployment_branch_policy = null'
check "deployments are no longer restricted" fail "DRIFT environment 'release': release.json: deployment_branch_policy"
reset; admin; rm "$work/live/environments__release.json"
check "the environment is gone" fail "DRIFT environment 'release': does not exist"
reset; admin
edit environments__release '(.body.protection_rules[] | select(has("reviewers")) | .reviewers) = [{"type": "Team", "reviewer": {"slug": "someone-else"}}]'
check "another team reviews" fail "DRIFT environment 'release': release.json: reviewers"

# Actions settings
for case in \
  'permissions|allowed_actions|selected|permissions.allowed_actions: file "all", live "selected"' \
  'permissions|sha_pinning_required|true|permissions.sha_pinning_required: file false, live true' \
  'permissions__workflow|default_workflow_permissions|read|workflow.default_workflow_permissions: file "write", live "read"' \
  'permissions__workflow|can_approve_pull_request_reviews|false|workflow.can_approve_pull_request_reviews: file true, live false' \
  'permissions__fork-pr-contributor-approval|approval_policy|all_external_contributors|fork_pr_contributor_approval.approval_policy: file "first_time_contributors", live "all_external_contributors"'; do
  IFS='|' read -r file key value want <<< "$case"
  reset; admin
  edit "actions__$file" ".body.$key = (\"$value\" | if . == \"true\" then true elif . == \"false\" then false else . end)"
  check "Actions setting $key changes" fail "DRIFT actions settings: actions-settings.json: $want"
done
reset; admin; printf '{"status":403,"body":{"message":"Resource not accessible by personal access token"}}' > "$work/live/actions__permissions__workflow.json"
check "an Actions endpoint that refuses the token is left out, not failed" pass \
  "NOT COMPARED Actions settings 'workflow' (actions/permissions/workflow, HTTP 403): the endpoint refuses a fine-grained token that has Administration read-only. No other permission has been tried"
if grep -q "needs administration access" <<< "$(grep "Actions settings" "$work/out")"; then failed=$((failed + 1)); echo "FAIL the Actions message still claims a cause"; else passed=$((passed + 1)); echo "ok   the Actions message claims no cause"; fi

# A refused token: every call answers 401, and the first one stops the run.
reset; admin
for f in "$work"/live/*.json; do printf '{"status":401,"body":{"message":"Bad credentials"}}' > "$f"; done
check "an expired or revoked token fails with one message" fail \
  "DRIFT token: SETTINGS_READ_TOKEN is expired or revoked. See .github/rulesets/README.md to renew it." "RESULT drift found in kairos-io/kairos: 1 differences"
if [[ "$(grep -c '^DRIFT' "$work/out")" -eq 1 ]]; then passed=$((passed + 1)); echo "ok   nothing but the token message is reported"; else failed=$((failed + 1)); echo "FAIL more than the token message"; cat "$work/out"; fi

# The token expiry header, when GitHub sends it.
with_expiry() { jq --arg e "$1" '.headers = {"github-authentication-token-expiration": $e}' "$work/live/rulesets.json" > "$work/tmp" && mv "$work/tmp" "$work/live/rulesets.json"; }
reset; admin; with_expiry "$(date -u -d '+10 days' '+%Y-%m-%d %H:%M:%S UTC')"
check "a token with 10 days left is warned about" pass "WARNING the token expires in 9 days" "See .github/rulesets/README.md to renew it."
reset; admin; with_expiry "$(date -u -d '+10 days' '+%Y-%m-%d %H:%M:%S %z')"
check "an expiry with a numeric offset is read" pass "WARNING the token expires in"
reset; admin; with_expiry "$(date -u -d '+90 days' '+%Y-%m-%d %H:%M:%S UTC')"
check "a token with 90 days left is not warned about" pass "RESULT no drift in what was compared"
if grep -q "^WARNING" "$work/out"; then failed=$((failed + 1)); echo "FAIL a warning for 90 days"; else passed=$((passed + 1)); echo "ok   no warning for 90 days"; fi
reset; admin; with_expiry "sometime next year"
check "an expiry that cannot be read is ignored" pass "RESULT no drift in what was compared"
reset; admin; with_expiry "$(date -u -d '+10 days' '+%Y-%m-%d %H:%M:%S UTC')"; edit rulesets '.body |= map(select(.name != "releases"))'
check "a warning does not hide a drift" fail "WARNING the token expires" "DRIFT ruleset 'releases'"
reset; printf '{"status":500,"body":null}' > "$work/live/rulesets.json"
check "an unreadable ruleset list fails" fail "could not read the live rulesets (HTTP 500)"

# Pagination: with a page size of 3 the five rulesets are on two pages, and the
# two deployment policies of the environment are on two pages of size 1.
split_rulesets() {
  jq '.body |= .[0:3]' "$work/live/rulesets.json" > "$work/tmp"
  jq '.body |= .[3:]' "$work/live/rulesets.json" > "$work/live/rulesets__page2.json"
  mv "$work/tmp" "$work/live/rulesets.json"
}
reset; admin; split_rulesets
SETTINGS_DRIFT_PER_PAGE=3 check "rulesets on two pages are all compared" pass "5 rulesets" "RESULT no drift in what was compared"
reset; admin; split_rulesets; rm "$work/live/rulesets__page2.json"
SETTINGS_DRIFT_PER_PAGE=3 check "a page that cannot be read is not ignored" fail "could not read the live rulesets (HTTP 404)"
reset; admin; split_rulesets
edit "rulesets__page2" '.body |= map(select(.name != "releases"))'
SETTINGS_DRIFT_PER_PAGE=3 check "a ruleset that is missing from the later page is reported" fail "DRIFT ruleset 'releases': releases.json has no live ruleset"
reset; admin; split_rulesets
jq -n '{status: 200, body: {total_count: 4, branch_policies: [{name: "v*", type: "tag"}, {name: "a", type: "branch"}, {name: "b", type: "branch"}]}}' > "$work/live/environments__release__deployment-branch-policies.json"
jq -n '{status: 200, body: {total_count: 4, branch_policies: [{name: "c", type: "branch"}]}}' > "$work/live/environments__release__deployment-branch-policies__page2.json"
SETTINGS_DRIFT_PER_PAGE=3 check "a deployment policy on the second page is seen" fail "DRIFT environment 'release': release.json: deployment_policies: only live" '"name": "c"'
jq '.deployment_policies += [{"type": "branch", "name": "a"}, {"type": "branch", "name": "b"}, {"type": "branch", "name": "c"}]' "$work/git/environments/release.json" > "$work/tmp" && mv "$work/tmp" "$work/git/environments/release.json"
SETTINGS_DRIFT_PER_PAGE=3 check "deployment policies on two pages are all compared" pass "RESULT no drift in what was compared"

echo "passed: $passed failed: $failed"
[ "$failed" -eq 0 ]
