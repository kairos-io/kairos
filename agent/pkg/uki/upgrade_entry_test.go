package uki

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"

	"github.com/foxboron/go-uefi/efi/attributes"
	agentConfig "github.com/kairos-io/kairos/v4/agent/pkg/config"
	v1 "github.com/kairos-io/kairos/v4/agent/pkg/implementations/spec"
	v1mock "github.com/kairos-io/kairos/v4/agent/tests/mocks"
	"github.com/kairos-io/kairos/v4/internal/testartifacts"
	sdkConfig "github.com/kairos-io/kairos/v4/sdk/types/config"
	sdkImages "github.com/kairos-io/kairos/v4/sdk/types/images"
	sdkLogger "github.com/kairos-io/kairos/v4/sdk/types/logger"
	sdkPartitions "github.com/kairos-io/kairos/v4/sdk/types/partitions"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/twpayne/go-vfs/v5"
)

// These specs run on the OS filesystem under a temporary directory. The specs
// in upgrade_test.go cover the same upgrade on a virtual one.
var _ = Describe("Uki recovery and single entry upgrade", func() {
	var (
		efiDir   string
		trusted  *testartifacts.KeyPair
		upgrader *UpgradeAction
		spec     *v1.UpgradeUkiSpec
		extract  *v1mock.FakeImageExtractor
	)

	const (
		installedEfi  = "installed recovery"
		installedConf = "title kairos (recovery)\nefi /EFI/kairos/recovery.efi\n"
	)

	// sourceSignedBy makes the extractor unpack an image whose artifact is
	// signed by key.
	sourceSignedBy := func(key *testartifacts.KeyPair) {
		signed, err := testartifacts.SignPE(testartifacts.MinimalPE(testartifacts.PEOptions{}), key)
		Expect(err).ToNot(HaveOccurred())
		extract.SideEffect = func(_, destination, _ string) error {
			if err := os.MkdirAll(filepath.Join(destination, "EFI", "kairos"), 0o755); err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Join(destination, "loader", "entries"), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(destination, "EFI", "kairos", UnassignedArtifactRole+".efi"), signed, 0o644); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(destination, "loader", "entries", UnassignedArtifactRole+".conf"),
				[]byte("title kairos\nefi /EFI/kairos/norole.efi\n"), 0o644)
		}
	}

	installed := func(rel string) string {
		content, err := os.ReadFile(filepath.Join(efiDir, rel))
		Expect(err).ToNot(HaveOccurred())
		return string(content)
	}

	BeforeEach(func() {
		root := GinkgoT().TempDir()
		efiDir = filepath.Join(root, "efi")
		Expect(os.MkdirAll(filepath.Join(efiDir, "EFI", "kairos"), 0o755)).To(Succeed())
		Expect(os.MkdirAll(filepath.Join(efiDir, "loader", "entries"), 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(efiDir, "EFI", "kairos", "recovery.efi"), []byte(installedEfi), 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(efiDir, "loader", "entries", "recovery.conf"), []byte(installedConf), 0o644)).To(Succeed())

		// The machine's db holds the trusted certificate only.
		var err error
		trusted, err = testartifacts.NewKeyPair("trusted signer")
		Expect(err).ToNot(HaveOccurred())
		db, err := testartifacts.CertDBVar(trusted.Cert)
		Expect(err).ToNot(HaveOccurred())
		efivars := filepath.Join(root, "efivars")
		Expect(os.MkdirAll(efivars, 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(efivars, testartifacts.SignatureDBVarName("db")), db, 0o644)).To(Succeed())
		oldEfivars := attributes.Efivars
		attributes.Efivars = efivars
		DeferCleanup(func() { attributes.Efivars = oldEfivars })

		// Whether the signer matches the booted entry has its own coverage.
		origSigner := requireSameSignerAsBootedFn
		requireSameSignerAsBootedFn = func(*sdkConfig.Config, string) error { return nil }
		DeferCleanup(func() { requireSameSignerAsBootedFn = origSigner })

		logger := sdkLogger.NewBufferLogger(&bytes.Buffer{})
		extract = v1mock.NewFakeImageExtractor(logger)
		cfg := agentConfig.NewConfig(
			agentConfig.WithFs(vfs.OSFS),
			agentConfig.WithLogger(logger),
			agentConfig.WithImageExtractor(extract),
		)
		spec = &v1.UpgradeUkiSpec{
			Active:       sdkImages.Image{Source: sdkImages.NewDockerSrc("example.com/os:latest")},
			EfiPartition: &sdkPartitions.Partition{MountPoint: efiDir},
		}
		upgrader = NewUpgradeAction(cfg, spec)
		upgrader.efiDir = efiDir
	})

	for name, install := range map[string]func() error{
		"recovery":     func() error { return upgrader.installRecovery() },
		"single entry": func() error { return upgrader.installEntry("recovery") },
	} {
		install := install

		Describe("for the "+name+" flavor", func() {
			It("installs an image signed by a key in the db", func() {
				sourceSignedBy(trusted)

				Expect(install()).To(Succeed())

				Expect(installed("EFI/kairos/recovery.efi")).ToNot(Equal(installedEfi))
			})

			It("refuses an image signed by a key that is not in the db and keeps the installed entry", func() {
				untrusted, err := testartifacts.NewKeyPair("untrusted signer")
				Expect(err).ToNot(HaveOccurred())
				sourceSignedBy(untrusted)

				err = install()

				Expect(err).To(HaveOccurred())
				Expect(installed("EFI/kairos/recovery.efi")).To(Equal(installedEfi))
				Expect(installed("loader/entries/recovery.conf")).To(Equal(installedConf))
			})

			It("refuses an image that was not signed by the key that signed the running system", func() {
				sourceSignedBy(trusted)
				requireSameSignerAsBootedFn = func(*sdkConfig.Config, string) error {
					return errors.New("refusing to upgrade: signed by another key")
				}

				err := install()

				Expect(err).To(MatchError(ContainSubstring("refusing to upgrade")))
				Expect(installed("EFI/kairos/recovery.efi")).To(Equal(installedEfi))
				Expect(installed("loader/entries/recovery.conf")).To(Equal(installedConf))
			})
		})
	}
})
