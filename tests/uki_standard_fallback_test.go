package mos_test

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/spectrocloud/peg/matcher"
)

// loaderEntrySelected is the systemd-boot variable that names the menu
// entry the firmware booted. efivarfs prefixes the UTF-16 value with four
// attribute bytes, so the NUL bytes are dropped before matching.
const loaderEntrySelected = "/sys/firmware/efi/efivars/LoaderEntrySelected-4a67b082-0a4c-41cf-b6c7-440b29bb8c4f"

// This spec boots a Trusted Boot ISO that also carries the standard
// installer (AuroraBoot build-uki --standard-iso) on a UEFI machine with
// Secure Boot off and no TPM. The Trusted Boot image cannot install there,
// so immucore has to schedule the standard menu entry for the next boot and
// reboot into it, and the standard installer has to finish the install.
//
// UKI_TEST makes the suite start the firmware with no keys enrolled, which
// leaves Secure Boot off. The ISO is built with secure-boot-enroll manual,
// so systemd-boot does not enroll the keys on its own and turn it on.
var _ = Describe("kairos UKI standard installer fallback", Label("standard-fallback"), func() {
	var vm VM
	var datasource string

	BeforeEach(func() {
		if os.Getenv("FIRMWARE") == "" {
			Fail("FIRMWARE environment variable set to a EFI firmware is needed for the standard installer fallback test")
		}
		if os.Getenv("UKI_TEST") == "" {
			Fail("UKI_TEST must be set, so that the firmware starts with Secure Boot off")
		}

		datasource = CreateDatasource("assets/autoinstall.yaml")
		Expect(os.Setenv("DATASOURCE", datasource)).ToNot(HaveOccurred())
		_, vm = startVMNoTPM()
	})

	AfterEach(func() {
		if CurrentSpecReport().Failed() {
			serial, _ := os.ReadFile(filepath.Join(vm.StateDir, "serial.log"))
			_ = os.MkdirAll("logs", os.ModePerm|os.ModeDir)
			_ = os.WriteFile(filepath.Join("logs", "serial.log"), serial, os.ModePerm)
			fmt.Println(string(serial))
			gatherLogs(vm)
		}

		Expect(vm.Destroy(nil)).ToNot(HaveOccurred())
		Expect(os.Remove(datasource)).ToNot(HaveOccurred())
	})

	It("reboots into the standard installer and installs without Trusted Boot", func() {
		// The Trusted Boot image never reaches userspace on this machine,
		// so a connection means the standard live system came up.
		vm.EventuallyConnects(600)

		By("checking that the live system is the standard one", func() {
			out, err := vm.Sudo("kairos-agent state get boot")
			Expect(err).ToNot(HaveOccurred(), out)
			Expect(out).To(ContainSubstring("livecd_boot"))

			out, err = vm.Sudo("stat /run/cos/uki_boot_mode")
			Expect(err).To(HaveOccurred(), "the live system booted in UKI mode: %s", out)
		})

		By("checking that systemd-boot booted the standard menu entry", func() {
			out, err := vm.Sudo(fmt.Sprintf("tr -d '\\000' < %s", loaderEntrySelected))
			Expect(err).ToNot(HaveOccurred(), out)
			Expect(out).To(ContainSubstring("kairos-standard.conf"))
		})

		expectStartedInstallation(vm)
		expectRebootedToActive(vm)

		By("checking that the installed system boots with UEFI and without UKI", func() {
			out, err := vm.Sudo("stat /sys/firmware/efi")
			Expect(err).ToNot(HaveOccurred(), out)

			out, err = vm.Sudo("stat /run/cos/uki_boot_mode")
			Expect(err).To(HaveOccurred(), "the installed system booted in UKI mode: %s", out)

			Eventually(func() string {
				out, _ := vm.Sudo("kairos-agent state get boot")
				return out
			}, 5*time.Minute, 10*time.Second).Should(ContainSubstring("active_boot"))
		})
	})
})
