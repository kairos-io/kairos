package auroraboot_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/kairos-io/kairos/auroraboot/internal/builder/auroraboot"
	"github.com/kairos-io/kairos/auroraboot/pkg/builder"
	"github.com/kairos-io/kairos/auroraboot/pkg/schema"
	"github.com/kairos-io/kairos/auroraboot/pkg/uki"
)

var _ = Describe("standard installer in the Trusted Boot ISO", func() {
	var (
		mu           sync.Mutex
		kairosified  []builder.BuildOptions
		deployedDirs []string
		ukiOpts      uki.Options
		standardSeen bool
	)

	BeforeEach(func() {
		kairosified, deployedDirs, ukiOpts, standardSeen = nil, nil, uki.Options{}, false
	})

	build := func(id string) *auroraboot.Builder {
		baseDir := GinkgoT().TempDir()
		deploy := func(_ context.Context, config schema.Config, _ schema.ReleaseArtifact, dir string, _ io.Writer) error {
			mu.Lock()
			deployedDirs = append(deployedDirs, dir)
			mu.Unlock()
			// The deployer of the standard installer writes the GRUB ISO.
			if !config.DisableISOboot {
				return os.WriteFile(filepath.Join(dir, "kairos-standard.iso"), []byte("iso"), 0o644)
			}
			return nil
		}
		kairosify := func(_ context.Context, image string, opts builder.BuildOptions, _ string, _ io.Writer) (string, error) {
			mu.Lock()
			kairosified = append(kairosified, opts)
			mu.Unlock()
			return image + "-kairosified", nil
		}
		b := auroraboot.New(baseDir, deploy, nil).WithKairosifyFunc(kairosify).WithUKIBuildFunc(func(o uki.Options) error {
			mu.Lock()
			defer mu.Unlock()
			ukiOpts = o
			_, err := os.Stat(o.StandardISO)
			standardSeen = err == nil
			return os.WriteFile(filepath.Join(o.OutputDir, "kairos.iso"), []byte("uki"), 0o644)
		})
		DeferCleanup(func() { Expect(b.Shutdown(context.Background())).To(Succeed()) })
		_, err := b.Build(context.Background(), builder.BuildOptions{
			ID:        id,
			BaseImage: "quay.io/kairos/ubuntu:latest",
			Outputs: builder.OutputOptions{
				ISO:               true,
				TrustedBoot:       true,
				StandardInstaller: true,
			},
			Signing: builder.SigningOptions{
				UKISecureBootKey:  "/keys/db.key",
				UKISecureBootCert: "/keys/db.pem",
				UKITPMPCRKey:      "/keys/tpm.pem",
			},
		})
		Expect(err).NotTo(HaveOccurred())
		return b
	}

	It("derives the standard installer without Trusted Boot and hands its ISO to the UKI build", func() {
		b := build("hybrid")
		var status *builder.BuildStatus
		Eventually(func() string {
			status, _ = b.Status(context.Background(), "hybrid")
			return status.Phase
		}, 5*time.Second, 10*time.Millisecond).Should(Equal(builder.BuildReady), func() string { return status.Message })

		mu.Lock()
		defer mu.Unlock()
		By("deriving the standard image from the base, without kairos-init -t")
		Expect(kairosified).To(HaveLen(1))
		Expect(kairosified[0].TrustedBoot).To(BeFalse())
		Expect(kairosified[0].Outputs.TrustedBoot).To(BeFalse())
		Expect(kairosified[0].ID).To(Equal("hybrid-standard"))

		By("building the standard ISO in its own directory")
		Expect(deployedDirs).To(HaveLen(2))
		standardDir := deployedDirs[1]
		Expect(filepath.Base(standardDir)).To(Equal("standard-installer"))

		By("passing that ISO to the UKI build while it still exists")
		Expect(ukiOpts.StandardISO).To(Equal(filepath.Join(standardDir, "kairos-standard.iso")))
		Expect(standardSeen).To(BeTrue())

		By("listing only the combined ISO as an artifact")
		Expect(status.Artifacts).To(HaveLen(1))
		Expect(filepath.Base(status.Artifacts[0])).To(Equal("kairos.iso"))
		Expect(standardDir).ToNot(BeADirectory())
	})
})
