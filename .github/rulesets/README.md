# Repository rulesets

GitHub keeps rulesets in the repository settings, not in git. The files in this
directory hold the expected state of the rulesets an administrator keeps in
place, so that a change in the settings can be compared with git and a lost
ruleset can be imported again (Settings, Rules, Rulesets, New ruleset, Import a
ruleset). A file here does not enforce anything by itself: an administrator
applies it in the settings.

A file named `org-*.json` records an organization ruleset. The files are
compared with the live settings every day, see "Drift check" below.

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

## Drift check

Settings can be weakened in the GitHub settings without leaving a trace in any
repository. The `settings-drift` workflow (`.github/workflows/settings-drift.yaml`,
`scripts/settings-drift.py`) notices. It runs every day and on demand
("Run workflow" under Actions), compares the live state with the files under
`.github/`, and fails on a difference:

- the rulesets of this repository and the organization ruleset
  (`.github/rulesets/*.json`): a ruleset with no file, a file with no live
  ruleset, an enforcement that is not `active`, and any difference in target,
  conditions, rules or bypass actors. The fields GitHub adds itself are ignored,
  and a value at GitHub's default counts as absent.
- the `release` environment (`.github/environments/release.json`): required
  reviewers, `prevent_self_review`, `wait_timer`, `can_admins_bypass` and the
  deployment branch and tag policies.

On a difference it opens an issue, or comments on the one that is open, and
posts to Slack. Fix it either by applying the file in the settings, or by
changing the file in the same pull request as the setting.

What is not compared today:

- The Actions settings (`.github/actions-settings.json`). Their three endpoints
  (`actions/permissions`, `actions/permissions/workflow` and
  `actions/permissions/fork-pr-contributor-approval`) answer HTTP 403 to a
  fine-grained token that has Administration read-only. No other permission has
  been tried. The file records the values as they were, and the run says "NOT
  COMPARED" for them.
- The bypass actors of the organization ruleset. GitHub hides them from
  repository administrators.

### The token

The workflow reads the bypass actors of the repository rulesets with the secret
`SETTINGS_READ_TOKEN`. A token without administration access never sees them.
It is a fine-grained personal access token whose resource owner is `kairos-io`,
limited to the repository `kairos`, with the repository permission
Administration set to read-only and nothing else. The workflow also runs
without the secret: it compares less and says so in a warning and in the run
summary. That is not a full pass.

The token expires on **1 December 2027**. Update this date when the token is
renewed. When it has less than 30 days left, GitHub's
`github-authentication-token-expiration` header makes the run warn about it, if
GitHub sends that header for this token (not confirmed). When it has expired or
was revoked, the run fails with "SETTINGS_READ_TOKEN is expired or revoked", opens an
issue titled "Settings drift check cannot read the settings" and posts to Slack.

To renew it:

1. Create the new token with the same resource owner (`kairos-io`), the same
   repository (`kairos`) and the same permission (Administration, read-only), at
   https://github.com/settings/personal-access-tokens/new. An organization owner
   may have to approve the request.
2. Check it before storing it. Use the id of the repository ruleset `main`, not
   the organization ruleset of the same name, whose bypass actors are hidden
   even from an administrator (the check would print `0`). To find the id, run
   this with your own login, before the next block:

   ```
   gh api repos/kairos-io/kairos/rulesets --jq '.[] | select(.source_type == "Repository" and .name == "main") | .id'
   ```

   Then read the new token into `GH_TOKEN` at a hidden prompt, run the check,
   and unset the variable so that `gh` goes back to your own login, which the
   next steps need:

   ```
   read -rs GH_TOKEN && export GH_TOKEN
   gh api repos/kairos-io/kairos/rulesets/<id> --jq '.bypass_actors|length'
   unset GH_TOKEN
   ```

   The check prints `1`.
3. With `GH_TOKEN` unset, store it with
   `gh secret set SETTINGS_READ_TOKEN --repo kairos-io/kairos` and paste it at the
   masked prompt. Never put it in a command line or a chat.
4. Dispatch `settings-drift` and check that no line says the bypass actors of
   the repository rulesets were not compared.
5. Delete the old token.
6. Update the expiry date above.
