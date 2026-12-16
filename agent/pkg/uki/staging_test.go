package uki

import (
	"os"

	"github.com/kairos-io/kairos/v4/agent/pkg/constants"
	fsutils "github.com/kairos-io/kairos/v4/agent/pkg/utils/fs"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/twpayne/go-vfs/v5"
	"github.com/twpayne/go-vfs/v5/vfst"
)

var _ = Describe("promoteStaged", func() {
	var fs vfs.FS
	var cleanup func()

	BeforeEach(func() {
		var err error
		fs, cleanup, err = vfst.NewTestFS(map[string]interface{}{})
		Expect(err).ToNot(HaveOccurred())
		Expect(fsutils.MkdirAll(fs, "/efi/EFI/BOOT", constants.DirPerm)).To(Succeed())
		Expect(fs.WriteFile("/efi/EFI/BOOT/BOOTX64.EFI", []byte("old loader"), os.ModePerm)).To(Succeed())
		Expect(fsutils.MkdirAll(fs, "/efi/"+constants.UkiUpgradeStagingDir+"/EFI/BOOT", constants.DirPerm)).To(Succeed())
		Expect(fsutils.MkdirAll(fs, "/efi/"+constants.UkiUpgradeStagingDir+"/EFI/Kairos", constants.DirPerm)).To(Succeed())
		Expect(fs.WriteFile("/efi/"+constants.UkiUpgradeStagingDir+"/EFI/BOOT/BOOTX64.EFI", []byte("new loader"), os.ModePerm)).To(Succeed())
		Expect(fs.WriteFile("/efi/"+constants.UkiUpgradeStagingDir+"/EFI/Kairos/norole.efi", []byte("new uki"), os.ModePerm)).To(Succeed())
	})

	AfterEach(func() { cleanup() })

	It("replaces files that exist and creates the ones that do not", func() {
		Expect(promoteStaged(fs, "/efi/"+constants.UkiUpgradeStagingDir, "/efi")).To(Succeed())

		loader, err := fs.ReadFile("/efi/EFI/BOOT/BOOTX64.EFI")
		Expect(err).ToNot(HaveOccurred())
		Expect(string(loader)).To(Equal("new loader"))

		uki, err := fs.ReadFile("/efi/EFI/Kairos/norole.efi")
		Expect(err).ToNot(HaveOccurred())
		Expect(string(uki)).To(Equal("new uki"))
	})

	It("removes the staging directory", func() {
		Expect(promoteStaged(fs, "/efi/"+constants.UkiUpgradeStagingDir, "/efi")).To(Succeed())

		exists, err := fsutils.Exists(fs, "/efi/"+constants.UkiUpgradeStagingDir)
		Expect(err).ToNot(HaveOccurred())
		Expect(exists).To(BeFalse())
	})
	Describe("when the promotion fails part way", func() {
		BeforeEach(func() {
			// /efi/EFI/Kairos is a file, so the artifact cannot be placed after
			// the boot loader has been replaced
			Expect(fs.WriteFile("/efi/EFI/Kairos", []byte("in the way"), os.ModePerm)).To(Succeed())
		})

		It("returns the error", func() {
			Expect(promoteStaged(fs, "/efi/"+constants.UkiUpgradeStagingDir, "/efi")).ToNot(Succeed())
		})

		It("puts the files it had replaced back", func() {
			Expect(promoteStaged(fs, "/efi/"+constants.UkiUpgradeStagingDir, "/efi")).ToNot(Succeed())

			loader, err := fs.ReadFile("/efi/EFI/BOOT/BOOTX64.EFI")
			Expect(err).ToNot(HaveOccurred())
			Expect(string(loader)).To(Equal("old loader"))
		})

		It("leaves no backup directory behind", func() {
			Expect(promoteStaged(fs, "/efi/"+constants.UkiUpgradeStagingDir, "/efi")).ToNot(Succeed())

			exists, err := fsutils.Exists(fs, "/efi/"+constants.UkiUpgradeBackupDir)
			Expect(err).ToNot(HaveOccurred())
			Expect(exists).To(BeFalse())
		})
	})

	It("refuses before it changes anything when a destination is a directory", func() {
		Expect(fsutils.MkdirAll(fs, "/efi/EFI/Kairos/norole.efi", constants.DirPerm)).To(Succeed())

		Expect(promoteStaged(fs, "/efi/"+constants.UkiUpgradeStagingDir, "/efi")).ToNot(Succeed())

		loader, err := fs.ReadFile("/efi/EFI/BOOT/BOOTX64.EFI")
		Expect(err).ToNot(HaveOccurred())
		Expect(string(loader)).To(Equal("old loader"))
	})
})
