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

var _ = Describe("installedEntryName", func() {
	var fs vfs.FS
	var cleanup func()

	BeforeEach(func() {
		var err error
		fs, cleanup, err = vfst.NewTestFS(map[string]interface{}{})
		Expect(err).ToNot(HaveOccurred())
		Expect(fsutils.MkdirAll(fs, "/efi/EFI/Kairos", constants.DirPerm)).To(Succeed())
		Expect(fs.WriteFile("/efi/EFI/Kairos/testentry.efi", []byte("uki"), os.ModePerm)).To(Succeed())
	})

	AfterEach(func() { cleanup() })

	It("accepts an entry that has an artifact on the partition", func() {
		Expect(installedEntryName(fs, "/efi", "testentry")).To(Equal("testentry"))
	})

	It("refuses an entry with no artifact on the partition", func() {
		_, err := installedEntryName(fs, "/efi", "other")
		Expect(err).To(HaveOccurred())
	})

	It("refuses an empty entry name", func() {
		_, err := installedEntryName(fs, "/efi", "")
		Expect(err).To(HaveOccurred())
	})

	It("refuses a name that points outside the artifact directory", func() {
		Expect(fs.WriteFile("/efi/EFI/outside.efi", []byte("uki"), os.ModePerm)).To(Succeed())
		_, err := installedEntryName(fs, "/efi", "../outside")
		Expect(err).To(HaveOccurred())
	})
})
