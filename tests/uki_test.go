package mos_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/spectrocloud/peg/matcher"
)

var _ = Describe("kairos UKI test", Label("uki"), Ordered, func() {
	var vm VM
	var datasource string

	BeforeAll(func() {
		if os.Getenv("FIRMWARE") == "" {
			Fail("FIRMWARE environment variable set to a EFI firmware is needed for UKI test")
		}
	})

	AfterEach(func() {
		if CurrentSpecReport().Failed() {
			serial, _ := os.ReadFile(filepath.Join(vm.StateDir, "serial.log"))
			_ = os.MkdirAll("logs", os.ModePerm|os.ModeDir)
			_ = os.WriteFile(filepath.Join("logs", "serial.log"), serial, os.ModePerm)
			fmt.Println(string(serial))
		}
		if CurrentSpecReport().Failed() {
			gatherLogs(vm)
		}

		err := vm.Destroy(nil)
		Expect(err).ToNot(HaveOccurred())
	})

	// Every reconnect below is capped at 10 minutes: the suite budget is 60
	// minutes, and three 20-minute ceilings plus the BeforeEach overran it, so a
	// slow reboot hit the suite timeout before its own assertion (#4489). The
	// measured green run of this spec is 453s end to end.
	Describe("Uki install + upgrade tests", Label("uki", "install-upgrade"), func() {
		BeforeEach(func() {
			datasource = CreateDatasource("assets/uki-install.yaml")
			Expect(os.Setenv("DATASOURCE", datasource)).ToNot(HaveOccurred())
			_, vm = startVM()
			vm.EventuallyConnects(300)
		})
		AfterEach(func() {
			Expect(os.Remove(datasource)).ToNot(HaveOccurred())
		})

		BeforeAll(func() {
			if os.Getenv("EXPECTED_NEW_VERSION") == "" {
				Fail("EXPECTED_NEW_VERSION environment variable is needed for the UKI upgrade test")
			}

			if os.Getenv("EXPECTED_SINGLE_ENTRY") == "" {
				Fail("EXPECTED_SINGLE_ENTRY environment variable is needed for the UKI upgrade test")
			}

			if os.Getenv("UPGRADE_IMAGE") == "" {
				Fail("UPGRADE_IMAGE environment variable is needed for the UKI upgrade test")
			}
		})
		It("passes checks", func() {

			genericTests(vm)

			By("checking corresponding state", func() {
				out, err := vm.Sudo("kairos-agent state")
				Expect(err).ToNot(HaveOccurred())
				Expect(out).To(ContainSubstring("boot: active_boot"))
				currentVersion, err := vm.Sudo(getVersionCmd)
				Expect(err).ToNot(HaveOccurred(), currentVersion)

				stateAssertVM(vm, "kairos.version", strings.ReplaceAll(strings.ReplaceAll(currentVersion, "\r", ""), "\n", ""))
				stateContains(vm, "system.os.name", "alpine", "opensuse", "ubuntu", "debian", "fedora", "hadron")
				stateContains(vm, "kairos.flavor", "alpine", "opensuse", "ubuntu", "debian", "fedora", "hadron")
			})

			By("rebooting to recovery")
			out, err := vm.Sudo("kairos-agent bootentry --select recovery")
			Expect(err).ToNot(HaveOccurred(), out)
			vm.Reboot()
			vm.EventuallyConnects(600)

			By("Checking the boot mode (recovery)", func() {
				out, err := vm.Sudo("stat /run/cos/recovery_mode")
				Expect(err).ToNot(HaveOccurred(), out)
			})

			By("Checking the recovery hostname resolves locally", func() {
				out, err := vm.Sudo("getent hosts cos-recovery")
				Expect(err).ToNot(HaveOccurred(), out)
				Expect(out).To(ContainSubstring("127.0.0.1"))
			})

			By("Checking sysext was not copied during boot", func() {
				out, err := vm.Sudo("stat /.extra/sysext")
				Expect(err).To(HaveOccurred(), out)
			})

			By("resetting")
			out, err = vm.Sudo("kairos-agent --debug reset --unattended")
			Expect(err).ToNot(HaveOccurred(), out)
			vm.Reboot()
			vm.EventuallyConnects(600)

			By("checking if after-reset was run")
			out, err = vm.Sudo("ls /usr/local/after-reset-file")
			Expect(err).ToNot(HaveOccurred(), out)
			Expect(out).ToNot(MatchRegexp("No such file or directory"))

			By("upgrading a single boot entry")
			upgradeImage := os.Getenv("UPGRADE_IMAGE")
			out, err = vm.Sudo(fmt.Sprintf("kairos-agent --debug upgrade --source oci:%s --boot-entry %s", upgradeImage, os.Getenv("EXPECTED_SINGLE_ENTRY")))
			Expect(err).ToNot(HaveOccurred(), out)
			out, err = vm.Sudo(fmt.Sprintf("kairos-agent --debug bootentry --select %s", os.Getenv("EXPECTED_SINGLE_ENTRY")))
			Expect(err).ToNot(HaveOccurred(), out)
			vm.Reboot()
			vm.EventuallyConnects(600)

			By("checking if upgrade worked")
			out, err = vm.Sudo("cat /etc/kairos-release")
			Expect(err).ToNot(HaveOccurred(), out)
			Expect(out).To(MatchRegexp(fmt.Sprintf("KAIROS_VERSION=\"?%s\"?", os.Getenv("EXPECTED_NEW_VERSION"))))

			out, err = vm.Sudo("cat /sys/firmware/efi/efivars/LoaderEntrySelected-*")
			Expect(err).ToNot(HaveOccurred(), out)
			selectedEntry := removeSpecialChars(out)
			Expect(selectedEntry).To(Equal(fmt.Sprintf("%s.conf", strings.TrimSpace(os.Getenv("EXPECTED_SINGLE_ENTRY")))))
		})
	})
	// UNTRUSTED_UPGRADE_IMAGE is the same OS as UPGRADE_IMAGE, signed with a key
	// that is not in the machine's Secure Boot db. The agent refuses it, and a
	// refusal has to leave the EFI partition as it was.
	Describe("Uki refused upgrade tests", Label("uki", "install-upgrade", "refused-upgrade"), func() {
		// Every file on the EFI partition except the random seed, which
		// systemd-boot rewrites on each boot.
		const efiChecksums = "cd /efi && find . -type f ! -path ./loader/random-seed -exec sha256sum {} + | sort -k2"

		var untrustedImage string

		BeforeAll(func() {
			untrustedImage = os.Getenv("UNTRUSTED_UPGRADE_IMAGE")
			if untrustedImage == "" {
				Fail("UNTRUSTED_UPGRADE_IMAGE environment variable is needed for the refused UKI upgrade test")
			}
			if os.Getenv("UPGRADE_IMAGE") == "" || os.Getenv("EXPECTED_NEW_VERSION") == "" {
				Fail("UPGRADE_IMAGE and EXPECTED_NEW_VERSION environment variables are needed for the refused UKI upgrade test")
			}
		})

		BeforeEach(func() {
			datasource = CreateDatasource("assets/uki-install.yaml")
			Expect(os.Setenv("DATASOURCE", datasource)).ToNot(HaveOccurred())
			_, vm = startVM()
			vm.EventuallyConnects(300)
		})
		AfterEach(func() {
			Expect(os.Remove(datasource)).ToNot(HaveOccurred())
		})

		It("refuses images signed by an untrusted key, leaves the EFI partition untouched and still upgrades to a trusted image", func() {
			By("Checking SecureBoot is enabled", func() {
				out, err := vm.Sudo(`dmesg|grep -i secure| grep -i enabled`)
				Expect(err).ToNot(HaveOccurred(), out)
			})
			// The agent refuses to upgrade from the live media, so the
			// installed system has to be up first.
			waitForInstallAndReboot(vm)

			By("refusing an active upgrade", func() {
				before, err := vm.Sudo(efiChecksums)
				Expect(err).ToNot(HaveOccurred(), before)

				out, err := vm.Sudo(fmt.Sprintf("kairos-agent --debug upgrade --source oci:%s", untrustedImage))
				Expect(err).To(HaveOccurred(), out)
				Expect(out).To(ContainSubstring("could not find a signature in EFIVars DB that matches the artifact"))

				after, err := vm.Sudo(efiChecksums)
				Expect(err).ToNot(HaveOccurred(), after)
				Expect(after).To(Equal(before), "a refused upgrade changed files on the EFI partition")
			})

			By("refusing a recovery upgrade", func() {
				before, err := vm.Sudo(efiChecksums)
				Expect(err).ToNot(HaveOccurred(), before)

				out, err := vm.Sudo(fmt.Sprintf("kairos-agent --debug upgrade --recovery --source oci:%s", untrustedImage))
				Expect(err).To(HaveOccurred(), out)
				Expect(out).To(ContainSubstring("could not find a signature in EFIVars DB that matches the artifact"))

				after, err := vm.Sudo(efiChecksums)
				Expect(err).ToNot(HaveOccurred(), after)
				Expect(after).To(Equal(before), "a refused recovery upgrade changed files on the EFI partition")
			})

			// The refusals above must not get in the way of a good upgrade, and
			// the system has to boot from what the upgrade installed.
			By("upgrading to an image signed by a trusted key", func() {
				out, err := vm.Sudo(fmt.Sprintf("kairos-agent --debug upgrade --source oci:%s", os.Getenv("UPGRADE_IMAGE")))
				Expect(err).ToNot(HaveOccurred(), out)
				vm.Reboot()
				vm.EventuallyConnects(600)

				out, err = vm.Sudo("kairos-agent state")
				Expect(err).ToNot(HaveOccurred(), out)
				Expect(out).To(ContainSubstring("boot: active_boot"))

				out, err = vm.Sudo(`dmesg|grep -i secure| grep -i enabled`)
				Expect(err).ToNot(HaveOccurred(), "Secure Boot is not enabled after the upgrade: "+out)

				out, err = vm.Sudo("cat /etc/kairos-release")
				Expect(err).ToNot(HaveOccurred(), out)
				Expect(out).To(MatchRegexp(fmt.Sprintf("KAIROS_VERSION=\"?%s\"?", os.Getenv("EXPECTED_NEW_VERSION"))))

				out, err = vm.Sudo("ls /efi/.kairos-upgrade-staging /efi/.kairos-upgrade-backup")
				Expect(err).To(HaveOccurred(), "an upgrade left its staging or backup directory behind: "+out)
			})
		})
	})

	Describe("Uki boot assessment tests", Label("uki", "boot-assessment"), func() {
		BeforeEach(func() {
			datasource = CreateDatasource("assets/uki-assessment.yaml")
			Expect(os.Setenv("DATASOURCE", datasource)).ToNot(HaveOccurred())
			_, vm = startVM()
			vm.EventuallyConnects(300)
		})
		AfterEach(func() {
			Expect(os.Remove(datasource)).ToNot(HaveOccurred())
		})
		It("works and boots in passive as failover from a broken active", func() {
			genericTests(vm)

			By("checking corresponding state", func() {
				out, err := vm.Sudo("kairos-agent state")
				Expect(err).ToNot(HaveOccurred())
				Expect(out).To(ContainSubstring("boot: passive_boot"))
				currentVersion, err := vm.Sudo(getVersionCmd)
				Expect(err).ToNot(HaveOccurred(), currentVersion)

				stateAssertVM(vm, "kairos.version", strings.ReplaceAll(strings.ReplaceAll(currentVersion, "\r", ""), "\n", ""))
				stateContains(vm, "system.os.name", "alpine", "opensuse", "ubuntu", "debian", "fedora", "hadron")
				stateContains(vm, "kairos.flavor", "alpine", "opensuse", "ubuntu", "debian", "fedora", "hadron")
			})

			By("Checking that the active entry is broken and with 0 retries", func() {
				// Check the /efi/boot/loader/entries/active.conf file
				// It should now be called active+0-3.conf as it was renamed due to the failures
				_, err := vm.Sudo("stat /efi/loader/entries/active+0-3.conf")
				Expect(err).ToNot(HaveOccurred())
			})
			By("Checking that the passive entry is active", func() {
				// Check the /efi/boot/loader/entries/passive.conf file
				// It should now be called passive.conf as it was marked as valid
				_, err := vm.Sudo("stat /efi/loader/entries/passive.conf")
				Expect(err).ToNot(HaveOccurred())
			})
		})
	})

})

func removeSpecialChars(str string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, str)
}

// waitForInstallAndReboot waits for the install that started on the live media
// to finish, ejects the ISO and waits for the installed system to come up.
func waitForInstallAndReboot(vm VM) {
	By("installing kairos", func() {
		// Install has already started, so we can use Eventually here to track the logs
		Eventually(func() string {
			out, err := vm.Sudo("journalctl -t kairos-agent")
			Expect(err).ToNot(HaveOccurred(), out)
			return out
		}, 5*time.Minute, 30*time.Second).Should(And(
			ContainSubstring("Running after-install hook"),
			ContainSubstring("Encrypting partitions"),
			ContainSubstring("Successfully encrypted partition"),
			ContainSubstring("Done executing stage 'kairos-uki-install.after.after'"),
			ContainSubstring("Unmounting disk partitions"),
		))
		vm.Sudo("sync")
		time.Sleep(10 * time.Second)
	})
	By("Ejecting Cdrom", func() {
		Expect(vm.DetachCD()).To(Succeed())
	})
	By("waiting for VM to reboot", func() {
		vm.Reboot(1200)
	})
}

func genericTests(vm VM) {
	By("Checking SecureBoot is enabled", func() {
		out, err := vm.Sudo(`dmesg|grep -i secure| grep -i enabled`)
		Expect(err).ToNot(HaveOccurred(), out)
	})
	By("Checking the boot mode (install)", func() {
		out, err := vm.Sudo("stat /run/cos/uki_install_mode")
		Expect(err).ToNot(HaveOccurred(), out)
	})
	By("Checking OEM/PERSISTENT are not mounted", func() {
		// On the livecd nothing should be mounted at /oem or /usr/local
		// yet. Assert the mountpoints directly rather than a specific
		// device-path form, since kairos-io/kairos#4403 removed
		// /dev/disk/by-label from the mount pipeline; a vacuously
		// passing "does not contain by-label" check would no longer
		// detect a stray mount.
		out, err := vm.Sudo("mount")
		Expect(err).ToNot(HaveOccurred())
		Expect(out).ToNot(MatchRegexp(`\son\s/oem\b`), out)
		Expect(out).ToNot(MatchRegexp(`\son\s/usr/local\b`), out)
	})
	waitForInstallAndReboot(vm)
	By("Checking that rootfs is mounted RO", func() {
		out, err := vm.Sudo("findmnt /")
		Expect(err).ToNot(HaveOccurred(), out)
		Expect(out).To(ContainSubstring("ro"))
		Expect(out).ToNot(ContainSubstring("rw"))
	})
	By("Checking the multi-call binary layout (UKI)", func() {
		out, err := vm.Sudo("test -f /usr/bin/kairos && ! test -L /usr/bin/kairos && echo ok")
		Expect(err).ToNot(HaveOccurred(), out)
		Expect(out).To(ContainSubstring("ok"), "/usr/bin/kairos should be a real file, not a symlink")

		for _, link := range []string{
			"/usr/bin/kairos-agent",
			"/usr/bin/immucore",
			"/system/discovery/kcrypt-discovery-challenger",
		} {
			out, err := vm.Sudo(fmt.Sprintf("readlink -f %s", link))
			Expect(err).ToNot(HaveOccurred(), out)
			Expect(strings.TrimSpace(out)).To(Equal("/usr/bin/kairos"),
				"expected %s to resolve to /usr/bin/kairos, got %q", link, out)
			out, err = vm.Sudo(fmt.Sprintf("test -L %s && echo symlink", link))
			Expect(err).ToNot(HaveOccurred(), out)
			Expect(out).To(ContainSubstring("symlink"),
				"%s should be a symlink to /usr/bin/kairos", link)
		}
	})
	By("Checking the boot mode (boot)", func() {
		out, err := vm.Sudo("stat /run/cos/uki_boot_mode")
		Expect(err).ToNot(HaveOccurred(), out)
	})
	By("Checking SecureBoot is enabled", func() {
		out, err := vm.Sudo(`dmesg|grep -i secure| grep -i enabled`)
		Expect(err).ToNot(HaveOccurred(), out)
	})
	By("Checking OEM/PERSISTENT are mounted", func() {
		// Immucore resolves the label to the concrete mapper path
		// before mounting (kairos-io/kairos#4403), so df reports
		// /dev/mapper/<name> for both /oem and /usr/local rather
		// than the racy /dev/disk/by-label form.
		out, err := vm.Sudo("df -h")
		Expect(err).ToNot(HaveOccurred())
		Expect(out).To(MatchRegexp(`/dev/mapper/\S+\s.*\s/oem\b`), out)
		Expect(out).To(MatchRegexp(`/dev/mapper/\S+\s.*\s/usr/local\b`), out)
		Expect(out).ToNot(ContainSubstring("/dev/disk/by-label/COS_OEM"), out)
		Expect(out).ToNot(ContainSubstring("/dev/disk/by-label/COS_PERSISTENT"), out)
	})
	By("Checking OEM/PERSISTENT are encrypted", func() {
		out, err := vm.Sudo("blkid /dev/vda2")
		Expect(err).ToNot(HaveOccurred())
		Expect(out).To(ContainSubstring("crypto_LUKS"))
		out, err = vm.Sudo("blkid /dev/vda3")
		Expect(err).ToNot(HaveOccurred())
		Expect(out).To(ContainSubstring("crypto_LUKS"))
	})
	By("checking custom cmdline", func() {
		out, err := vm.Sudo("cat /proc/cmdline")
		Expect(err).ToNot(HaveOccurred())
		Expect(out).To(ContainSubstring("rd.immucore.uki"))
	})
	By("checking the use of dracut immutable module", func() {
		out, err := vm.Sudo("cat /run/immucore/immucore.log")
		Expect(err).ToNot(HaveOccurred())
		Expect(out).To(ContainSubstring("Running stage: initramfs.before"))
		Expect(out).To(ContainSubstring("Running stage: initramfs.after"))
		Expect(out).To(ContainSubstring("Running stage: initramfs"))
	})
	By("checking writeable tmp", func() {
		_, err := vm.Sudo("echo 'foo' > /tmp/bar")
		Expect(err).ToNot(HaveOccurred())

		out, err := vm.Sudo("sudo cat /tmp/bar")
		Expect(err).ToNot(HaveOccurred())

		Expect(out).To(ContainSubstring("foo"))
	})
	By("checking /dev/shm is mounted nosuid and nodev", func() {
		// The UKI initramfs mounts /dev/shm itself, and UkiPivotToSysroot
		// moves it into the new root with MS_MOVE, which keeps the flags,
		// so whatever immucore set is what the booted system runs with.
		// A world-writable tmpfs that honours setuid bits and device nodes
		// is the one entry of that table where that matters.
		//
		// Read the one /proc/mounts line rather than the whole mount
		// output, so the assertion cannot be satisfied by some other
		// filesystem that does carry the flags.
		out, err := vm.Sudo(`grep " /dev/shm " /proc/mounts`)
		Expect(err).ToNot(HaveOccurred(), out)
		Expect(out).To(ContainSubstring(" /dev/shm tmpfs "), out)
		Expect(out).To(ContainSubstring("nosuid"), out)
		Expect(out).To(ContainSubstring("nodev"), out)
	})
	By("checking bpf mount", func() {
		out, err := vm.Sudo("mount")
		Expect(err).ToNot(HaveOccurred())
		Expect(out).To(ContainSubstring("bpf"))
	})
	By("checking rootfs shared mount", func() {
		out, err := vm.Sudo(`cat /proc/1/mountinfo | grep ' / / '`)
		Expect(err).ToNot(HaveOccurred(), out)
		Expect(out).To(ContainSubstring("shared"))
	})
	By("checking that networking is functional", func() {
		out, err := vm.Sudo(`curl google.it`)
		Expect(err).ToNot(HaveOccurred(), out)
		Expect(out).To(ContainSubstring("Moved"))
	})
	By("Checking install/recovery services do not exist", func() {
		if !isFlavor(vm, "alpine") {
			for _, service := range []string{"kairos-interactive", "kairos-recovery"} {
				By(fmt.Sprintf("Checking that service %s does not exist", service), func() {})
				Eventually(func() string {
					out, _ := vm.Sudo(fmt.Sprintf("systemctl status %s", service))
					return out
				}, 3*time.Minute, 2*time.Second).Should(
					And(
						ContainSubstring(fmt.Sprintf("Unit %s.service could not be found", service)),
					),
				)
			}
		}
	})
	By("Checking sysext was copied during boot", func() {
		out, err := vm.Sudo("ls /run/extensions")
		Expect(err).ToNot(HaveOccurred(), out)
		// Should not contain hello-broke.sysext.raw as it didn't pass validation
		Expect(out).ToNot(MatchRegexp("hello-broke.sysext.raw"))
		// Should contain work.sysext.raw as it passed validation
		Expect(out).To(MatchRegexp("work.sysext.raw"))
	})
	By("Checking that sysext was loaded", func() {
		type sysextStatus []struct {
			Hierarchy  string `json:"hierarchy"`
			Extensions any    `json:"extensions"`
		}

		// when calling the status we need to set the hierarchy env variable so it can find them
		out, err := vm.Sudo(fmt.Sprintf("%s systemd-sysext --json=short", sysextHierarchiesEnv))
		Expect(err).ToNot(HaveOccurred(), out)
		// marshall output to struct
		var sysexts sysextStatus
		err = json.Unmarshal([]byte(out), &sysexts)
		Expect(err).ToNot(HaveOccurred())
		// check if sysexts are loaded
		var merged bool
		for _, sysext := range sysexts {
			if sysext.Hierarchy == mergedExtensionHierarchy {
				Expect(sysext.Extensions).To(ContainElement("work"))
				merged = true
			}
		}
		Expect(merged).To(BeTrue(), "no %s hierarchy in %s", mergedExtensionHierarchy, out)
	})
	By("Checking that we can run a command from a sysext", func() {
		out, err := vm.Sudo(mergedExtensionCommand)
		Expect(err).ToNot(HaveOccurred(), out)
		Expect(out).To(ContainSubstring(mergedExtensionOutput))
	})

}
