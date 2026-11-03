package secureboot

import (
	"crypto/rsa"
	"crypto/x509"
	"os"
	"path/filepath"

	efiutil "github.com/foxboron/go-uefi/efi/util"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("GenerateKeySet key type", func() {
	It("creates RSA 2048 keys signed with SHA-256 whatever openssl.cnf says", func() {
		// A host openssl.cnf with other defaults must not change the keys.
		conf := filepath.Join(GinkgoT().TempDir(), "openssl.cnf")
		Expect(os.WriteFile(conf, []byte("[ req ]\ndefault_bits = 3072\ndefault_md = sha512\ndistinguished_name = dn\n[ dn ]\n"), 0o644)).To(Succeed())
		GinkgoT().Setenv("OPENSSL_CONF", conf)

		out := GinkgoT().TempDir()
		l := nullLogger()
		Expect(GenerateKeySet(Options{
			Name:               "auroraboot-test",
			OutputDir:          out,
			SkipMicrosoftCerts: true,
			Logger:             &l,
		})).To(Succeed())

		for _, kt := range []string{"PK", "KEK", "db"} {
			keyBytes, err := os.ReadFile(filepath.Join(out, kt+".key"))
			Expect(err).ToNot(HaveOccurred())
			key, err := efiutil.ReadKey(keyBytes)
			Expect(err).ToNot(HaveOccurred(), "%s.key", kt)
			Expect(key.N.BitLen()).To(Equal(2048), "%s.key size", kt)

			pemBytes, err := os.ReadFile(filepath.Join(out, kt+".pem"))
			Expect(err).ToNot(HaveOccurred())
			cert, err := efiutil.ReadCert(pemBytes)
			Expect(err).ToNot(HaveOccurred(), "%s.pem", kt)
			Expect(cert.PublicKeyAlgorithm).To(Equal(x509.RSA), "%s.pem key type", kt)
			Expect(cert.PublicKey.(*rsa.PublicKey).N.BitLen()).To(Equal(2048), "%s.pem key size", kt)
			Expect(cert.SignatureAlgorithm).To(Equal(x509.SHA256WithRSA), "%s.pem signature", kt)
		}
	})
})
