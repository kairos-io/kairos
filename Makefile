# Kairos monorepo build entrypoints.
#
# All Go binaries produced by this repo are declared here. CI runs these
# targets; local dev calls them the same way.
#
# Override flags on the command line, e.g.:
#   make GOFLAGS='-race' kairos
#   make LDFLAGS='-s -w -X main.Version=v0.0.1' all

GO      ?= go
GOFLAGS ?= -trimpath

# VERSION is the human-readable version string every binary reports.
# Format: git describe (e.g. v1.2.3, or v1.2.3-5-gabc1234 between tags, plus
# a "-dirty" suffix if the tree has uncommitted changes). Falls back to "dev"
# outside a git checkout. A CI build of a tag takes the tag's own name instead:
# git describe keeps the alphabetically first tag when two sit on one commit,
# so a release re-cut at the same commit would be stamped with the rejected one.
VERSION ?= $(shell if [ "$$GITHUB_REF_TYPE" = tag ] && [ -n "$$GITHUB_REF_NAME" ]; then printf '%s' "$$GITHUB_REF_NAME"; else git describe --tags --always --dirty 2>/dev/null || echo dev; fi)

# BINARY_VERSION is the version stamped into every binary. kairos-init
# writes it into each image as KAIROS_INIT_VERSION, and the upgrade
# downgrade gate compares it with semver. A tagged build is VERSION
# unchanged. A build between tags becomes a pre-release of the next patch,
# v1.2.3-5-gabc1234 -> v1.2.4-dev.5+gabc1234, so plain semver orders it
# after its tag and after every earlier build. scripts/binary-version.sh
# holds the rule and scripts/binary-version_test.sh the cases.
BINARY_VERSION ?= $(shell $(CURDIR)/scripts/binary-version.sh '$(VERSION)' 2>/dev/null || echo '$(VERSION)')

# LDFLAGS default: strip debug/symbol tables and inject the version. Override
# to add your own -X flags; if you override LDFLAGS, remember to include -X
# for the version or every binary will report "dev".
LDFLAGS ?= -s -w -X github.com/kairos-io/kairos/v4/internal/version.Version=$(BINARY_VERSION)

.PHONY: test
test: kairos-init-embed-stubs test-actions test-binary-version
	$(GO) test ./...

# The version rule BINARY_VERSION applies, checked against a table of
# git describe strings.
.PHONY: test-binary-version
test-binary-version:
	scripts/binary-version_test.sh

# Nested go modules under .github/actions/ have their own go.mod, so the
# root `go test ./...` above never descends into them -- discovered when
# the ghcr-cleanup action landed with tests nothing was running. Iterate
# explicitly; add any future action module here.
.PHONY: test-actions
test-actions:
	@for m in .github/actions/ghcr-cleanup; do \
	    echo "=== go test $$m/..."; \
	    (cd $$m && $(GO) test ./...) || exit $$?; \
	done

# kairos-init/pkg/bundled/bundled.go uses //go:embed binaries/*, and
# bundled_fips.go uses //go:embed binaries/fips/* (excluded on riscv64).
# Compiling the package -- which `go test ./...` does even if the tests
# don't inspect the bytes -- requires those files to exist. For unit
# tests we do not need REAL binaries, only files, so touch zero-byte
# placeholders. Guarded with `test -e || touch` so a preceding real
# `make binaries` is never clobbered.
.PHONY: kairos-init-embed-stubs
kairos-init-embed-stubs:
	@mkdir -p kairos-init/pkg/bundled/binaries/fips
	@for f in kairos provider-kairos kairos-installer edgevpn version-info.yaml; do \
	    [ -e kairos-init/pkg/bundled/binaries/$$f ] || : > kairos-init/pkg/bundled/binaries/$$f; \
	done
	@for f in kairos provider-kairos kairos-installer; do \
	    [ -e kairos-init/pkg/bundled/binaries/fips/$$f ] || : > kairos-init/pkg/bundled/binaries/fips/$$f; \
	done

.PHONY: tidy
tidy:
	$(GO) mod tidy

# ============================================================================
# Local workflow lint. Mirrors the two checks CI runs on every push:
#
#   * _lint.yaml calls the in-tree reusable-linting.yaml (absorbed from
#     the archived kairos-io/linting-composite-action), which under the
#     hood runs cytopia/yamllint against .github/workflows/. Rule set
#     comes from the repo-level .yamllint file. `make lint-workflows-yaml`
#     produces the same output; xargs's exit-code-123 is what CI trips on.
#
#   * actionlint validates step/job-level GitHub Actions semantics that
#     yamllint does not touch (unknown contexts, bad matrix keys, missing
#     inputs). Not currently a CI job on this repo, but the errors it
#     catches manifest as workflow "startup_failure" once GitHub tries to
#     load the file. Adding it locally is the cheapest gate against that.
#
# Both use the same images the CI check uses (or an equivalent), so a green
# `make lint-workflows` is a strong signal the next push will not trip the
# lint job. Requires Docker.
# ============================================================================

.PHONY: lint-workflows lint-workflows-yaml lint-workflows-actions
lint-workflows: lint-workflows-yaml lint-workflows-actions
	@echo 'workflow lint: ok'

# yamllint runs twice: strict (warnings -> errors) over the canonical
# pipeline files (pr.yaml, pr-full.yaml, master.yaml, release.yaml and every
# `_*.yaml` reusable we own) so a warning that tomorrow's yamllint
# image promotes to error cannot slip through, and non-strict over
# the leftover independent workflows (upload-cloud-images.yaml,
# reusable-qemu-test.yaml, scorecards.yaml, etc.) to preserve the CI
# contract without dragging in unrelated cleanup.
lint-workflows-yaml:
	@find .github/workflows -maxdepth 1 \
	    \( -name 'pr.yaml' -o -name 'pr-full.yaml' -o -name 'master.yaml' -o -name 'release.yaml' -o -name '_*.yaml' \) \
	    -print0 \
	    | xargs -0 -r -n1 docker run --rm -v "$$PWD":/work -w /work cytopia/yamllint --strict
	@find .github/workflows -maxdepth 1 \( -name '*.yml' -o -name '*.yaml' \) \
	    ! -name 'pr.yaml' ! -name 'pr-full.yaml' ! -name 'master.yaml' ! -name 'release.yaml' \
	    ! -name '_*.yaml' -print0 \
	    | xargs -0 -r -n1 docker run --rm -v "$$PWD":/work -w /work cytopia/yamllint

# actionlint over the canonical pipeline only. reusable-qemu-test.yaml
# and upload-cloud-images.yaml carry pre-existing shellcheck-through-
# actionlint findings we do not want to fix as drive-by, and CI does
# not currently run actionlint on them either.
lint-workflows-actions:
	@docker run --rm -v "$$PWD":/repo -w /repo rhysd/actionlint -color \
	    $$(find .github/workflows -maxdepth 1 \
	        \( -name 'pr.yaml' -o -name 'pr-full.yaml' -o -name 'master.yaml' -o -name 'release.yaml' -o -name '_*.yaml' \))

# ============================================================================
# k8s image-tag derivation regression guard (kairos-io/kairos#4579).
#
# reusable-factory.yaml derives the $K8S image-tag segment in shell, and
# reusable-qemu-test.yaml / _uki-test.yaml each hand-reconstruct the same
# segment to find the image a test consumes -- reusable-factory.yaml is a
# cross-repo callable, so the three copies cannot be collapsed into one
# composite action/script. #4579 was exactly that: the derivation drifted
# and a k3s cell and a k0s cell silently collided on the same pushed tag.
#
# .github/scripts/verify_k8s_tag.py extracts the real `run:` shell out of
# all three files via PyYAML and executes it under bash, so a future
# drift shows up as a mismatch rather than as a passing test of stale
# text. It also walks pr.yaml/master.yaml and requires every qemu/UKI
# test job to resolve to exactly one build-iso matrix cell, which is the
# other half of #4579: a test job whose kubernetes_distro does not match
# the cell it consumes boots one image and reports as another's coverage.
# Like actionlint above, this is a local-only check -- not currently
# wired into a CI job -- because it needs PyYAML and this is otherwise a
# Python-free repo. Requires: pip install pyyaml.
# ============================================================================

.PHONY: test-rulesets
test-rulesets:
	@scripts/rulesets-check.sh

.PHONY: verify-k8s-tag
verify-k8s-tag:
	@python3 .github/scripts/verify_k8s_tag.py

# ============================================================================
# Local Go lint. Mirrors the golangci-lint step in
# .github/workflows/reusable-linting.yaml -- same image tag (pinned in
# .golangci-version), same flags, same CGO_ENABLED, same embed-stub
# preflight. A green `make lint-go` here means the CI golangci_lint job
# will pass with the same output. Requires Docker.
#
# Pin lives in .golangci-version at the repo root. Bumping it there
# rolls both this target and CI forward in the same commit; nothing
# else needs to change.
# ============================================================================

.PHONY: lint-go
lint-go: kairos-init-embed-stubs
	@docker run --rm -e CGO_ENABLED=0 -v "$$PWD":/work -w /work \
	    "golangci/golangci-lint:$$(cat .golangci-version)" \
	    golangci-lint -v --timeout=10m run

# ============================================================================
# Release targets. Nothing here publishes; publishing is the workflow's job.
#
# Pipeline:
#   1. `make kairos`      -- build the multi-call kairos.
#   2. `make kcrypt-challenger` -- build the k8s challenger server.
#   3. `make standalones` -- build the backward-compat entry points
#                            (immucore, kairos-agent,
#                            kcrypt-discovery-challenger). Temporary --
#                            nothing in the pipeline consumes these,
#                            they only exist for tarball backward compat.
#   4. `make kairos-init` -- fetch externals + prep + compile
#                            kairos-init. Needs the multi-call kairos
#                            for BOTH default and FIPS variants already
#                            present under dist/linux-<arch>{,-fips}/.
#
# All build targets honour ARCH (default: host arch) and VARIANT (default:
# `default`, or `fips`). Setting ARCH to something other than the host
# produces a cross-compiled binary; ARCH matching the host is a native
# build. Same target either way -- Go picks the toolchain.
#
# Each step is per (ARCH, VARIANT) except kairos-init which is
# per ARCH (embeds both variants; ships from the default cell only).
#
# `make binaries` is a local convenience that runs the whole pipeline
# in one go. CI drives the steps individually across matrix cells.
# ============================================================================

DIST_DIR ?= dist
DOCKER   ?= docker
ARCH     ?= $(shell go env GOARCH)
VARIANT  ?= default

# Where compiled binaries land for a given ARCH+VARIANT.
DIST_SUBDIR := linux-$(ARCH)$(if $(filter fips,$(VARIANT)),-fips)
DIST_ARCH_DIR := $(DIST_DIR)/$(DIST_SUBDIR)

# Build env for the current ARCH+VARIANT. FIPS binaries use GOFIPS140=v1.0.0
GOFIPS140_VERSION := v1.0.0
BUILD_ENV := GOOS=linux GOARCH=$(ARCH) CGO_ENABLED=0
ifeq ($(VARIANT),fips)
  BUILD_ENV += GOFIPS140=$(GOFIPS140_VERSION)
endif

GO_BUILD = $(BUILD_ENV) $(GO) build $(GOFLAGS) -ldflags='$(LDFLAGS)'

# Verify every FIPS binary under dist/ was really built against the Go native
# FIPS 140-3 module.
.PHONY: verify-fips
verify-fips:
ifneq ($(VARIANT),fips)
	@echo "verify-fips: VARIANT=$(VARIANT), nothing to verify"
else
	@set -e; found=0; \
	for f in $(DIST_ARCH_DIR)/*; do \
	  [ -f "$$f" ] || continue; \
	  found=$$((found+1)); \
	  meta="$$($(GO) version -m "$$f")"; \
	  echo "$$meta" | grep -qF 'GOFIPS140=$(GOFIPS140_VERSION)' \
	    || { echo "verify-fips: $$f not built with GOFIPS140=$(GOFIPS140_VERSION)" >&2; exit 1; }; \
	  echo "$$meta" | grep -qE 'DefaultGODEBUG=.*fips140=on' \
	    || { echo "verify-fips: $$f does not default to fips140=on" >&2; exit 1; }; \
	  echo "verify-fips: $$f OK"; \
	done; \
	[ "$$found" -gt 0 ] \
	  || { echo "verify-fips: no binaries under $(DIST_ARCH_DIR) -- refusing to report success" >&2; exit 1; }
endif

# Multi-call binary. Symlink it (or hard-link) as immucore, kairos-agent,
# or kcrypt-discovery-challenger to invoke a specific sub-tool by argv[0].
# The form `kairos <sub-tool> [args]` also works.
.PHONY: kairos
kairos: | $(DIST_ARCH_DIR)
	$(GO_BUILD) -o $(DIST_ARCH_DIR)/kairos ./cmd/kairos

# In-cluster kcrypt challenger server (kubernetes controller manager).
# Shipped as its own container image; not linked into the multi-call binary.
.PHONY: kcrypt-challenger
kcrypt-challenger: | $(DIST_ARCH_DIR)
	$(GO_BUILD) -o $(DIST_ARCH_DIR)/kcrypt-challenger ./cmd/kcrypt-challenger

# Interactive installer (bubbletea TUI). Embedded by kairos-init into
# /system/installer/kairos-installer inside the OS image, invoked by
# `kairos-agent interactive-install`. Not shipped as its own container
# image; only the binary matters.
.PHONY: kairos-installer
kairos-installer: | $(DIST_ARCH_DIR)
	$(GO_BUILD) -o $(DIST_ARCH_DIR)/kairos-installer ./installer

# The p2p/mesh provider. Two jobs in one binary: an agent bus plugin that
# answers events over go-pluggable, and the CLI behind `kairos provider <cmd>`
# (get-kubeconfig, role, bridge, register, ...). Embedded by kairos-init into
# /system/providers/agent-provider-kairos, standard images only. Not linked
# into the multi-call kairos: its edgevpn/libp2p/kube-vip tree adds ~46 MiB,
# which core images would carry for nothing.
.PHONY: provider-kairos
provider-kairos: | $(DIST_ARCH_DIR)
	$(GO_BUILD) -o $(DIST_ARCH_DIR)/provider-kairos ./provider

# Layout a real deployment ships: one kairos binary + argv[0] symlinks.
.PHONY: symlinks
symlinks: kairos
	ln -sf kairos $(DIST_ARCH_DIR)/immucore
	ln -sf kairos $(DIST_ARCH_DIR)/kairos-agent
	ln -sf kairos $(DIST_ARCH_DIR)/kcrypt-discovery-challenger

# Backward-compat entry points. Only reachable by explicitly running
# `make standalones`; CI does not build these and the release archives
# do not ship them. Kept as a local escape hatch until the main.go
# files under agent/, immucore/, and kcrypt/cmd/discovery/ are deleted.
.PHONY: standalones
standalones: | $(DIST_ARCH_DIR)
	$(GO_BUILD) -o $(DIST_ARCH_DIR)/immucore                    ./immucore
	$(GO_BUILD) -o $(DIST_ARCH_DIR)/kairos-agent                ./agent
	$(GO_BUILD) -o $(DIST_ARCH_DIR)/kcrypt-discovery-challenger ./kcrypt/cmd/discovery

# Populate kairos-init/pkg/bundled/binaries/. Expects the multi-call
# kairos for BOTH default and FIPS variants to already be present at
# dist/linux-<arch>/kairos and dist/linux-<arch>-fips/kairos.
# FIPS is skipped on riscv64 (bundled_fips.go's build tag excludes it).
.PHONY: kairos-init-embed
kairos-init-embed:
	ARCH=$(ARCH) VARIANT=$(VARIANT) \
	    BIN_SOURCE=$(CURDIR)/$(DIST_DIR)/linux-$(ARCH) \
	    BIN_SOURCE_FIPS=$(CURDIR)/$(DIST_DIR)/linux-$(ARCH)-fips \
	    scripts/prepare-kairos-init-binaries.sh

.PHONY: kairos-init
kairos-init: kairos-init-embed
	$(GO_BUILD) -o $(DIST_DIR)/linux-$(ARCH)/kairos-init ./kairos-init

# Local convenience: build the whole pipeline for one arch. Mirrors CI:
# the multi-call kairos and kcrypt-challenger run per (arch, variant),
# kairos-init runs once per arch (it embeds both variants and ships
# out of the default directory). FIPS is skipped on riscv64.
# Standalones are not part of this -- run `make standalones` explicitly
# if you want them.
.PHONY: binaries
binaries:
	$(MAKE) kairos kcrypt-challenger kairos-installer provider-kairos ARCH=$(ARCH) VARIANT=default
ifneq ($(ARCH),riscv64)
	$(MAKE) kairos kcrypt-challenger kairos-installer provider-kairos ARCH=$(ARCH) VARIANT=fips
	$(MAKE) verify-fips ARCH=$(ARCH) VARIANT=fips
endif
	$(MAKE) kairos-init ARCH=$(ARCH) VARIANT=default

# All default-variant arches. Rarely useful locally; more of a convenience
# to reproduce what release CI does across the default matrix.
ARCHES ?= amd64 arm64 riscv64
.PHONY: binaries-all
binaries-all:
	@set -e; for arch in $(ARCHES); do \
	  echo "=== binaries: linux/$$arch (default) ==="; \
	  $(MAKE) binaries ARCH=$$arch; \
	done

$(DIST_ARCH_DIR):
	mkdir -p $@

# tar.gz-package binaries under dist/$(DIST_SUBDIR) into
# dist/archives/<binary>-<version>-linux-<arch>[-fips].tar.gz plus a
# per-arch-variant checksums file. The BINARIES list is derived from
# whatever is actually present under DIST_ARCH_DIR, so `archives` can
# run against the output of any single pipeline step in isolation
# (kairos, standalones, kairos-init, ...) or against the umbrella
# `binaries` build.
.PHONY: archives
archives:
	@mkdir -p $(DIST_DIR)/archives
	@set -e; for f in $(DIST_ARCH_DIR)/*; do \
	  [ -f "$$f" ] || continue; \
	  b=$$(basename $$f); \
	  tar -czf $(DIST_DIR)/archives/$$b-$(VERSION)-$(DIST_SUBDIR).tar.gz \
	      -C $(DIST_ARCH_DIR) $$b; \
	done
	@cd $(DIST_DIR)/archives && \
	  sha256sum *-$(VERSION)-$(DIST_SUBDIR).tar.gz \
	  > checksums-$(DIST_SUBDIR).txt

# --- container images ---
#
# Local (buildx --load) container image builds. CI overrides with --push
# and multi-platform. Both Dockerfiles pick up their binary from
# dist/linux-<TARGETARCH>/, which the corresponding build step
# (`make kcrypt-challenger`, `make kairos-init`) has populated.

IMAGE_REGISTRY ?= ghcr.io/kairos-io/kairos
IMAGE_TAG      ?= dev

.PHONY: image-kcrypt-challenger
image-kcrypt-challenger: kcrypt-challenger
	$(DOCKER) buildx build --load \
	  --platform linux/$(ARCH) \
	  --build-arg TARGETARCH=$(ARCH) \
	  -t $(IMAGE_REGISTRY)/kcrypt-challenger:$(IMAGE_TAG) \
	  -f cmd/kcrypt-challenger/Dockerfile .

.PHONY: image-kairos-init
image-kairos-init: kairos-init
	$(DOCKER) buildx build --load \
	  --platform linux/$(ARCH) \
	  --build-arg TARGETARCH=$(ARCH) \
	  -t $(IMAGE_REGISTRY)/kairos-init:$(IMAGE_TAG) \
	  -f kairos-init/Dockerfile .

.PHONY: images
images: image-kcrypt-challenger image-kairos-init

# --- bootable artifacts ---
#
# Everything above stops at container images. `make iso` carries on to a
# bootable ISO by running the two remaining steps CI does in
# .github/workflows/reusable-factory.yaml: bake the OS image with
# images/Dockerfile, then hand it to auroraboot. Defaults reproduce the
# amd64-standard cell, which is what the provider and standard qemu suites
# test against. Needs docker with a usable socket; see the script header for
# the environment variables it honours.
.PHONY: iso
iso:
	scripts/build-iso.sh

.PHONY: clean
clean:
	rm -rf $(DIST_DIR)
