package uki

import (
	"os"
	"os/exec"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// fakeStandardISO writes a minimal standard installer ISO with the layout
// build-iso produces: the GRUB config, the EFI image holding GRUB and its
// grub.cfg files, and with bios the El Torito BIOS files.
func fakeStandardISO(bios bool) string {
	for _, tool := range []string{"xorriso", "mformat", "mmd", "mcopy"} {
		if _, err := exec.LookPath(tool); err != nil {
			Skip(tool + " is not installed")
		}
	}
	dir := tTempDir()
	tree := filepath.Join(dir, "tree")
	write := func(rel, data string) {
		p := filepath.Join(tree, rel)
		Expect(os.MkdirAll(filepath.Dir(p), 0o755)).To(Succeed())
		Expect(os.WriteFile(p, []byte(data), 0o644)).To(Succeed())
	}
	write("boot/grub2/grub.cfg", "linux ($root)/boot/kernel cdroot root=live:CDLABEL=COS_LIVE rd.live.dir=/\n")
	write("config.yaml", "#cloud-config\nfrom: the standard iso\n")
	write("rootfs.squashfs", "squash")
	if bios {
		write("boot/eltorito.img", "eltorito")
		write("boot/boot_hybrid.img", "mbr")
	}

	efiFiles := filepath.Join(dir, "efi")
	Expect(os.MkdirAll(efiFiles, 0o755)).To(Succeed())
	for name, data := range map[string]string{"grubx64.efi": "grub", "bootx64.efi": "shim", "grub.cfg": "search --file /boot/kernel\n"} {
		Expect(os.WriteFile(filepath.Join(efiFiles, name), []byte(data), 0o644)).To(Succeed())
	}
	img := filepath.Join(tree, "boot", "uefi.img")
	run := func(args ...string) {
		out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
		Expect(err).ToNot(HaveOccurred(), string(out))
	}
	run("dd", "if=/dev/zero", "of="+img, "bs=1M", "count=2")
	run("mformat", "-i", img, "::")
	run("mmd", "-i", img, "::/EFI", "::/EFI/BOOT", "::/EFI/ubuntu")
	for _, name := range []string{"grubx64.efi", "bootx64.efi", "grub.cfg"} {
		run("mcopy", "-i", img, filepath.Join(efiFiles, name), "::/EFI/BOOT/"+name)
	}
	run("mcopy", "-i", img, filepath.Join(efiFiles, "grub.cfg"), "::/EFI/ubuntu/grub.cfg")

	iso := filepath.Join(dir, "standard.iso")
	run("xorriso", "-as", "mkisofs", "-V", "COS_LIVE", "-o", iso, tree)
	return iso
}

var _ = Describe("standard installer in the UKI ISO", func() {
	Describe("stageStandardISO", func() {
		It("extracts the standard ISO and prepares it for the combined media", func() {
			iso := fakeStandardISO(true)
			isoDir, workDir := tTempDir(), tTempDir()

			s, err := stageStandardISO(iso, isoDir, workDir, "amd64")
			Expect(err).ToNot(HaveOccurred())

			By("choosing GRUB rather than shim, which only loads a GRUB next to it")
			Expect(s.grubEFIName).To(Equal("grubx64.efi"))
			data, err := os.ReadFile(s.grubEFI)
			Expect(err).ToNot(HaveOccurred())
			Expect(string(data)).To(Equal("grub"))

			By("pointing the live root at the label of the combined ISO")
			cfg, err := os.ReadFile(filepath.Join(isoDir, "boot/grub2/grub.cfg"))
			Expect(err).ToNot(HaveOccurred())
			Expect(string(cfg)).To(ContainSubstring("root=live:CDLABEL=UKI_ISO_INSTALL "))
			Expect(string(cfg)).ToNot(ContainSubstring("COS_LIVE"))

			By("mirroring the grub.cfg files of the EFI image into the ISO tree")
			for _, rel := range []string{"EFI/BOOT/grub.cfg", "EFI/ubuntu/grub.cfg"} {
				Expect(filepath.Join(isoDir, rel)).To(BeARegularFile())
			}

			By("dropping the config.yaml of the standard ISO")
			Expect(filepath.Join(isoDir, "config.yaml")).ToNot(BeAnExistingFile())
			Expect(filepath.Join(isoDir, "rootfs.squashfs")).To(BeARegularFile())

			Expect(s.bios).To(BeTrue())
		})

		It("reports no BIOS boot when the standard ISO has no BIOS files", func() {
			iso := fakeStandardISO(false)
			s, err := stageStandardISO(iso, tTempDir(), tTempDir(), "amd64")
			Expect(err).ToNot(HaveOccurred())
			Expect(s.bios).To(BeFalse())
		})

		It("fails when the standard ISO has no GRUB EFI binary for the architecture", func() {
			iso := fakeStandardISO(true)
			_, err := stageStandardISO(iso, tTempDir(), tTempDir(), "arm64")
			Expect(err).To(MatchError(ContainSubstring("no GRUB EFI binary")))
		})
	})

	Describe("relabelGRUBConfig", func() {
		It("fails when the config does not boot from the label of the ISO", func() {
			p := filepath.Join(tTempDir(), "grub.cfg")
			Expect(os.WriteFile(p, []byte("root=live:CDLABEL=OTHER\n"), 0o644)).To(Succeed())
			Expect(relabelGRUBConfig(p, "COS_LIVE", ukiISOVolumeID)).To(MatchError(ContainSubstring("does not boot from CDLABEL=COS_LIVE")))
		})
	})

	Describe("standardEntryConf", func() {
		It("chainloads GRUB from next to systemd-boot and sorts after the UKI entries", func() {
			Expect(standardEntryConf("Kairos", "grubx64.efi")).To(Equal(
				"title Kairos (standard install, no Trusted Boot)\nsort-key zz-standard\nefi /EFI/BOOT/grubx64.efi\n"))
		})
	})

	Describe("standardFallbackCmdline", func() {
		It("names the standard entry for immucore", func() {
			Expect(standardFallbackCmdline()).To(Equal("rd.immucore.uki.fallback-entry=kairos-standard.conf"))
		})
	})

	Describe("grubEFINames", func() {
		DescribeTable("prefers GRUB over the fallback boot name",
			func(arch string, expected []string) {
				names, err := grubEFINames(arch)
				Expect(err).ToNot(HaveOccurred())
				Expect(names).To(Equal(expected))
			},
			Entry("amd64", "amd64", []string{"grubx64.efi", "bootx64.efi"}),
			Entry("arm64", "arm64", []string{"grubaa64.efi", "bootaa64.efi"}),
		)
	})

	Describe("isoXorrisoArgs", func() {
		It("writes a plain UKI ISO unchanged without a BIOS standard installer", func() {
			Expect(isoXorrisoArgs("/iso", "efiboot.img", "/out/k.iso", false)).To(Equal([]string{
				"-as", "mkisofs", "-V", "UKI_ISO_INSTALL", "-isohybrid-gpt-basdat",
				"-e", "efiboot.img", "-no-emul-boot", "-o", "/out/k.iso", "/iso",
			}))
		})

		It("adds the BIOS El Torito image and no GPT EFI partition with one", func() {
			args := isoXorrisoArgs("/iso", "efiboot.img", "/out/k.iso", true)
			Expect(args).To(ContainElements("--grub2-mbr", "/iso/boot/boot_hybrid.img", "-b", "boot/eltorito.img", "-eltorito-alt-boot", "-e", "efiboot.img"))
			// A GPT EFI partition makes systemd-boot record a partition UUID,
			// and immucore then takes the media for an installed disk.
			Expect(args).ToNot(ContainElement("-isohybrid-gpt-basdat"))
			Expect(args).ToNot(ContainElement("-efi-boot-part"))
			Expect(args).ToNot(ContainElement("-append_partition"))
		})
	})
})

var _ = Describe("validating the standard installer option", func() {
	It("accepts a standard ISO for ISO output", func() {
		opts := validTestOptions()
		opts.OutputType = "iso"
		opts.StandardISO = filepath.Join(tTempDir(), "standard.iso")
		Expect(os.WriteFile(opts.StandardISO, []byte("iso"), 0o644)).To(Succeed())
		Expect(opts.validate()).To(Succeed())
	})

	It("rejects a standard ISO for any other output", func() {
		opts := validTestOptions()
		opts.StandardISO = filepath.Join(tTempDir(), "standard.iso")
		Expect(os.WriteFile(opts.StandardISO, []byte("iso"), 0o644)).To(Succeed())
		Expect(opts.validate()).To(MatchError("standard-iso is only supported for iso artifacts"))
	})

	It("rejects a standard ISO that does not exist", func() {
		opts := validTestOptions()
		opts.OutputType = "iso"
		opts.StandardISO = filepath.Join(tTempDir(), "missing.iso")
		Expect(opts.validate()).To(MatchError(ContainSubstring("standard ISO does not exist")))
	})
})
