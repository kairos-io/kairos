package gorm_test

import (
	"context"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	gormstore "github.com/kairos-io/kairos/auroraboot/internal/store/gorm"
	"github.com/kairos-io/kairos/auroraboot/pkg/store"
)

var _ = Describe("Gorm Store RecordAttestation", func() {
	var (
		s   *gormstore.Store
		ctx context.Context
		n   *store.ManagedNode
	)

	attestation := func(hash string) store.NodeAttestation {
		return store.NodeAttestation{
			TPMHash:     hash,
			EKPublicKey: "-----BEGIN PUBLIC KEY-----",
			PCRValues:   map[int]string{7: "aa"},
			AttestedAt:  time.Now(),
		}
	}

	BeforeEach(func() {
		var err error
		s, err = gormstore.New(filepath.Join(GinkgoT().TempDir(), "attest.db"))
		Expect(err).NotTo(HaveOccurred())
		ctx = context.Background()
		n = &store.ManagedNode{MachineID: "m1"}
		Expect(s.Register(ctx, n)).To(Succeed())
	})

	AfterEach(func() {
		Expect(s.Close()).To(Succeed())
	})

	It("binds a node without a TPM", func() {
		recorded, err := s.RecordAttestation(ctx, n.ID, attestation("hash-a"))
		Expect(err).NotTo(HaveOccurred())
		Expect(recorded).To(BeTrue())

		got, err := s.NodeGetByID(ctx, n.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.TPMHash).To(Equal("hash-a"))
		Expect(got.PCRValues).To(Equal(map[int]string{7: "aa"}))
		Expect(got.AttestedAt).NotTo(BeNil())
	})

	It("refreshes the same TPM", func() {
		_, err := s.RecordAttestation(ctx, n.ID, attestation("hash-a"))
		Expect(err).NotTo(HaveOccurred())

		recorded, err := s.RecordAttestation(ctx, n.ID, attestation("hash-a"))
		Expect(err).NotTo(HaveOccurred())
		Expect(recorded).To(BeTrue())
	})

	It("refuses a different TPM", func() {
		_, err := s.RecordAttestation(ctx, n.ID, attestation("hash-a"))
		Expect(err).NotTo(HaveOccurred())

		recorded, err := s.RecordAttestation(ctx, n.ID, attestation("hash-b"))
		Expect(err).NotTo(HaveOccurred())
		Expect(recorded).To(BeFalse())

		got, err := s.NodeGetByID(ctx, n.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.TPMHash).To(Equal("hash-a"))
	})

	It("reports false for an unknown node", func() {
		recorded, err := s.RecordAttestation(ctx, "missing", attestation("hash-a"))
		Expect(err).NotTo(HaveOccurred())
		Expect(recorded).To(BeFalse())
	})
})
