package uki

import (
	"errors"
	"os"
	"strings"

	"github.com/kairos-io/kairos/v4/agent/pkg/constants"
	fsutils "github.com/kairos-io/kairos/v4/agent/pkg/utils/fs"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/twpayne/go-vfs/v5"
	"github.com/twpayne/go-vfs/v5/vfst"
)

// failingRenameFS fails every rename for which fail returns true.
type failingRenameFS struct {
	vfs.FS
	fail func(oldpath, newpath string) bool
}

func (f failingRenameFS) Rename(oldpath, newpath string) error {
	if f.fail(oldpath, newpath) {
		return errors.New("input/output error")
	}
	return f.FS.Rename(oldpath, newpath)
}

// failingStatFS fails Stat of one path with an error other than "not found".
type failingStatFS struct {
	vfs.FS
	path string
}

func (f failingStatFS) Stat(name string) (os.FileInfo, error) {
	if name == f.path {
		return nil, errors.New("input/output error")
	}
	return f.FS.Stat(name)
}

// recordingCreateFS records the path of every file created through it.
type recordingCreateFS struct {
	vfs.FS
	created *[]string
}

func (r recordingCreateFS) Create(name string) (*os.File, error) {
	*r.created = append(*r.created, name)
	return r.FS.Create(name)
}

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

	Describe("when the promotion fails and restoring a replaced file fails too", func() {
		var failing failingRenameFS

		BeforeEach(func() {
			failing = failingRenameFS{FS: fs, fail: func(oldpath, newpath string) bool {
				// the artifact cannot be moved in, and the loader cannot be moved back
				return strings.HasSuffix(newpath, "/EFI/Kairos/norole.efi") ||
					(strings.HasPrefix(oldpath, "/efi/"+constants.UkiUpgradeBackupDir) && strings.HasSuffix(newpath, "BOOTX64.EFI"))
			}}
		})

		It("keeps the backup of the file it could not restore", func() {
			err := promoteStaged(failing, "/efi/"+constants.UkiUpgradeStagingDir, "/efi")
			Expect(err).To(HaveOccurred())

			backup, readErr := fs.ReadFile("/efi/" + constants.UkiUpgradeBackupDir + "/EFI/BOOT/BOOTX64.EFI")
			Expect(readErr).ToNot(HaveOccurred())
			Expect(string(backup)).To(Equal("old loader"))
		})

		It("names the backup directory in the error", func() {
			err := promoteStaged(failing, "/efi/"+constants.UkiUpgradeStagingDir, "/efi")
			Expect(err).To(MatchError(ContainSubstring("/efi/" + constants.UkiUpgradeBackupDir)))
		})

		It("leaves a boot loader at its path", func() {
			Expect(promoteStaged(failing, "/efi/"+constants.UkiUpgradeStagingDir, "/efi")).ToNot(Succeed())

			exists, err := fsutils.Exists(fs, "/efi/EFI/BOOT/BOOTX64.EFI")
			Expect(err).ToNot(HaveOccurred())
			Expect(exists).To(BeTrue())
		})

		It("removes the kept backup when the next promotion starts", func() {
			Expect(promoteStaged(failing, "/efi/"+constants.UkiUpgradeStagingDir, "/efi")).ToNot(Succeed())
			Expect(fs.RemoveAll("/efi/EFI/Kairos")).To(Succeed())
			Expect(fsutils.MkdirAll(fs, "/efi/"+constants.UkiUpgradeStagingDir+"/EFI/Kairos", constants.DirPerm)).To(Succeed())
			Expect(fs.WriteFile("/efi/"+constants.UkiUpgradeStagingDir+"/EFI/Kairos/norole.efi", []byte("newer uki"), os.ModePerm)).To(Succeed())

			Expect(promoteStaged(fs, "/efi/"+constants.UkiUpgradeStagingDir, "/efi")).To(Succeed())

			exists, err := fsutils.Exists(fs, "/efi/"+constants.UkiUpgradeBackupDir)
			Expect(err).ToNot(HaveOccurred())
			Expect(exists).To(BeFalse())
		})
	})

	Describe("when an earlier upgrade left a norole artifact on the partition", func() {
		BeforeEach(func() {
			Expect(fsutils.MkdirAll(fs, "/efi/EFI/Kairos", constants.DirPerm)).To(Succeed())
			Expect(fs.WriteFile("/efi/EFI/Kairos/norole.efi", []byte("left behind"), os.ModePerm)).To(Succeed())
		})

		It("replaces it without copying it to the backup", func() {
			var created []string
			recording := recordingCreateFS{FS: fs, created: &created}

			Expect(promoteStaged(recording, "/efi/"+constants.UkiUpgradeStagingDir, "/efi")).To(Succeed())

			uki, err := fs.ReadFile("/efi/EFI/Kairos/norole.efi")
			Expect(err).ToNot(HaveOccurred())
			Expect(string(uki)).To(Equal("new uki"))
			// the boot loader is still copied
			Expect(created).To(ContainElement(HaveSuffix("/EFI/BOOT/BOOTX64.EFI")))
			Expect(created).ToNot(ContainElement(ContainSubstring("norole")))
		})

		It("does not bring the leftover back when the promotion fails", func() {
			failing := failingRenameFS{FS: fs, fail: func(oldpath, newpath string) bool {
				return strings.HasSuffix(newpath, "/EFI/Kairos/norole.efi")
			}}

			Expect(promoteStaged(failing, "/efi/"+constants.UkiUpgradeStagingDir, "/efi")).ToNot(Succeed())

			loader, err := fs.ReadFile("/efi/EFI/BOOT/BOOTX64.EFI")
			Expect(err).ToNot(HaveOccurred())
			Expect(string(loader)).To(Equal("old loader"))
		})
	})

	It("never leaves a path without a file while it replaces it", func() {
		var missing []string
		watching := failingRenameFS{FS: fs, fail: func(oldpath, newpath string) bool {
			if _, err := fs.Stat(newpath); err != nil && strings.HasSuffix(newpath, "BOOTX64.EFI") {
				missing = append(missing, newpath)
			}
			return false
		}}

		Expect(promoteStaged(watching, "/efi/"+constants.UkiUpgradeStagingDir, "/efi")).To(Succeed())

		Expect(missing).To(BeEmpty())
	})

	It("does not overwrite a file it could not check", func() {
		unreadable := failingStatFS{FS: fs, path: "/efi/EFI/BOOT/BOOTX64.EFI"}

		Expect(promoteStaged(unreadable, "/efi/"+constants.UkiUpgradeStagingDir, "/efi")).ToNot(Succeed())

		loader, err := fs.ReadFile("/efi/EFI/BOOT/BOOTX64.EFI")
		Expect(err).ToNot(HaveOccurred())
		Expect(string(loader)).To(Equal("old loader"))
	})

	It("refuses before it changes anything when a destination is a directory", func() {
		Expect(fsutils.MkdirAll(fs, "/efi/EFI/Kairos/norole.efi", constants.DirPerm)).To(Succeed())

		Expect(promoteStaged(fs, "/efi/"+constants.UkiUpgradeStagingDir, "/efi")).ToNot(Succeed())

		loader, err := fs.ReadFile("/efi/EFI/BOOT/BOOTX64.EFI")
		Expect(err).ToNot(HaveOccurred())
		Expect(string(loader)).To(Equal("old loader"))
	})
})
