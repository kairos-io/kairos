package uki

import (
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("upgrade signers", func() {
	const (
		fpA = "aa11aa11aa11aa11aa11aa11aa11aa11aa11aa11aa11aa11aa11aa11aa11aa11"
		fpB = "bb22bb22bb22bb22bb22bb22bb22bb22bb22bb22bb22bb22bb22bb22bb22bb22"
	)

	var rootfs string
	signersPath := func() string { return filepath.Join(rootfs, "etc", "kairos", "upgrade-signers") }

	BeforeEach(func() {
		rootfs = GinkgoT().TempDir()
	})

	It("writes a header and the normalized fingerprints", func() {
		Expect(writeUpgradeSigners(rootfs, []string{fpA, fpB})).To(Succeed())
		data, err := os.ReadFile(signersPath())
		Expect(err).ToNot(HaveOccurred())
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		Expect(lines).To(HaveLen(3))
		Expect(lines[0]).To(HavePrefix("#"))
		Expect(lines[1:]).To(Equal([]string{fpA, fpB}))
	})

	It("writes the file with mode 0644", func() {
		Expect(writeUpgradeSigners(rootfs, []string{fpA})).To(Succeed())
		st, err := os.Stat(signersPath())
		Expect(err).ToNot(HaveOccurred())
		Expect(st.Mode().Perm()).To(Equal(os.FileMode(0o644)))
	})

	It("writes nothing and creates no directory for an empty list", func() {
		Expect(writeUpgradeSigners(rootfs, nil)).To(Succeed())
		_, err := os.Stat(filepath.Join(rootfs, "etc"))
		Expect(os.IsNotExist(err)).To(BeTrue())
	})

	It("collapses duplicates written in different forms and keeps first-seen order", func() {
		colon := "BB:22:BB:22:BB:22:BB:22:BB:22:BB:22:BB:22:BB:22:BB:22:BB:22:BB:22:BB:22:BB:22:BB:22:BB:22:BB:22"
		Expect(writeUpgradeSigners(rootfs, []string{fpB, strings.ToUpper(fpA), colon, fpA})).To(Succeed())
		data, err := os.ReadFile(signersPath())
		Expect(err).ToNot(HaveOccurred())
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		Expect(lines[1:]).To(Equal([]string{fpB, fpA}))
	})

	It("replaces a file that came from the overlay", func() {
		Expect(os.MkdirAll(filepath.Dir(signersPath()), 0o755)).To(Succeed())
		Expect(os.WriteFile(signersPath(), []byte(fpB+"\n"), 0o600)).To(Succeed())
		Expect(writeUpgradeSigners(rootfs, []string{fpA})).To(Succeed())
		data, err := os.ReadFile(signersPath())
		Expect(err).ToNot(HaveOccurred())
		Expect(string(data)).To(ContainSubstring(fpA))
		Expect(string(data)).ToNot(ContainSubstring(fpB))
		st, err := os.Stat(signersPath())
		Expect(err).ToNot(HaveOccurred())
		Expect(st.Mode().Perm()).To(Equal(os.FileMode(0o644)))
	})

	Describe("checking the list that ends up in the rootfs", func() {
		It("passes when there is no list", func() {
			Expect(checkUpgradeSigners(rootfs)).To(Succeed())
		})

		It("passes for a valid list", func() {
			Expect(os.MkdirAll(filepath.Dir(signersPath()), 0o755)).To(Succeed())
			Expect(os.WriteFile(signersPath(), []byte("# c\n"+fpA+"\n"), 0o644)).To(Succeed())
			Expect(checkUpgradeSigners(rootfs)).To(Succeed())
		})

		It("fails for a malformed list and names the file and line", func() {
			Expect(os.MkdirAll(filepath.Dir(signersPath()), 0o755)).To(Succeed())
			Expect(os.WriteFile(signersPath(), []byte(fpA+"\nnot-a-fingerprint\n"), 0o644)).To(Succeed())
			err := checkUpgradeSigners(rootfs)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("upgrade-signers line 2"))
		})
	})

	Describe("symlinks in the rootfs", func() {
		var outside string

		BeforeEach(func() {
			outside = GinkgoT().TempDir()
		})

		It("does not follow an absolute symlink at etc/kairos out of the rootfs", func() {
			Expect(os.MkdirAll(filepath.Join(rootfs, "etc"), 0o755)).To(Succeed())
			Expect(os.Symlink(outside, filepath.Join(rootfs, "etc", "kairos"))).To(Succeed())
			// The build either fails or writes inside the root; it never writes outside.
			_ = writeUpgradeSigners(rootfs, []string{fpA})
			entries, err := os.ReadDir(outside)
			Expect(err).ToNot(HaveOccurred())
			Expect(entries).To(BeEmpty())
		})

		It("replaces a symlink at the list path with a regular file and leaves its target alone", func() {
			target := filepath.Join(outside, "shadow")
			Expect(os.WriteFile(target, []byte("root:x\n"), 0o600)).To(Succeed())
			Expect(os.MkdirAll(filepath.Dir(signersPath()), 0o755)).To(Succeed())
			Expect(os.Symlink(target, signersPath())).To(Succeed())

			Expect(writeUpgradeSigners(rootfs, []string{fpA})).To(Succeed())

			data, err := os.ReadFile(target)
			Expect(err).ToNot(HaveOccurred())
			Expect(string(data)).To(Equal("root:x\n"))
			st, err := os.Stat(target)
			Expect(err).ToNot(HaveOccurred())
			Expect(st.Mode().Perm()).To(Equal(os.FileMode(0o600)))
			lst, err := os.Lstat(signersPath())
			Expect(err).ToNot(HaveOccurred())
			Expect(lst.Mode().IsRegular()).To(BeTrue())
			list, err := os.ReadFile(signersPath())
			Expect(err).ToNot(HaveOccurred())
			Expect(string(list)).To(ContainSubstring(fpA))
		})

		It("follows a relative symlink at etc that stays inside the rootfs", func() {
			Expect(os.MkdirAll(filepath.Join(rootfs, "usr", "etc"), 0o755)).To(Succeed())
			Expect(os.Symlink("usr/etc", filepath.Join(rootfs, "etc"))).To(Succeed())

			Expect(writeUpgradeSigners(rootfs, []string{fpA})).To(Succeed())

			data, err := os.ReadFile(filepath.Join(rootfs, "usr", "etc", "kairos", "upgrade-signers"))
			Expect(err).ToNot(HaveOccurred())
			Expect(string(data)).To(ContainSubstring(fpA))
		})
	})

	Describe("option validation", func() {
		base := func() Options {
			dir := GinkgoT().TempDir()
			for _, f := range []string{"sb.key", "sb.pem", "tpm.key"} {
				Expect(os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o600)).To(Succeed())
			}
			return Options{
				Source:           "dir:x",
				SBKey:            filepath.Join(dir, "sb.key"),
				SBCert:           filepath.Join(dir, "sb.pem"),
				TPMPCRPrivateKey: filepath.Join(dir, "tpm.key"),
			}
		}

		It("rejects a bad fingerprint and names the flag", func() {
			o := base()
			o.UpgradeSigners = []string{"not-a-fingerprint"}
			err := o.validate()
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("--upgrade-signer"))
		})

		It("accepts fingerprints with surrounding whitespace", func() {
			o := base()
			o.UpgradeSigners = []string{" " + fpA + "\n"}
			Expect(o.validate()).To(Succeed())
		})
	})
})
