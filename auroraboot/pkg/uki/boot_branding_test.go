package uki

import (
	"os"
	"path/filepath"

	"github.com/kairos-io/kairos/auroraboot/pkg/constants"
	"github.com/kairos-io/kairos/v4/sdk/types/logger"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the boot title of build-uki", func() {
	rootfsWith := func(release string) string {
		root := GinkgoT().TempDir()
		Expect(os.MkdirAll(filepath.Join(root, "etc"), 0o755)).To(Succeed())
		if release != "" {
			Expect(os.WriteFile(filepath.Join(root, "etc", "kairos-release"), []byte(release), 0o644)).To(Succeed())
		}
		return root
	}

	Describe("resolveBootBranding", func() {
		It("takes --boot-branding over the image", func() {
			Expect(resolveBootBranding("Flag", rootfsWith("KAIROS_BOOT_NAME=Image\n"))).To(Equal("Flag"))
		})
		It("takes the image's KAIROS_BOOT_NAME when the flag is empty", func() {
			Expect(resolveBootBranding("", rootfsWith("KAIROS_BOOT_NAME=Image\n"))).To(Equal("Image"))
		})
		It("takes the image's GRUB_ENTRY_NAME when the flag is empty", func() {
			Expect(resolveBootBranding("", rootfsWith("GRUB_ENTRY_NAME=\"Old\"\n"))).To(Equal("Old"))
		})
		It("gives Kairos when neither the flag nor the image names it", func() {
			Expect(resolveBootBranding("", rootfsWith("KAIROS_FLAVOR=hadron\n"))).To(Equal("Kairos"))
		})
	})

	// Each kind of entry takes the title from the one resolved name.
	Describe("every entry", func() {
		titles := func(branding string) map[string]string {
			l := logger.KairosLogger{}
			out := map[string]string{}
			for _, e := range getUkiCmdline(constants.UkiCmdline, "", branding, []string{"extra=1"}, false) {
				if e.FileName == constants.ArtifactBaseName {
					out["default"] = e.Title
				} else {
					out["extra-cmdline"] = e.Title
				}
			}
			single := getUkiSingleCmdlines(constants.UkiCmdline, branding, []string{"Debug: a=b", "c=d"}, l)
			out["single-efi-cmdline with title"] = single[0].Title
			out["single-efi-cmdline without title"] = single[1].Title
			return out
		}

		It("carries the image's name", func() {
			branding := resolveBootBranding("", rootfsWith("KAIROS_BOOT_NAME=MyOS\n"))
			Expect(titles(branding)).To(Equal(map[string]string{
				"default":                          "MyOS",
				"extra-cmdline":                    "MyOS",
				"single-efi-cmdline with title":    "MyOS (Debug)",
				"single-efi-cmdline without title": "MyOS",
			}))
			Expect(standardEntryConf(branding, "grubx64.efi")).To(HavePrefix("title MyOS (standard install, no Trusted Boot)\n"))
		})

		It("carries Kairos when nothing names it", func() {
			branding := resolveBootBranding("", rootfsWith(""))
			Expect(titles(branding)).To(Equal(map[string]string{
				"default":                          "Kairos",
				"extra-cmdline":                    "Kairos",
				"single-efi-cmdline with title":    "Kairos (Debug)",
				"single-efi-cmdline without title": "Kairos",
			}))
			Expect(standardEntryConf(branding, "grubx64.efi")).To(HavePrefix("title Kairos (standard"))
		})

		It("carries --boot-branding over the image's name", func() {
			branding := resolveBootBranding("Flag", rootfsWith("KAIROS_BOOT_NAME=MyOS\n"))
			Expect(titles(branding)["default"]).To(Equal("Flag"))
			Expect(standardEntryConf(branding, "grubx64.efi")).To(HavePrefix("title Flag (standard"))
		})
	})
})
