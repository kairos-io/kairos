package uki

import (
	"bytes"
	"crypto/x509"
	"os"
	"path/filepath"

	"github.com/foxboron/go-uefi/efi/attributes"
	"github.com/kairos-io/kairos/v4/internal/testartifacts"
	"github.com/kairos-io/kairos/v4/sdk/signatures"
	sdkConfig "github.com/kairos-io/kairos/v4/sdk/types/config"
	sdkLogger "github.com/kairos-io/kairos/v4/sdk/types/logger"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/twpayne/go-vfs/v5"
	"github.com/twpayne/go-vfs/v5/vfst"
)

var _ = Describe("requireUpgradeSigner", func() {
	const (
		bootedEfi = "/efi/EFI/Kairos/active.efi"
		noroleEfi = "/efi/EFI/Kairos/norole.efi"
	)

	var (
		fs      vfs.FS
		cleanup func()
		cfg     *sdkConfig.Config
		logBuf  *bytes.Buffer
		keyA    *testartifacts.KeyPair
		keyB    *testartifacts.KeyPair
		unsign  []byte
	)

	writeDB := func(keys ...*testartifacts.KeyPair) {
		certs := make([]*x509.Certificate, 0, len(keys))
		for _, k := range keys {
			certs = append(certs, k.Cert)
		}
		data, err := testartifacts.CertDBVar(certs...)
		Expect(err).ToNot(HaveOccurred())
		Expect(fs.WriteFile(filepath.Join("/sys/firmware/efi/efivars", testartifacts.SignatureDBVarName("db")), data, os.ModePerm)).To(Succeed())
	}

	writeEfi := func(path string, keys ...*testartifacts.KeyPair) {
		signed, err := testartifacts.SignPEMulti(unsign, keys...)
		Expect(err).ToNot(HaveOccurred())
		Expect(fs.WriteFile(path, signed, os.ModePerm)).To(Succeed())
	}

	writeList := func(content string) {
		Expect(fs.WriteFile(signatures.UpgradeSignersFile, []byte(content), os.ModePerm)).To(Succeed())
	}

	BeforeEach(func() {
		var err error
		fs, cleanup, err = vfst.NewTestFS(map[string]interface{}{})
		Expect(err).ToNot(HaveOccurred())
		Expect(vfs.MkdirAll(fs, "/sys/firmware/efi/efivars", 0o755)).To(Succeed())
		Expect(vfs.MkdirAll(fs, "/efi/EFI/Kairos", 0o755)).To(Succeed())
		Expect(vfs.MkdirAll(fs, "/etc/kairos", 0o755)).To(Succeed())

		fake, err := fs.RawPath("/sys/firmware/efi/efivars")
		Expect(err).ToNot(HaveOccurred())
		orig := attributes.Efivars
		attributes.Efivars = fake
		DeferCleanup(func() { attributes.Efivars = orig })

		keyA, err = testartifacts.NewKeyPair("upgrade signer A")
		Expect(err).ToNot(HaveOccurred())
		keyB, err = testartifacts.NewKeyPair("upgrade signer B")
		Expect(err).ToNot(HaveOccurred())
		unsign = testartifacts.MinimalPE(testartifacts.PEOptions{})

		logBuf = &bytes.Buffer{}
		cfg = &sdkConfig.Config{Fs: fs, Logger: sdkLogger.NewBufferLogger(logBuf)}
	})

	AfterEach(func() { cleanup() })

	It("accepts the signer of the booted image with no list", func() {
		writeDB(keyA)
		writeEfi(bootedEfi, keyA)
		writeEfi(noroleEfi, keyA)
		Expect(requireUpgradeSigner(cfg, bootedEfi, noroleEfi)).To(Succeed())
	})

	It("refuses an unlisted different signer and names both subjects and the list file", func() {
		writeDB(keyA, keyB)
		writeEfi(bootedEfi, keyA)
		writeEfi(noroleEfi, keyB)
		err := requireUpgradeSigner(cfg, bootedEfi, noroleEfi)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("upgrade signer A"))
		Expect(err.Error()).To(ContainSubstring("upgrade signer B"))
		Expect(err.Error()).To(ContainSubstring(signatures.UpgradeSignersFile))
	})

	It("accepts a different signer whose fingerprint is listed on the fs of the images", func() {
		writeDB(keyA, keyB)
		writeEfi(bootedEfi, keyA)
		writeEfi(noroleEfi, keyB)
		writeList("# successor\n" + signatures.Fingerprint(keyB.Cert) + "\n")
		Expect(requireUpgradeSigner(cfg, bootedEfi, noroleEfi)).To(Succeed())
	})

	It("logs that the booted signer accepted the upgrade", func() {
		writeDB(keyA)
		writeEfi(bootedEfi, keyA)
		writeEfi(noroleEfi, keyA)
		Expect(requireUpgradeSigner(cfg, bootedEfi, noroleEfi)).To(Succeed())
		out := logBuf.String()
		Expect(out).To(ContainSubstring("signed by the booted signer"))
		Expect(out).To(ContainSubstring("upgrade signer A"))
		Expect(out).To(ContainSubstring(signatures.Fingerprint(keyA.Cert)))
	})

	It("logs the list path when a listed signer accepted the upgrade", func() {
		writeDB(keyA, keyB)
		writeEfi(bootedEfi, keyA)
		writeEfi(noroleEfi, keyB)
		writeList(signatures.Fingerprint(keyB.Cert) + "\n")
		Expect(requireUpgradeSigner(cfg, bootedEfi, noroleEfi)).To(Succeed())
		out := logBuf.String()
		Expect(out).To(ContainSubstring("listed in " + signatures.UpgradeSignersFile))
		Expect(out).To(ContainSubstring("upgrade signer B"))
		Expect(out).To(ContainSubstring(signatures.Fingerprint(keyB.Cert)))
	})

	It("refuses when the list names a different fingerprint", func() {
		other, err := testartifacts.NewKeyPair("upgrade signer C")
		Expect(err).ToNot(HaveOccurred())
		writeDB(keyA, keyB)
		writeEfi(bootedEfi, keyA)
		writeEfi(noroleEfi, keyB)
		writeList(signatures.Fingerprint(other.Cert) + "\n")
		err = requireUpgradeSigner(cfg, bootedEfi, noroleEfi)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("refusing to upgrade"))
		Expect(err.Error()).To(ContainSubstring("upgrade signer A"))
		Expect(err.Error()).To(ContainSubstring("upgrade signer B"))
		Expect(err.Error()).To(ContainSubstring(signatures.UpgradeSignersFile))
	})

	It("refuses a listed signer that is not in db", func() {
		writeDB(keyA)
		writeEfi(bootedEfi, keyA)
		writeEfi(noroleEfi, keyB)
		writeList(signatures.Fingerprint(keyB.Cert) + "\n")
		err := requireUpgradeSigner(cfg, bootedEfi, noroleEfi)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("cannot identify the signer of " + noroleEfi))
	})

	It("accepts a new image signed by one of the two keys of the booted image", func() {
		writeDB(keyA, keyB)
		writeEfi(bootedEfi, keyA, keyB)
		writeEfi(noroleEfi, keyB)
		Expect(requireUpgradeSigner(cfg, bootedEfi, noroleEfi)).To(Succeed())
	})

	It("refuses a malformed list line with the file and line in the error and leaves the images unmodified", func() {
		writeDB(keyA, keyB)
		writeEfi(bootedEfi, keyA)
		writeEfi(noroleEfi, keyB)
		before, err := fs.ReadFile(noroleEfi)
		Expect(err).ToNot(HaveOccurred())
		writeList(signatures.Fingerprint(keyB.Cert) + "\nnot-a-fingerprint\n")
		err = requireUpgradeSigner(cfg, bootedEfi, noroleEfi)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring(signatures.UpgradeSignersFile))
		Expect(err.Error()).To(ContainSubstring("line 2"))
		after, err := fs.ReadFile(noroleEfi)
		Expect(err).ToNot(HaveOccurred())
		Expect(after).To(Equal(before))
	})
	It("accepts booted A+B with new A", func() {
		writeDB(keyA, keyB)
		writeEfi(bootedEfi, keyA, keyB)
		writeEfi(noroleEfi, keyA)
		Expect(requireUpgradeSigner(cfg, bootedEfi, noroleEfi)).To(Succeed())
	})

	It("accepts booted A with new A+B", func() {
		writeDB(keyA, keyB)
		writeEfi(bootedEfi, keyA)
		writeEfi(noroleEfi, keyA, keyB)
		Expect(requireUpgradeSigner(cfg, bootedEfi, noroleEfi)).To(Succeed())
	})

	It("accepts booted A with new B+A", func() {
		writeDB(keyA, keyB)
		writeEfi(bootedEfi, keyA)
		writeEfi(noroleEfi, keyB, keyA)
		Expect(requireUpgradeSigner(cfg, bootedEfi, noroleEfi)).To(Succeed())
	})

	It("refuses booted A with new B+C when only B is in db and nothing is listed", func() {
		keyC, err := testartifacts.NewKeyPair("upgrade signer C")
		Expect(err).ToNot(HaveOccurred())
		writeDB(keyA, keyB)
		writeEfi(bootedEfi, keyA)
		writeEfi(noroleEfi, keyB, keyC)
		err = requireUpgradeSigner(cfg, bootedEfi, noroleEfi)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("refusing to upgrade"))
		Expect(err.Error()).To(ContainSubstring("upgrade signer A"))
		Expect(err.Error()).To(ContainSubstring("upgrade signer B"))
		Expect(err.Error()).To(ContainSubstring(signatures.UpgradeSignersFile))
	})

	Context("under Kubernetes with the node's root at HOST_DIR", func() {
		BeforeEach(func() {
			GinkgoT().Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")
			GinkgoT().Setenv("HOST_DIR", "/host")
			Expect(vfs.MkdirAll(fs, "/host/etc/kairos", 0o755)).To(Succeed())
			writeDB(keyA, keyB)
			writeEfi(bootedEfi, keyA)
			writeEfi(noroleEfi, keyB)
		})

		It("honours a list under the host dir", func() {
			Expect(fs.WriteFile("/host"+signatures.UpgradeSignersFile, []byte(signatures.Fingerprint(keyB.Cert)+"\n"), os.ModePerm)).To(Succeed())
			Expect(requireUpgradeSigner(cfg, bootedEfi, noroleEfi)).To(Succeed())
		})

		It("ignores the list of the image being installed at the plain /etc", func() {
			writeList(signatures.Fingerprint(keyB.Cert) + "\n")
			err := requireUpgradeSigner(cfg, bootedEfi, noroleEfi)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("refusing to upgrade"))
			Expect(err.Error()).To(ContainSubstring("upgrade signer B"))
			Expect(err.Error()).To(ContainSubstring(signatures.UpgradeSignersFile))
		})
	})
})
