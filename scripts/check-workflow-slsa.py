#!/usr/bin/env python3
"""Checks GitHub workflows against the SLSA rules that must not regress.

Part of kairos-io/kairos#215, item 5.3. The script depends only on python3 and
PyYAML, and on nothing else in the repository, so another repository can copy
it with its fixtures and its allowlist.

Usage: check-workflow-slsa.py <workflows directory> [allowlist file]

Every *.yaml and *.yml file of the directory is checked. The allowlist is a
YAML file, by default none. Exit status 1 when a rule is broken, with one
message per violation naming the file, the job, the rule and what to do.

Rules
  1  no-provenance-false: no `provenance: false` (also "false" as a string)
     in a `with:` block, and no `--provenance=false` or `provenance=false` in a
     `run:` block. Without provenance, a build leaves nothing that says how the
     artifact was made.
  2  push-needs-provenance: a `docker/build-push-action` step that pushes
     (`push: true`, a `push:` expression, or `push=true` or `type=registry` in
     `outputs:`, which is what `push` stands for) must set
     `provenance`. A step that does not push is out of scope: it publishes
     nothing, so there is nothing for provenance to describe.
  3  id-token-only-for-signing: a job with `id-token: write` (set on the job,
     or inherited from the workflow when the job sets no `permissions`) must
     either have a step that signs or attests (a `run:` block with `cosign
     sign`, `cosign sign-blob`, `cosign attest` or `cosign attest-blob`, or a
     step using actions/attest-build-provenance or actions/attest; commented-out
     lines do not count), or only call a reusable workflow (`uses:` on the job
     and no steps), because a caller has to grant what the callee needs. Any other
     job must be named in the allowlist. A build job that holds the OIDC token
     lets build steps reach the signing identity. `cosign verify` and
     sigstore/cosign-installer do not count: verifying needs no token.
  4  no-socket-with-id-token: a job with `id-token: write` must not mount
     docker.sock (a `-v`, `--volume` or `--mount` of it in a `run:` block, with the
     argument attached or detached and shell continuations joined, or
     in the job's container or services volumes). A container that can talk to
     the host's Docker daemon can run anything next to the token. This rule has
     no allowlist. Limit: it reads the workflow files only. A mount inside a
     script that a step calls (scripts/build-iso.sh, for example) is not seen,
     so a pass is not a guarantee that no such job mounts the socket.
  5  reusable-needs-permissions: a workflow that has a `workflow_call` trigger
     must declare `permissions:` at the top level. Without it, a job that sets
     none inherits the caller's permissions, id-token: write included, and rule
     3 cannot see that in the file on its own. `permissions: {}` is a valid
     declaration.

Allowlist format (for rule 3 only), a YAML list. Each entry names a job and the
reason it holds `id-token: write` without signing:

  - workflow: scorecards.yaml
    job: analysis
    reason: OpenSSF Scorecard publishes its results with the OIDC token

An entry with no workflow, no job or an empty reason fails the check, and so
does an entry that matches no job that needs it, so the list cannot go stale.
"""

import os
import re
import sys

import yaml

SIGNING_USES = ("actions/attest-build-provenance", "actions/attest@", "actions/attest/")
# Only commands that need the OIDC token. `cosign verify` and installing cosign
# do not, so they do not make a job a signing job.
SIGNING_RUN = re.compile(r"(^|[^\w-])cosign\s+(sign|sign-blob|attest|attest-blob)\b")
PROVENANCE_FALSE_RUN = re.compile(r"provenance[=\s]+false\b|provenance=false\b", re.I)
# -v/path (attached argument), -v path, --volume=path, --volume path, and the
# source= or src= of a --mount.
SOCKET_MOUNT = re.compile(r"(?<![\w-])(-v|--volume)(=|\s*)\S*docker\.sock|(source|src)=\S*docker\.sock")
PUSHING_OUTPUT = re.compile(r"push=true|type=registry")


def shell_text(run):
    """A run block as the shell reads it: continuations joined, comment lines dropped."""
    joined = re.sub(r"\\\n\s*", " ", str(run or ""))
    return "\n".join(line for line in joined.splitlines() if not line.lstrip().startswith("#"))


def is_false(value):
    return value is False or (isinstance(value, str) and value.strip().lower() == "false")


def is_true_or_expr(value):
    return value is True or (isinstance(value, str) and (value.strip().lower() == "true" or "${{" in value))


def id_token_write(workflow, job):
    perms = job["permissions"] if "permissions" in job else workflow.get("permissions")
    if perms == "write-all":
        return True
    return isinstance(perms, dict) and str(perms.get("id-token")).lower() == "write"


def steps_of(job):
    return [s for s in (job.get("steps") or []) if isinstance(s, dict)]


def is_signing_job(job):
    for step in steps_of(job):
        uses = str(step.get("uses", ""))
        if uses.startswith(SIGNING_USES):
            return True
        if SIGNING_RUN.search(shell_text(step.get("run"))):
            return True
    return False


def is_caller_only(job):
    return "uses" in job and not steps_of(job)


def mounts_socket(job):
    for step in steps_of(job):
        if SOCKET_MOUNT.search(shell_text(step.get("run"))):
            return True
    volumes = list((job.get("container") or {}).get("volumes") or []) if isinstance(job.get("container"), dict) else []
    for svc in (job.get("services") or {}).values():
        if isinstance(svc, dict):
            volumes += svc.get("volumes") or []
    return any("docker.sock" in str(v) for v in volumes)


def load_allowlist(path, errors):
    entries = []
    if not path:
        return entries
    with open(path) as f:
        data = yaml.safe_load(f) or []
    if not isinstance(data, list):
        errors.append(f"{path}: the allowlist must be a YAML list of entries")
        return entries
    for i, entry in enumerate(data, 1):
        entry = entry if isinstance(entry, dict) else {}
        missing = [k for k in ("workflow", "job", "reason")
                   if not (isinstance(entry.get(k), str) and entry[k].strip())]
        if missing:
            errors.append(f"{path}: entry {i} has no {', no '.join(missing)}. "
                          "Every entry needs a workflow, a job and the reason the job holds id-token: write.")
            continue
        entries.append((str(entry["workflow"]), str(entry["job"])))
    return entries


def check_file(path, name, allowed, used, errors):
    with open(path) as f:
        workflow = yaml.safe_load(f)
    if not isinstance(workflow, dict):
        return
    # PyYAML reads the `on` key as True.
    triggers = workflow.get("on", workflow.get(True))
    is_reusable = (isinstance(triggers, dict) and "workflow_call" in triggers) or triggers == "workflow_call" \
        or (isinstance(triggers, list) and "workflow_call" in triggers)
    if is_reusable and "permissions" not in workflow:
        errors.append(f"{name}: (rule 5, reusable-needs-permissions): the workflow can be called and has no top-level permissions:. "
                      "Add permissions: {} (or the permissions every job needs), so a job without its own permissions "
                      "does not inherit the caller's, id-token: write included.")
    for job_id, job in (workflow.get("jobs") or {}).items():
        if not isinstance(job, dict):
            continue
        where = f"{name}: job '{job_id}'"

        # Rule 1, in the job's own `with` (a reusable workflow call) and in steps.
        withs = [("job", job.get("with"))] + [(s.get("name") or s.get("uses") or "step", s.get("with")) for s in steps_of(job)]
        for label, with_ in withs:
            if isinstance(with_, dict) and "provenance" in with_ and is_false(with_["provenance"]):
                errors.append(f"{where} (rule 1, no-provenance-false): step '{label}' sets provenance to false. "
                              "Remove it, or set provenance: mode=max, so the build records how it was made.")
        for step in steps_of(job):
            if PROVENANCE_FALSE_RUN.search(shell_text(step.get("run"))):
                errors.append(f"{where} (rule 1, no-provenance-false): a run block passes provenance=false. "
                              "Remove the flag, or pass --provenance=mode=max.")

        # Rule 2
        for step in steps_of(job):
            if not str(step.get("uses", "")).startswith("docker/build-push-action"):
                continue
            with_ = step.get("with") or {}
            pushes = is_true_or_expr(with_.get("push")) or bool(PUSHING_OUTPUT.search(str(with_.get("outputs", ""))))
            if pushes and "provenance" not in with_:
                errors.append(f"{where} (rule 2, push-needs-provenance): step '{step.get('name') or step['uses']}' pushes an image "
                              "and sets no provenance. Add provenance: mode=max to its with: block.")

        if not id_token_write(workflow, job):
            continue

        # Rule 4 first: it has no allowlist.
        if mounts_socket(job):
            errors.append(f"{where} (rule 4, no-socket-with-id-token): the job holds id-token: write and mounts docker.sock. "
                          "Move the build steps that use the socket to a job without id-token: write, and sign in a separate job.")

        # Rule 3
        if is_signing_job(job) or is_caller_only(job):
            continue
        if (name, job_id) in allowed:
            used.add((name, job_id))
            continue
        errors.append(f"{where} (rule 3, id-token-only-for-signing): the job holds id-token: write but has no step that signs or attests "
                      "(cosign sign, cosign attest, actions/attest-build-provenance, actions/attest), and does not only call a reusable workflow. "
                      "Remove id-token: write from it, move the signing to a separate job, or add the job with a reason to the allowlist.")


def main(argv):
    if len(argv) not in (2, 3):
        print(__doc__.split("\n\n")[1] if False else "usage: check-workflow-slsa.py <workflows directory> [allowlist file]", file=sys.stderr)
        return 2
    directory = argv[1]
    errors = []
    allowed = set(load_allowlist(argv[2] if len(argv) == 3 else None, errors))
    used = set()
    files = sorted(f for f in os.listdir(directory) if f.endswith((".yaml", ".yml")))
    for name in files:
        check_file(os.path.join(directory, name), name, allowed, used, errors)
    for workflow, job in sorted(allowed - used):
        errors.append(f"{argv[2]}: the entry for {workflow} job '{job}' matches no job that holds id-token: write without signing. Remove it.")
    for e in errors:
        print(f"FAIL {e}", file=sys.stderr)
    print(f"{len(files)} workflows checked, {len(errors)} violations")
    return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
