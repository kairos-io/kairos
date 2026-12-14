#!/usr/bin/env python3
"""Compares the live settings of a GitHub repository with files in git.

Part of kairos-io/kairos#215, item 5.4. The script needs python3 (standard
library only) and the `gh` CLI, and nothing else in the repository, so another
repository can copy it with its fixtures.

Usage: settings-drift.py <owner/repo> <directory> [--api-dir DIR]

<directory> holds the expected state:
  rulesets/*.json         one file per ruleset, in the format of the ruleset
                          import. A file named org-*.json is an organization
                          ruleset that applies to the repository.
  environments/<name>.json  an environment: reviewers, prevent_self_review,
                          wait_timer, can_admins_bypass, deployment_branch_policy
                          and deployment_policies
  actions-settings.json   permissions, workflow and fork_pr_contributor_approval,
                          the repository Actions settings that are recorded

The live state is read with `gh api` (token from GH_TOKEN), following the pages of
the list endpoints (rulesets and deployment branch policies). With --api-dir it is
read from files named like the API path with "/" replaced by "__" (for example
rulesets__123.json; page n > 1 of a list is rulesets__page<n>.json), each
holding {"status": 200, "body": ...}. The tests use that and no network.

Output, one line each: `DRIFT <area>: <what differs>`, `NOT COMPARED <what>`,
`WARNING <what>` and a `RESULT` line. The exit status is 1 when anything drifted or could not be
read, and 0 otherwise. Exit 0 with a NOT COMPARED line is not a full pass: the
RESULT line says what was left out.

What is compared
  Rulesets: a live ruleset with no file, a file with no live ruleset, an
  enforcement that is not `active`, and any difference in target, conditions,
  rules or bypass_actors. Fields GitHub adds (id, source, source_type,
  created_at, updated_at, node_id, _links, current_user_can_bypass) are ignored.
  A value that is null, and a parameter that is at GitHub's default (see
  DEFAULTS), count as absent. Lists are compared as sets. A key that only the
  live ruleset has is a difference, so a weaker value of a key the file does not
  mention is caught.
  bypass_actors: only a reader with administration access sees them. When the
  live ruleset has no bypass_actors key they are reported as NOT COMPARED, and so
  are those of an organization ruleset, which stay hidden from repository
  administrators.
  Environments: required reviewers, prevent_self_review, wait_timer,
  can_admins_bypass, the deployment branch policy and its branch or tag
  policies. An environment that does not exist is a difference.
  Actions settings: each key the file lists. They are readable only with
  administration access. GitHub answers 403 to a fine-grained token that has
  Administration read-only (observed), so a 401, 403 or 404 is reported as NOT
  COMPARED, with the endpoint, and not as a failure. Nothing is claimed about
  which permission would work.
  Token: a 401 on the first call is reported as `DRIFT token` ("SETTINGS_READ_TOKEN
  is expired or revoked") and nothing else is read. When GitHub sends the
  github-authentication-token-expiration header, a WARNING line says so once
  less than 30 days are left (the formats "YYYY-MM-DD HH:MM:SS UTC" and with a
  numeric offset are read; any other value is ignored).
"""

import json
import os
import subprocess
import sys
from datetime import datetime, timedelta, timezone
from pathlib import Path

# GitHub fills these in; a file does not have to say them.
DEFAULTS = {
    ("pull_request", "dismissal_restriction"): {"allowed_actors": [], "enabled": False},
}
IGNORED = {"id", "source", "source_type", "created_at", "updated_at", "node_id", "_links", "current_user_can_bypass"}
UNREADABLE = (401, 403, 404)
# List endpoints answer 30 entries by default. The size is an environment
# variable so that the tests can paginate small fixtures.
# Warn when the token has less than this left. GitHub sends the expiry of a
# token that has one in the github-authentication-token-expiration header.
EXPIRY_WARNING = timedelta(days=30)
EXPIRY_HEADER = "github-authentication-token-expiration"
EXPIRY_FORMATS = ("%Y-%m-%d %H:%M:%S UTC", "%Y-%m-%d %H:%M:%S %z")
EXPIRED_TOKEN = "SETTINGS_READ_TOKEN is expired or revoked. See .github/rulesets/README.md to renew it."
PER_PAGE = int(os.environ.get("SETTINGS_DRIFT_PER_PAGE", "100"))


def canon(value):
    """Sorted keys, lists as sets, null values dropped."""
    if isinstance(value, dict):
        return {k: canon(v) for k, v in sorted(value.items()) if v is not None}
    if isinstance(value, list):
        return sorted((canon(v) for v in value), key=lambda v: json.dumps(v, sort_keys=True))
    return value


def short(value):
    return json.dumps(value, sort_keys=True)


def diff(want, got, path=""):
    """Differences between two canonical values, as `path: file X, live Y`."""
    if isinstance(want, dict) and isinstance(got, dict):
        out = []
        for key in sorted(set(want) | set(got)):
            sub = f"{path}.{key}" if path else key
            if key not in want:
                out.append(f"{sub}: file has none, live {short(got[key])}")
            elif key not in got:
                out.append(f"{sub}: file {short(want[key])}, live has none")
            else:
                out += diff(want[key], got[key], sub)
        return out
    if isinstance(want, list) and isinstance(got, list):
        only_file = [v for v in want if v not in got]
        only_live = [v for v in got if v not in want]
        out = []
        if only_file:
            out.append(f"{path}: only in file {short(only_file)}")
        if only_live:
            out.append(f"{path}: only live {short(only_live)}")
        return out
    return [] if want == got else [f"{path}: file {short(want)}, live {short(got)}"]


class Api:
    def __init__(self, repo, api_dir):
        self.repo = repo
        self.api_dir = api_dir
        self.token_expiry = None  # the header value, when GitHub sent one

    def get(self, path, page=None):
        """(status, body). A file or a gh answer that cannot be read is (0, None).

        With a page, the answer is that page of a list endpoint. Page 1 of a
        recorded answer is the file of the path, page n > 1 is <path>__page<n>.
        """
        if self.api_dir:
            name = path.replace("/", "__") + (f"__page{page}" if page and page > 1 else "")
            f = Path(self.api_dir) / (name + ".json")
            if not f.exists():
                return 404, None
            data = json.loads(f.read_text())
            self.token_expiry = (data.get("headers") or {}).get(EXPIRY_HEADER) or self.token_expiry
            return data["status"], data["body"]
        query = f"?per_page={PER_PAGE}&page={page}" if page else ""
        proc = subprocess.run(["gh", "api", "-i", f"repos/{self.repo}/{path}{query}"], capture_output=True, text=True)
        head, sep, body = proc.stdout.replace("\r\n", "\n").partition("\n\n")
        for line in head.splitlines()[1:]:
            name, _, value = line.partition(":")
            if name.strip().lower() == EXPIRY_HEADER:
                self.token_expiry = value.strip()
        try:
            status = int(head.split()[1])
            return status, (json.loads(body) if body.strip() else None)
        except (IndexError, ValueError):
            return 0, None


    def get_all(self, path, key=None):
        """(status, entries) of every page of a list endpoint.

        The entries are the answer itself, or its `key` member for the endpoints
        that wrap the list in an object. A page that cannot be read ends it with
        that page's status.
        """
        entries, page = [], 1
        while True:
            status, body = self.get(path, page)
            if status != 200:
                return status, None
            items = body.get(key) if key and isinstance(body, dict) else body
            if not isinstance(items, list):
                return status, None
            entries += items
            if len(items) < PER_PAGE:
                return 200, entries
            page += 1


class Report:
    def __init__(self):
        self.drift = []
        self.not_compared = []
        self.warnings = []
        self.compared = {"rulesets": 0, "environments": 0, "actions settings": 0}

    def add(self, area, text):
        self.drift.append(f"DRIFT {area}: {text}")

    def warn(self, text):
        self.warnings.append(f"WARNING {text}")


def ruleset_view(doc):
    """The comparable part of a ruleset."""
    rules = {}
    for rule in doc.get("rules") or []:
        params = dict(rule.get("parameters") or {})
        for (rtype, key), default in DEFAULTS.items():
            if rule["type"] == rtype and key in params and canon(params[key]) == canon(default):
                del params[key]
        name, n = rule["type"], 1
        while name in rules:
            n += 1
            name = f"{rule['type']}#{n}"
        rules[name] = params
    return canon({"target": doc.get("target"), "conditions": doc.get("conditions") or {}, "rules": rules})


def bypass_view(doc):
    return canon(doc.get("bypass_actors") or [])


def compare_rulesets(api, directory, report):
    status, listing = api.get_all("rulesets")
    if status == 401:
        # Bad credentials. The rulesets of a public repository are readable
        # without a token, so a 401 on the first call means the token is
        # refused, and every other call would be refused too.
        report.add("token", EXPIRED_TOKEN)
        return False
    if status != 200 or not isinstance(listing, list):
        report.add("rulesets", f"could not read the live rulesets (HTTP {status})")
        return True
    files = {}
    for f in sorted((directory / "rulesets").glob("*.json")):
        doc = json.loads(f.read_text())
        files[(f.name.startswith("org-"), doc["name"])] = (f.name, doc)
    live = {}
    for item in listing:
        status, doc = api.get(f"rulesets/{item['id']}")
        if status != 200:
            report.add(f"ruleset '{item['name']}'", f"could not read it (HTTP {status})")
            continue
        live[(item["source_type"] == "Organization", item["name"])] = doc | {"source_type": item["source_type"]}

    bypass_hidden, org_hidden = [], []
    for key in sorted(set(files) | set(live)):
        is_org, name = key
        shown = ("organization ruleset '%s'" if is_org else "ruleset '%s'") % name
        if key not in live:
            report.add(shown, f"{files[key][0]} has no live ruleset")
            continue
        doc = live[key]
        report.compared["rulesets"] += 1
        if doc.get("enforcement") != "active":
            report.add(shown, f"enforcement is '{doc.get('enforcement')}', want 'active'")
        if key not in files:
            report.add(shown, "is live and has no file in git")
            continue
        fname, want = files[key]
        for line in diff(ruleset_view(want), ruleset_view(doc)):
            report.add(shown, f"{fname}: {line}")
        if is_org:
            org_hidden.append(name)
        elif "bypass_actors" in doc:
            for line in diff({"bypass_actors": bypass_view(want)}, {"bypass_actors": bypass_view(doc)}):
                report.add(shown, f"{fname}: {line}")
        else:
            bypass_hidden.append(name)
    if bypass_hidden:
        report.not_compared.append(f"bypass actors of the rulesets {', '.join(bypass_hidden)}: the token cannot see them (it needs administration access)")
    if org_hidden:
        report.not_compared.append(f"bypass actors of the organization rulesets {', '.join(org_hidden)}: hidden from repository administrators")
    return True


def reviewer_name(entry):
    who = entry.get("reviewer") or {}
    return {"type": entry.get("type"), "name": who.get("slug") or who.get("login")}


def environment_view(doc, policies):
    reviewers, prevent_self, wait = [], None, 0
    for rule in doc.get("protection_rules") or []:
        if "reviewers" in rule:
            reviewers = [reviewer_name(r) for r in rule["reviewers"]]
            prevent_self = rule.get("prevent_self_review")
        if "wait_timer" in rule:
            wait = rule["wait_timer"]
    return canon({
        "reviewers": reviewers,
        "prevent_self_review": prevent_self,
        "wait_timer": wait,
        "can_admins_bypass": doc.get("can_admins_bypass"),
        "deployment_branch_policy": doc.get("deployment_branch_policy") or {},
        "deployment_policies": [{"type": p.get("type"), "name": p.get("name")} for p in policies],
    })


def compare_environments(api, directory, report):
    for f in sorted((directory / "environments").glob("*.json")):
        want = json.loads(f.read_text())
        name = want["name"]
        status, doc = api.get(f"environments/{name}")
        if status == 404:
            report.add(f"environment '{name}'", "does not exist")
            continue
        if status != 200:
            report.add(f"environment '{name}'", f"could not read it (HTTP {status})")
            continue
        policies = []
        if (doc.get("deployment_branch_policy") or {}).get("custom_branch_policies"):
            pstatus, policies = api.get_all(f"environments/{name}/deployment-branch-policies", "branch_policies")
            if pstatus != 200:
                report.add(f"environment '{name}'", f"could not read its deployment policies (HTTP {pstatus})")
                continue
        report.compared["environments"] += 1
        expected = canon({k: v for k, v in want.items() if k != "name"} | {})
        expected["deployment_policies"] = canon(want.get("deployment_policies") or [])
        expected["reviewers"] = canon([{"type": r.get("type"), "name": r.get("slug") or r.get("login")} for r in want.get("reviewers") or []])
        for line in diff(expected, environment_view(doc, policies)):
            report.add(f"environment '{name}'", f"{f.name}: {line}")


ACTIONS_SECTIONS = {
    "permissions": "actions/permissions",
    "workflow": "actions/permissions/workflow",
    "fork_pr_contributor_approval": "actions/permissions/fork-pr-contributor-approval",
}


def compare_actions(api, directory, report):
    f = directory / "actions-settings.json"
    if not f.exists():
        return
    want = json.loads(f.read_text())
    for section, path in ACTIONS_SECTIONS.items():
        if section not in want:
            continue
        status, doc = api.get(path)
        if status == 403:
            report.not_compared.append(
                f"Actions settings '{section}' ({path}, HTTP 403): the endpoint refuses a fine-grained token "
                "that has Administration read-only. No other permission has been tried")
            continue
        if status in UNREADABLE:
            report.not_compared.append(f"Actions settings '{section}' ({path}, HTTP {status}): not readable with this token")
            continue
        if status != 200 or not isinstance(doc, dict):
            report.add(f"actions settings '{section}'", f"could not read them (HTTP {status})")
            continue
        report.compared["actions settings"] += 1
        got = {k: doc.get(k) for k in want[section]}
        for line in diff(canon(want[section]), canon(got), section):
            report.add("actions settings", f"{f.name}: {line}")


def check_token_expiry(api, report, now=None):
    if not api.token_expiry:
        return
    for fmt in EXPIRY_FORMATS:
        try:
            expires = datetime.strptime(api.token_expiry, fmt)
        except ValueError:
            continue
        expires = expires if expires.tzinfo else expires.replace(tzinfo=timezone.utc)
        left = expires - (now or datetime.now(timezone.utc))
        if left < EXPIRY_WARNING:
            report.warn(f"the token expires in {max(left.days, 0)} days ({api.token_expiry}). See .github/rulesets/README.md to renew it.")
        return


def main(argv):
    args = [a for a in argv[1:] if not a.startswith("--")]
    api_dir = None
    if "--api-dir" in argv:
        api_dir = argv[argv.index("--api-dir") + 1]
        args.remove(api_dir)
    if len(args) != 2:
        print("usage: settings-drift.py <owner/repo> <directory> [--api-dir DIR]", file=sys.stderr)
        return 2
    repo, directory = args[0], Path(args[1])
    api = Api(repo, api_dir)
    report = Report()
    if compare_rulesets(api, directory, report):
        compare_environments(api, directory, report)
        compare_actions(api, directory, report)
    check_token_expiry(api, report)

    for line in report.warnings:
        print(line)
    for line in report.drift:
        print(line)
    for item in report.not_compared:
        print(f"NOT COMPARED {item}")
    counts = ", ".join(f"{n} {what}" for what, n in report.compared.items())
    if report.drift:
        print(f"RESULT drift found in {repo}: {len(report.drift)} differences (compared {counts})")
        return 1
    if report.not_compared:
        print(f"RESULT no drift in what was compared in {repo} ({counts}). Some settings were NOT compared, see above.")
    else:
        print(f"RESULT no drift in {repo} (compared {counts})")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
