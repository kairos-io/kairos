package signatures

import (
	"bytes"
	"crypto/sha256"
	"debug/pe"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/foxboron/go-uefi/authenticode"
	"github.com/foxboron/go-uefi/efi/attributes"
	"github.com/kairos-io/kairos/v4/internal/testartifacts"
	sdkTypes "github.com/kairos-io/kairos/v4/sdk/types/fs"
	sdkLogger "github.com/kairos-io/kairos/v4/sdk/types/logger"
	fsUtils "github.com/kairos-io/kairos/v4/sdk/utils/fs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/twpayne/go-vfs/v4/vfst"
)

func TestSuite(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Signatures Test Suite")
}

// The fixtures are generated per spec with testartifacts: one unsigned PE, the
// same PE signed by a generated key, db variables with and without that key's
// certificate, and dbx variables with and without the PE's hash.

var _ = Describe("Uki utils", Label("uki", "utils"), func() {
	var fs sdkTypes.KairosFS
	var logger sdkLogger.KairosLogger
	var memLog *bytes.Buffer
	var cleanup func()
	var signer, other *testartifacts.KeyPair
	var dbVar, dbWrongVar, dbxVar, dbxWrongVar []byte

	writeVar := func(name string, data []byte) {
		Expect(fs.WriteFile(filepath.Join("/sys/firmware/efi/efivars", testartifacts.SignatureDBVarName(name)), data, os.ModePerm)).To(Succeed())
	}

	BeforeEach(func() {
		var err error
		fs, cleanup, err = vfst.NewTestFS(map[string]interface{}{})
		Expect(err).Should(BeNil())
		// create fs with proper setup
		err = fsUtils.MkdirAll(fs, "/sys/firmware/efi/efivars", os.ModeDir|os.ModePerm)
		Expect(err).ToNot(HaveOccurred())
		memLog = &bytes.Buffer{}
		logger = sdkLogger.NewBufferLogger(memLog)
		// Override the Efivars location to point to our fake ones
		// so the go-uefi lib looks in there
		fakeEfivars, err := fs.RawPath("/sys/firmware/efi/efivars")
		Expect(err).ToNot(HaveOccurred())
		attributes.Efivars = fakeEfivars

		signer, err = testartifacts.NewKeyPair("signatures test signer")
		Expect(err).ToNot(HaveOccurred())
		other, err = testartifacts.NewKeyPair("signatures test unrelated")
		Expect(err).ToNot(HaveOccurred())

		unsigned := testartifacts.MinimalPE(testartifacts.PEOptions{})
		signed, err := testartifacts.SignPE(unsigned, signer)
		Expect(err).ToNot(HaveOccurred())
		Expect(fs.WriteFile("/efitest.efi", unsigned, os.ModePerm)).To(Succeed())
		Expect(fs.WriteFile("/efitest.signed.efi", signed, os.ModePerm)).To(Succeed())

		dbVar, err = testartifacts.CertDBVar(signer.Cert, other.Cert)
		Expect(err).ToNot(HaveOccurred())
		dbWrongVar, err = testartifacts.CertDBVar(other.Cert)
		Expect(err).ToNot(HaveOccurred())
		hash, err := testartifacts.PEHash(unsigned)
		Expect(err).ToNot(HaveOccurred())
		dbxVar, err = testartifacts.HashDBVar(hash)
		Expect(err).ToNot(HaveOccurred())
		unrelated := sha256.Sum256([]byte("unrelated"))
		dbxWrongVar, err = testartifacts.HashDBVar(unrelated[:])
		Expect(err).ToNot(HaveOccurred())
	})
	AfterEach(func() {
		cleanup()
	})
	It("Fails if it cant find the file to check", func() {
		err := CheckArtifactSignatureIsValid(fs, "/notexists.efi", logger)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("does not exist"))
	})

	It("Fails if the file is empty", func() {
		// File needs to not be empty for the parser to try to parse it
		err := fs.WriteFile("/nonefi.file", []byte(""), os.ModePerm)
		Expect(err).ToNot(HaveOccurred())
		err = CheckArtifactSignatureIsValid(fs, "/nonefi.file", logger)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("has zero size"))
	})

	It("Fails if the file is not a valid efi file", func() {
		// File needs to not be empty for the parser to try to parse it
		err := fs.WriteFile("/nonefi.file", []byte("asdkljhfjklahsdfjk,hbasdfjkhas"), os.ModePerm)
		Expect(err).ToNot(HaveOccurred())
		err = CheckArtifactSignatureIsValid(fs, "/nonefi.file", logger)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("not a PE file"))
	})

	It("Fails if the file to check has no signatures", func() {
		writeVar("db", dbVar)
		err := CheckArtifactSignatureIsValid(fs, "/efitest.efi", logger)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("no signatures in the file"))
	})

	It("fails when signature doesn't match the db", func() {
		writeVar("db", dbWrongVar)
		err := CheckArtifactSignatureIsValid(fs, "/efitest.signed.efi", logger)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("could not find a signature in EFIVars DB that matches the artifact"))
	})

	Context("when the artifact was modified after signing", func() {
		var tampered []byte

		BeforeEach(func() {
			signed, err := fs.ReadFile("/efitest.signed.efi")
			Expect(err).ToNot(HaveOccurred())
			tampered = append([]byte{}, signed...)
			// 0x200 is the raw data of .text in MinimalPE
			for i := 0x200; i < 0x210; i++ {
				tampered[i] ^= 0xff
			}
			Expect(tampered).ToNot(Equal(signed))
			Expect(fs.WriteFile("/efitest.tampered.efi", tampered, os.ModePerm)).To(Succeed())
			writeVar("db", dbVar)
		})

		It("CheckArtifactSignatureIsValid rejects it", func() {
			err := CheckArtifactSignatureIsValid(fs, "/efitest.tampered.efi", logger)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("could not find a signature in EFIVars DB that matches the artifact"))
		})

		It("VerifyingDBCerts rejects it", func() {
			certs, err := VerifyingDBCerts(fs, "/efitest.tampered.efi")
			Expect(err).To(HaveOccurred())
			Expect(certs).To(BeNil())
		})
	})

	Context("VerifyingDBCerts", func() {
		var signedAB, signedBA []byte

		BeforeEach(func() {
			unsigned := testartifacts.MinimalPE(testartifacts.PEOptions{})
			var err error
			signedAB, err = testartifacts.SignPEMulti(unsigned, signer, other)
			Expect(err).ToNot(HaveOccurred())
			signedBA, err = testartifacts.SignPEMulti(unsigned, other, signer)
			Expect(err).ToNot(HaveOccurred())
			Expect(fs.WriteFile("/efitest.ab.efi", signedAB, os.ModePerm)).To(Succeed())
			Expect(fs.WriteFile("/efitest.ba.efi", signedBA, os.ModePerm)).To(Succeed())
		})

		It("returns the certificate of a file signed by one key", func() {
			writeVar("db", dbVar)
			certs, err := VerifyingDBCerts(fs, "/efitest.signed.efi")
			Expect(err).ToNot(HaveOccurred())
			Expect(certs).To(HaveLen(1))
			Expect(certs[0].Raw).To(Equal(signer.Cert.Raw))
		})

		It("returns both certificates in the order of the signatures", func() {
			writeVar("db", dbVar)
			certs, err := VerifyingDBCerts(fs, "/efitest.ab.efi")
			Expect(err).ToNot(HaveOccurred())
			Expect(certs).To(HaveLen(2))
			Expect(certs[0].Raw).To(Equal(signer.Cert.Raw))
			Expect(certs[1].Raw).To(Equal(other.Cert.Raw))
		})

		It("follows the signature order when it is reversed", func() {
			writeVar("db", dbVar)
			certs, err := VerifyingDBCerts(fs, "/efitest.ba.efi")
			Expect(err).ToNot(HaveOccurred())
			Expect(certs).To(HaveLen(2))
			Expect(certs[0].Raw).To(Equal(other.Cert.Raw))
			Expect(certs[1].Raw).To(Equal(signer.Cert.Raw))
		})

		It("returns only the certificates that are in db", func() {
			writeVar("db", dbWrongVar)
			certs, err := VerifyingDBCerts(fs, "/efitest.ab.efi")
			Expect(err).ToNot(HaveOccurred())
			Expect(certs).To(HaveLen(1))
			Expect(certs[0].Raw).To(Equal(other.Cert.Raw))
		})

		It("yields exactly two certificate table entries from SignPEMulti", func() {
			bin, err := authenticode.Parse(bytes.NewReader(signedAB))
			Expect(err).ToNot(HaveOccurred())
			sigs, err := bin.Signatures()
			Expect(err).ToNot(HaveOccurred())
			Expect(sigs).To(HaveLen(2))
		})

		It("fails without falling back when a later signature does not parse", func() {
			writeVar("db", dbVar)
			corrupted := bytes.Clone(signedAB)
			bin, err := authenticode.Parse(bytes.NewReader(corrupted))
			Expect(err).ToNot(HaveOccurred())
			sigs, err := bin.Signatures()
			Expect(err).ToNot(HaveOccurred())
			Expect(sigs).To(HaveLen(2))
			// The certificate table starts at the security data directory entry.
			pf, err := pe.NewFile(bytes.NewReader(corrupted))
			Expect(err).ToNot(HaveOccurred())
			dd := pf.OptionalHeader.(*pe.OptionalHeader64).DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_SECURITY]
			table := corrupted[dd.VirtualAddress : dd.VirtualAddress+dd.Size]
			firstLen := (binary.LittleEndian.Uint32(table[:4]) + 7) &^ 7
			// Entry header is 8 bytes; the PKCS7 DER starts right after it.
			secondBody := table[firstLen+8:]
			Expect(secondBody[0]).To(Equal(byte(0x30)))
			for i := 0; i < 16; i++ {
				secondBody[i] = 0xff
			}
			Expect(fs.WriteFile("/efitest.corrupt.efi", corrupted, os.ModePerm)).To(Succeed())

			certs, err := VerifyingDBCerts(fs, "/efitest.corrupt.efi")
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("parse PKCS7"))
			Expect(certs).To(BeNil())
		})

		It("fails when no signer is in db", func() {
			onlyOther, err := testartifacts.NewKeyPair("signatures test third")
			Expect(err).ToNot(HaveOccurred())
			dbThird, err := testartifacts.CertDBVar(onlyOther.Cert)
			Expect(err).ToNot(HaveOccurred())
			writeVar("db", dbThird)
			certs, err := VerifyingDBCerts(fs, "/efitest.signed.efi")
			Expect(err).To(HaveOccurred())
			Expect(certs).To(BeNil())
		})
	})

	It("matches the DB", func() {
		writeVar("db", dbVar)
		err := CheckArtifactSignatureIsValid(fs, "/efitest.signed.efi", logger)
		Expect(err).ToNot(HaveOccurred())
	})

	It("doesn't fail when it matches the DB and not DBX", func() {
		writeVar("db", dbVar)
		writeVar("dbx", dbxWrongVar)
		err := CheckArtifactSignatureIsValid(fs, "/efitest.signed.efi", logger)
		Expect(err).ToNot(HaveOccurred())
	})

	It("Fails if signature is in DBX, even if its also on DB", func() {
		writeVar("db", dbVar)
		writeVar("dbx", dbxVar)
		err := CheckArtifactSignatureIsValid(fs, "/efitest.signed.efi", logger)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("hash appears on DBX"))
	})

})
