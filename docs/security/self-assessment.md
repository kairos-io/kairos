# Kairos security self-assessment

This is the security self-assessment of Kairos, in the format of the
[OpenSSF security self-assessment](https://security-assessments.openssf.org/self-assessment/getting-started-self-assessment/).
The CNCF asks for it in an incubation application.

Status: draft. The Kairos maintainers have not reviewed or endorsed it yet.
Text marked **(Maintainer input)** needs an answer or a check from a
maintainer before this document is complete.

## Table of contents

* [Metadata](#metadata)
  * [Security links](#security-links)
* [Overview](#overview)
  * [Background](#background)
  * [Actors](#actors)
  * [Actions](#actions)
  * [Goals](#goals)
  * [Non-goals](#non-goals)
* [Self-assessment use](#self-assessment-use)
* [Security functions and features](#security-functions-and-features)
* [Project compliance](#project-compliance)
* [Secure development practices](#secure-development-practices)
* [Security issue resolution](#security-issue-resolution)
* [Appendix](#appendix)

## Metadata

| | |
| -- | -- |
| Assessment Stage | Incomplete (draft, not yet reviewed by the maintainers) |
| Software | <https://github.com/kairos-io/kairos> (also [AuroraBoot](https://github.com/kairos-io/kairos/tree/master/auroraboot), [Hadron](https://github.com/kairos-io/hadron), [kairos-operator](https://github.com/kairos-io/kairos-operator), [cluster-api-provider-kairos](https://github.com/kairos-io/cluster-api-provider-kairos)) |
| Security Provider | No. Kairos is an operating system builder and lifecycle manager. It has security features (Trusted Boot, disk encryption, an immutable root), but security is not its primary function. |
| Languages | Go (most of the code), TypeScript (the AuroraBoot web UI), Shell. Hadron, the base OS, is built from C sources of upstream projects. |
| SBOM | The released OS images and the container images of `kairos-init`, `kcrypt-challenger` and AuroraBoot on `quay.io/kairos` carry an SBOM as an OCI attestation, except the NVIDIA Jetson images, whose SBOM is too large to attach. The images of the tools also carry build provenance. Go dependencies: [`go.mod`](../../go.mod). |

### Security links

| Doc | URL |
| -- | -- |
| Security policy | [SECURITY.md](../../SECURITY.md) |
| Security Insights | [security-insights.yml](../../security-insights.yml) |
| OpenSSF Baseline Level 1 evidence | [docs/security/osps-baseline-level1.md](osps-baseline-level1.md) |
| OpenSSF Best Practices badge | <https://www.bestpractices.dev/projects/9100> |
| Verify release signatures | <https://kairos.io/docs/installation/check-the-signatures/> |
| Immutable architecture | <https://kairos.io/docs/architecture/immutable/> |
| Trusted Boot architecture | <https://kairos.io/docs/architecture/trustedboot/> |
| Secure Boot | <https://kairos.io/docs/architecture/secureboot/> |
| Disk encryption | <https://kairos.io/docs/advanced/partition_encryption/> |
| SELinux | <https://kairos.io/docs/security/selinux/> |
| CIS benchmark status | <https://kairos.io/docs/security/cis/> |
| Configuration reference | <https://kairos.io/docs/reference/configuration/> |

## Overview

Kairos turns a container image of a Linux distribution into an immutable,
bootable operating system for edge and Kubernetes nodes, and upgrades it
with a new container image.

### Background

Edge nodes run outside a data center: in shops, factories, vehicles and
remote sites. Nobody guards them physically, the network to them is often
slow or unreliable, and an operator may run thousands of them. A
traditional, mutable Linux install drifts over time, and every node ends up
different. A failed package upgrade can leave a remote node that does not
boot.

Kairos makes the OS an artifact. The user builds an OCI container image
(from Ubuntu, Debian, Fedora, Rocky, openSUSE, Alpine or Hadron, the
minimal base OS of the project) and Kairos converts it into an installable
image. On the node, the root filesystem is read-only. An upgrade writes a
new image next to the current one and boots it, and the node can fall back
to the previous image or to a recovery image. Configuration comes from a
`cloud-config` file. Kairos can also install k3s or k0s, and can form a
cluster over a peer-to-peer network.

Kairos has a Trusted Boot mode for nodes at risk of physical attack. In
that mode the whole OS is one signed Unified Kernel Image (UKI), the
firmware checks the signature with Secure Boot, and the TPM releases the
key for the encrypted data partitions only when the boot measurements
match.

### Actors

**(Maintainer input)** Confirm the actors and the isolation between them.

* **Image builder (`kairos-init`)**. Runs during a container build. It adds
  the Kairos components and configuration to a base distribution image. It
  runs only on the build machine of the user, with the privileges of that
  build.
* **AuroraBoot**. Converts a Kairos container image into an ISO, a raw disk
  image, a UKI or netboot artifacts. It holds the Secure Boot and PCR
  policy signing keys when it builds Trusted Boot images. It can serve
  netboot (PXE) artifacts and deploy images to servers through Redfish. It
  runs on an operator machine, never on the node.
* **AuroraBoot fleet manager** (`auroraboot web`). An HTTP server (port
  8080 by default) with a web UI and an API to build images and manage
  nodes. Nodes register with a shared registration token and get their own
  API key. A registered node keeps a WebSocket command channel open to the
  server. Administrators sign in with an admin password.
* **Installer and `kairos-agent`**. Run on the node. They partition the
  disk, install the image, apply `cloud-config`, and run upgrades and
  resets. They run as root.
* **Immucore**. Runs in the initramfs of the node. It mounts the active,
  passive or recovery image read-only, sets up the ephemeral and persistent
  paths, and unlocks encrypted partitions.
* **kcrypt and the kcrypt challenger**. kcrypt runs on the node and
  encrypts and unlocks LUKS partitions. The challenger is an optional key
  management server that runs in a Kubernetes cluster, separate from the
  node. It identifies a node by the endorsement key of its TPM, checks a
  PCR quote, and then gives the node its passphrase. The passphrases are
  Kubernetes Secrets. **(Maintainer input)** Describe the enrollment
  policy for a new node and the recommended TLS setup.
* **Kubernetes provider**. Runs on the node. It installs and configures
  k3s or k0s, and can set up the optional peer-to-peer network
  ([EdgeVPN](https://github.com/mudler/edgevpn)) between nodes.
* **kairos-operator** and **cluster-api-provider-kairos**. Run in a
  Kubernetes cluster. They upgrade and manage Kairos nodes from the
  cluster.
* **The release pipeline**. GitHub Actions workflows in kairos-io/kairos
  build, sign and publish the release artifacts.

Isolation: the node components share the node and run as root, so the
project treats them as one trust domain. The build tools (kairos-init,
AuroraBoot) run on separate machines. The challenger runs in its own
cluster and reaches the node only over the network. In Trusted Boot mode
the firmware, Secure Boot and the TPM separate the boot chain from the
running system.

### Actions

**Build.** The user builds a container image `FROM` a base distribution
and runs `kairos-init` in it. AuroraBoot converts that image into
installable media. For Trusted Boot, AuroraBoot signs the UKI with the
Secure Boot keys of the user and signs the expected PCR policy.

**Install.** The node boots the installation media. The installer reads
`cloud-config` (from the media, a URL, or an interactive prompt),
partitions the disk, writes the active, passive and recovery images, and
encrypts the partitions listed in `install.encrypted_partitions`.

**Boot.** The bootloader (GRUB, or systemd-boot for Trusted Boot) starts
the active image. Immucore mounts the image read-only, mounts `/etc` and
`/var` as ephemeral overlays, and bind-mounts the persistent paths from
the persistent partition. If the active image does not boot, the node can
boot the passive or recovery image. With encryption, kcrypt unlocks the
partitions with a key from the TPM, or from the challenger after the TPM
challenge. With Trusted Boot, the firmware checks the UKI signature, and
the TPM releases the disk key only if the PCR measurements match the
signed policy.

**Upgrade.** `kairos-agent upgrade` (started by hand, by the
kairos-operator, or by Cluster API) pulls a new container image, writes it
as the new active image and keeps the old one as passive. The node boots
the new image on the next reboot. If the `cosign` setting is on, the agent
pins the image to a digest and checks its cosign signature first. For
Trusted Boot, the agent installs the new UKI only if its signature is valid
for the Secure Boot databases of the machine, and only if the same
certificate signed it as the UKI that runs now.

**Release.** A maintainer approves a release in the protected `release`
environment. The pipeline signs the published container images and the
checksum files with cosign (keyless, through Sigstore), and attests the
build provenance.

### Goals

* An attacker who changes files of the running system cannot make the
  change persist across a reboot, except in the persistent paths.
* An upgrade is atomic. A failed upgrade leaves the previous image in
  place and bootable.
* Every node that boots the same image runs the same OS.
* With Trusted Boot, the node boots only a UKI that the keys of the owner
  signed, and the encrypted data partitions unlock only on that node and
  only when the boot chain matches the signed policy.
* With encryption, a stolen disk does not give the data in the encrypted
  partitions.
* Users can check that a release artifact came from the Kairos release
  pipeline.

### Non-goals

* Kairos does not harden Kubernetes. It installs k3s or k0s with the
  defaults of those projects, and the operator sets the hardening flags
  (see the [CIS status](https://kairos.io/docs/security/cis/)).
* Kairos does not fix vulnerabilities in the base distribution packages.
  The user rebuilds the image on a patched base. Hadron is the exception,
  because the project builds it.
* Without Trusted Boot, Kairos does not protect against an attacker with
  physical access or root on the node.
* Kairos does not manage the Secure Boot keys of the user after it creates
  them. The user stores and protects them.
* The persistent paths (for example `/usr/local`, `/home`, `/etc/ssh`) are
  writable on purpose. Kairos does not detect changes to them.
* Without Trusted Boot, a signature check of the upgrade image is
  optional. The `cosign` and `cosign-key` settings turn on a cosign check,
  and a Kyverno policy can check the image when the upgrade comes from
  Kubernetes. **(Maintainer input)** State whether this stays opt-in.

## Self-assessment use

This self-assessment is created by the Kairos team to perform an internal
analysis of the project's security. It is not intended to provide a
security audit of Kairos, or function as an independent assessment or
attestation of Kairos's security health.

This document serves to provide Kairos users with an initial understanding
of Kairos's security, where to find existing security documentation,
Kairos plans for security, and general overview of Kairos security
practices, both for development of Kairos as well as security of Kairos.

This document provides readers with an initial understanding of Kairos to
assist in a joint-assessment, necessary for projects under incubation.
Taken together, this document and the joint-assessment serve as a
cornerstone for if and when Kairos seeks graduation and is preparing for a
security audit.

## Security functions and features

### Critical

* **Immutable root filesystem and A/B images** (Immucore, installer). The
  OS image is mounted read-only. `/etc` and `/var` are ephemeral. An
  upgrade never changes the running image, and the passive and recovery
  images allow a fallback.
* **Trusted Boot** (AuroraBoot, kairos-agent, Immucore). Secure Boot
  checks the signed UKI. Measured boot and a signed PCR policy bind the
  disk encryption key to the TPM and to the boot chain. See the
  [architecture](https://kairos.io/docs/architecture/trustedboot/).
* **Partition encryption** (kcrypt). LUKS encryption of the partitions
  listed in `install.encrypted_partitions` (normally the persistent
  partition). Trusted Boot encrypts the persistent and OEM partitions by
  default. Without Trusted Boot the OEM partition, which holds the
  `cloud-config`, stays unencrypted unless the user lists it, and the
  [documentation](https://kairos.io/docs/advanced/partition_encryption/)
  says that support for it is partial. The key is sealed in the TPM, or
  held by the kcrypt challenger and given to the node after a TPM
  challenge.
* **The release pipeline**. Builds and signs every published artifact. A
  compromise of the pipeline compromises every user.
* **The AuroraBoot fleet manager**. It can send commands to every
  registered node, so its admin password, the registration token and the
  node API keys protect the whole fleet.

### Security relevant

* **`cloud-config`**. Sets users, SSH keys, passwords, the encrypted
  partitions, the challenger address and certificate, and the P2P network
  token. It is the main input of a node, and a secret in many setups.
* **Secure Boot key management**. AuroraBoot generates the keys, and the
  user stores them. [Revoking access](https://kairos.io/docs/advanced/revoking-secureboot-access/)
  describes how to remove a key.
* **SELinux**. Off by default. It can be turned on, in permissive or
  enforcing mode, on RHEL and SUSE family bases.
* **The P2P network token**. Gives a node access to the EdgeVPN network of
  the cluster.
* **Network services**: the AuroraBoot fleet manager, the netboot and
  image servers of AuroraBoot, the challenger API and the interactive
  installer. The fleet manager serves HTTP on port 8080 by default, and
  serves HTTPS when `--tls-cert` and `--tls-key` are set.
  **(Maintainer input)** List the default listen address and the
  authentication of each other service, and give the recommended TLS
  setup.
* **Default users and SSH**. **(Maintainer input)** Describe the default
  users and the SSH configuration of the published images.

## Project compliance

* The project self-assesses against the
  [OpenSSF Security Baseline](https://baseline.openssf.org/) Level 1, and
  meets every Level 1 control as of 2026-10-09. The evidence is in
  [osps-baseline-level1.md](osps-baseline-level1.md).
* The project holds the
  [OpenSSF Best Practices passing badge](https://www.bestpractices.dev/projects/9100).
* The [CIS status page](https://kairos.io/docs/security/cis/) lists the
  status of each control of the CIS Kubernetes Benchmark v1.9.0 and the
  CIS Distribution Independent Linux Level 1 benchmark. Kairos does not
  claim to comply with either benchmark.
* **(Maintainer input)** FIPS: the master pipeline builds FIPS images for
  testing. State if Kairos makes any FIPS claim. If it does not, say so.
* The project does not claim compliance with PCI-DSS, ISO 27001 or other
  regulatory standards.

## Secure development practices

### Development pipeline

* Every change goes through a pull request. The default branch rulesets
  require one approving review, the required status checks and the merge
  queue, and block force pushes and branch deletion. Administrators do not
  bypass them.
* Release tags (`v*`) cannot be moved or deleted.
* A DCO check runs on every pull request. Commit signing is not required
  on `master`. The `release/*` backport branches require signed commits.
* Checks on pull requests and on `master`: unit tests, golangci-lint,
  CodeQL, OSV-Scanner on changes to the Go dependencies and to the
  AuroraBoot UI dependencies, zizmor on workflow changes, and boot tests in
  QEMU. The UKI and Secure Boot boot tests run on `master`, and on a pull
  request when a maintainer adds the `ci/full` label.
  OpenSSF Scorecard runs weekly and on every push to `master`.
* Grype and Trivy scan the built OS images (Grype skips the NVIDIA Jetson
  images). OSV-Scanner scans the Go
  dependencies again at release time.
* Renovate opens pull requests for Go modules, GitHub Actions, container
  images and other pinned versions. GitHub Actions are pinned by commit
  SHA.
* Secret scanning and push protection are on for the organization.
* Releases come from tags on `master`, or on a `release/*` branch for a
  backport. A maintainer must approve the
  protected `release` environment before a release becomes final.
* Release signing is keyless. cosign signs the container images of
  `kairos-init`, `kcrypt-challenger` and AuroraBoot by digest, and the
  `checksums.txt` of the binary archives, through the Sigstore public
  instance. A GitHub artifact attestation records the build provenance.
  The signing job of the tool images has the OIDC token and runs no code
  from the repository.
* The release build also signs the OS images on `quay.io/kairos` and the
  checksum files of the ISO and raw images with cosign, in the same keyless
  way. [Check the signatures](https://kairos.io/docs/installation/check-the-signatures/)
  shows how a user checks them.

### Communication channels

* **Internal**: the maintainers talk in the Cloud Native Slack and in
  GitHub issues and pull requests. **(Maintainer input)** Name the private
  channel the maintainers use for security work, as the CNCF asks for
  non-public channels too.
* **Inbound**: [GitHub issues](https://github.com/kairos-io/kairos/issues)
  and discussions, the
  [#kairos channel](https://cloud-native.slack.com/archives/C0707M8UEU8)
  on Cloud Native Slack, [#kairos-io on Matrix](https://matrix.to/#/#kairos-io:matrix.org),
  and the project office hours. Security reports go to the private channels
  in [SECURITY.md](../../SECURITY.md).
* **Outbound**: GitHub releases and release notes, the
  [kairos.io blog](https://kairos.io/blog/), the Slack channel, and GitHub
  security advisories.

### Ecosystem

Kairos is a CNCF Sandbox project. It runs Kubernetes distributions (k3s
and k0s) on edge nodes, and integrates with Cluster API
(cluster-api-provider-kairos) and with a Kubernetes operator for node
upgrades. It uses OCI images and registries as the format and the
transport for the whole OS, so the tools of the container ecosystem
(registries, scanners, cosign) work for OS images too. Adopters are listed
in [adopters.md](../../adopters.md).

## Security issue resolution

### Responsible disclosure process

A reporter opens a
[GitHub draft security advisory](https://github.com/kairos-io/kairos/security/advisories/new)
on kairos-io/kairos. A reporter without a GitHub account sends an email to
the address in [SECURITY.md](../../SECURITY.md). Private vulnerability
reporting is on. The project does not run a bug bounty, and credits the
reporter.

The email contact is members@kairos.io. The
[SECURITY.md of the community repository](https://github.com/kairos-io/community/blob/main/SECURITY.md)
still gives a different address;
[kairos-io/community#54](https://github.com/kairos-io/community/pull/54)
aligns it.

### Vulnerability response process

This process is proposed in
[kairos-io/community#54](https://github.com/kairos-io/community/pull/54)
and waits for the agreement of the maintainers.

* **Team.** The Security Response Team is the Administrators: Ettore Di
  Giacinto, Dimitris Karakasilis, Itxaka Serrano Garcia and Mauro Morales.
* **Person in charge.** Mauro Morales makes sure that every report is
  acknowledged and has an owner. The person in charge does not have to be
  the one who fixes the problem or makes the decisions.
* **Acknowledgement.** A team member replies to the reporter within 3
  working days.
* **Severity and CVE.** The owner of the report rates the severity with
  [CVSS](https://www.first.org/cvss/). The team publishes the advisory and
  requests a CVE when one is needed.
* **Escalation.** A reporter with no reply within 3 working days can write
  to cncf-kairos-maintainers@lists.cncf.io. If the owner of a report cannot
  continue, another team member takes it over and tells the reporter. If the
  team cannot agree, the maintainers decide in a private channel.
* **Disclosure.** The target is to disclose within 90 days of the report, or
  earlier if the problem is already public or being exploited.

**(Maintainer input)** Set the target time to triage a report, and say
whether the project gives early notice to downstream users or vendors.

### Incident response

**(Maintainer input)** Describe the steps for triage, confirmation,
notification and the fix. A proposed process:

1. A maintainer confirms the report in a private fork of the advisory.
2. The maintainers fix it in the private fork and prepare a release.
3. The project releases the fix. Only the latest release gets fixes, as
   [SECURITY.md](../../SECURITY.md) says. A maintainer may backport a fix
   by hand.
4. The project publishes the GitHub security advisory and names the fixed
   release in the release notes.

## Appendix

### Known issues over time

The project has published one security advisory:
[GHSA-fg9p-3w6c-652f](https://github.com/kairos-io/kairos/security/advisories/GHSA-fg9p-3w6c-652f)
(2024-06-25), about CVE-2024-24790 in the Go standard library, which
affected `kcrypt-discovery-challenger` and `luet` in Kairos v3.0.13.

Most security fixes are dependency updates. Renovate, OSV-Scanner, Grype
and Trivy find them, and the weekly release ships them.

### OpenSSF Best Practices

Kairos holds the passing badge
([project 9100](https://www.bestpractices.dev/projects/9100)).
**(Maintainer input)** Decide whether to work toward the silver level, and
list the open criteria.

### Case studies

**(Maintainer input)** Add two or three adopter scenarios from
[adopters.md](../../adopters.md), with the consent of each adopter. For
example: a retail or industrial edge fleet that uses Trusted Boot and
encryption on nodes without physical security.

### Related projects and vendors

* **Talos Linux**: an immutable Linux for Kubernetes only, with its own
  minimal userland and an API in place of a shell. Kairos instead turns
  any supported distribution into an immutable OS, and does not require
  Kubernetes.
* **Flatcar Container Linux** and **Fedora CoreOS**: immutable,
  container-focused distributions with A/B updates, each built from one
  distribution. Kairos is distribution-agnostic and ships the OS as an
  OCI image.
* **bootc**: builds bootable OS images from containers, for the Fedora
  and RHEL family. Kairos covers several distribution families and adds
  edge features such as P2P cluster formation and Trusted Boot with UKI.
* **(Maintainer input)** Check these comparisons.
