# Trusted Boot signing infrastructure: evidence

This page holds the tests behind [the design](trusted-boot-signing.md). Each section says what was tested, how to repeat it and what came out. Everything ran in QEMU virtual machines or containers unless a section says otherwise. Anything not run is marked untested.

The commands in each section are enough to repeat it. The helper scripts and patches that drove these runs are not in the repository. Environment for everything unless noted: Arch Linux host with kernel 7.3.8, QEMU 11.1.4, OVMF from edk2 202611 (`OVMF_CODE.secboot.4m.fd` for Secure Boot), swtpm 0.10.2, Go 1.27.5, Docker for ordinary containers, systemd 262.2 on the host and 262.1 in the Hadron guest (some guests had 257.13), go-ukify v0.5.2, kairos at master 51a38a3bc and at the branch head 0cc9d213a.

**Terms.** Secure Boot makes the firmware refuse a boot image unless it is signed by a key in the variable `db`. `dbx` lists distrusted keys. Changes to `db` and `dbx` must be signed by the KEK, and changes to the KEK by the platform key (PK). A UKI is one signed file with kernel, initrd and command line. The PCR key signs the expected TPM measurement of a UKI, so the TPM releases the disk key only to a matching UKI. It is a different key from the Secure Boot key.

## Per-maintainer Secure Boot certificates under a CA (firmware)

**How.** Container with `sbsigntool`, `efitools`, `python3-virt-firmware`. Keys from `openssl`. Variables built with `virt-fw-vars --set-pk ... --add-kek ... --add-db ...`. A `dbx` update made with `cert-to-efi-hash-list` and `sign-efi-sig-list -k kek.key -c kek.crt dbx`. Each case boots a directory as a FAT drive (`-drive file=fat:rw:DIR`) under OVMF with Secure Boot enforcing, and looks for `Access Denied` in the serial log. Leaf certificates had the code-signing usage and `CA:FALSE`.

I put only a CA certificate in `db` and booted files signed by two leaf certificates ("alice" and "bob") issued by that CA. I used OVMF, the open source UEFI firmware, with Secure Boot enforcing.

| `db` contains | Image signed by | Result |
|---|---|---|
| the signer's own certificate | that certificate | boots |
| the signer's own certificate | an unrelated key | `Access Denied -- rejected probably by Secure Boot` |
| the CA only | alice | boots |
| the CA only | bob | boots |
| the CA only | a leaf from an unrelated CA | denied |
| the CA, plus the hash of alice's certificate in `dbx` | alice | denied |
| the CA, plus the hash of alice's certificate in `dbx` | bob | boots |

The `dbx` update was signed with the KEK, as a real update would be. go-ukify (the library AuroraBoot uses to sign) needs no change: it embeds only the signing certificate, which is what the firmware needs, and it gave the same results as `sbsign`.

Not covered: only OVMF was tested, and real vendor firmware may treat chains or `dbx` differently. My leaf certificates had the code-signing usage and `CA:FALSE`. I did not test what happens without them.


## What the agent does with such images, and with keys A and B

**How.** A throwaway Go program called the functions of `sdk/signatures` (`CheckArtifactSignatureIsValid`, `VerifyingDBCert`) in a guest VM that had the EFI variables, for each stage. The program was not kept. The same cases are unit tests on the branch (`sdk/signatures`, `agent/pkg/uki/upgrade_signer_test.go`). Both keys were self-signed certificates placed in `db`.

`kairos-agent` would refuse them. Before an upgrade it checks the new image against `db` (`sdk/signatures`, functions `CheckArtifactSignatureIsValid` and `VerifyingDBCert`). It asks each certificate in `db` whether that certificate itself made the signature. With a CA in `db`, the signer is a leaf the CA issued, so no certificate matches. I ran the check on an image signed by alice's leaf: alice's leaf matched, while the CA, bob's leaf and an unrelated CA did not.

There are two more gaps:
- The agent understands `dbx` entries that hold a whole certificate or an image hash. It does not understand an entry holding the hash of a certificate, which is the entry type used above and the one the firmware enforces. The parser that fails is in `go-uefi` (`efi/signature/signature_list.go`), so it can be fixed upstream or worked around in the agent.
- The upgrade rule in `agent/pkg/uki/upgrade.go` requires the new image to be signed by the exact certificate that signed the running one. With one leaf per maintainer, an upgrade signed by a different maintainer would be refused.

So a CA design works in the firmware and needs agent changes (chain support and the hash entry parsing). Both are in code we control. I have not estimated their size.

For the first set of results I used a VM with real EFI variables for each stage and ran the agent's own signature functions (the ones its upgrade check calls) on images signed with the old key A, the new key B, or both. This set does not run the full `kairos-agent upgrade`. The rotation prototype section does. The firmware results come from booting the same images with Secure Boot enforcing. Both keys are self-signed certificates placed directly in `db`, which is how Kairos builds its keys today.

**Step 1: both keys are in `db`, `dbx` is empty.** The firmware boots every image below. The agent decides like this:

| Running system signed by | Upgrade signed by | Agent |
|---|---|---|
| A | A | accepts |
| A | B | refuses: signed by B but the running system is signed by A |
| B | B | accepts |
| B | A | refuses |
| A | A then B | accepts |
| A | B then A | refuses |
| B | A then B | refuses |
| B | B then A | accepts |

The agent refuses the move from A to B because of its same-signer rule (its message says having both keys in `db` is not sufficient). Signing the upgrade with both keys does not help, because the agent uses the first signature it can verify, so the result depends on the order of the signatures in the file. A fleet cannot get from A to B until the agent changes. I have not designed that change.

**Step 2: revoking A.** The firmware behaves the same for both forms of revocation: it denies images signed by A and boots images signed only by B. It also denies an image signed by both A and B once A is in `dbx`, so dual signing only helps until A is revoked. The agent differs:

| How A is removed | Agent |
|---|---|
| A is removed from `db`, only B remains | refuses everything, because it cannot identify the signer of the running A image. The list file of the prototype does not change this, so the agent would need a rule for it. |
| the hash of A's certificate goes into `dbx` | every check fails with `not implemented signature list certificate: X509 SHA256`, even for images signed by B, so every upgrade stops |
| A's whole certificate goes into `dbx` | rejects images signed by A and accepts images signed by B |

Revoking with the whole certificate works end to end for self-signed keys. Revoking with the certificate hash is what a CA design needs, to revoke one maintainer's leaf. It needs the `dbx` parsing of the go-uefi library, which the agent uses, to be fixed first. That fix is ours to make, upstream or in the agent.

Untested inference: the agent compares against the slot the machine booted from, so the passive and recovery images keep the old signature until they are replaced. Revoking A before every slot is re-signed could leave a slot that does not boot.


## Secure Boot rotation prototype

**How.** The boot spec is `tests/uki_signer_rotation_test.go` on the branch, label `signer-rotation`. Build the artifacts: an AuroraBoot image, an OS image, new keys with `auroraboot genkey`, an ISO signed by the old key, release 1 signed by the old key with `build-uki --upgrade-signer`, and release 2 signed by the new key, both pushed to a local `registry:2`. Then run `ginkgo -v --label-filter signer-rotation .` in `tests/` with `FIRMWARE=/usr/share/edk2/x64/OVMF_CODE.secboot.4m.fd UKI_TEST=true`. For a plain HTTP registry add `--allow-insecure-registries` to the upgrade commands, locally only.

The rule exists because `db` often holds several unrelated trusted keys, and the agent runs the `kairos-agent` that ships inside the new image. A key that is trusted for boot must not be able to replace the system. So the prototype keeps the rule and adds an allowlist that comes from the signed image.

- The image contains a file, `/etc/kairos/upgrade-signers`, with one SHA-256 fingerprint of a certificate per line.
- The agent accepts an upgrade when the new image is signed by a certificate that also signed the running image, or by one listed in that file. The file is read from the running system, which in UKI mode is a copy of the signed initrd, so the list comes from the signed image and the cloud config cannot widen it.
- When an image carries several signatures, the agent now collects every `db` certificate that verifies it instead of using the first. The order of signatures no longer matters.
- AuroraBoot gets `build-uki --upgrade-signer CERT` to write the file during a build. A malformed list fails the build.
- A rotation takes two releases. Release 1 is signed by the old key and lists the new key. Release 2 is signed by the new key.

I considered three other places for the list: the kernel command line, a new section in the UKI, and a file read out of the booted image's initrd. The command line changes what the TPM measures, the new section needs a go-ukify change and release first, and the initrd file holds the same data as the running root file system. The design document in the branch has the details.

**What was tested.**
- Unit tests of the rule pass: same signer accepted, unlisted signer refused, listed signer accepted, listed but not in `db` refused, listed but in `dbx` refused, dual-signed images accepted in either signature order, and a missing, empty or malformed list file.
- A boot test in QEMU with Secure Boot on: a UKI signed by the old key whose list names the new key upgraded to an image signed by the new key, rebooted, and the new image was running. The final version of the test passed in 270 seconds on a tree rebuilt from the branch head.
- The new CI job for this boot test exists in the workflow file but nothing calls it yet, so it has never run in GitHub Actions.
- Not tested: real vendor firmware, a failed or interrupted rotation, and revoking the old key before every slot is re-signed.

**The agent can also apply the `db` update.** In the rotation above, someone has to add the new certificate to `db` with a KEK-signed update. I tested having the agent do it, as an option. The KEK holder signs the update offline, and the agent writes it to the `db` variable from the running system. The firmware checks the signature against the KEK on the machine, so the agent trusts nothing itself and never holds the KEK private key. On OVMF with Secure Boot enforcing:

| Write from the running OS to `db` | Result |
|---|---|
| append of the new certificate, signed by the KEK, with the variable file still immutable | rejected |
| the same file after `chattr -i` on the variable file | accepted. The new certificate was trusted at once and after a reboot, and the firmware booted an image signed by it |
| append signed by a key that is not the KEK | rejected, `db` unchanged |
| a file signed as a replace of `db`, written as an append | rejected, `db` unchanged |
| append signed with a timestamp older than the one already on `db` | accepted |
| the same certificate appended twice | accepted |

The write has to be a single `write` call with four attribute bytes (`0x67`) followed by the contents of the `.auth` file. This is manual shell testing. The branch does not contain agent code for it, and vendor firmware may behave differently.

**What stays open.**
- Revoking with the hash of a certificate still breaks the go-uefi parser, so revocation has to use the whole certificate until that is fixed. The fix is ours to make (see the revocation scenario in the design).
- A rotation needs a release that already contains the new agent and a list file, so machines on older agents have to update first.
- The list is only as trustworthy as `/etc/kairos`. If an operator persists `/etc/kairos` or `/etc`, an old list survives later releases. The documentation would have to say so.
- Per-maintainer keys through a CA in `db` need a different comparison and are not covered. The agent today matches the exact certificate that signed the image.

## Disk-unlock key rotation with a UKI built by AuroraBoot

**How.** Apply `pcr-auroraboot/go-ukify-multi-pcr-key.patch` to go-ukify v0.5.2 and `auroraboot-multi-pcr-key.patch` to the branch (with a `replace` to the local go-ukify). Export the rootfs of `kairos-local/kairos-os-uki:rotation` with `docker create` and `docker export`, and build three UKIs with `build-ukis.sh`: `auroraboot build-uki --tpm-pcr-private-key pcr-a.pem --tpm-pcr-private-key pcr-b.pem --sb-key sb.key --sb-cert sb.crt dir:ROOTFS` (then with B only, and with A only). Boot each directly under OVMF with Secure Boot (`pcr-auroraboot/run.sh <ab|b|a> bootN.sh`), with swtpm as TPM, a GPT disk with an EFI partition and the UKI as `EFI/BOOT/BOOTX64.EFI`, and a 64 MiB data disk. TPM state and data disk persist between boots. The script enrolls with `systemd-cryptenroll --tpm2-device=auto --tpm2-public-key=KEY.pub --tpm2-public-key-pcrs=11 --tpm2-pcrs= --tpm2-signature=<running signature>` and tests with `systemd-cryptsetup attach t DISK - tpm2-device=auto,headless=1` with the chosen signature file bind-mounted over `/run/systemd/tpm2-pcr-signature.json`.

The old key is A and the new key is B.

| Boot | UKI signed by | Disk has slots for | Signatures offered to the unlock | Result |
|---|---|---|---|---|
| 1 | A and B | A and B (enrolled in this boot, password slot removed) | the UKI's own (A and B) | unlocks |
| 1 | A and B | A and B | only A's entries | unlocks |
| 1 | A and B | A and B | only B's entries | unlocks |
| 1 | A and B | A and B | empty list (control) | fails: `No passphrase or recovery key registered.` |
| 2 | B only | A and B | the UKI's own (B) | unlocks |
| 2 | B only | B (A's slot wiped through this boot's TPM unlock) | the UKI's own (B) | unlocks |
| 2 | B only | B | empty list (control) | fails |
| 3 | A only | B | the UKI's own (A) | fails: `No passphrase or recovery key registered.` |

Each case ran once. The same A+B UKI under firmware whose `db` holds a different certificate was refused with `Access Denied -- rejected probably by Secure Boot`. A machine that never got a slot for B would be left with only a recovery key, and Kairos does not create one. That follows from the tests and was not run.

How the signature list matches systemd: for the UKI above I cut out the measured sections and ran `systemd-measure sign` for key A, then `--append` for key B, in all four hash banks. The two outputs have the same entries in the same order with equal fields. The sha256 bank, which systemd uses on any TPM that has one, is byte for byte identical. In the sha1, sha384 and sha512 banks the signatures differ, because go-ukify signs with the bank's own hash and systemd always signs with SHA-256. That is already so in go-ukify v0.5.2 with one key and is a separate issue. Whether systemd can use a go-ukify entry in a bank other than sha256 is untested.

Not covered: no full Kairos install (the UKI was booted from a hand-made disk, and enrollment was by hand with the options kcrypt uses, except `--tpm2-device-key`), only systemd 262, only OVMF and swtpm, one run per case.

Size of the patches: go-ukify +72/-19 lines of product code and +277 of tests, AuroraBoot +38/-9 and +47 of tests. kcrypt (`luksifyMeasurements` in `sdk/kcrypt/lock.go`) would need a signed list of all public keys (`.pcrpkey` holds only the first), a loop that runs `systemd-cryptenroll` once per key before the password slot is wiped (20 to 40 lines), and new code to add or wipe slots on installed machines.


## First disk-unlock experiment with `ukify`

Building blocks tested with systemd's own tools and a software TPM, using two RSA keys (Debian 13 and Arch guests booted with `-kernel`, `swtpm`, `systemd-measure sign --current --private-key=KEY --public-key=KEY [--append=FILE]`, the `enter-initrd` phase string extended into PCR 11 after signing). Secure Boot was off. Scripts: `pcr-ukify/`.

- One signature file can carry signatures from several keys (`systemd-measure sign --append`), so a UKI can carry them. go-ukify v0.5.2 has a single PCR signer, so AuroraBoot could not build such a UKI. The section on a UKI built by AuroraBoot repeats this with a patched AuroraBoot.
- With a slot enrolled for each key, the disk unlocks if the file has a signature for either key, on systemd 262 (what Hadron v0.6.3 reports). In my first experiment, on systemd 257 only the first slot was tried, so a file without a signature for the first slot's key fell back to asking for a password. That experiment selected the signature file in a way that does not work (see the correction below), so the 257 observation needs repeating. Trying a slot explicitly with `cryptsetup open --token-only --token-id N` works on both versions, so a loop over the slots in kcrypt would remove the version dependency. I did not check the systemd version of the other flavors.
- A new key can be enrolled using the TPM unlock alone, with no password. Wiping a slot with `systemd-cryptenroll --wipe-slot` retires that key.


## Signing with keys in a PKCS#11 token

**How.** Container from `golang:1.27` with `softhsm2 opensc libltdl-dev libpcsclite-dev gcc efitools sbsigntool openssl libengine-pkcs11-openssl pkcs11-provider python3-virt-firmware rsync`. Build `auroraboot` inside it so it links against the container's libc. Then:

```
softhsm2-util --init-token --free --label kairos --so-pin SOPIN --pin PIN
pkcs11-tool --module /usr/lib/softhsm/libsofthsm2.so --token-label kairos --login --pin PIN --keypairgen --key-type rsa:2048 --usage-sign --label sbkey  --id 01 --sensitive
pkcs11-tool ... --keypairgen ... --label pcrkey --id 02 --sensitive
openssl req -new -x509 -days 3650 -subj "/CN=Kairos token db key/" -key "pkcs11:token=kairos;object=sbkey;type=private" -out token-db.crt -sha256   # OPENSSL_CONF loads the pkcs11 provider
cert-to-efi-sig-list -g GUID token-db.crt token-db.esl
sign-efi-sig-list -g GUID -k KEK.key -c KEK.pem db token-db.esl db.auth
auroraboot build-uki --output-dir out --output-type uki --public-keys enroll \
  --sb-key 'pkcs11:module-path=/usr/lib/softhsm/libsofthsm2.so;pin-value=PIN;token=kairos;id=01' --sb-cert token-db.crt \
  --tpm-pcr-private-key 'pkcs11:module-path=/usr/lib/softhsm/libsofthsm2.so;pin-value=PIN;token=kairos;id=02' \
  --sdboot-in-source dir:ROOTFS
```

Verification: `sbverify --cert token-db.crt` on the UKI and on systemd-boot; the `.pcrsig` section checked against the token's public key in all four banks; section list and sizes compared with a build from PEM keys; boot under OVMF with Secure Boot with a `db` that holds the token certificate (kernel started) and with an unrelated `db` (`Access Denied`). Scripts: `softhsm/`.

Results: the build took about 7 seconds, the same as with key files, with the same section layout; `sbverify` accepted both files; all four banks verified; the kernel started under the matching `db`.

What to know before relying on it:
- The PIN has to be in the URI on the command line, so every user of the build machine can see it in the process list while the build runs. go-ukify has a TODO for an environment variable and nothing else, so it can be fixed on our side.
- A wrong PIN in the Secure Boot URI goes unnoticed when the other URI has the right one, because both open the same token. Only a wrong PIN on the disk-unlock key fails the build. A check of each key after loading would fix it on our side.
- With two keys on one token that share an `id`, go-ukify picks one without a warning. Distinct ids or the `object=` form avoid it.
- `build-uki --sdboot-in-source` still needs the bundled files in `/amd/systemd-boot/` on the machine, even though the flag says to take them from the source image. This is an unrelated bug in AuroraBoot, fixable on our side.
- SoftHSM did not lock the token after four wrong PINs. Real hardware locks after a few tries (untested).

Not tested: a real hardware token, a cloud key service behind a PKCS#11 bridge, a TPM unlocking against these signatures, and elliptic curve keys. This shows that the build tools can sign through a token. It does not show that any particular cloud service works.


## Two upgrade bugs

**How.** Fresh VM per case, installed from the ISO of the rotation prototype section, no `/etc/kairos/upgrade-signers` in the running image, `/efi` mounted read-only. Checksum command run before and after each upgrade, over every file on the partition except `loader/random-seed`:

```
cd /efi && find . -type f ! -path ./loader/random-seed -exec sha256sum {} + | sort -k2
```

Reproduced in the QEMU VM with Secure Boot on. Reading the code, I expect both on master too, but I did not build master.

- **A refused upgrade still overwrites the boot loader.** `writeArtifacts` in `agent/pkg/uki/upgrade.go` extracts the whole new image onto the EFI partition before the signature and signer checks run. When the check refuses the image, the agent prints an error and the operator assumes nothing changed, yet `/efi/EFI/BOOT/BOOTX64.EFI` has been replaced by the loader from the refused image. In the minimal pair the checksum of that file went from `1e5cf835...` to `17116c83...` (the loader inside the refused image) when I refused release 2 with the signer rule, and from `1e5cf835...` to `095cafb2...` when I refused an image signed by a key that is not in `db` at all. An accepted upgrade changes the same file, which is intended. All other files on the partition stayed identical. The code comment that says a refused upgrade leaves the partition as it found it is wrong for this file.
  - Not reproduced: a machine that fails to start afterwards. After the refused upgrade the VM rebooted normally, and a control where I corrupted the loader by hand also booted. So this test setup does not check the signature of that file, and I do not know why. Whether a real machine refuses the foreign loader is untested. It is a prediction, not an observation. If it does refuse, the recovery entry sits behind the same loader and would be unreachable except by booting the install media.
- **`upgrade --recovery` skips the checks.** `kairos-agent upgrade --recovery --source oci:IMAGE` with the same image signed by a key that is not in `db` exited with code 0 and overwrote `recovery.efi` and `recovery.conf`. An ordinary upgrade of that image is refused with `could not find a signature in EFIVars DB that matches the artifact`. The lines that skip the check are 101 to 109 of `agent/pkg/uki/upgrade.go`. I found no command line route to the single-entry path and did not test it.

For the third image the key C was made with `auroraboot genkey`, and the image was built with the same recipe as release 1 and 2 with only `--sb-key` and `--sb-cert` changed.


## Build repeatability

**How.** `auroraboot build-uki --tpm-pcr-private-key pcr-a.pem --sb-key sb.key --sb-cert sb.crt --overlay-rootfs OVERLAY --extend-cmdline console=ttyS0 dir:ROOTFS` run twice with identical inputs into two directories, then `sha256sum` of every output file. `EFI/BOOT/BOOTX64.EFI` and `EFI/kairos/norole.efi` differ between the two runs, the other files are identical. Comparing the two UKIs with `openssl asn1parse` showed two causes:
- go-uefi puts the current time into the PKCS#7 signed attributes (`pkcs7.go`, `SignPKCS7`), so the signature changes every second. The disk-unlock signatures were identical in both builds.
- GNU objcopy writes the current time into the PE header time stamp, which is inside the Authenticode hash. With `SOURCE_DATE_EPOCH` set, the unsigned parts of two builds were identical.

Neither affects validity, because firmware does not check either time. In the split flow CI picks the signing time once and keeps the prepared file, so nothing is regenerated between the request and the signature.


## Parent keys and the CNCF

- **Secure Boot.** A CA in `db` is a parent key that issues one certificate per maintainer. Every design also needs the KEK, because the firmware only accepts a `dbx` update (a revocation) signed by it, and the PK, which signs changes to the KEK. So even option C depends on rarely used keys.
- **PCR key.** No parent is possible, because the TPM pins the raw public key.

The CA, KEK and PK are used only when a maintainer joins or leaves, on a rotation, or in an incident. They do not have to be available every week.

**Proposed custody (untested).** Split each parent key between custodians, for example 3 of 5, with people from more than one company. Using the key takes a slow ceremony, which is acceptable for a key used a few times a year. The maintainers' call ruled out split keys for the weekly signing key, because that key is used every week. That reason does not apply to the parent keys.

**What the CNCF says.** I read [What it Means to be a Vendor Neutral Project in the CNCF](https://contribute.cncf.io/maintainers/community/vendor-neutrality/) and the [TOC Due Diligence Guide](https://contribute.cncf.io/community/toc/operations/dd-toc-guide). Infrastructure should be hosted on CNCF resources or "other neutral, 3rd-party resources", separate from a company's products. "No single organization should be the deciding authority in a project". The incubation triage asks for an "assertion of vendor neutrality" and names no evidence. Neither page mentions who may hold secrets, admin access or signing keys, or any supply chain requirement.

No rule found says how keys must be held. The principles still point one way: root custody should not sit with one company, and the arrangement should be in the governance documents so the assertion can be checked. A split key with custodians from several companies fits. Option B (a machine hosted by one company) is harder to defend, because it puts the key in one company's resource.


## Building unsigned and signing afterwards

**How.** A prototype program (`splitsign`, about 890 lines of Go, using go-ukify v0.5.2 and go-uefi unmodified) with these steps: `inline` (go-ukify as AuroraBoot calls it, the reference), `prepare` (CI, no private key), `signer` (the maintainer), `inject` and `attach` (CI). Inputs were the sections of the Kairos UKI from the disk-unlock section (kernel 7.3.0-hadron, 144 MB initrd), `linuxx64.efi.stub` and `systemd-bootx64.efi` from the same image, in a Debian 13 container built as in the PKCS#11 section with `SOURCE_DATE_EPOCH=1797300000`. Keys: PEM keys from the disk-unlock section, then two RSA 2048 keys generated inside a SoftHSM2 token (`pkcs11-tool --keypairgen --sensitive`, reported as never extractable). A token signs one request with:

```
pkcs11-tool --module /usr/lib/softhsm/libsofthsm2.so --token-label split --login --pin 1234 --sign --mechanism RSA-PKCS --id 01 -i REQUEST.dinfo -o REQUEST.sig
```

For each UKI the maintainer's side signs 16 disk-unlock digests, the UKI's Authenticode hash and the loader's. The `.dinfo` file is the digest with the DigestInfo prefix, which `RSA-PKCS` needs. Without the prefix CI's check refuses the signature.

**Results.**
- Two rounds with key files: the maintainer signed 17 digests (688 bytes), then 1. CI's output was byte for byte identical to the inline build for the UKI and the loader.
- One round: CI sent 18,925 bytes (the 16 requests, a SHA-256 midstate of the UKI hash just before `.pcrsig`, and the last 8,704 bytes). The signer returned 18 signatures (4,608 bytes). The UKI hash computed from the midstate was equal to the one CI computed over the whole 164 MB file. Output identical to the inline build.
- The same with the keys inside the SoftHSM2 token: identical to the inline build that signs through PKCS#11. The one-round signing took 0.08 s.
- `sbverify` accepted the split-signed UKI and loader with the token's certificate and refused them with an unrelated one.
- `systemd-measure sign` on the sha256 bank gave the same entries as the split `.pcrsig` (the other banks were not compared).
- Booted under OVMF with Secure Boot enforcing and swtpm, with the token's certificate in `db`: systemd-boot and the UKI both passed the firmware check, and a service in the initrd enrolled the TPM with the UKI's public key and its `.pcrsig` and unlocked a LUKS disk (`TPM unlock with the split-signed .pcrsig -> UNLOCKED`). The control with an empty signature list failed, and a `db` with only an unrelated certificate gave `Access Denied -- rejected probably by Secure Boot`.
- What CI refuses : a signature over a digest CI did not compute (as if the laptop signed another image), a signature from a key that is not the expected Secure Boot key, and disk-unlock signatures from another key. Each failed with `signature does not verify over CI's digest`.

**What CI must check.** Derive every request again from CI's own prepared files, never from what the maintainer sends back (only raw signatures come back, and CI builds the `.pcrsig` and the PKCS#7 structure itself). Verify each disk-unlock signature with the configured public key, and check it matches `.pcrpkey` and the `pkfp` of every entry. Verify each Secure Boot signature against the Authenticode hash of CI's own file with the pinned certificate. Verify the final files again with `sbverify`. Keep the prepared files inside CI and record their SHA-256 so the finishing job can check them.

**Enrollment files.** `PK.auth`, `KEK.auth` and `db.auth` are made once per key and not once per build. They can also be signed detached: `sign-efi-sig-list -o` writes the 849 bytes to sign and `-i` takes the signature, and the detached result was identical to the one-step result (tested with a key file, not with a token). System extensions are signed when they are built by `systemd-repart`. Its `--defer-partitions=` and `--join-signature=` options look like the offline path (untested).

**Not covered.** AuroraBoot end to end (the prototype drives go-ukify with AuroraBoot's builder settings and does not run AuroraBoot's initramfs and packaging steps), images with several boot entries, a hardware token, and the other hash banks against systemd.


## GitHub Actions limits for a workflow that waits

From the GitHub documentation read on 2026-12-15, nothing run:
- A job that needs approval from a protected environment waits up to 30 days. A run is cancelled after 35 days in total, waiting included.
- Up to six required reviewers can be set, and one approval is enough.
- A job on a GitHub-hosted runner is limited to 6 hours.
- `repository_dispatch` accepts at most 10 properties in `client_payload` and 65,535 characters.
- The documentation says only that a wait timer does not count towards billable time. I found nothing for waiting on reviewers.
- I did not find the artifact retention default or maximum, whether a job can read a file uploaded from outside the run, or whether a release asset upload starts a workflow.

## Correction to an earlier experiment

A table of the first disk-unlock experiment listed rows where the disk unlocked with signatures of A alone and of B alone. The signature file was picked with the `tpm2-signature=FILE` option of `systemd-cryptsetup attach`. That option does not change which file is read, and an empty list still unlocked, so those two rows did not test one key at a time. The repeat in the section on a UKI built by AuroraBoot uses a different method, and its controls fail as they should.
