# Secure Boot signer rotation Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `kairos-agent upgrade` accepts an image signed by a certificate that the running image names in `/etc/kairos/upgrade-signers`, and an image signed by both the old and the new key is accepted whatever the order of its signatures.

**Architecture:** `sdk/signatures` collects every `db` certificate that verifies an image, reads the allowlist file and decides with one pure function. `agent/pkg/uki/upgrade.go` calls them instead of comparing one certificate against one certificate. AuroraBoot writes the file into the rootfs it builds.

**Tech Stack:** Go, ginkgo v2 and gomega, `go-vfs` `vfst` test file systems, `internal/testartifacts` fixtures, the `tests/` boot-test module (peg).

**Spec:** `docs/superpowers/specs/2026-12-11-secure-boot-signer-rotation-design.md`. The optional agent-applied `db` update in the spec is not part of this plan; it is a separate decision.

## Global Constraints

- File: `/etc/kairos/upgrade-signers`. One SHA-256 fingerprint of a certificate's DER encoding per line, hex, case-insensitive, colons allowed. Blank lines and lines starting with `#` are ignored.
- A missing or empty file means no extra signers, which is today's behaviour.
- A line that is not a valid fingerprint makes the upgrade fail with an error naming the file and the line. The line is never skipped.
- The upgrade is refused before anything is written to the ESP, as today.
- The existing validity check (`CheckArtifactSignatureIsValid`: `db` verifies, `dbx` does not match) still runs first and is not changed.
- The agent reads the file from the running system, never from configuration outside the signed image.
- Commits: conventional subject, `Part of kairos-io/kairos#5878` in the pull request, `Co-Authored-By` line from the harness. The user's global rules say no sign-off and no GPG signing (`git commit --no-gpg-sign`), the project `AGENTS.md` says `-s` for DCO. Ask the user which to use before the first commit.
- Branch off `origin/master` with `git switch --create <name> --no-track origin/master`. Never push.
- No em dashes and no emojis in code, comments, commits or docs. Comments describe the current code, not its history.
- Tests are ginkgo style. `go build ./...` needs `make test` and `make lint-go` because of the generated embeds; `auroraboot/` is its own module (`make -C auroraboot test`).

## Review Focus

- A list file with Windows line endings, trailing spaces or a missing final newline is read like a clean one (Task 2).
- The same fingerprint written in upper case, with colons, or twice, is one entry (Task 2).
- A list path that exists but cannot be read, or is a directory, refuses the upgrade with a clear error and is not treated as a missing file (Task 2).
- The booted image carries two signatures and the new image one of the same certificates, in either order, and the reverse (Task 3).
- An image with a signature that does not parse refuses the upgrade and does not fall back to another signature (Task 1).

---

### Task 1: Collect every verifying `db` certificate

**Files:**
- Modify: `sdk/signatures/verifier.go` (replace `VerifyingDBCert`, `SameSigner` stays until Task 3 deletes it)
- Modify: `sdk/signatures/signatures_test.go` (the two `VerifyingDBCert` specs near line 142)
- Create: helper in `internal/testartifacts/pe.go`
- Test: `sdk/signatures/signatures_test.go`

**Interfaces:**
- Produces: `func VerifyingDBCerts(fs fs.KairosFS, artifact string) ([]*x509.Certificate, error)` returns every distinct certificate from `db` that verifies a signature of the artifact, in the order of the artifact's signatures. Error when none verifies, or when any signature's PKCS7 does not parse.
- Produces: `func SignPEMulti(img []byte, kps ...*KeyPair) ([]byte, error)` in `internal/testartifacts`: a PE with one Authenticode signature per key, in the given order.

- [ ] **Step 1: Write the failing tests.** In `signatures_test.go`, replace the `VerifyingDBCert` specs with `VerifyingDBCerts` ones: a file signed by one key returns exactly that certificate; a file signed by keys A then B with both in `db` returns `[A, B]`; the same file signed B then A returns `[B, A]`; with only B in `db` it returns `[B]`; a tampered file returns an error; a file whose signer is not in `db` returns an error.
- [ ] **Step 2: Run** `go test ./sdk/signatures/ -run TestSuite -v` and expect a compile failure for the undefined names.
- [ ] **Step 3: Implement `SignPEMulti`** in `internal/testartifacts/pe.go`. Sign once with `SignPE`, then append further signatures to the certificate table, each over the same Authenticode digest. Check against `sbverify --list` if available that two signatures are present.
- [ ] **Step 4: Implement `VerifyingDBCerts`** in `verifier.go` by looping over every signature and every `db` certificate (the loop the current function has, without the early return). Delete `VerifyingDBCert`.
- [ ] **Step 5: Run** `go test ./sdk/signatures/...` and expect PASS.
- [ ] **Step 6: Commit** `feat(sdk): list every db certificate that verifies an image`.

---

### Task 2: The allowlist file and the rule

**Files:**
- Create: `sdk/signatures/upgrade_signers.go`
- Test: `sdk/signatures/upgrade_signers_test.go`

**Interfaces:**
- Consumes: nothing from Task 1 at compile time.
- Produces:
  - `const UpgradeSignersFile = "/etc/kairos/upgrade-signers"`
  - `func Fingerprint(cert *x509.Certificate) string`: lower-case hex SHA-256 of `cert.Raw`.
  - `func NormalizeFingerprint(s string) (string, error)`: strips colons, lower-cases, requires exactly 64 hex digits.
  - `func ReadUpgradeSigners(fs fs.KairosFS, path string) ([]string, error)`: normalized fingerprints without duplicates, `nil, nil` when the file does not exist, an error naming the path and the 1-based line number for an invalid line, an error for any other read failure including a directory.
  - `func SignerPermitted(booted, target []*x509.Certificate, allowed []string) (*x509.Certificate, bool)`: returns the first target certificate whose fingerprint equals the fingerprint of any booted certificate or is in `allowed`.

- [ ] **Step 1: Write the failing tests** named for the cases: `reads fingerprints, ignores comments and blank lines`; `accepts upper case, colons, CRLF line endings, trailing spaces and no final newline`; `collapses duplicates`; `returns nothing for a missing file`; `returns nothing for an empty file`; `names the line of an invalid entry` (assert the error contains the path and `line 3`); `fails on a directory`; and for `SignerPermitted`: same certificate permitted, different certificate refused, different certificate in the list permitted, booted with two certificates and target with one of them permitted, target with two certificates one of them listed permitted in either order, empty target refused.
- [ ] **Step 2: Run** `go test ./sdk/signatures/ -v` and expect FAIL for the undefined names.
- [ ] **Step 3: Implement** the four functions. Treat `fs.ErrNotExist` as missing; `NormalizeFingerprint` is also used by AuroraBoot in Task 4.
- [ ] **Step 4: Run** `go test ./sdk/signatures/...` and expect PASS.
- [ ] **Step 5: Commit** `feat(sdk): read the signers an image allows to follow it`.

---

### Task 3: The agent uses the rule

**Files:**
- Modify: `agent/pkg/uki/upgrade.go:226-262` (`requireSameSignerAsBooted`)
- Modify: `sdk/signatures/verifier.go` (delete `SameSigner` once unused)
- Test: `agent/pkg/uki/upgrade_signer_test.go`

**Interfaces:**
- Consumes: `VerifyingDBCerts`, `ReadUpgradeSigners`, `UpgradeSignersFile`, `SignerPermitted`, `Fingerprint`.
- Produces: `func requireUpgradeSigner(cfg *sdkConfig.Config, bootedEfi, noroleEfi string) error`, the part of today's function that follows the boot role lookup. `requireSameSignerAsBooted` keeps its signature, picks the booted file from the role and calls it.

- [ ] **Step 1: Write the failing tests** with `vfst`, a fake `efivars` directory (as `sdk/signatures/signatures_test.go` does) and `SignPEMulti`: booted signed by A, new signed by A, no list file: accepted. Booted A, new B, `db` holds both, no list: refused with a message naming both subjects. Same with a list file containing B's fingerprint: accepted. List containing a different fingerprint: refused. List containing B but B not in `db`: refused with the cannot-identify error. Booted signed by A and B, new signed by B only: accepted without a list. A malformed list line: refused with an error naming the file and line, and the ESP files are untouched.
- [ ] **Step 2: Run** `go test ./agent/pkg/uki/ -run TestSuite -v` (use the suite function the package has) and expect FAIL.
- [ ] **Step 3: Implement.** `requireUpgradeSigner` reads both certificate sets, reads the list from `cfg.Fs` at `signatures.UpgradeSignersFile`, and returns nil when `SignerPermitted` does. The refusal text states the new signer, the running signer and that the running image's `/etc/kairos/upgrade-signers` can name allowed successors. Update the comment block at the call site in `Run` so it describes the new rule. Delete `SameSigner` and its tests if nothing else uses it.
- [ ] **Step 4: Run** `go test ./agent/... ./sdk/signatures/...` and expect PASS, then `make lint-go`.
- [ ] **Step 5: Commit** `feat(agent): allow an upgrade signed by a key the running image names`.

---

### Task 4: AuroraBoot writes the list into the rootfs

**Files:**
- Modify: `auroraboot/pkg/uki/uki.go` (add `UpgradeSigners []string` to `Options`, validate it in the options validation near line 468, write the file after the overlay step near line 283)
- Modify: `auroraboot/internal/cmd/build-uki.go` (repeatable `--upgrade-signer` flag read with `wholeStringSliceValues`, passed into `uki.Options`)
- Test: `auroraboot/pkg/uki/upgrade_signers_test.go`

**Interfaces:**
- Consumes: `signatures.NormalizeFingerprint` from the root module (the `replace` in `auroraboot/go.mod` makes it available).
- Produces: `func writeUpgradeSigners(rootfs string, fingerprints []string) error` creates `<rootfs>/etc/kairos/upgrade-signers` with mode 0644, a one-line `#` header and one normalized fingerprint per line, and does nothing for an empty list.

- [ ] **Step 1: Write the failing tests:** the file has the header and the normalized fingerprints; an empty list writes nothing; a bad fingerprint makes options validation fail with the flag name in the error; an existing file from the overlay is replaced by the flag's list.
- [ ] **Step 2: Run** `make -C auroraboot test` (or `go test ./pkg/uki/ -run TestUki` in `auroraboot/`) and expect FAIL.
- [ ] **Step 3: Implement** `writeUpgradeSigners`, the option, its validation and the flag (usage text: SHA-256 fingerprint of a certificate allowed to sign the next release).
- [ ] **Step 4: Run** `make -C auroraboot test` and `make -C auroraboot vet-tagged`, expect PASS.
- [ ] **Step 5: Commit** `feat(auroraboot): add --upgrade-signer to build-uki`.

---

### Task 5: Boot test of a two-release rotation

**Files:**
- Modify: `tests/uki_test.go` (new `Describe` under the `uki` label) and the assets or helpers it needs
- Read first: `tests/uki_test.go`, the Makefile or workflow that builds the UKI artifacts for it, `internal/testartifacts/auroraboot.go` (`GenerateKeySet`)

**Interfaces:**
- Consumes: Task 3 and Task 4 in the built image and in the artifacts.
- Produces: a spec that fails on a build without the rotation support.

- [ ] **Step 1: Define the artifacts.** Two db signing keys, old and new, both enrolled in the VM's `db`. Release 1 is a UKI signed by the old key, built with `--upgrade-signer <fingerprint of the new certificate>`. Release 2 is a UKI signed by the new key. How these are built in CI follows the existing UKI test's artifact pipeline; the plan fixes only what they contain.
- [ ] **Step 2: Write the spec.** Install release 1, run `kairos-agent upgrade` to release 2, reboot, and assert the system booted from release 2 (the version file or `kairos-agent` version). Add the negative case: the same upgrade to release 2 from an image installed without the list is refused with the signer message and the ESP files are unchanged.
- [ ] **Step 3: Run** the spec the way the existing UKI test runs (see the Makefile target in `tests/`) and expect PASS. If the environment cannot run it, say so; a unit test run is not a boot test.
- [ ] **Step 4: Commit** `test(uki): rotate the signing key through two releases`.

---

## Self-review

- Spec coverage: the list file and parsing (Task 2), the rule and the order-independence (Tasks 1 and 3), the agent wiring and refusal text (Task 3), the build option (Task 4), the unit and boot tests (Tasks 1 to 5). Out of scope by the spec: the `db` update from the agent, revocation, CA designs, PCR rotation.
- Names are consistent across tasks: `VerifyingDBCerts`, `ReadUpgradeSigners`, `SignerPermitted`, `Fingerprint`, `NormalizeFingerprint`, `UpgradeSignersFile`, `requireUpgradeSigner`, `SignPEMulti`, `writeUpgradeSigners`.
- The `dbx` rule is covered by the unchanged validity check that runs before this one, so Task 3's tests do not repeat it.
