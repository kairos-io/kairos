package uki

import (
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("lockUpgrade", func() {
	var path string

	BeforeEach(func() {
		path = filepath.Join(GinkgoT().TempDir(), "upgrade.lock")
	})

	It("refuses a second upgrade while the first holds the lock", func() {
		release, err := lockUpgrade(path)
		Expect(err).ToNot(HaveOccurred())
		defer release()

		_, err = lockUpgrade(path)

		Expect(err).To(MatchError(ContainSubstring("another upgrade is running")))
	})

	It("lets the next upgrade in once the first has released the lock", func() {
		release, err := lockUpgrade(path)
		Expect(err).ToNot(HaveOccurred())
		Expect(release()).To(Succeed())

		release, err = lockUpgrade(path)

		Expect(err).ToNot(HaveOccurred())
		Expect(release()).To(Succeed())
	})

	It("fails when the lock file cannot be created", func() {
		_, err := lockUpgrade(filepath.Join(path, "no-such-dir", "upgrade.lock"))

		Expect(err).To(HaveOccurred())
	})
})
