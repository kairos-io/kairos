# Secure Boot signing key rotation in `kairos-agent upgrade`

Part of kairos-io/kairos#5878.

## Intent

An installed machine cannot move from one Secure Boot signing key to another through a normal upgrade. `kairos-agent upgrade` refuses any image whose signing certificate differs from the certificate that signed the running image, even when both certificates are in the firmware's `db`. The spike on #5878 confirmed this on real EFI variables: with the old key A and the new key B both in `db`, a machine booted from A refuses an upgrade signed by B.

The rule exists for a reason. `db` often holds several unrelated trusted keys, and the agent extracts and runs the `kairos-agent` that ships inside the new image. A key that is trusted for boot must not be able to replace the system. The change has to let a rotation through without giving that up.

## Design

The running image names the certificates that may sign the next release. The agent accepts an upgrade signed by the same certificate as the running image, or by a certificate named in that list.

### The list

- File: `/etc/kairos/upgrade-signers`, shipped inside the image.
- One SHA-256 fingerprint of a certificate's DER encoding per line. Hex digits, case-insensitive, colons allowed. Blank lines and lines starting with `#` are ignored.
- A missing file or an empty file means no extra signers, which is today's behaviour.
- A line that is not a valid fingerprint makes the agent refuse the upgrade with an error that names the file and the line. It does not skip the line, so a typo never turns into a silently different rule.
- The fingerprint is that of the signing certificate itself, not of a CA above it. The agent compares it with the `db` certificate that verifies the image's signature, and that verification does not follow certificate chains. The signing certificate must therefore be enrolled in `db` itself. A certificate that only chains to a CA in `db` boots in the firmware but is not accepted by the agent. Compute the value with `openssl x509 -in cert.pem -outform der | sha256sum`.
- Every certificate that signs the running image may sign its successor. A release that is additionally signed by a third-party key in `db` therefore lets that key sign the next release.
- The guarantee that the list comes from the signed image holds only while `/etc/kairos` is on the root tmpfs. It does not hold when an operator puts `/etc/kairos` or `/etc` in `PERSISTENT_STATE_PATHS` or `CUSTOM_BIND_MOUNTS`, because the persisted copy is synced back without deleting and survives later releases. Those paths must not be persisted.
- The agent reads the file from the running system. In UKI mode the root file system is a tmpfs filled from the signed initrd, so the file comes from the booted image. Running from the passive or recovery slot reads that slot's file, which matches the image the agent compares against today.

### The rule

An upgrade is accepted when all of these hold:

1. The existing validity check passes: a certificate in `db` verifies a signature on the image, the signature digest matches the image, and nothing in `dbx` matches.
2. At least one certificate that verifies the new image has the same fingerprint as a certificate that verifies the booted image, or a fingerprint listed in `/etc/kairos/upgrade-signers`.

Today `VerifyingDBCert` returns the first matching certificate, so an image with two signatures gets a result that depends on their order. The agent will collect every `db` certificate that verifies an image and compare the sets, so the order of signatures stops mattering. An image signed by both keys is then accepted from either side of a rotation.

### What a rotation looks like

1. Release 1 is signed by the old key and its list names the new key.
2. The operator adds the new certificate to `db` with a KEK-signed update. By default this is a manual step outside the agent. The option below describes having the agent apply it.
3. Machines upgrade to release 1, then to release 2, which is signed by the new key. Release 2 lists whichever keys may sign release 3, possibly none.
4. After every slot on every machine runs an image signed by the new key, the operator revokes the old certificate in `dbx`.

### Option: apply the `db` update from the agent (works on OVMF, not tried on vendor firmware)

Step 2 above could be automatic. The KEK holder signs an update offline (an `.auth` file that appends the new certificate to `db`) and ships it inside release 1. The agent writes it to the `db` variable through `/sys/firmware/efi/efivars`, after the signature check of release 1 passes and before anything is written to the ESP. The firmware verifies the file against the KEK stored on the machine, so the agent makes no trust decision of its own, and it never holds the KEK private key.

It would make the rotation one step for the operator. The boot test below ran on OVMF with Secure Boot enforcing (the `SecureBoot` variable read 1), in a guest booted from a kernel signed with the old key. The machine's `db` held the old key and a KEK was enrolled.

| Write from the running OS to `db` | Result |
|---|---|
| append of the new certificate, signed by the KEK, first write without clearing the immutable flag | rejected |
| the same file after `chattr -i` on the variable file | accepted. The new certificate was trusted at once, and still was after a reboot, and the firmware booted an image signed by it |
| append signed by a key that is not the KEK (immutable flag cleared) | rejected, `db` unchanged |
| file signed as a replace of `db`, written with the append attribute | rejected, `db` unchanged |
| append of a third certificate, signed with a timestamp older than the one already on `db` | accepted |
| the same certificate appended again with a newer timestamp | accepted |

What follows from this:
- The write must be one `write` call that holds the four attribute bytes (`0x67`: non-volatile, boot and runtime access, time-based authentication, append) followed by the `.auth` contents. The agent has to clear the immutable flag first.
- The attributes are part of what the KEK holder signs. A file signed as a replace cannot be written as an append, so an agent that always sets the append attribute can only append, whatever file it is given.
- A file signed ahead of time was still accepted after `db` had been updated with a later timestamp. This held for appends only.
- A duplicate append was accepted without an error.

Not covered: real vendor firmware, which may order timestamps differently or refuse writes from the OS. A machine whose KEK is not the signer's gets nothing from this, and a written certificate cannot be removed without a full replace signed by the KEK. If this turns out to be a problem on real hardware, step 2 stays an operator action and the rest of the design is unchanged.

### Build side

AuroraBoot gets the option `build-uki --upgrade-signer`, which writes the list directly into the extracted rootfs after the overlay (`OverlayRootfs`) has been applied, replacing a copy of the file that came from the overlay. The write does not follow symlinks out of the rootfs, and the build fails when the file that ends up in the rootfs cannot be read. go-ukify does not change.

## Goals

- A fleet can move to a new Secure Boot key through ordinary upgrades.
- The signing key of the running image decides who may follow it.
- The behaviour for images without the file stays exactly as it is.

## Non-goals

- Changing the KEK or `dbx` from the agent. Getting the new certificate into `db` stays an operator step, unless the optional `db` update above is adopted.
- Revoking certificates. Revoking with the hash of a certificate (`X509_SHA256`) fails in the go-uefi library the agent uses, and fixing that is a separate piece of work. Revoking with the whole certificate works today.
- Per-maintainer keys through a CA in `db`. That needs a different comparison and its own design.
- PCR key rotation. It was tested separately and needs no agent change for a shared key.

## Anti-goals

- Accepting any certificate that is in `db`. That is the behaviour the rule was written to prevent.
- Letting configuration outside the signed image widen the rule, for example the cloud config or a command line flag.

## Constraints

- The upgrade must still be refused before anything is written to the ESP, as it is today.
- The agent that runs the check is the one on the running system. A rotation therefore needs a release that already contains this agent and the list before the signing key changes. Machines on older agents will refuse the rotation upgrade and have to be updated first.
- Root on a running machine can edit the list, which lives on a tmpfs. This is accepted: root can also replace the agent binary on the same tmpfs, so the list adds no new exposure.

## Approaches considered

1. The list in the kernel command line (`kairos.next-signers=...`). It is covered by the signature and needs no go-ukify change. Not chosen: it changes what is measured into PCR 11, command line length is limited, and AuroraBoot builds several command line variants, which would all have to carry it.
2. The list in a new PE section of the UKI. This is the cleanest signed field. Not chosen: go-ukify cannot add custom sections, so it needs a go-ukify change, a release and an AuroraBoot bump before anything can be tested.
3. The list as a file in the signed initrd, read by extracting the booted image. Not chosen as a separate mechanism: the running root file system already holds the same file, so extracting it adds work and no protection.
4. The list as a file on the running system (chosen). Simple to build, read and test, and the same file serves every command line variant.

## Tests

- Unit tests of the rule in ginkgo style:
  - same signer, accepted
  - different signer not listed, refused
  - different signer listed, accepted
  - listed but not in `db`, refused
  - listed and in `dbx`, refused
  - image signed by both keys, accepted regardless of signature order, from both directions
  - missing file, empty file and a file with a malformed line
- A boot test of the two-release rotation, since this changes the upgrade path: boot a UKI signed by the old key with the list naming the new key, upgrade to an image signed by the new key, reboot, and check that the new image is running.
- The rig used for the spike (OVMF with prepared `db` and `dbx` variables, and a small program that calls `sdk/signatures` in a guest) already produces the unit-level cases.

## Left to the builder

- The name of the helper that collects every verifying certificate, and whether it replaces `VerifyingDBCert` or sits next to it.
- Where the list parser lives (probably `sdk/signatures`).
- The AuroraBoot option name and flag.
- Whether the error text for a refused upgrade should mention the list file.

## Open points

- The effect of a failed or interrupted rotation on the passive and recovery slots has not been tested. The agent compares against the slot the machine booted from, so those slots keep the old signature until they are replaced. Revoking the old certificate before they are re-signed could leave a slot that does not boot.
- Only OVMF has been tested. Real vendor firmware has not.
- Whether the agent applies the `db` update itself is a decision for the maintainers. It works on OVMF and has not been tried on vendor firmware.
