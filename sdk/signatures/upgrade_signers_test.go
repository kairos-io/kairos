package signatures

import (
	"crypto/x509"
	"strings"

	"github.com/kairos-io/kairos/v4/internal/testartifacts"
	sdkTypes "github.com/kairos-io/kairos/v4/sdk/types/fs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/twpayne/go-vfs/v4/vfst"
)

var _ = Describe("Upgrade signers", Label("upgrade-signers"), func() {
	var certA, certB, certC *x509.Certificate

	BeforeEach(func() {
		a, err := testartifacts.NewKeyPair("signer a")
		Expect(err).ToNot(HaveOccurred())
		b, err := testartifacts.NewKeyPair("signer b")
		Expect(err).ToNot(HaveOccurred())
		c, err := testartifacts.NewKeyPair("signer c")
		Expect(err).ToNot(HaveOccurred())
		certA, certB, certC = a.Cert, b.Cert, c.Cert
	})

	Describe("NormalizeFingerprint", func() {
		It("lower-cases and strips colons", func() {
			fp := Fingerprint(certA)
			upper := strings.ToUpper(fp)
			var parts []string
			for i := 0; i < len(upper); i += 2 {
				parts = append(parts, upper[i:i+2])
			}
			got, err := NormalizeFingerprint(strings.Join(parts, ":"))
			Expect(err).ToNot(HaveOccurred())
			Expect(got).To(Equal(fp))
		})
		It("rejects the wrong length", func() {
			_, err := NormalizeFingerprint(Fingerprint(certA)[:62])
			Expect(err).To(HaveOccurred())
			_, err = NormalizeFingerprint(Fingerprint(certA) + "00")
			Expect(err).To(HaveOccurred())
			_, err = NormalizeFingerprint("")
			Expect(err).To(HaveOccurred())
		})
		It("rejects non-hex characters", func() {
			_, err := NormalizeFingerprint(strings.Repeat("g", 64))
			Expect(err).To(HaveOccurred())
		})
	})

	Describe("Fingerprint", func() {
		It("is the lower-case hex SHA-256 of the certificate", func() {
			fp := Fingerprint(certA)
			Expect(fp).To(HaveLen(64))
			Expect(fp).To(Equal(strings.ToLower(fp)))
			Expect(Fingerprint(certB)).ToNot(Equal(fp))
		})
	})

	Describe("ReadUpgradeSigners", func() {
		const path = "/etc/kairos/upgrade-signers"
		var fs sdkTypes.KairosFS
		var cleanup func()

		build := func(files map[string]interface{}) {
			var err error
			fs, cleanup, err = vfst.NewTestFS(files)
			Expect(err).ToNot(HaveOccurred())
		}
		AfterEach(func() {
			if cleanup != nil {
				cleanup()
				cleanup = nil
			}
		})

		It("reads fingerprints, ignores comments and blank lines", func() {
			content := "# the rotation key\n\n" + Fingerprint(certA) + "\n   # indented comment\n" + Fingerprint(certB) + "\n"
			build(map[string]interface{}{path: content})
			got, err := ReadUpgradeSigners(fs, path)
			Expect(err).ToNot(HaveOccurred())
			Expect(got).To(Equal([]string{Fingerprint(certA), Fingerprint(certB)}))
		})

		It("accepts upper case, colons, CRLF line endings, trailing spaces and no final newline", func() {
			upper := strings.ToUpper(Fingerprint(certA))
			var parts []string
			for i := 0; i < len(upper); i += 2 {
				parts = append(parts, upper[i:i+2])
			}
			content := strings.Join(parts, ":") + "  \r\n# note\r\n" + Fingerprint(certB) + "\t\r\n" + Fingerprint(certC)
			build(map[string]interface{}{path: content})
			got, err := ReadUpgradeSigners(fs, path)
			Expect(err).ToNot(HaveOccurred())
			Expect(got).To(Equal([]string{Fingerprint(certA), Fingerprint(certB), Fingerprint(certC)}))
		})

		It("collapses duplicates", func() {
			content := Fingerprint(certB) + "\n" + Fingerprint(certA) + "\n" + strings.ToUpper(Fingerprint(certB)) + "\n" + Fingerprint(certA) + "\n"
			build(map[string]interface{}{path: content})
			got, err := ReadUpgradeSigners(fs, path)
			Expect(err).ToNot(HaveOccurred())
			Expect(got).To(Equal([]string{Fingerprint(certB), Fingerprint(certA)}))
		})

		It("returns nothing for a missing file", func() {
			build(map[string]interface{}{"/etc/kairos": &vfst.Dir{Perm: 0o755}})
			got, err := ReadUpgradeSigners(fs, path)
			Expect(err).ToNot(HaveOccurred())
			Expect(got).To(BeNil())
		})

		It("returns nothing for an empty file", func() {
			build(map[string]interface{}{path: ""})
			got, err := ReadUpgradeSigners(fs, path)
			Expect(err).ToNot(HaveOccurred())
			Expect(got).To(BeEmpty())
		})

		It("names the line of an invalid entry", func() {
			content := "# comment\n\nnot-a-fingerprint\n" + Fingerprint(certA) + "\n"
			build(map[string]interface{}{path: content})
			got, err := ReadUpgradeSigners(fs, path)
			Expect(err).To(HaveOccurred())
			Expect(got).To(BeNil())
			Expect(err.Error()).To(ContainSubstring(path))
			Expect(err.Error()).To(ContainSubstring("line 3"))
		})

		It("fails on a directory", func() {
			build(map[string]interface{}{path: &vfst.Dir{Perm: 0o755}})
			got, err := ReadUpgradeSigners(fs, path)
			Expect(err).To(HaveOccurred())
			Expect(got).To(BeNil())
		})
	})

	Describe("SignerPermitted", func() {
		It("permits the same certificate", func() {
			got, ok := SignerPermitted([]*x509.Certificate{certA}, []*x509.Certificate{certA}, nil)
			Expect(ok).To(BeTrue())
			Expect(got).To(Equal(certA))
		})
		It("refuses a different certificate", func() {
			got, ok := SignerPermitted([]*x509.Certificate{certA}, []*x509.Certificate{certB}, nil)
			Expect(ok).To(BeFalse())
			Expect(got).To(BeNil())
		})
		It("permits a different certificate that is in the list", func() {
			got, ok := SignerPermitted([]*x509.Certificate{certA}, []*x509.Certificate{certB}, []string{Fingerprint(certC), Fingerprint(certB)})
			Expect(ok).To(BeTrue())
			Expect(got).To(Equal(certB))
		})
		It("permits a target that matches one of two booted certificates", func() {
			_, ok := SignerPermitted([]*x509.Certificate{certA, certB}, []*x509.Certificate{certB}, nil)
			Expect(ok).To(BeTrue())
		})
		It("permits a target with two certificates when one is listed, in either order", func() {
			allowed := []string{Fingerprint(certC)}
			got, ok := SignerPermitted([]*x509.Certificate{certA}, []*x509.Certificate{certB, certC}, allowed)
			Expect(ok).To(BeTrue())
			Expect(got).To(Equal(certC))
			got, ok = SignerPermitted([]*x509.Certificate{certA}, []*x509.Certificate{certC, certB}, allowed)
			Expect(ok).To(BeTrue())
			Expect(got).To(Equal(certC))
		})
		It("refuses an empty target", func() {
			got, ok := SignerPermitted([]*x509.Certificate{certA}, nil, []string{Fingerprint(certA)})
			Expect(ok).To(BeFalse())
			Expect(got).To(BeNil())
		})
	})
})
