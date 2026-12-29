# Releasing Kairos

The `weekly-release` workflow (`.github/workflows/weekly-release.yaml`) builds
a release every Monday at 06:00 UTC. A maintainer approves it before it is
published.

## What happens on Monday

1. `scripts/green-commit.sh` looks at the newest finished `master.yaml` push
   run on `master`. Cancelled, skipped and in-progress runs are ignored. When
   that run succeeded, its commit is released. Any other result skips the
   week. The workflow never falls back to an older green commit.
2. `scripts/release-version.sh` reads the commit messages since the newest
   `vX.Y.Z` tag the commit contains, whether that release is final, pending
   approval or rejected. A breaking change asks for a major bump, `feat` for a
   minor bump and anything else for a patch bump. The version counts up from
   the highest `vX.Y.Z` tag in the repository, release branches included.
3. The workflow checks that none of `quay.io/kairos/kairos-init:<version>`,
   `quay.io/kairos/kcrypt-challenger:<version>` and
   `quay.io/kairos/auroraboot:<version>` exists. If one does, the
   version was built before and is used up, so the run fails. It also
   fails when quay.io cannot answer, and a maintainer reruns it later. A
   used-up version is never rebuilt: cut a newer one (see "Reject a
   release").
4. It creates the tag and a GitHub prerelease on the commit, starts
   `release.yaml` on the tag and posts to Slack that the release is building.
   `release.yaml` builds every image, pushes it to quay.io and attaches the
   artifacts to the prerelease. AuroraBoot is part of that: the same tag gives
   `quay.io/kairos/auroraboot:<version>`, the `auroraboot_<version>_linux_<arch>`
   archives on the release, and the Helm chart at
   `oci://ghcr.io/kairos-io/charts/auroraboot` with the version number
   without the leading `v`. AuroraBoot has no version line of its own.
   The image covers amd64 and arm64. A riscv64 image is built on a native
   riscv64 runner and joins the tag only when that job succeeds, so a stalled
   runner does not hold the release back.
   The chart in the repository deploys the `master` image from ghcr.io. The
   release job points the published chart at `quay.io/kairos/auroraboot` before
   it packages it.
   The `kairos-init`, `kcrypt-challenger` and `auroraboot` images get an SBOM
   at build time, and `_attest-image.yaml` then signs them with cosign and
   attests their build provenance. The riscv64 AuroraBoot image has provenance
   but no SBOM. `upload-release` waits for that, so a release whose images could
   not be signed never reaches the approval step.
   `upload-release` signs `checksums.txt` and attests the build provenance of
   every archive in it, in a job that cannot write to the release. A second job
   checks the archives against that `checksums.txt` and uploads them.
   The `verify-attestations` job then runs `gh attestation verify` on every
   asset of the release, with `--repo kairos-io/kairos`, the release tag as
   `--source-ref` and the workflow that produces the artifact as
   `--signer-workflow`: `reusable-factory.yaml` for ISOs and OS images,
   `_upload-release.yaml` for the tarballs, `_attest-image.yaml` for the
   `kairos-init`, `kcrypt-challenger` and `auroraboot` images
   (`scripts/verify-release-attestations.sh`). The files are listed from the
   release and the OS images from lists the build jobs upload, so an asset
   type that nothing attests fails the job. `notify-approval`, `promote` and
   `publish` wait for it, so a release with a missing attestation is never
   offered for approval. Checksum files and signature bundles are not checked
   on their own: the files they describe are. The RAW image is verified as the
   `-img` OCI image, because it is not attached to the release.
   The `reverify-releases` workflow runs the same check every Wednesday and on
   demand on the three highest final releases at or above `MIN_VERSION` (the
   first release that carries attestations, set in the workflow) and on a
   release that an open backport pull request against its `release/<tag>`
   branch targets, so that a backport line stays covered while work on it is
   open. These are the recent releases to re-check, not the support policy,
   which is in `SECURITY.md` (only the latest release receives fixes). It
   lists the images of a past
   release from the tags on quay.io: `kairos-init`, `kcrypt-challenger` and
   `auroraboot`, and the OS images in the `hadron` and `ubuntu` repositories
   (`OS_REPOS` in `scripts/list-release-images.sh`; a flavor repository added
   later is not seen until it is added there). Images deleted from quay.io are
   not seen either. When anything fails it files an issue titled "Release
   attestation check failed" in this repository, or comments on the open one,
   and posts "Release attestation check failed" with the run link to Slack with
   `SLACK_RELEASE_WEBHOOK`, like `notify-release-failure` (a warning when the
   secret is empty).
   The factory (`reusable-factory.yaml`) attests the build provenance of each
   OS image it pushes, after the push and on the digest the registry holds. A
   `sign` job does it. It is the only job of the factory that holds an OIDC
   token, and it runs no build step: the build job hands it the image digests
   and the artifact checksums. Check an image with
   `gh attestation verify oci://<image>:<tag> --owner kairos-io --signer-workflow kairos-io/kairos/.github/workflows/reusable-factory.yaml`.
   The ISO and raw disk artifacts and the `-img` image that carries the raw disk
   get the same attestation, and the bundle for an ISO is attached to the
   release as `<name>.provenance.sigstore.json`. Check an ISO with
   `gh attestation verify <file>.iso --owner kairos-io --signer-workflow kairos-io/kairos/.github/workflows/reusable-factory.yaml`.
   A build that pushes resolves the base image and the AuroraBoot image to
   digests before it uses them. The job summary lists both digests, and the
   provenance of the OS image names the base image by digest.

The run ends successfully without a release when `master.yaml` did not
succeed, when no run has finished, when no commit landed since the newest
release tag, and when a commit is a breaking change. The job summary says
which one happened. For a breaking change the Slack message names the version
to cut, and a maintainer starts it with `bump=major` (see "Cut a minor or
major release"). A prerelease that waits for approval counts as a release
tag, so the Monday run does not cut it again.

`:latest` on quay.io and the Latest mark on GitHub stay on the previous
release until a maintainer approves the new one.

## Approve a release

1. Open the `release` run of the new tag under Actions. When the build is
   done, `release.yaml` posts to Slack that the release waits for approval and
   links to the run.
2. The `promote` job waits for approval. Click "Review deployments", tick
   `release`, and approve. The reviewers are the maintainers team.

The `publish` job then marks the release as a full release. When the tag is
the highest among the final releases plus itself, it also points `:latest` of
`kairos-init`, `kcrypt-challenger` and `auroraboot` at the tag and marks the release as
Latest. An older tag, such as a backport `v4.3.2` cut after `v4.4.0`, becomes a
full release and leaves `:latest` and Latest alone, provided its release branch
carries this `release.yaml` (see "Release by hand"). Publishing runs one
release at a time. Last, `publish` starts `release-notes-diff.yaml`.

When several approvals land within seconds, GitHub may cancel a waiting
`publish` job. Re-run that job from the release run.

`upload-cloud-images.yaml` uploads the Latest release to the cloud providers.
It runs every night and on demand, so the images appear up to a day after
approval. Each cloud runs three jobs. A check job logs in and looks for the
Latest tag among the uploaded versions. A build job, which holds no cloud login,
builds the disk image with the AuroraBoot image of that release and keeps it as
a workflow artifact for a day. An upload job logs in again and uploads that
file. The build job resolves the tag to a digest, checks that `_attest-image.yaml` of
the same tag signed it, and runs the digest. It does the same for the Hadron
image that AuroraBoot builds the disk image from: the tag is found through the
quay.io API, resolved to a digest, and the digest is used only after
`reusable-factory.yaml` of the same Kairos tag is shown to have signed it. A
release whose AuroraBoot or Hadron image is unsigned fails the job and is not
uploaded.

## Known advisories

The `vulnerability-scan` job scans the shipped binaries. An advisory of high or
critical severity, or one whose severity the scanner does not report, fails the
job and stops the release before anything is published. Advisories of medium or
low severity do not. When the scan finds any, the `notify-advisories` job posts
them to Slack (`SLACK_RELEASE_WEBHOOK`) and adds a "Known advisories" section
to the prerelease notes, so read both before you approve. The scan only knows
that a vulnerable module is present, not whether Kairos calls the vulnerable
code. Before approving, edit the prerelease notes to say whether Kairos is
affected, if you know. For an urgent advisory, bump the component and cut a new
version instead of approving this one. The pull request trigger of
`release-scan.yml` still fails on any advisory.

## Failed release

When a job of `release.yaml` fails, `notify-release-failure` posts the tag and a
link to the run to Slack. A rejected or expired approval of `promote` does not
trigger it. Fix the cause and re-run the failed jobs from the run, or cut a new
version.

## Reject a release

Reject the `promote` deployment and leave the tag and the prerelease in place.
The run is marked failed, which is expected. The same happens when nobody
approves it.

The tag keeps its version, because its images already exist on quay.io. The
next release counts up from it, and its notes list only the commits after the
rejected tag. The next Monday run cuts a release when commits have landed
since. To re-cut with another bump:

```
gh workflow run weekly-release.yaml -f bump=<patch|minor|major>
```

An explicit `bump` cuts a release even when nothing landed since the tag. It
cuts at the newest green commit, which is the rejected one when nothing landed
since.

## Release after a skipped Monday

Fix `master` and wait for the `master.yaml` run on the fixing commit to finish
green. A run that is still going is ignored, so starting early decides on the
previous finished run, which is the red one. Then start the release by hand:

```
gh workflow run weekly-release.yaml
```

It picks the commit and the version the same way the Monday run does, and the
release is approved as usual.

## Cut a minor or major release

The weekly run chooses the bump from commit messages and stops at a breaking
change. To choose the bump yourself:

```
gh workflow run weekly-release.yaml -f bump=minor
gh workflow run weekly-release.yaml -f bump=major
```

The release is built from the newest finished `master.yaml` run when it
succeeded, and approved like the weekly one.

## Check what a run would do

```
gh workflow run weekly-release.yaml -f dry_run=true
```

A dry run writes the chosen commit, the previous version, the next version and
the commit list to the job summary. It creates nothing and posts nothing to
Slack, and writes the message it would have posted to the job summary. It
accepts `bump` too.

## If the build did not start

If `weekly-release` created the prerelease but failed to start the build,
running it again finds nothing new. Start the build by hand:

```
gh workflow run release.yaml --ref vX.Y.Z
```

## Release by hand

Push only the tag:

```
git tag vX.Y.Z <commit>
git push origin vX.Y.Z
```

`release.yaml` creates the prerelease itself, with release notes of only
"Release <tag>". Do not create the release in the GitHub UI as a full release,
because GitHub marks it Latest before it is built. A tag pushed by hand also
skips the quay.io reuse check that `weekly-release` runs, so make sure the
version was never built before.

A tag runs the `release.yaml` stored at its commit. A release branch cut before
the approval step existed still has a `release.yaml` that pushes `:latest` at
build time with no approval. Cherry-pick the current `release.yaml` onto the
release branch before tagging a backport on it.

The `guard` job of `release.yaml` accepts only `vX.Y.Z` and `vX.Y.Z-rcN` tags.
A release candidate such as `v4.5.0-rc1` builds as a prerelease, skips
`promote` and is never published. Release candidates are not counted when the
next version is chosen.

## Setup an administrator must keep in place

- The `release` environment (Settings, Environments). Required reviewers: the
  maintainers team. Deployment branches and tags rule: tags matching `v*`.
  `promote` waits on it. Without the environment or its reviewers, `promote`
  and `publish` run as soon as the build is done and nobody approves the
  release.
- The repository secret `SLACK_RELEASE_WEBHOOK`. It holds the URL of a
  Workflow Builder webhook in the CNCF Slack. The Slack workflow belongs to
  Dimitris Karakasilis, and its collaborators are Ettore Di Giacinto, Itxaka
  Serrano Garcia, Mauro Morales and William Rizzo. Any of them can edit it in
  Workflow Builder. Its trigger has one text variable, `text`, and its only
  step sends `{{text}}` to the channel. A new workflow needs no app
  installation, only its URL in the secret
  (`gh secret set SLACK_RELEASE_WEBHOOK`). Without the secret the messages
  appear only as warnings in the workflow run, and the release still works.
- The repository secret `SETTINGS_READ_TOKEN`. The `settings-drift` workflow
  uses it to read the bypass actors of the rulesets, which only a token with
  administration access sees. The workflow still runs without it, and compares
  less. See the Drift check section of `.github/rulesets/README.md` for the
  expiry date and how to renew it.
- The rulesets in `.github/rulesets/` (Settings, Rules, Rulesets, New
  ruleset, Import a ruleset). They carry the repository's expected state, so a
  change to the rulesets in the settings should come with a change to the
  files.
  `release-tags-immutable.json` stops anyone, administrators included, from
  moving or deleting a `v*` tag. The same file is applied in `kairos-io/hadron`.
  `releases.json` protects the `release/*` branches, where a backport is
  prepared before it is tagged: they cannot be deleted or force-pushed and keep
  a linear history. They stay writable while a backport is prepared. Every
  commit on them must carry a verified signature. A pull request merged in the
  GitHub web interface is signed by GitHub, so only a direct push needs the
  author's own signing key.
  A released tag is never deleted or moved, because the images of the version
  are already on quay.io and the version is used up whether or not the tag
  exists. A release cannot be removed together with its tag any more:
  `gh release delete --cleanup-tag` deletes the release and then fails on the
  tag, which stays. To withdraw a release, reject it as described in "Reject a
  release" and cut the next version.
