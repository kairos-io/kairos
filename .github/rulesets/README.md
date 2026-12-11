# Repository rulesets

GitHub keeps rulesets in the repository settings, not in git. The files in this
directory hold the expected state of the rulesets an administrator keeps in
place, so that a change in the settings can be compared with git and a lost
ruleset can be imported again (Settings, Rules, Rulesets, New ruleset, Import a
ruleset). A file here does not enforce anything by itself: an administrator
applies it in the settings.

The files are compared with the live settings every day by the `settings-drift`
workflow (`scripts/settings-drift.py`). It also compares the `release`
environment (`.github/environments/release.json`) and the repository Actions
settings (`.github/actions-settings.json`). A difference opens an issue,
or comments on the open one, and posts to Slack. Fix it either by applying the
file in the settings, or by changing the file in the same pull request as the
setting. The comparison ignores the fields GitHub adds itself and treats a
value at GitHub's default as absent. The bypass actors of a ruleset and the
Actions settings are visible only with administration access, so the workflow
reads them with the secret `SETTINGS_READ_TOKEN` when it exists. Without it the
summary says they were not compared. The bypass actors of the organization
ruleset are never compared, because they are hidden from repository
administrators. A file named `org-*.json` records an organization ruleset.

- `org-main.json` records the `main` ruleset that the `kairos-io` organization
  applies to every repository, as it is live. Only organization administrators
  can open it in the settings, so the copy is here for everyone else. It
  requires one approval, but not a review from the code owners, and it does not
  dismiss stale approvals or ask for a new approval after a push. It is
  deliberately weaker than the rulesets of this repository for the default
  branch: the organization ruleset applies to every repository of the
  organization, including many that release nothing, so the stricter review
  rules are set in the repository rulesets of the repositories that matter for
  SLSA.
- `main.json` and `main-merge-queue.json` are the rulesets of this repository
  for the default branch. Both set the pull request rule with a review from the
  code owners (the maintainers, see `.github/CODEOWNERS`) and a new approval
  after every push. `main.json` adds the required checks and
  `main-merge-queue.json` adds the merge queue. Where two rulesets disagree,
  the stricter rule applies, so these two decide what `master` requires.
- `release-tags-immutable.json` stops anyone, administrators included, from
  moving or deleting a tag that matches `v*`. A tag starts a release, so a
  moved tag would build a release from a revision nobody released. The bypass
  list is empty on purpose. Creating a new `v*` tag is not restricted: the
  release workflow creates its tags with the workflow token, and GitHub does
  not accept the GitHub Actions app as a bypass actor. A mistaken release is
  never fixed by deleting its tag: reject it and cut the next version.
- `releases.json` protects the `release/*` backport branches from deletion and
  force pushes, and requires linear history and signed commits.

`make test-rulesets` fails when a file is not valid JSON, or when a pull request
rule in `main.json` or `main-merge-queue.json` drops one of the three review
requirements. It does not apply that to `org-main.json`.

The tag file is also used in `kairos-io/hadron`. When a ruleset changes in the
settings, change its file in the same pull request.
