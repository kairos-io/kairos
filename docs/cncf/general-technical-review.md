# General Technical Review - Kairos / Incubation

> Draft for maintainer review. Each answer links to evidence at a fixed commit.
> An answer marked **MAINTAINER INPUT NEEDED** has no written source yet, and a
> maintainer must answer it before this document goes to the TOC.

- **Project:** Kairos
- **Project Version:** v4.8.0 (latest stable release; v4.9.0 is a pre-release)
- **Website:** https://kairos.io
- **Date Updated:** 2026-12-07
- **Template Version:** v1.0.1
- **Description:** The immutable Linux meta-distribution for edge Kubernetes.

Questions are from the CNCF TOC
[General Technical Review questions](https://github.com/cncf/toc/blob/main/operations/project-reviews/general-technical-questions.md),
template v1.0.1. Incubation requires Day 0 and Day 1. Day 2 is answered where
evidence exists.

## Day 0 - Planning Phase

### Scope

* **Describe the project's vision and goals.**

  Kairos is "the immutable Linux meta-distribution for edge Kubernetes"
  ([README](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/README.md#L19-L26)).
  Users build immutable, bootable OS images as container images, as easily as
  a Dockerfile, and update nodes by pushing a new image to a registry. The
  goal is to "bridge the gap between Cloud and Edge" with one way to build,
  deliver and upgrade the OS on edge, cloud and bare metal nodes, on top of a
  Linux distribution that the user chooses
  ([what is Kairos](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/getting-started/what-is-kairos.md#L59-L65)).

* **Describe the primary use cases for the project. Describe any additional use cases the project supports. Describe any use cases specifically out of scope of the project.**

  Primary use cases
  ([README](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/README.md#L37-L42)):

  - run Kubernetes nodes (k3s, k0s or kubeadm) on an immutable OS, with the
    Linux distribution of the user's choice
  - remove configuration drift with an immutable root and atomic A/B
    upgrades with automatic fallback
  - manage the node lifecycle (build, provision, upgrade) with Kubernetes and
    container tooling

  Additional use cases:

  - edge devices such as Raspberry Pi, NVIDIA Jetson and DGX, and RISC-V
    boards
    ([edge devices](https://github.com/kairos-io/kairos-docs/tree/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/installation/edge-devices))
  - an immutable OS without Kubernetes, for appliances
    ([without Kubernetes](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/examples/without-kubernetes.md))
  - Trusted Boot (Secure Boot, measured boot and TPM-bound disk encryption)
    ([Trusted Boot](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/architecture/trustedboot.md#L8-L32))
  - air-gapped installs and upgrades from an in-cluster registry
    ([airgap](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/examples/airgap.md))
  - optional peer-to-peer cluster bootstrap over a VPN mesh (experimental)
    ([network](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/architecture/network.md#L24-L35))
  - Cluster API clusters on Kairos nodes, through
    [cluster-api-provider-kairos](https://github.com/kairos-io/cluster-api-provider-kairos/blob/4110a36a5073a8f3a4690aa7f3e95c8f82fb5862/README.md)
    (pre-1.0)

  Out of scope, as the docs state it today:

  - Kairos installs k3s or k0s with their own upstream installers and sets
    no CIS hardening flags. Kubernetes CIS hardening is the cluster
    operator's job
    ([CIS](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/security/cis.md#L25-L27)).
  - Kairos does not ship a CNI with provider-kubernetes
    ([provider-kubernetes](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/provider-kubernetes-docs/index.md#L22-L26)).
  - Official prebuilt artifacts use Hadron only. Other distributions are
    supported through kairos-init, and users build those images themselves
    ([image matrix](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/reference/image_matrix.md#L8-L10)).

  **MAINTAINER INPUT NEEDED:** the project has no written out-of-scope
  statement. Confirm or extend the list above.

* **Describe the roadmap process, how scope is determined for mid to long term features, as well as how the roadmap maps back to current contributions and maintainer ladder?**

  - The roadmap is a public GitHub project with one column per quarter
    ([Roadmap](https://github.com/orgs/kairos-io/projects/2)). On 2026-12-07
    it holds 44 items from Q4 2026 to Q4 2027, for example SLSA level 3
    base images, Kairos-signed UKI images, FIPS certification and Cluster
    API integration.
  - Every new feature must fit one of ten ordered "guiding user stories", and
    lower-numbered stories come first
    ([CONTRIBUTING](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/CONTRIBUTING.md#L17-L33)).
    Contributors open an issue before they write code for a feature
    ([CONTRIBUTING](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/CONTRIBUTING.md#L40-L49)).
  - Maintainers set direction and priorities
    ([GOVERNANCE](https://github.com/kairos-io/community/blob/05c61aa3629b95a2c1f221728202cdb6b8f470ee/GOVERNANCE.md#L26-L30)),
    help define milestones and releases, and decide when pull requests merge
    to control the release scope
    ([GOVERNANCE](https://github.com/kairos-io/community/blob/05c61aa3629b95a2c1f221728202cdb6b8f470ee/GOVERNANCE.md#L103-L104)).
    Approvers organize the backlog with labels, milestones and projects
    ([GOVERNANCE](https://github.com/kairos-io/community/blob/05c61aa3629b95a2c1f221728202cdb6b8f470ee/GOVERNANCE.md#L71-L71)).
    The ladder is Contributor, Approver, Maintainer, Administrator
    ([GOVERNANCE](https://github.com/kairos-io/community/blob/05c61aa3629b95a2c1f221728202cdb6b8f470ee/GOVERNANCE.md#L107-L125)).
  - Discussion happens in weekly office hours, on Matrix and in GitHub
    Discussions
    ([community](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/getting-started/what-is-kairos.md#L78-L90)).

  **MAINTAINER INPUT NEEDED:** no document says how an item gets onto the
  roadmap, who reviews it, or how often. Describe the practice, or point to
  the governance change that will add it.

* **Describe the target persona or user(s) for the project?**

  **MAINTAINER INPUT NEEDED:** the project has no persona document. A
  proposal from the docs:

  - platform engineers who build and ship OS images through their existing
    container pipelines
    ([container](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/architecture/container.md#L16-L16))
  - operators of edge and bare metal Kubernetes fleets
  - image builders who turn their own base distribution into a Kairos image
    ([BYOI](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/reference/byoi.md))
  - security teams who need Secure Boot, measured boot and TPM-bound disk
    encryption
  - homelab users, who start with the single-node quickstart

* **Describe the intended types of organizations who would benefit from adopting this project.**

  Organizations that run Kubernetes or appliances outside the data center:
  edge sites, factories, retail, telco, research labs and hosting providers.
  [ADOPTERS.md](https://github.com/kairos-io/community/blob/05c61aa3629b95a2c1f221728202cdb6b8f470ee/ADOPTERS.md#L5-L23)
  lists six organizations: an education and research institute and an IT
  integrator, a hosting provider (all three in production), two Kubernetes
  platform vendors and a research institute (proof of concept or
  pre-production).

  **MAINTAINER INPUT NEEDED:** confirm the industry list in the first
  sentence. Only the ADOPTERS.md part has a source.

* **Please describe any completed end user research and link to any reports.**

  None completed. Input comes from the adopter issue forms
  ([form](https://github.com/kairos-io/community/blob/05c61aa3629b95a2c1f221728202cdb6b8f470ee/.github/ISSUE_TEMPLATE/adoption.yaml)),
  office hours, Matrix and GitHub issues. A proposal to add feedback surveys
  is open:
  [kairos-io/kairos#3668](https://github.com/kairos-io/kairos/issues/3668).

### Usability

* **How should the target personas interact with your project?**

  - **cloud-config**, a YAML file and the single source of configuration,
    read at boot
    ([immutable](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/architecture/immutable.md#L90-L96)).
  - **Container tooling.** The OS is an OCI image. Users customize it with a
    Dockerfile and push it to a registry
    ([container](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/architecture/container.md#L9-L16)).
  - **`kairos-agent`** on the node, to install, upgrade, reset and validate.
  - **AuroraBoot**, to build ISOs, disk images and netboot artifacts, and to
    serve them
    ([AuroraBoot](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/reference/auroraboot.md#L14-L34)).
  - **Kubernetes**, through the operator CRDs, to upgrade nodes and run node
    operations with `kubectl apply`
    ([upgrade with Kubernetes](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/upgrade/kubernetes.md#L9-L25)).

* **Describe the user experience (UX) and user interface (UI) of the project.**

  Mostly YAML and command line. At install time a terminal installer and a
  web installer on port 8080 are available
  ([web UI](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/installation/webui.md#L9-L13),
  [interactive](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/getting-started/index.md#L47-L59)).
  AuroraBoot has a web UI and a REST API for builds and fleet enrollment
  ([API](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/auroraboot/docs/swagger.json#L1-L14)).
  The running OS has no resident management UI. The docs at
  [kairos.io](https://kairos.io/docs/) start with a single-node VM quickstart.

* **Describe how this project integrates with other projects in a production environment.**

  - **Kubernetes distributions:** k3s and k0s (official), kubeadm through
    provider-kubernetes
    ([providers](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/architecture/providers.md#L67-L70)).
  - **Cluster API:** bootstrap and control plane providers. The README lists
    support for the Docker (development only), vSphere, KubeVirt and Metal3
    infrastructure providers, with a quickstart for each
    ([README](https://github.com/kairos-io/cluster-api-provider-kairos/blob/4110a36a5073a8f3a4690aa7f3e95c8f82fb5862/README.md)).
  - **Cloud native projects documented in the integrations section:**
    Kyverno (image signature checks), Dragonfly and Nydus, MetalLB, Keylime
    (attestation) and LocalAI
    ([integrations](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/integrations/index.md#L11-L15)).
    Examples elsewhere in the docs use kube-vip for an HA control plane
    ([kube-vip](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/examples/cluster-setup/multi-node-p2p-ha-kubevip.md))
    and Spegel for peer-to-peer image distribution
    ([bandwidth](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/examples/bandwidth-optimized-upgrades.md#L26-L30)).
  - **Boot and security stack:** systemd-boot, UKI, systemd-sysext and TPM 2.0.

  **MAINTAINER INPUT NEEDED:** add any commercial or downstream platform that
  builds on Kairos if we want to name it. No public doc describes one.

### Design

* **Explain the design principles and best practices the project is following.**

  - **Immutable root.** The root filesystem is read-only. Changes outside
    persistent paths are lost on reboot
    ([immutable](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/architecture/immutable.md#L9-L22)).
  - **The container image is the OS.** One OCI image holds the kernel,
    initrd and user space. The node boots a snapshot of that image, with no
    container runtime at boot
    ([container](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/architecture/container.md#L9-L16)).
  - **Atomic upgrades** with A/B images, a recovery image and boot assessment
    ([immutable](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/architecture/immutable.md#L115-L121)).
  - **One configuration source** (cloud-config), and no configuration
    management tool on the node.
  - **Distribution-agnostic.** kairos-init converts a stock distribution image
    ([meta-distribution](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/architecture/meta.md#L8-L31)).
  - **Modular.** Core images without Kubernetes, provider plugins for
    Kubernetes distributions, and system extensions
    ([providers](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/architecture/providers.md#L16-L37)).
  - **Secure by design,** with Trusted Boot and TPM-bound encryption as
    options.
  - **Project hygiene:** OpenSSF Best Practices badge, OpenSSF Scorecard,
    CLOMonitor, and an OpenSSF Security Baseline Level 1 self-assessment
    ([README](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/README.md#L12-L14),
    [OSPS baseline](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/docs/security/osps-baseline-level1.md#L3-L9)).

* **Outline or link to the project's architecture requirements? Describe how they differ for Proof of Concept, Development, Test and Production environments, as applicable.**

  The architecture is in the docs
  ([architecture](https://github.com/kairos-io/kairos-docs/tree/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/architecture),
  [components](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/architecture/meta.md#L35-L56)).
  Images are built for amd64, arm64 and riscv64. Nodes boot with UEFI or
  legacy BIOS. Trusted Boot needs UEFI.

  The docs give sizes for demo and lab use only
  ([quickstart](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/quickstart/index.md#L77-L86)):

  | Use | Disk | RAM |
  |---|---|---|
  | Smoke tests, constrained devices | 8 GB | 2 GB |
  | Demos, labs, proofs of concept | 16 GB | 4 GB |
  | Recommended playground | 32 GB | 8 GB |

  For production, the docs recommend an odd number of server nodes with a
  load balancer in front of the control plane, and link a kube-vip example
  ([HA](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/examples/ha.md#L16-L25)).

  **MAINTAINER INPUT NEEDED:** no production sizing guidance exists.

* **Define any specific service dependencies the project relies on in the cluster.**

  The OS has none. It runs below Kubernetes and starts the Kubernetes
  distribution itself. Optional parts depend on:

  - an OCI registry for images and upgrades (in-cluster for air gap)
  - a Kubernetes cluster, for the operator
  - an in-cluster KMS (kcrypt-challenger), for the online disk encryption
    mode
    ([encryption](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/advanced/partition_encryption.md#L8-L18))
  - cert-manager and Cluster API core, for the Cluster API provider

* **Describe how the project implements Identity and Access Management.**

  Kairos has no IAM service of its own.

  - Local users, passwords and SSH keys come from cloud-config. Keys can be
    fetched from GitHub or GitLab
    ([configuration](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/reference/configuration.md#L682-L760)).
  - Device identity and disk keys are bound to the TPM, or released by a KMS
    after a TPM challenge.
  - Secure Boot keys belong to the user, who can enroll and revoke them
    ([revoking access](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/advanced/revoking-secureboot-access.md)).
  - Kubernetes RBAC belongs to the Kubernetes distribution
    ([CIS](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/security/cis.md#L45-L45)).
  - The AuroraBoot API uses an admin bearer token, a per-node API key and a
    registration token
    ([API](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/auroraboot/docs/swagger.json#L1-L14)).

* **Describe how the project has addressed sovereignty.**

  - Everything is self-hosted. Images are OCI artifacts in any registry the
    user runs, also offline
    ([airgap](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/examples/airgap.md)).
  - The user owns the keys: Secure Boot keys, TPM-bound disk keys and the KMS.
  - We found no code that sends data to the project. The only call home is
    the opt-in `phonehome` setting. It enrolls a node with the user's own
    AuroraBoot, and the node then sends that AuroraBoot heartbeats with node
    metrics
    ([agent](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/agent/internal/agent/agent.go#L69-L70),
    [metrics](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/auroraboot/pkg/store/metrics.go#L5-L5)).
  - The optional p2p mesh uses the default bootstrap servers built into
    libp2p unless the user sets their own
    ([FAQ](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/reference/faq.md#L32-L34)).

* **Describe any compliance requirements addressed by the project.**

  - OpenSSF Security Baseline Level 1: self-assessed as met on 2026-10-09
    ([OSPS baseline](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/docs/security/osps-baseline-level1.md#L3-L9)).
  - CIS: the docs map the CIS Kubernetes Benchmark v1.9.0 and the CIS
    Distribution Independent Linux benchmark to Kairos. Kubernetes controls
    are applied through the distribution settings, not by Kairos
    ([CIS](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/security/cis.md#L12-L51)).
  - FIPS: kairos-init can build an image with FIPS packages
    ([FIPS](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/examples/fips.md#L7-L40)).
    It is not a validated module. Certification is on the roadmap
    ([kairos-io/kairos#3907](https://github.com/kairos-io/kairos/issues/3907)).
  - SLSA: releases carry signatures, provenance attestations and SBOMs. We
    claim no SLSA level yet
    ([kairos-io/kairos#215](https://github.com/kairos-io/kairos/issues/215)).

* **Describe the project's High Availability requirements.**

  Kairos is an OS. Cluster availability comes from the Kubernetes
  distribution and the layout: an odd number of control plane nodes behind a
  load balancer or kube-vip
  ([HA](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/examples/ha.md#L10-L25)).
  The Cluster API control plane provider accepts 1, 3 or 5 replicas
  ([README](https://github.com/kairos-io/cluster-api-provider-kairos/blob/4110a36a5073a8f3a4690aa7f3e95c8f82fb5862/README.md)).
  On each
  node, A/B images, the recovery image and automatic fallback keep the node
  bootable
  ([boot assessment](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/upgrade/boot_assessment.md#L9-L30)).
  The operator rolls upgrades out in batches. `concurrency` sets the batch
  size and `stopOnFailure` stops the rollout at the first failure, which the
  docs call canary mode
  ([NodeOpUpgrade](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/operator-docs/nodeop-upgrade.md#L138-L138)).

* **Describe the project's resource requirements, including CPU, Network and Memory.**

  The quickstart recommends 2 CPUs and 4 GB of RAM, and says Kairos runs on
  less
  ([getting started](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/getting-started/index.md#L42-L42)).
  The writable overlay is a tmpfs of 25% of RAM
  ([rootfs](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/kairos-init/pkg/bundled/cloudconfigs/00_rootfs.yaml#L16-L18)).
  Upgrades pull a full OS image. The docs describe peer-to-peer image
  distribution with Spegel and Dragonfly to save bandwidth
  ([Spegel](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/examples/bandwidth-optimized-upgrades.md#L26-L30),
  [Dragonfly](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/integrations/dragonfly-nydus.md)).

  **MAINTAINER INPUT NEEDED:** no measurement of the agent footprint and no
  list of network ports exist.

* **Describe the project's storage requirements, including its use of ephemeral and/or persistent storage.**

  - **Partitions:** EFI, OEM (`/oem`, configuration), RECOVERY, STATE (active
    and passive images) and PERSISTENT (`/usr/local`, fills the rest of the
    disk). Each OS image is 3072 MiB by default
    ([constants](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/sdk/constants/constants.go#L76-L80),
    [immutable](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/architecture/immutable.md#L104-L117)).
    Users can resize partitions and add their own
    ([partitions](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/advanced/configuring_partitions.md#L10-L83)).
  - **Ephemeral:** `/etc`, `/var` and `/srv` are writable on a tmpfs overlay
    and reset on reboot.
  - **Persistent:** a fixed list of paths is bind-mounted from the persistent
    partition, including `/var/lib/containerd`, `/var/lib/etcd` and storage
    driver paths such as `/var/lib/longhorn`. Users add paths with
    `bind_mounts`
    ([rootfs](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/kairos-init/pkg/bundled/cloudconfigs/00_rootfs.yaml#L19-L50)).
  - The persistent and OEM partitions can be encrypted with LUKS and a TPM.

* **Please outline the project's API Design:**

  * **Describe the project's API topology and conventions**

    Kairos has several API surfaces:

    - **cloud-config:** YAML, a subset of cloud-init, with a JSON Schema
      generated from the code. `kairos-agent print-schema` prints it for the
      running release
      ([configuration](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/reference/configuration.md#L504-L541)).
    - **Operator CRDs,** built with kubebuilder: `NodeOp` and `NodeOpUpgrade`
      in `operator.kairos.io/v1alpha1`, and `OSArtifact` in
      `build.kairos.io/v1alpha2`, all with a status subresource.
    - **Cluster API CRDs:** `KairosConfig` and `KairosControlPlane`, on the
      Cluster API v1beta2 contract.
    - **AuroraBoot REST API** under `/api/v1`, version 0.1.0.
    - **The Go SDK** at `github.com/kairos-io/kairos/v4/sdk`, and provider
      plugins over an event bus
      ([providers](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/architecture/providers.md#L31-L37)).

  * **Describe the project defaults**

    A read-only root, the partition sizes above, the `kairos` user with no
    usable password, SSH hardening, `panic=5`, and Kubernetes off in core
    images. In standard images, Kubernetes starts when the cloud-config sets
    `k3s.enabled` or `k0s.enabled`.

  * **Outline any additional configurations from default to make reasonable use of the project**

    A cloud-config with the install device, a user with an SSH key, and the
    Kubernetes provider
    ([automated](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/installation/automated.md#L16-L54)).
    For production: Kubernetes hardening through `k3s.args` or `k0s.args`, a
    CNI with provider-kubernetes, an HA layout, the user's own Secure Boot
    keys for Trusted Boot, and registry credentials for private registries.

  * **Describe any new or changed API types and calls - including to cloud providers - that will result from this project being enabled and used**

    The OS adds no API types. The operator adds the three CRDs above, a node
    labeler DaemonSet, and labels on Kairos nodes. The Cluster API provider
    adds its CRDs and webhooks. Kairos makes no cloud provider API calls on
    the node. The project's release pipeline uploads cloud images.

  * **Describe compatibility of any new or changed APIs with API servers, including the Kubernetes API server**

    The operator uses client-go v0.37.3 and controller-runtime v0.25.3
    ([go.mod](https://github.com/kairos-io/kairos-operator/blob/a842d4cdacb2d00d2d13bb02c63c7a3c152990aa/go.mod#L3-L15)).
    The Cluster API provider supports management clusters on Kubernetes
    v1.32 to v1.36
    ([README](https://github.com/kairos-io/cluster-api-provider-kairos/blob/4110a36a5073a8f3a4690aa7f3e95c8f82fb5862/README.md)).

    **MAINTAINER INPUT NEEDED:** the operator has no documented Kubernetes
    version range.

  * **Describe versioning of any new or changed APIs, including how breaking changes are handled**

    - The operator CRDs are alpha. New CRDs go into a new version
      package
      ([operator README](https://github.com/kairos-io/kairos-operator/blob/a842d4cdacb2d00d2d13bb02c63c7a3c152990aa/README.md#L32-L32)).
      Release notes list behavior changes under "Upgrade notes".
    - cloud-config has no version field. A replaced key stays in the schema,
      marked deprecated, so existing configurations still validate. Some
      deprecated keys are still read (`uri`) and some are ignored (`image`,
      `no_format`), as each key's description says. Tests check that
      deprecated keys stay declared
      ([schema](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/sdk/schema/install_schema.go#L14-L86),
      [test](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/sdk/schema/install_schema_test.go#L405-L408)).
    - A breaking change needs a major release, which a maintainer starts by
      hand.

    **MAINTAINER INPUT NEEDED:** no written API deprecation policy exists.

* **Describe the project's release processes, including major, minor and patch releases.**

  - A workflow releases every Monday at 06:00 UTC, when the latest `master`
    run is green and something changed
    ([RELEASING.md](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/RELEASING.md#L1-L17)).
  - Conventional Commit titles choose the version: `feat` makes a minor
    release and other changes make a patch. A breaking change makes a major
    release, and a maintainer starts it by hand
    ([release policy](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/reference/release-policy.md#L15-L34)).
  - The release is first a GitHub pre-release. A vulnerability scan blocks
    high and critical findings. A maintainer approves before the release is
    published and `:latest` moves
    ([RELEASING.md](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/RELEASING.md#L39-L94)).
  - Only the latest release gets fixes. A maintainer can backport a fix to an
    older minor on a `release/*` branch, best effort
    ([SECURITY.md](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/SECURITY.md#L1-L17),
    [RELEASING.md](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/RELEASING.md#L215-L218)).
  - Release tags are immutable through a repository ruleset
    ([RELEASING.md](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/RELEASING.md#L209-L226)).

### Installation

* **Describe how the project is installed and initialized.**

  A minimal install is one ISO and one cloud-config file. The user boots the
  ISO and runs `kairos-agent manual-install --device auto cloud-config.yaml`,
  or puts an `install:` block with `auto: true` in the cloud-config for a
  zero-touch install
  ([manual](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/installation/manual.md#L10-L60),
  [automated](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/installation/automated.md#L12-L51)).
  The cloud-config is the single configuration surface. It uses yip, a subset
  of cloud-init, with named stages such as `boot`, `after-install` and
  `after-upgrade`
  ([cloud-init](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/architecture/cloud-init.md#L80-L83)).

  Other documented methods are interactive install, netboot, QR code pairing,
  takeover of a running Linux host, MAAS, a web UI, cloud images (AWS, Azure,
  GCE, Hetzner) and edge boards
  ([installation docs](https://github.com/kairos-io/kairos-docs/tree/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/installation)).
  AuroraBoot builds ISOs, raw disks, cloud images and netboot artifacts from
  any Kairos container image
  ([AuroraBoot reference](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/reference/auroraboot.md)).

  To bring their own base image, users run `kairos-init` in a Dockerfile on
  top of a distribution image, and pick `k3s` or `k0s` as the Kubernetes
  provider
  ([choosing a distribution](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/examples/choosing-kubernetes-distribution.md#L17-L39),
  [BYOI](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/reference/byoi.md#L8-L50)).
  Hadron is the default base. Ubuntu, Debian, Fedora, Rocky, Alma, openSUSE
  Leap and Alpine are supported through kairos-init, several of them with
  features marked experimental
  ([feature sets](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/reference/featuresets.md#L19-L55)).

  Complexity grows with the features a user turns on: Trusted Boot, disk
  encryption and custom images need more configuration than a plain install.

* **How does an adopter test and validate the installation?**

  - `kairos-agent state get boot` returns `active_boot` on a healthy, installed
    node (`recovery_boot` means the node still runs the installer)
    ([AWS guide](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/installation/cloud-servers/aws.md#L77-L85)).
  - `kairos-agent validate` checks a cloud-config against the published
    schema before install, and `kairos-agent config` prints the merged
    configuration
    ([validate](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/agent/pkg/cmd/root.go#L1003-L1018),
    [config](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/agent/pkg/cmd/root.go#L672-L675)).
  - Users can verify image signatures before install
    ([check the signatures](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/installation/check-the-signatures.md)).
  - With the Kairos operator installed, every Kairos node gets the label
    `kairos.io/managed: true` and labels for its release, flavor and Trusted
    Boot state
    ([operator install](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/operator-docs/installation.md#L95-L95),
    [labeler](https://github.com/kairos-io/kairos-operator/blob/a842d4cdacb2d00d2d13bb02c63c7a3c152990aa/cmd/node-labeler/labeler.go#L18-L43)).
  - The project's own end-to-end install tests boot each artifact in a VM,
    install it and assert the state after reboot. Adopters can use them as a
    reference
    ([install test](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/tests/install_test.go#L20-L50),
    [test matrix](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/.github/workflows/master.yaml#L325-L341)).

  **MAINTAINER INPUT NEEDED:** the docs have no single post-install checklist
  page. Decide if we write one before we submit.

### Security

* **Please provide a link to the project's cloud native security self assessment.**

  **MAINTAINER INPUT NEEDED:** the security self-assessment is being drafted in
  a separate pull request. Add the link here when it merges.

  What exists today is an OpenSSF Security Baseline Level 1 self-assessment,
  which reports every Level 1 control as met on 2026-10-09
  ([OSPS baseline](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/docs/security/osps-baseline-level1.md#L1-L35)),
  and a machine-readable
  [security-insights.yml](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/security-insights.yml#L120-L125).

* **Please review the Cloud Native Security Tenets from TAG Security.**

  * **How are you satisfying the tenets of cloud native security projects?**

    - **Secure by default, immutable:** the root filesystem is read-only, and
      changes outside persistent paths are lost on reboot
      ([immutable](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/architecture/immutable.md#L9-L60)).
    - **Hardened access:** the CIS page says the installed `kairos` user has
      a locked password and root is locked (see the open question below)
      ([CIS](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/security/cis.md#L368-L368)).
      Every image gets an SSH hardening drop-in (no root password login, no
      empty passwords, no forwarding, verbose logging), and
      `install.ssh_hardening: true` turns password login off completely
      ([CIS](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/security/cis.md#L306-L320)).
      CI checks the sshd configuration against the DevSec SSH baseline, and
      runs the CIS Distribution Independent Linux Level 1 profile against an
      installed Hadron core system, with each waiver written down
      ([CIS](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/security/cis.md#L320-L329)).
    - **Verified boot chain:** Secure Boot through shim and GRUB with
      distribution-signed artifacts, or Trusted Boot with a signed Unified
      Kernel Image, measured boot, and disk encryption bound to TPM PCR
      policies
      ([Secure Boot](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/architecture/secureboot.md#L10-L33),
      [Trusted Boot](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/architecture/trustedboot.md#L22-L89)).
      The user owns the Secure Boot keys. Release images never ship with
      Trusted Boot enabled, so the project holds no signing key for user
      nodes
      ([CI guard](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/.github/workflows/_build-iso.yaml#L296-L301)).
    - **Encryption at rest:** LUKS with a TPM, offline or with a KMS in the
      cluster
      ([encryption](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/advanced/partition_encryption.md#L73-L100)).
    - **Optional SELinux** on RHEL and SUSE based images
      ([SELinux](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/security/selinux.md#L1-L14)).

    The `kairos`/`kairos` login on the Raspberry Pi and Jetson install pages
    ([example](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/installation/edge-devices/raspberry.md#L68-L68))
    and the locked password on the CIS page can both be right. `kairos-init`
    sets the `kairos` password to `kairos` in live mode and in UKI installer
    mode, and locks it (`!`) on the installed system
    ([10_accounting.yaml](https://github.com/kairos-io/kairos-init/blob/main/pkg/bundled/cloudconfigs/10_accounting.yaml#L14-L25)).

    **MAINTAINER INPUT NEEDED:** confirm that the edge-device pages say the
    `kairos`/`kairos` login is for the live ISO and the installer only.

  * **How do you recommend users alter security defaults in order to "loosen" the security of the project?**

    - Add users, passwords and SSH keys in cloud-config
      ([configuration](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/reference/configuration.md#L745-L761)).
    - Make more paths writable or persistent with bind mounts
      ([customizing](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/advanced/customizing.md#L119-L172)).
    - Override the SSH hardening with a lower-numbered `sshd` drop-in.
    - For troubleshooting only: `rd.cos.debugrw` mounts the system read-write,
      and `rd.immucore.securebootdisabled` with Secure Boot off in firmware
      skips the Secure Boot checks. The docs say the Secure Boot switch is
      not supported and is for troubleshooting only, because it defeats the
      purpose of Secure Boot
      ([troubleshooting](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/reference/troubleshooting.md#L107-L111),
      [troubleshooting](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/reference/troubleshooting.md#L230-L232)).
      With Trusted Boot the kernel command line is signed and cannot be
      changed.

* **Security Hygiene**

  * **Please describe the frameworks, practices and procedures the project uses to maintain the basic health and security of the project.**

    - OpenSSF Best Practices badge at "passing"
      ([project 9100](https://www.bestpractices.dev/projects/9100)) and
      OpenSSF Scorecard on every push to `master` and weekly
      ([workflow](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/.github/workflows/scorecards.yaml#L1-L39)).
    - CodeQL for Go, JavaScript and workflows; golangci-lint; zizmor for
      GitHub Actions workflows (its findings do not block a merge); Go fuzz
      tests
      ([CodeQL](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/.github/workflows/codeql.yaml#L1-L22),
      [zizmor](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/.github/workflows/zizmor.yaml#L1-L12),
      [fuzz test](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/sdk/schema/fuzz_test.go)).
    - OSV-Scanner on pull requests that change dependencies. Grype and Trivy
      scan built images. Before each release, OSV-Scanner scans the shipped
      binaries and blocks the release on high or critical findings
      ([release scan](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/.github/workflows/release-scan.yml#L1-L26)).
    - Renovate keeps dependencies and action digests current, and updatecli
      covers what Renovate cannot
      ([renovate.json](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/renovate.json#L1-L80)).
    - Every change goes through a pull request, because the default branch is
      protected against direct commits, and CODEOWNERS routes every review to
      the maintainers
      ([branch protection](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/docs/security/osps-baseline-level1.md#L17-L17),
      [CODEOWNERS](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/.github/CODEOWNERS#L1-L2)).
      Every commit carries a DCO sign-off
      ([CONTRIBUTING](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/CONTRIBUTING.md#L112-L112)).
    - The organization requires 2FA, and secret scanning with push protection
      is on for the whole organization
      ([OSPS baseline](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/docs/security/osps-baseline-level1.md#L15-L21)).
    - The [kairos-io/security](https://github.com/kairos-io/security/blob/6f363ffe98f3f9e4f53d9c9d0293e0ca2c046e4b/README.md#L5-L37)
      repository collects open CVEs from all repositories (image scans,
      govulncheck, GitHub alerts, Hadron components) into one dashboard and
      one tracking issue.

    **MAINTAINER INPUT NEEDED:** confirm the 2FA statement. An organization
    admin must check it, because the public API does not show it.

  * **Describe how the project has evaluated which features will be a security risk to users if they are not maintained by the project?**

    No formal evaluation exists. The practice:

    - Only the latest release is supported, so the project maintains one code
      line
      ([SECURITY.md](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/SECURITY.md#L3-L23)).
    - Kairos installs Kubernetes from upstream and does not fork it.
    - Features with more risk are opt-in and marked experimental, such as p2p
      image sources
      ([configuration](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/reference/configuration.md#L293-L294)).
    - Most accepted risks in scanner ignore files and version caps in Renovate
      carry a written reason
      ([.grype.yaml](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/.grype.yaml#L1-L24)).
    - The project removed or archived components it no longer maintains, for
      example the standalone provider and AuroraBoot repositories after the
      move to one repository.

    **MAINTAINER INPUT NEEDED:** decide if we write this down as a policy.

* **Cloud Native Threat Modeling**

  * **Explain the least minimal privileges required by the project and reasons for additional privileges.**

    - The OS components (`kairos-agent`, immucore in the initramfs, kcrypt)
      run as root on the host. They install, upgrade and mount the OS, which
      needs root.
    - The operator manager runs as non-root, with a seccomp profile, no
      privilege escalation, all capabilities dropped and resource limits
      ([manager](https://github.com/kairos-io/kairos-operator/blob/a842d4cdacb2d00d2d13bb02c63c7a3c152990aa/config/manager/manager.yaml#L60-L114)).
    - A `NodeOp` job runs a privileged container with the host root
      filesystem mounted, because it writes the new OS image and reboots the
      node
      ([controller](https://github.com/kairos-io/kairos-operator/blob/a842d4cdacb2d00d2d13bb02c63c7a3c152990aa/internal/controller/nodeop_controller.go#L541-L596)).
      `OSArtifact` image builds also use privileged containers.
    - The operator ClusterRole can patch nodes, create and evict pods, and
      manage jobs, daemonsets and secrets
      ([role](https://github.com/kairos-io/kairos-operator/blob/a842d4cdacb2d00d2d13bb02c63c7a3c152990aa/config/rbac/role.yaml)).
      The metrics endpoint is off by default and uses HTTPS when on
      ([main.go](https://github.com/kairos-io/kairos-operator/blob/a842d4cdacb2d00d2d13bb02c63c7a3c152990aa/cmd/main.go#L75-L82)).
    - In CI, only the signing job gets an OIDC token, and it runs no code
      from the repository
      ([attest](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/.github/workflows/_attest-image.yaml#L1-L23)).

    **MAINTAINER INPUT NEEDED:** decide if the operator ClusterRole can be
    smaller, for example secrets access limited to one namespace.

  * **Describe how the project is handling certificate rotation and mitigates any issues with certificates.**

    - **Secure Boot keys:** the docs describe two cases. If a signing
      certificate is no longer trusted, the user enrolls a new one, upgrades,
      and adds the old certificate to `dbx`. A node whose disk encryption is
      bound to PCR 7 (not the default) must also unbind and rebind it. If one
      image is no longer trusted, the user adds its hash to `dbx`
      ([revoking](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/advanced/revoking-secureboot-access.md#L13-L356)).
    - **Release signing** is keyless (Sigstore with GitHub OIDC), so the
      project has no long-lived signing key to rotate.
    - **Kubernetes certificates** belong to the Kubernetes distribution (k3s,
      k0s or kubeadm), and Kairos keeps them on the persistent partition.
    - **KMS TLS:** the node can pin the KMS certificate
      ([encryption](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/advanced/partition_encryption.md#L358-L366)).

  * **Describe how the project is following and implementing secure software supply chain best practices**

    - Release images are signed with keyless cosign by digest, and carry
      GitHub build provenance attestations and SBOMs from syft
      ([attest](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/.github/workflows/_attest-image.yaml#L95-L110)).
    - Release archives come with a signed `checksums.txt` and a provenance
      attestation
      ([upload](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/.github/workflows/_upload-release.yaml#L52-L107)).
      Users can verify ISO checksums and signatures
      ([check the signatures](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/installation/check-the-signatures.md#L9-L69)).
    - Hadron is built from source. Each image has an SBOM from the BuildKit
      syft scanner, a cosign signature, and a SLSA v1 provenance predicate
      that lists every upstream source tarball with its checksum
      ([SBOM](https://github.com/kairos-io/hadron/blob/9c74827c6c518fbf284065a4c1b7b3544658f48d/.github/workflows/build-multiarch-images.yml#L956-L957),
      [signature and provenance](https://github.com/kairos-io/hadron/blob/9c74827c6c518fbf284065a4c1b7b3544658f48d/.github/workflows/build-multiarch-images.yml#L2072-L2115)).
    - Actions are pinned by digest. Release tags are immutable. A maintainer
      approves every release, and the vulnerability scan gates it.
    - We do not claim a SLSA level yet. SLSA work is on the roadmap
      ([kairos-io/kairos#215](https://github.com/kairos-io/kairos/issues/215)).

## Day 1 - Installation and Deployment Phase

Kairos is an operating system, not an in-cluster add-on. In this section,
"the project" means three parts that an adopter enables separately:

1. **The Kairos OS** on each node. This is the core of the project.
2. **The Kairos operator**, an optional Kubernetes controller for node
   operations, OS upgrades and image builds.
3. **cluster-api-provider-kairos**, an optional Cluster API bootstrap and
   control plane provider.

### Project Installation and Configuration

* **Describe what project installation and configuration look like.**

  For the OS, see [Installation](#installation) in Day 0. Configuration
  comes from a cloud-config that the node reads from a user-data ISO, a
  `config_url`, the kernel command line or a cloud datasource
  ([configuration reference](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/reference/configuration.md)).
  The node joins a Kubernetes cluster through the provider settings (`k3s`,
  `k0s`, or kubeadm through
  [provider-kubernetes](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/provider-kubernetes-docs/installation.md#L9-L50))
  in the same cloud-config.

  The operator has four documented install methods
  ([operator installation](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/operator-docs/installation.md)):

  - a Helm chart from `oci://ghcr.io/kairos-io/helm-charts/kairos-operator`
    (recommended)
  - `kubectl apply -f` of the `install.yaml` release asset, or
    `kubectl apply -k` of `config/default`
  - a cloud-config bundle that drops the manifest into the k3s or k0s
    manifests directory
  - GitOps with Argo CD

  The Cluster API provider installs with `clusterctl init --bootstrap
  kairos-io --control-plane kairos-io`, or with one flat manifest. It needs
  cert-manager v1.15 or later and Cluster API v1.13.4 or later
  ([README](https://github.com/kairos-io/cluster-api-provider-kairos/blob/4110a36a5073a8f3a4690aa7f3e95c8f82fb5862/README.md)).

### Project Enablement and Rollback

* **How can this project be enabled or disabled in a live cluster? Please describe any downtime required of the control plane or nodes.**

  - **OS:** a node runs Kairos once it is installed or reimaged with a Kairos
    image. A manual install erases the target disk
    ([manual install](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/installation/manual.md#L49-L58)).
    Each node is replaced one at a time, so the downtime is the downtime of
    one node, and the cluster keeps running if it has spare capacity.
    `kairos-agent reset` returns a node to its recovery image and keeps the
    `/oem` configuration
    ([reset](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/reference/reset.md#L12-L26)).
  - **Operator:** it runs as a normal Deployment and adds no node agent of its own
    beyond the labeler DaemonSet, so installing it does not restart nodes or
    the control plane. Removal is `helm uninstall` or
    `kubectl delete -f install.yaml`
    ([Helm](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/operator-docs/installation.md#L60-L73),
    [kubectl](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/operator-docs/installation.md#L100-L100)).
    Node downtime happens only when a user asks the operator to change a
    node (see [Rollout, Upgrade and Rollback Planning](#rollout-upgrade-and-rollback-planning)).
  - **Cluster API provider:** install with `clusterctl` or the flat manifest.
    Removal is `clusterctl delete --bootstrap kairos-io --control-plane
    kairos-io`, or `kubectl delete -f` of the flat manifest
    ([install guide](https://github.com/kairos-io/cluster-api-provider-kairos/blob/4110a36a5073a8f3a4690aa7f3e95c8f82fb5862/docs/INSTALL.md#L89-L146)).

* **Describe how enabling the project changes any default behavior of the cluster or running workloads.**

  On the node, Kairos makes the root filesystem read-only, keeps two OS
  images (active and passive) and a recovery image, reboots on kernel panic
  (`panic=5`, `systemd.crash_reboot=yes`)
  ([boot assessment](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/upgrade/boot_assessment.md#L22-L36)),
  and, on the installed system, locks the default user's password (the sshd
  drop-in leaves `PasswordAuthentication` unset on purpose, so the locked
  password is what blocks password login) unless the cloud-config adds users and keys
  ([manual install](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/installation/manual.md#L10-L14)).

  In the cluster, the operator adds three CRDs: `osartifacts.build.kairos.io`
  (`v1alpha2`), and `nodeops.operator.kairos.io` and
  `nodeopupgrades.operator.kairos.io` (`v1alpha1`)
  ([v1alpha1](https://github.com/kairos-io/kairos-operator/blob/a842d4cdacb2d00d2d13bb02c63c7a3c152990aa/api/v1alpha1/groupversion_info.go#L14-L14),
  [v1alpha2](https://github.com/kairos-io/kairos-operator/blob/a842d4cdacb2d00d2d13bb02c63c7a3c152990aa/api/v1alpha2/groupversion_info.go#L30-L30)).
  It also runs a node labeler DaemonSet on Kairos nodes only
  ([e2e test](https://github.com/kairos-io/kairos-operator/blob/a842d4cdacb2d00d2d13bb02c63c7a3c152990aa/test/e2e/node_labeler_test.go#L130-L130)).
  Installing the operator does not touch running workloads. A `NodeOp` runs
  a privileged Pod with the host root filesystem mounted on each matching
  node
  ([NodeOp](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/operator-docs/nodeop.md#L9-L9)).
  A `NodeOp` cordons and drains only when the user asks (`cordon` and
  `drainOptions.enabled` default to `false`). A `NodeOpUpgrade` cordons
  and drains each node it upgrades, and skips nodes that already run the
  target version. The operator lifts only cordons
  that it set itself
  ([NodeOp](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/operator-docs/nodeop.md#L118-L180),
  [NodeOpUpgrade](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/operator-docs/nodeop-upgrade.md#L275-L300)).

* **Describe how the project tests enablement and disablement.**

  - The OS install, reset and acceptance suites boot every artifact in QEMU on
    each push to `master` and in the full pull request matrix
    ([test matrix](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/.github/workflows/master.yaml#L325-L341)).
  - The operator end-to-end suite installs the operator in a kind cluster and
    runs the node labeler, `NodeOpUpgrade`, preflight and `OSArtifact` specs
    ([workflow](https://github.com/kairos-io/kairos-operator/blob/a842d4cdacb2d00d2d13bb02c63c7a3c152990aa/.github/workflows/test-e2e.yml#L1-L40)).
    Controller unit tests run with envtest.

  **MAINTAINER INPUT NEEDED:** no test uninstalls the operator and checks
  that its resources are gone. Decide if we add one.

* **How does the project clean up any resources created, including CRDs?**

  - Helm installs the CRDs but never deletes them. After `helm uninstall`,
    the user deletes the three CRDs by hand, with the command in the docs
    ([operator installation](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/operator-docs/installation.md#L52-L73)).
  - `kubectl delete -f install.yaml` removes the CRDs too, because the
    manifest includes them
    ([kustomization](https://github.com/kairos-io/kairos-operator/blob/a842d4cdacb2d00d2d13bb02c63c7a3c152990aa/config/default/kustomization.yaml#L17-L18)).
  - A `NodeOp` with reboot creates a ServiceAccount, a Role and a
    RoleBinding in its own namespace. The `NodeOp` owns all three, so
    Kubernetes garbage collection removes them with it
    ([reboot RBAC](https://github.com/kairos-io/kairos-operator/blob/a842d4cdacb2d00d2d13bb02c63c7a3c152990aa/internal/controller/nodeop_controller.go#L1118-L1128)).
    A `NodeOpUpgrade` owns its `NodeOp` in the same way
    ([owner reference](https://github.com/kairos-io/kairos-operator/blob/a842d4cdacb2d00d2d13bb02c63c7a3c152990aa/internal/controller/nodeopupgrade_controller.go#L167-L167)).
  - `NodeOp` objects created by operator versions before v0.4.0 used a
    cluster-wide ClusterRoleBinding instead, and carry a finalizer that
    deletes it when the `NodeOp` is deleted
    ([finalizer](https://github.com/kairos-io/kairos-operator/blob/a842d4cdacb2d00d2d13bb02c63c7a3c152990aa/internal/controller/nodeop_controller.go#L52-L57)).

  **MAINTAINER INPUT NEEDED:** if the operator is removed while a `NodeOp`
  created before v0.4.0 still has its finalizer, nothing removes the
  finalizer. Document the order (delete `NodeOp` objects first) or handle it
  in code.

### Rollout, Upgrade and Rollback Planning

* **How does the project intend to provide and maintain compatibility with infrastructure and orchestration management tools like Kubernetes and with what frequency?**

  Kairos ships Kubernetes inside the OS image. Each weekly release builds k3s
  and k0s images for the latest patch of the three newest upstream minor
  versions, read from the upstream release APIs at build time
  ([release workflow](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/.github/workflows/release.yaml#L208-L270)).
  provider-kubernetes (kubeadm) supports the three newest upstream minors,
  one image for each
  ([upgrades](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/provider-kubernetes-docs/upgrades.md#L13-L25)).
  Releases come out every Monday when `master` is green and has new changes
  ([release policy](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/reference/release-policy.md#L15-L34)).
  Renovate and updatecli keep the dependencies current
  ([updatecli](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/.github/workflows/updatecli.yaml#L1-L13)).
  The Cluster API provider documents its target versions: management
  clusters on Kubernetes v1.32 to v1.36, workload clusters on v1.30 to v1.36
  ([README](https://github.com/kairos-io/cluster-api-provider-kairos/blob/4110a36a5073a8f3a4690aa7f3e95c8f82fb5862/README.md)).

  **MAINTAINER INPUT NEEDED:** the operator has no documented supported
  Kubernetes version range.

* **Describe how the project handles rollback procedures.**

  Each node keeps an active image, a passive image and a recovery image
  ([immutable architecture](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/architecture/immutable.md#L106-L117)).
  An upgrade writes a new image. When it succeeds, the old active image
  becomes passive and the new image becomes active. When the node runs from
  passive, the upgrade does not overwrite passive, so a working fallback is
  always kept
  ([upgrade action](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/agent/pkg/action/upgrade.go#L202-L226)).

  - **Automatic rollback:** on GRUB installs, sentinel files detect a failed
    boot after an upgrade and set the fallback entry as default. On Trusted
    Boot installs, systemd-boot boot counting gives each entry three tries,
    then boots passive, then recovery
    ([boot assessment](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/upgrade/boot_assessment.md#L22-L65)).
  - **Manual rollback:** `kairos-agent bootentry --select fallback` and a
    reboot select passive for one boot. To stay on the old version, the user
    upgrades to that version
    ([boot assessment](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/upgrade/boot_assessment.md#L67-L112)).
  - **Downgrade guard:** the agent refuses an upgrade to an image built with
    an older `kairos-init` than the running one, before it changes any image
    ([version gate](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/agent/pkg/action/version_gate.go#L18-L66)).
  - **Kubernetes state:** an OS rollback does not roll back the cluster.
    kubeadm and etcd upgrades go forward only. provider-kubernetes can take
    an etcd snapshot before an upgrade
    ([upgrades](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/provider-kubernetes-docs/upgrades.md#L57-L69)).

  **MAINTAINER INPUT NEEDED:** two docs pages disagree on when systemd-boot
  marks a Trusted Boot entry good: `boot-complete.target`
  ([boot assessment](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/upgrade/boot_assessment.md#L61-L65))
  or `multi-user.target`
  ([example](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/examples/boot_assessment_trusted_boot.md#L19-L38)).
  Fix one page before we submit.

* **How can a rollout or rollback fail? Describe any impact to already running workloads.**

  Every OS upgrade reboots the node. With the operator, a `NodeOpUpgrade`
  runs a preflight check, cordons and drains the node, runs the upgrade,
  reboots, confirms the new boot ID and uncordons, one batch at a time,
  control plane nodes first. `concurrency` and `stopOnFailure` limit the
  blast radius
  ([NodeOpUpgrade](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/operator-docs/nodeop-upgrade.md#L289-L321)).
  Pods on the node are evicted during the drain, so only replicated
  workloads stay available.

  Known failure modes:

  - A new image that does not boot falls back to passive automatically. A
    boot counts as good before Kubernetes and workloads start, so a broken
    workload on a node that boots does not trigger a rollback
    ([boot assessment](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/upgrade/boot_assessment.md#L52-L59)).
  - A node whose upgrade fails stays cordoned unless `uncordonOnFailure` is
    set. A cluster with one control plane node can then not schedule work
    until someone acts
    ([NodeOpUpgrade](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/operator-docs/nodeop-upgrade.md#L275-L281)).
  - On Trusted Boot, the upgrade stops if the firmware does not trust the
    certificate that signed the new image
    ([boot assessment](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/upgrade/boot_assessment.md#L114-L116)).
  - With kubeadm, a new kubelet can fail on removed flags after the image
    swap, and the provider repairs it with `kubeadm init phase kubelet-start`
    ([upgrades](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/provider-kubernetes-docs/upgrades.md#L27-L55)).

* **Describe any specific metrics that should inform a rollback.**

  The signals that exist today:

  - `kairos-agent state` reports `boot: passive_boot` after an automatic
    fallback
    ([UKI test](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/tests/uki_test.go#L149-L158)).
  - The `NodeOpUpgrade` status has a phase (`Completed` or `Failed`) and a
    status for each node
    ([types](https://github.com/kairos-io/kairos-operator/blob/a842d4cdacb2d00d2d13bb02c63c7a3c152990aa/api/v1alpha1/nodeopupgrade_types.go#L124-L136),
    [e2e test](https://github.com/kairos-io/kairos-operator/blob/a842d4cdacb2d00d2d13bb02c63c7a3c152990aa/test/e2e/nodeopupgrade_test.go#L196-L212)).
  - The operator serves controller-runtime metrics, with a ServiceMonitor
    manifest
    ([monitor](https://github.com/kairos-io/kairos-operator/blob/a842d4cdacb2d00d2d13bb02c63c7a3c152990aa/config/prometheus/monitor.yaml)).

  **MAINTAINER INPUT NEEDED:** the project documents no metric or threshold
  that should start a rollback. State that node readiness and workload health
  after the upgrade are the user's decision, or write guidance.

* **Explain how upgrades and rollbacks were tested and how the upgrade->downgrade->upgrade path was tested.**

  Tested in CI, in QEMU VMs, on every push to `master` and in the full pull
  request matrix:

  - `upgrade-latest-with-cli` installs the latest released ISO, upgrades it to
    the current build, reboots, and checks the new version and an unchanged
    SSH host key
    ([test](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/tests/upgrade_latest_cli_test.go#L15-L99)).
  - `provider-upgrade-latest-k8s-with-kubernetes` upgrades the latest released
    k3s image to the current build through a `NodeOpUpgrade`
    ([test](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/tests/provider_upgrade_latest_k8s_test.go#L31-L120)).
  - `provider-upgrade-k8s` also checks that the operator refuses a downgrade
    ([test](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/tests/provider_upgrade_k8s_test.go#L219-L295)).
  - The Trusted Boot `boot-assessment` test breaks the active entry and
    checks that the node boots passive
    ([test](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/tests/uki_test.go#L139-L178)).

  Not tested: an upgrade, downgrade, upgrade round trip. The agent refuses a
  downgrade of the build tooling by design, and the test above checks that
  refusal. Automatic fallback on GRUB installs has no CI test.

  **MAINTAINER INPUT NEEDED:** decide if we add a GRUB fallback test before we
  submit.

* **Explain how the project informs users of deprecations and removals of features and APIs.**

  - Release notes on GitHub for every release, and blog posts on kairos.io
    for some releases. A breaking change needs a `!` or `BREAKING CHANGE:` commit,
    which makes a major release
    ([release policy](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/reference/release-policy.md#L24-L34)).
  - The Announcements page lists known issues, deprecations and notable
    changes
    ([announcements](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/announcements/_index.md#L6-L29)).
  - Deprecated docs pages carry a warning. For example, the System Upgrade
    Controller path is deprecated in favor of the operator
    ([page](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/upgrade/system-upgrade-controller.md#L2-L10)).
  - Deprecations are announced ahead of time. For example, the v3 release
    post said that reading `/etc/elemental/config.yaml` would be deprecated
    ([v3 notes](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/blog/2024-03-08-release-v3.md#L47-L47)),
    the v3.5.0 post moved that change to v4
    ([v3.5.0 notes](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/blog/2025-07-25-release-v3.5.0.md#L108-L108)),
    and v4.2.0 deprecated it
    ([v4.2.0 notes](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/blog/2026-08-18-kairos-v4-2-0-in-memory-boot-maas-extension-layers.md#L70-L70)).

  **MAINTAINER INPUT NEEDED:** there is no written deprecation policy (how
  long, or how many releases, a deprecated feature stays). Decide if we write
  one.

* **Explain how the project permits utilization of alpha and beta capabilities as part of a rollout.**

  - The operator APIs are `v1alpha1` and `v1alpha2`, and the operator, the
    Cluster API provider and provider-kubernetes are before v1.0.
  - Experimental features need an explicit switch. For example, the p2p image
    source is "alpha, opt-in" and needs `p2p-source.experimental: true` or
    `--experimental-p2p`
    ([p2p source](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/reference/image-sources/p2p.md#L9-L12)).
    The docs mark other experimental features on their pages, such as p2p
    clusters and VisionFive2 support.
  - Release candidates and weekly releases are first published as GitHub
    pre-releases, and `kairos-agent upgrade list-releases` lists them
    ([RELEASING.md](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/RELEASING.md#L1-L30),
    [manual upgrade](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/upgrade/manual.md#L16-L27)).

  The project has no general feature gate framework.

## Day 2 - Day-to-Day Operations Phase

Day 2 is not required for Incubation. The answers below record what exists
today, and mark the rest as not yet in place.

### Scalability/Reliability

* **Describe how the project increases the size or count of existing API objects.** A `NodeOp` creates one Job per matching node, limited by a concurrency setting ([NodeOp](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/operator-docs/nodeop.md#L128-L128)). The node labeler adds labels to Kairos nodes.
* **SLOs and SLIs, operations covered by SLOs, load testing, recommended limits.** None defined or performed yet.
* **Increase in resource usage.** The operator manager requests 10m CPU and 64Mi of memory, with a limit of 500m and 128Mi ([manager](https://github.com/kairos-io/kairos-operator/blob/a842d4cdacb2d00d2d13bb02c63c7a3c152990aa/config/manager/manager.yaml#L60-L114)). The OS overlay uses up to 25% of RAM as tmpfs.
* **Resource exhaustion.** The tmpfs overlay can fill up if a workload writes outside persistent paths. Not measured further.
* **Resilience patterns.** A/B images with a recovery image, automatic fallback after a failed boot, reboot on kernel panic, operator leader election, and `stopOnFailure` for rollouts ([boot assessment](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/upgrade/boot_assessment.md#L9-L40)).

### Observability Requirements

* **Signals.** Logs go to journald. `kairos-agent logs` collects the journal of the Kairos and Kubernetes units, the Kairos log files and machine diagnostics into one archive ([troubleshooting](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/reference/troubleshooting.md#L33-L52), [code](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/agent/internal/agent/logs.go#L24-L60)). The operator serves controller-runtime Prometheus metrics. The OS has no metrics or traces.
* **Audit logging.** None of our own. Kubernetes audit logging is a setting of the Kubernetes distribution. Remote attestation is possible with Keylime ([Keylime](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/integrations/keylime.md)).
* **Dashboards, FinOps.** None.
* **Health and "is it working".** `kairos-agent state get boot` on the node, the operator node labels, and the `NodeOp` and `NodeOpUpgrade` status.
* **SLOs and SLIs.** None defined yet.

### Dependencies

* **Running services in the cluster.** None for the OS. See Day 0 Design for the optional parts.
* **Dependency lifecycle policy.** No written policy. Renovate and updatecli keep dependencies current, version caps carry written reasons, and weekly releases ship the updates ([renovate.json](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/renovate.json#L1-L80)).
* **Source composition analysis.** OSV-Scanner, Grype, Trivy and GitHub alerts feed the central [security dashboard](https://github.com/kairos-io/security/blob/6f363ffe98f3f9e4f53d9c9d0293e0ca2c046e4b/README.md#L16-L37). The release gate blocks high and critical findings. There is no written response time.

### Troubleshooting

* **Recovery when a component is unavailable.** The OS boots without the Kubernetes API. If the new image fails, the node falls back to passive, then recovery. Remote recovery mode and reset are documented ([recovery](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/reference/recovery_mode.md#L8-L40), [reset](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/reference/reset.md#L18-L62)). With the online encryption mode, a node cannot unlock its disk while the KMS is unreachable.
* **Known failure modes.** See the troubleshooting guide ([troubleshooting](https://github.com/kairos-io/kairos-docs/blob/b96e4d8d94cc43738e5d3bea35893fbea3ef8e60/docs/reference/troubleshooting.md#L18-L112)) and the rollout failure modes in Day 1.

### Compliance

* **Attribution and license notices.** All repositories are Apache-2.0. CLOMonitor links a Snyk license report ([.clomonitor.yml](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/.clomonitor.yml#L8-L15)). Images carry SBOMs, and the distribution packages inside an image keep their own license files.

  **MAINTAINER INPUT NEEDED:** there is no NOTICE file and no written process for the three CNCF attribution cases. Decide if we need one before Graduation.

### Security

* **Access control.** GitHub teams map to the governance roles (Contributor to Triage, Approver to Write, Maintainer to Maintain, Administrator to Admin), and a monthly workflow audits every repository for drift ([GOVERNANCE](https://github.com/kairos-io/community/blob/05c61aa3629b95a2c1f221728202cdb6b8f470ee/GOVERNANCE.md#L110-L116), [audit](https://github.com/kairos-io/community/blob/05c61aa3629b95a2c1f221728202cdb6b8f470ee/.github/workflows/repo-access-audit.yml#L1-L36)).
* **Representative security team, invitation and rotation.** Security reports go to the maintainers through GitHub private advisories or email ([SECURITY.md](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/SECURITY.md#L25-L31)). Maintainers join by nomination and vote, and move to emeritus after three months of inactivity ([GOVERNANCE](https://github.com/kairos-io/community/blob/05c61aa3629b95a2c1f221728202cdb6b8f470ee/GOVERNANCE.md#L118-L137)).

  **MAINTAINER INPUT NEEDED:** name the security response team, and decide how it is chosen and rotated. Also, the two SECURITY.md files give different contacts: `members@kairos.io` in [kairos](https://github.com/kairos-io/kairos/blob/2a2639da0fa0ca0fef3c5e32026b732fb8c98f5b/SECURITY.md#L31-L31) and `security@kairos.io` in [community](https://github.com/kairos-io/community/blob/05c61aa3629b95a2c1f221728202cdb6b8f470ee/SECURITY.md#L9-L9). Pick one.
