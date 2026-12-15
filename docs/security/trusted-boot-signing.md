# Trusted Boot signing infrastructure

Status: draft for discussion. Part of kairos-io/kairos#5878. The tests behind every claim are on [the evidence page](trusted-boot-signing-evidence.md), each with the commands to repeat it.

## In short

Kairos wants to publish official Trusted Boot images that people can boot after they enroll our keys, and then keep upgrading without signing anything themselves. This page designs how we keep and use those keys.

The proposal is that maintainers sign each release by hand with hardware tokens, in a step between the build and the final ISOs. The build runs in CI and holds no private key. A maintainer signs only small digests that CI computed, and CI checks every signature before it builds the ISOs and cloud images. A cloud key service is the fallback if signing by hand turns out not to work.

Every scenario we need has a path. A few work today, most need changes in our own code, and three have limits we have to accept. The scenarios are in [section 3](#3-scenarios) and the limits in [section 4](#4-what-does-not-work).

## 1. Requirements

### What we sign and why

Trusted Boot means the machine only runs software that was signed by a key it trusts, and the disk can only be unlocked by that software. Two private keys are involved.

- The **Secure Boot key** signs the boot image and the boot loader. The machine's firmware refuses to run anything that is not signed by a certificate in its trusted list (`db`). A second list (`dbx`) names certificates that are no longer trusted. Changes to both lists have to be signed by another key, the KEK, and changes to the KEK by the platform key (PK).
- The **PCR key** signs the expected measurements of the boot image. The disk key is sealed in the machine's TPM (the chip that stores secrets and measures what booted). The TPM releases it only to a boot image whose measurements were signed by this key. A PCR is one of the TPM's measurement registers.

A boot image here is a UKI (unified kernel image): one file with the kernel, the initrd and the command line. The signed UKI is what ends up inside the ISOs and cloud images.

Users can enroll our certificate in their firmware. After that they can install official images and take every upgrade. The alternative is the one other projects mostly leave to users: sign your own images.

### What we do today

CI signs with a set of test keys. The test keys are public, and nobody is supposed to trust them. There are no official Trusted Boot images yet.

### What a solution has to meet

1. **Signing material never reaches a build step.** This follows SLSA build level 3 (kairos-io/kairos#215). A step in the build, including one a user defines, must not be able to read a key.
2. **Weekly releases stay automated.** A human approval on Monday is fine, as it is today. Going back to fully manual releases is not.
3. **The team is distributed.** No ceremony where people meet in a room with their keys.
4. **Vendor neutrality.** The CNCF may object to one company controlling the keys. This is not settled.
5. **Departures.** When a maintainer leaves, we must be able to lock them out, whether they leave on good terms or not.
6. **Recovery.** Keys must be backed up, and there must be a plan for users if a key is lost.
7. **Auditable custody.** We should be able to say who can use each key and who did.
8. **PKCS#11 and keyless.** The design must work with keys in hardware tokens or key services through PKCS#11 URIs (kairos-io/kairos#4974), and with keyless (Sigstore) signing where that makes sense.

### Limits we cannot change

- Firmware has no per-certificate expiry and no roles. A certificate in `db` is trusted until someone adds it to `dbx` or removes it. We cannot say "this maintainer's key is valid until March".
- The TPM stores one raw public key per disk slot. There is no certificate chain, so a CA cannot stand in for several PCR keys.
- Kairos creates no LUKS recovery key. If the disk cannot be unlocked through the TPM, there is no second way in.
- The agent (`kairos-agent upgrade`) refuses an upgrade signed by a different key than the running system. This is our own rule, and it can be changed.

## 2. History

### What we looked at

Keyless signing, which Kairos already uses for container images, was ruled out for the firmware key early. The firmware needs a long-lived certificate, and keyless signing makes a new short-lived one every time.

Other distributions handle this in different ways. Some hold keys in an in-person ceremony, sometimes split between several people. Some share a CA key, some use a cloud service, and some leave signing to the user. This comes from earlier research and was not re-checked.

We compared these ways of holding the key for ourselves.

| Option | What it gives | What it costs |
|---|---|---|
| A. Cloud key service | Maintainers sign through their cloud account and never see the key. Removing an account locks that person out, and nothing has to be rotated. | Whoever administers the account, and the provider, can sign. If the account is lost, so is the key, because it cannot be exported. Audit logs are off by default and have to be enabled and tested. |
| B. A machine hosted by one company, with a hardware key | We control the hardware and nothing depends on a cloud. | It relies on that company's staff and data centre, which is hard to defend for vendor neutrality. An outage on Monday morning in another time zone blocks the release. Someone has to maintain it, and it cannot be a self-hosted build runner, because that breaks the build level 3 isolation. |
| C. Sign by hand after the build | Each maintainer holds the key on a token that they plug in only to sign. There is no always-on machine and no cloud account. Anyone available on the day can sign. | A person has to be available, so it cannot run unattended. Every holder is a full signer, and a laptop with malware could sign anything. A leaving maintainer needs a key rotation. |
| C, variant: a small always-on device per maintainer | The release can be signed without anyone being present, because any online device can sign. | Every device is a full signer. Each needs a TPM and secure boot of its own, someone has to buy, set up and wipe it, and not everyone wants one running all the time. |
| Split key (for example 3 of 5 custodians) | Needs several people for every signature. | The tools we found only work with everyone in the same place. It does not suit a distributed team and a weekly key. |

### What was decided

On a maintainers' call on 3 December, the group preferred option C, with option A as the fallback if C does not work. Option B was not chosen, because of the vendor neutrality question, the outage risk and the maintenance it needs. Split keys were ruled out for the weekly signing key, because they only work in person. The call left two questions open: whether each maintainer can have their own key, and whether keys can be rotated.

### What the spike added

Testing in virtual machines answered the open questions and led to the proposals in this page. These are proposals and have not been agreed yet.

- Each maintainer can have their own Secure Boot key, issued by one CA that is the only certificate enrolled in the firmware. The disk-unlock key has to be shared, because of the TPM limit.
- The build can be split so that CI never holds a key and the maintainer's tool signs only digests. This answers the concern about a compromised laptop and the need to sign "between" the build and the ISOs.
- Both keys can be rotated. The Secure Boot key through a list of allowed signers carried in the signed image, the disk-unlock key through images that carry signatures from two keys for a while.
- A maintainer who leaves can be locked out in two steps, a revocation on the first day and a rotation of the shared key over two releases.

## 3. Scenarios

Each scenario has one of three states. **Works now** means it was tested with today's code. **Needs changes from us** means it works in a prototype or the missing piece is in our own code or in a library we can patch. **Does not work** means it cannot be done.

| # | Scenario | State |
|---|---|---|
| 1 | Signing with keys in a hardware token | Works now |
| 2 | Signing apart from the build | Needs changes from us |
| 3 | The weekly release waits for a maintainer | Needs changes from us |
| 4 | Nobody is available on Monday | Does not work unattended |
| 5 | Knowing who signed | Needs changes from us for Secure Boot, does not work for the disk-unlock key |
| 6 | A maintainer leaves: the Secure Boot key | Needs changes from us |
| 7 | A maintainer leaves: the disk-unlock key | Needs changes from us |
| 8 | Replacing the Secure Boot key | Needs changes from us |
| 9 | Users who skip a release or were offline | Needs changes from us |
| 10 | A key is lost | To write |
| 11 | Audit of who signed | To write |
| 12 | Cloud key service as the fallback | Untested |
| 13 | Keyless signing | Does not apply to firmware keys |

### 1. Signing with keys in a hardware token

**Works now**, tested with a software token. AuroraBoot builds a signed image with both keys held in a PKCS#11 token, using `pkcs11:` URIs on the command line, and needed no code change. The build took about 7 seconds, the same as with key files. Firmware accepted the result, and the signature on the disk-unlock sections checked out in all four hash banks. A real hardware token has not been tested.

Small problems to fix on our side:
- The PIN is part of the URI, so other users of the machine can see it while the build runs. go-ukify has a TODO for reading it from the environment.
- A wrong PIN in the Secure Boot URI goes unnoticed if the other URI has the right one, because both open the same token.
- Two keys on one token with the same `id` are picked without a warning.
- `build-uki --sdboot-in-source` still needs the loader files on the host.

Evidence: [signing with keys in a PKCS#11 token](trusted-boot-signing-evidence.md#signing-with-keys-in-a-pkcs11-token).

### 2. Signing apart from the build

**Needs changes from us.** Today `auroraboot build-uki` builds and signs in one step with the keys mounted, so the key sits next to the build. A prototype shows the split works. CI builds the UKI and the loader without any private key, and the maintainer's tool signs 18 small digests (16 for the disk unlock and 2 for Secure Boot, one for the UKI and one for the loader) in one session. CI recomputes every digest from its own files, checks each signature against pinned public keys, and attaches them. The result was byte for byte identical to a build that signs inline with the same keys. It booted under Secure Boot, and a software TPM unlocked an encrypted disk with the signatures added afterwards. It worked with key files and with keys that never left a software token.

The prototype drove go-ukify directly, so it did not need to change it. The real feature needs about 15 lines in go-uefi, a prepare and a finish step in go-ukify, a split of AuroraBoot's build into a stage step and a packaging step, and workflow changes (see [section 8](#8-work-needed)).

Evidence: [building unsigned and signing afterwards](trusted-boot-signing-evidence.md#building-unsigned-and-signing-afterwards).

### 3. The weekly release waits for a maintainer

**Needs changes from us.** The workflow pauses on a protected environment that requires a maintainer's approval. From the GitHub documentation (not run), a job waits up to 30 days for that approval, and a run is cancelled after 35 days in total. Up to six reviewers can be set and one approval is enough.

Two details are open. We have to choose where the maintainer uploads the signatures so the workflow can read them. A container registry artifact tagged with the run id is the preferred candidate, and a draft release asset or a signatures branch are the others. The documentation did not say whether a job can read an upload made from outside the run. We also did not find whether waiting for reviewers is billed.

Evidence: [GitHub Actions limits](trusted-boot-signing-evidence.md#github-actions-limits-for-a-workflow-that-waits).

### 4. Nobody is available on Monday

**Does not work unattended.** With signing by hand a release cannot go out until a maintainer signs. Having several maintainers who can sign makes this rare, and a release waits up to 30 days. The team accepted this when it preferred option C. If it proves too slow, option A (scenario 12) removes the person from the loop.

### 5. Knowing who signed

**For the Secure Boot key, needs changes from us.** Each maintainer gets a certificate issued by one CA, and only the CA is enrolled in the firmware. The firmware accepts any certificate the CA issued (tested on OVMF, an open source firmware). The certificate on a signature then says who signed. The agent does not accept this yet. It checks that one of the certificates in `db` made the signature itself, so it has to learn to accept a certificate issued by a CA in `db`.

**For the disk-unlock key, does not work per person.** The TPM pins one raw public key per slot. Per-maintainer keys would need one disk slot per maintainer on every machine and one set of signatures per key in every image. We use one shared key instead, which several maintainers hold on their tokens. The shared key's signatures do not say who signed. The record of that is the Secure Boot certificate on the same release and the GitHub approval.

The shared key has to exist in several tokens. A non-exportable key can only be in the token it was made in, so it is either generated once outside the tokens and copied into each one (a ceremony, untested), or one token is passed around.

Evidence: [per-maintainer certificates under a CA](trusted-boot-signing-evidence.md#per-maintainer-secure-boot-certificates-under-a-ca-firmware) and [what the agent does with such images](trusted-boot-signing-evidence.md#what-the-agent-does-with-such-images-and-with-keys-a-and-b).

### 6. A maintainer leaves: the Secure Boot key

**Needs changes from us.** The maintainer's certificate hash goes into `dbx` with an update signed by the KEK. The firmware then refuses their signatures and still accepts everyone else's (tested). The agent's signature check cannot read this kind of `dbx` entry today. It fails with `not implemented signature list certificate: X509 SHA256` for every image, so every upgrade would stop. The fix is ours, either upstream in go-uefi or in the agent, which can compute the hash of each signing certificate and compare it with the entries.

Revoking a whole certificate already works end to end, but that only helps when each key is a self-signed certificate.

Evidence: [what the agent does with such images](trusted-boot-signing-evidence.md#what-the-agent-does-with-such-images-and-with-keys-a-and-b).

### 7. A maintainer leaves: the disk-unlock key

**Needs changes from us.** The shared key is replaced over two releases, and machines do the switch themselves. [Section 6](#6-when-a-maintainer-leaves) has the steps. The pieces that were tested are signing an image with two keys (go-ukify and AuroraBoot need a patch of about 110 lines in total, written and tested), unlocking with either key, and removing a disk slot using only the TPM unlock. Adding the new slot automatically (kcrypt) and refusing an upgrade that would skip a release (the agent) are not written.

Evidence: [disk-unlock key rotation](trusted-boot-signing-evidence.md#disk-unlock-key-rotation-with-a-uki-built-by-auroraboot).

### 8. Replacing the Secure Boot key

**Needs changes from us.** This covers a planned replacement and a replacement after a leak. Today it does not work, because of the agent's rule that an upgrade must be signed by the same key as the running system. A prototype on the branch [feat/secure-boot-signer-rotation](https://github.com/kairos-io/kairos/tree/feat/secure-boot-signer-rotation) changes the rule. Each signed image carries a list of certificates that may sign the next release, and the agent accepts an upgrade signed by a certificate on that list that is also in `db`. A rotation takes two releases: release 1 is signed by the old key and lists the new key, and release 2 is signed by the new key. A boot test of exactly that, with Secure Boot on, passed.

The new certificate also has to reach `db`. An update signed by the KEK can be written by the agent from the running system, which was tested by hand on OVMF. The branch has no agent code for it. The branch is a proof of concept and is not meant to be merged as it is.

Evidence: [Secure Boot rotation prototype](trusted-boot-signing-evidence.md#secure-boot-rotation-prototype).

### 9. Users who skip a release, and machines that were offline

**Needs changes from us.** Releases are never deleted, so a machine that was offline can step through the required release when it comes back. What goes wrong today is a skipped release. An image signed only by the new disk-unlock key was refused by a machine that had only the old slot, and with no recovery key the disk stays locked. The proposal is a guard in the agent. Before it writes an image, it checks that the image's disk-unlock public key matches a slot on the disk, and if it does not, it refuses and names the release to install first. The guard lives in the installed agent, so it has to ship before the release that starts the rotation, and machines older than that cannot be protected. Whether a skipped machine falls back to its previous boot entry is untested.

### 10. A key is lost

**To write.** What is known:
- If the Secure Boot signing key is lost, no new image can boot on machines that trust only that key. The KEK holders could enroll a new key through a signed `db` update, which the agent can apply (tested by hand).
- If the PCR key is lost, no new image can unlock existing disks. Kairos creates no recovery key.
- The backups, the custody of the parent keys and the plan for users are not designed yet.

### 11. Audit of who signed

**To write.** The Secure Boot certificate identifies a maintainer on every signature. GitHub records the approval and the upload. A token that logs what it signs, or asks for a touch on each signature, limits the damage from a stolen laptop. One UKI needs 18 signatures, so touching for each is slow. The access model and log retention are not designed yet.

### 12. A cloud key service as the fallback

**Untested.** The build side is proven, so the test is cheap. Point `build-uki` at the bridge's `pkcs11:` URI instead of the SoftHSM one. It needs a cloud project to test against. If it works, the person on Monday signs without a token, and a leaving maintainer is locked out by removing their account.

### 13. Keyless signing

**Does not apply to the firmware keys.** The firmware needs a long-lived certificate, and keyless signing makes a new short-lived one for each run. It keeps its place for container images and provenance. How it fits with the rest of the design is still to check.

## 4. What does not work

The spike found nothing that blocks the goal. Three limits remain.

- **Releases cannot run fully unattended with option C.** A person has to sign each time. The decision on 3 December accepted this, and option A is the way out if it is not acceptable.
- **The disk-unlock key cannot be per maintainer.** The TPM design forces a shared key. A leaving maintainer means a rotation of that key.
- **Keyless signing cannot replace the firmware keys.** Firmware needs certificates that outlive a single run.

## 5. How a release is signed

The workflow builds everything up to the point where files are wrapped into ISOs and cloud images, waits for a maintainer, and continues with the signed files. The maintainer never rebuilds anything.

1. **Prepare.** CI builds the unsigned UKI and the unsigned loader. No private key is present. It publishes a signing request with the digests to sign and a small bundle per image (about 19 KB).
2. **Wait.** A job on a protected environment (for example `release-signing`) waits for approval from one of the required reviewers.
3. **Sign.** A maintainer downloads the request and runs a signing tool with their token. For each UKI it makes 16 disk-unlock signatures (4 hash banks times 4 boot phases) and one Secure Boot signature, plus one Secure Boot signature for the loader. The disk-unlock signatures are stored inside the UKI and the Secure Boot signature covers them. With generic tools this needs two rounds. A purpose-built tool does it in one session by being sent the hash state just before the signature section plus the last few kilobytes of the file. It took 0.08 seconds for the 18 signatures on a software token. The maintainer uploads the signatures and approves.
4. **Verify and attach.** CI recomputes every digest from its own files and checks each signature against public keys pinned in the repository: the CA certificate for Secure Boot and the public key for disk unlock. It refused a signature over another digest, a signature from another key and disk-unlock signatures from another key (tested). A compromised laptop cannot get into the release anything CI did not build.
5. **Finish.** CI wraps the signed files into the ISOs and cloud images.

Limits of the checks. A person who controls an unlocked token can still sign other things outside this flow. The maintainer sees digests and not the content, so trust in the content rests on CI. An independent second build that produces the same digests would cover a compromised CI. The go-ukify part of the build was reproducible once the signing time and the PE time stamp were fixed. Whether AuroraBoot's initramfs step is reproducible has not been tested.

## 6. When a maintainer leaves

On the first day, the maintainer's Secure Boot certificate goes into `dbx` (scenario 6). This does not touch disk unlocking, so it can be done at once. A Secure Boot key must not go into `dbx` before every machine has taken an image signed by its replacement, or those machines will refuse to boot or upgrade.

The shared disk-unlock key is replaced over several releases, because every installed machine has to learn the new key before the old one is dropped.

1. Generate a new key offline, import it into the tokens of the maintainers who stay, make a new sealed backup, and wipe or collect the departing maintainer's token.
2. Release signed with both keys. A machine can still unlock with the old key's signature (tested).
3. On the first boot of that release, each machine adds a slot for the new key. It can do this while unlocked through the TPM, with no password (tested by hand). kcrypt creates only one slot today, so it needs a change.
4. Release signed with the new key only. Each machine removes the old slot after it has unlocked with the new one. Removing a slot using only the TPM unlock works (tested).
5. Destroy the old key once the release lines that still need it are no longer supported. A fix backported to an older line has to be signed with both keys until then.

A Kairos user only has to upgrade, in order. Releases are never deleted, so a machine that was offline steps through when it comes back. The slot handling in kcrypt and the guard against skipping (scenario 9) are new code and untested.

All tests used OVMF and a software TPM. Real vendor firmware has not been tested.

## 7. Who holds the parent keys

The CA that issues maintainer certificates, the KEK and the PK are used only when a maintainer joins or leaves, on a rotation or in an incident. They do not have to be available every week. The PCR key has no parent, because the TPM pins the raw public key.

The proposal is to split each parent key between custodians, for example 3 of 5, with people from more than one company. Using a key then takes a slow ceremony, which suits a key used a few times a year. The maintainers' call ruled out split keys for the weekly signing key because it is used every week, and that reason does not apply here. This has not been tested.

The CNCF pages on vendor neutrality and its technical due diligence guide set no rule on who may hold keys. They say that infrastructure should be hosted on CNCF resources or other neutral third-party resources, and that no single organization should be the deciding authority in a project. A split key with custodians from several companies fits. A machine hosted by one company (option B) is harder to defend.

Evidence: [parent keys and the CNCF](trusted-boot-signing-evidence.md#parent-keys-and-the-cncf).

## 8. Work needed

For any option:
- Agent: take the Secure Boot rotation prototype to a pull request. It needs its planning documents removed, sign-off on its commits and a CI job that calls the boot test.
- go-ukify and AuroraBoot: publish and release the two-key patch (go-ukify about 72 lines plus tests, AuroraBoot about 38 lines plus tests). kcrypt: enroll and wipe one slot per key.
- Agent: accept certificates issued by a CA in `db`, and read revocation entries that hold a certificate hash, in the agent or upstream in go-uefi.
- Agent: refuse an upgrade whose disk-unlock key matches no slot on the disk.
- Two bugs in `kairos-agent upgrade`, reproduced in a VM and to be filed on their own. A refused upgrade still overwrites `/efi/EFI/BOOT/BOOTX64.EFI` with the loader of the refused image, and `upgrade --recovery` installs an image without a signature check.
- Documentation rule: do not put the old key in `dbx` until every slot on every machine is signed by the new one.

For signing after the build. The sizes are the prototype's estimates and have not been measured on a real implementation:
- go-uefi: an option to set the signing time of a PKCS#7 signature (about 15 lines plus a test).
- go-ukify: a prepare step and a finish step (about 320 lines plus about 300 of tests).
- AuroraBoot: split the UKI build into a stage step and a packaging step, add prepare and finish commands and the maintainer signing tool (about 500 lines plus about 400 of tests).
- Workflow: the ISO step becomes a prepare job, a wait for approval and a finish job (about 100 lines of YAML), plus a maintainer section in `RELEASING.md`.

## 9. Not tested

- Vendor firmware. Everything ran on OVMF and a software TPM.
- A hardware token, a cloud key service behind a PKCS#11 bridge, and elliptic curve keys.
- AuroraBoot end to end through the new split path, images with several boot entries or `--cmd-lines-v2` profiles, the sha1, sha384 and sha512 banks against `systemd-measure`, and signing system extensions in the split flow.
- A failed or interrupted rotation, the systemd 257 slot-order behaviour, and the single-entry upgrade path.
- The GitHub side: the approval wait and its billing, and uploading signatures from outside the run.
- Several maintainers sharing one key through copies in several tokens.

## 10. Still to write

- Backup and recovery of every key, and the emergency plan for users (scenario 10).
- The access model and audit logging (scenario 11).
- The inventory: what each key is, where the current ones live and who can reach them today. The provenance key is not covered.
- How the design fits keyless (Sigstore) signing and SLSA build level 3.
- Questions for people: whether the CNCF can hold a key share or host a service, whether credits apply, and who the custodians would be.
