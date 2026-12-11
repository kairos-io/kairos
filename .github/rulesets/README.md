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

- `org-main.json` is a copy of the `main` ruleset that the `kairos-io`
  organization applies to every repository. Only organization administrators
  can open it in the settings, so the copy is here for everyone else. It
  requires one approval, a review from the code owners (the maintainers, see
  `.github/CODEOWNERS`), and a new approval after every push to the pull
  request.
- `main.json` and `main-merge-queue.json` are the rulesets of this repository
  for the default branch. Both repeat the pull request rule of the
  organization ruleset. `main.json` adds the required checks and
  `main-merge-queue.json` adds the merge queue. Where two rulesets disagree,
  the stricter rule applies, so a copy that is weaker than the organization one
  has no effect.
- `release-tags-immutable.json` stops anyone, administrators included, from
  moving or deleting a tag that matches `v*`. A tag starts a release, so a
  moved tag would build a release from a revision nobody released. The bypass
  list is empty on purpose. Creating a new `v*` tag is not restricted: the
  release workflow creates its tags with the workflow token, and GitHub does
  not accept the GitHub Actions app as a bypass actor. A mistaken release is
  never fixed by deleting its tag: reject it and cut the next version.
- `releases.json` protects the `release/*` backport branches from deletion and
  force pushes, and requires linear history and signed commits.

`make test-rulesets` fails when a pull request rule in these files drops one of
the three review requirements.

The tag file is also used in `kairos-io/hadron`. When a ruleset changes in the
settings, change its file in the same pull request.
