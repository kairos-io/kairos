package config

import (
	"os"
	"path/filepath"

	"github.com/kairos-io/kairos/v4/agent/pkg/constants"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("staleUpgradeStagingMiB", func() {
	var efi string

	BeforeEach(func() {
		efi = GinkgoT().TempDir()
	})

	It("is zero when there is no staging directory", func() {
		Expect(staleUpgradeStagingMiB(efi)).To(BeZero())
	})

	It("counts the files an earlier upgrade left, rounded up to whole MiB", func() {
		dir := filepath.Join(efi, constants.UkiUpgradeStagingDir, "EFI", "Kairos")
		Expect(os.MkdirAll(dir, 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "norole.efi"), make([]byte, 3<<20+1), 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "norole.conf"), []byte("x"), 0o644)).To(Succeed())

		Expect(staleUpgradeStagingMiB(efi)).To(BeNumerically("==", 4))
	})

	It("does not count files outside the staging directory", func() {
		Expect(os.WriteFile(filepath.Join(efi, "active.efi"), make([]byte, 5<<20), 0o644)).To(Succeed())

		Expect(staleUpgradeStagingMiB(efi)).To(BeZero())
	})
})
