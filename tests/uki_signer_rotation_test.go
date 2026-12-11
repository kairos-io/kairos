package mos_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/spectrocloud/peg/matcher"
)

// The signer rotation spec moves an installed UKI system from one Secure Boot
// signing key to another through ordinary upgrades. It needs these artifacts,
// which the signer-rotation cell of _uki-test.yaml builds:
//
//   - ISO: a UKI ISO signed by the old key, whose image has no
//     /etc/kairos/upgrade-signers. Its enrollment keys put both the old and
//     the new db certificate into the machine's db.
//   - SIGNER_ROTATION_RELEASE_1: an upgrade image signed by the old key, built
//     with --upgrade-signer naming the new certificate.
//   - SIGNER_ROTATION_RELEASE_2: an upgrade image signed by the new key.
//   - SIGNER_ROTATION_RELEASE_1_VERSION and SIGNER_ROTATION_RELEASE_2_VERSION:
//     the KAIROS_VERSION each of those images carries.
//   - SIGNER_ROTATION_NEW_FINGERPRINT: the SHA-256 fingerprint of the new db
//     certificate, as given to --upgrade-signer.
//
// Both certificates are in db for the whole spec, so every refusal it sees is
// the agent's signer rule and never the firmware's.
var _ = Describe("kairos UKI signing key rotation", Label("uki", "signer-rotation"), Ordered, func() {
	var vm VM
	var datasource string
	var release1, release2, release1Version, release2Version, newFingerprint string

	BeforeAll(func() {
		if os.Getenv("FIRMWARE") == "" {
			Fail("FIRMWARE environment variable set to a EFI firmware is needed for the UKI signer rotation test")
		}
		release1 = requireEnv("SIGNER_ROTATION_RELEASE_1")
		release2 = requireEnv("SIGNER_ROTATION_RELEASE_2")
		release1Version = requireEnv("SIGNER_ROTATION_RELEASE_1_VERSION")
		release2Version = requireEnv("SIGNER_ROTATION_RELEASE_2_VERSION")
		newFingerprint = strings.ToLower(strings.ReplaceAll(requireEnv("SIGNER_ROTATION_NEW_FINGERPRINT"), ":", ""))

		datasource = CreateDatasource("assets/uki-install.yaml")
		Expect(os.Setenv("DATASOURCE", datasource)).ToNot(HaveOccurred())
		_, vm = startVM()
		vm.EventuallyConnects(300)

		installUKIAndReboot(vm)
	})

	AfterEach(func() {
		if CurrentSpecReport().Failed() {
			serial, _ := os.ReadFile(filepath.Join(vm.StateDir, "serial.log"))
			_ = os.MkdirAll("logs", os.ModePerm|os.ModeDir)
			_ = os.WriteFile(filepath.Join("logs", "serial.log"), serial, os.ModePerm)
			fmt.Println(string(serial))
			gatherLogs(vm)
		}
	})

	AfterAll(func() {
		Expect(vm.Destroy(nil)).ToNot(HaveOccurred())
		Expect(os.Remove(datasource)).ToNot(HaveOccurred())
	})

	It("refuses an upgrade signed by a key the running image does not list", func() {
		versionBefore := runningVersion(vm)

		By("checking that the installed image lists no upgrade signers", func() {
			out, err := vm.Sudo("test -e /etc/kairos/upgrade-signers && echo present || echo absent")
			Expect(err).ToNot(HaveOccurred(), out)
			Expect(out).To(ContainSubstring("absent"))
		})

		espBefore := espChecksums(vm)

		By("upgrading to the release signed by the new key", func() {
			out, err := vm.Sudo(fmt.Sprintf("kairos-agent --debug upgrade --source oci:%s", release2))
			Expect(err).To(HaveOccurred(), out)
			Expect(out).To(ContainSubstring("refusing to upgrade"))
			Expect(out).To(ContainSubstring("/etc/kairos/upgrade-signers"))
		})

		By("checking that the ESP files are unchanged", func() {
			// Compared line by line, so a failure names the files that differ.
			Expect(espChecksums(vm)).To(ConsistOf(espBefore))
		})

		By("checking that the system still boots the installed release", func() {
			vm.Reboot()
			vm.EventuallyConnects(600)
			Expect(runningVersion(vm)).To(Equal(versionBefore))
		})
	})

	It("upgrades to a release signed by the new key after a release that lists it", func() {
		By("upgrading to release 1, signed by the old key", func() {
			out, err := vm.Sudo(fmt.Sprintf("kairos-agent --debug upgrade --source oci:%s", release1))
			Expect(err).ToNot(HaveOccurred(), out)
			vm.Reboot()
			vm.EventuallyConnects(600)
		})

		By("checking that release 1 runs and lists the new key", func() {
			Expect(runningVersion(vm)).To(Equal(release1Version))
			out, err := vm.Sudo("cat /etc/kairos/upgrade-signers")
			Expect(err).ToNot(HaveOccurred(), out)
			Expect(out).To(ContainSubstring(newFingerprint))
			expectUKIActiveBoot(vm)
		})

		By("upgrading to release 2, signed by the new key", func() {
			out, err := vm.Sudo(fmt.Sprintf("kairos-agent --debug upgrade --source oci:%s", release2))
			Expect(err).ToNot(HaveOccurred(), out)
			vm.Reboot()
			vm.EventuallyConnects(600)
		})

		By("checking that release 2 runs", func() {
			Expect(runningVersion(vm)).To(Equal(release2Version))
			expectUKIActiveBoot(vm)
		})
	})
})

// requireEnv returns the value of an environment variable the spec cannot run
// without, and fails the spec when it is empty.
func requireEnv(name string) string {
	v := os.Getenv(name)
	if v == "" {
		Fail(fmt.Sprintf("%s environment variable is needed for the UKI signer rotation test", name))
	}
	return v
}

// installUKIAndReboot waits for the unattended UKI install that the datasource
// starts, ejects the ISO and boots the installed system.
func installUKIAndReboot(vm VM) {
	By("waiting for the UKI install to finish", func() {
		Eventually(func() string {
			out, _ := vm.Sudo("journalctl -t kairos-agent")
			return out
		}, 15*time.Minute, 30*time.Second).Should(And(
			ContainSubstring("Done executing stage 'kairos-uki-install.after.after'"),
			ContainSubstring("Unmounting disk partitions"),
		))
		vm.Sudo("sync")
		time.Sleep(10 * time.Second)
	})
	By("ejecting the ISO and booting the installed system", func() {
		Expect(vm.DetachCD()).To(Succeed())
		vm.Reboot(1200)
	})
	expectUKIActiveBoot(vm)
}

// expectUKIActiveBoot checks that the machine booted the active UKI entry with
// Secure Boot enforcing.
func expectUKIActiveBoot(vm VM) {
	By("checking that the active UKI entry booted with Secure Boot on", func() {
		out, err := vm.Sudo("stat /run/cos/uki_boot_mode")
		Expect(err).ToNot(HaveOccurred(), out)
		out, err = vm.Sudo("kairos-agent state get boot")
		Expect(err).ToNot(HaveOccurred(), out)
		Expect(out).To(ContainSubstring("active_boot"))
		out, err = vm.Sudo(`dmesg | grep -i secure | grep -i enabled`)
		Expect(err).ToNot(HaveOccurred(), out)
	})
}

// runningVersion returns the KAIROS_VERSION of the booted system.
func runningVersion(vm VM) string {
	out, err := vm.Sudo(getVersionCmd)
	Expect(err).ToNot(HaveOccurred(), out)
	return strings.TrimSpace(out)
}

// espChecksums lists every file on the ESP with its SHA-256. systemd-boot
// rewrites loader/random-seed on its own, so that file is left out.
func espChecksums(vm VM) []string {
	out, err := vm.Sudo("find /efi -type f ! -path /efi/loader/random-seed | sort | xargs sha256sum")
	Expect(err).ToNot(HaveOccurred(), out)
	// FAT keeps the case a file was created with, so match the path without it.
	Expect(out).To(MatchRegexp(`(?i)/efi/EFI/kairos/active\.efi`))
	return strings.Split(strings.TrimSpace(strings.ReplaceAll(out, "\r", "")), "\n")
}
