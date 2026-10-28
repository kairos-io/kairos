package auroraboot_test

import (
	"context"
	"io"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/kairos-io/kairos/auroraboot/internal/builder/auroraboot"
	"github.com/kairos-io/kairos/auroraboot/pkg/builder"
	"github.com/kairos-io/kairos/auroraboot/pkg/schema"
	"github.com/kairos-io/kairos/auroraboot/pkg/store"
)

var _ = Describe("AuroraBoot Builder timeout", func() {
	var (
		s       *recStore
		started chan struct{}
	)

	// blockingDeploy signals started, then returns the context error once the build ends.
	blockingDeploy := func(ctx context.Context, _ schema.Config, _ schema.ReleaseArtifact, _ string, _ io.Writer) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}

	newTimedBuilder := func(timeout time.Duration) *auroraboot.Builder {
		b, err := auroraboot.New(GinkgoT().TempDir(), blockingDeploy, s).
			WithKairosifyFunc(noopKairosify).
			WithTimeout(timeout)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = b.Shutdown(context.Background()) })
		return b
	}

	messageOf := func(id string) func() string {
		return func() string {
			r, err := s.GetByID(context.Background(), id)
			if err != nil {
				return ""
			}
			return r.Message
		}
	}

	BeforeEach(func() {
		s = newRecStore()
		started = make(chan struct{})
	})

	It("ends a build that runs past the timeout in Error with the timeout message", func() {
		b := newTimedBuilder(time.Second)

		_, err := b.Build(context.Background(), builder.BuildOptions{
			ID:        "timeout-deploy",
			BaseImage: "quay.io/kairos/hadron:latest",
		})
		Expect(err).NotTo(HaveOccurred())
		Eventually(started, 10*time.Second).Should(BeClosed())

		Eventually(messageOf("timeout-deploy"), 10*time.Second, 100*time.Millisecond).
			Should(Equal("build timed out after 1s"))

		st, err := b.Status(context.Background(), "timeout-deploy")
		Expect(err).NotTo(HaveOccurred())
		Expect(st.Phase).To(Equal(builder.BuildError))
		Expect(st.Message).To(Equal("build timed out after 1s"))

		rec, err := s.GetByID(context.Background(), "timeout-deploy")
		Expect(err).NotTo(HaveOccurred())
		Expect(rec.Phase).To(Equal(store.ArtifactError))
	})

	It("still reports a user cancel as cancelled when a timeout is set", func() {
		b := newTimedBuilder(time.Hour)

		_, err := b.Build(context.Background(), builder.BuildOptions{
			ID:        "timeout-cancel",
			BaseImage: "quay.io/kairos/hadron:latest",
		})
		Expect(err).NotTo(HaveOccurred())
		Eventually(started, 10*time.Second).Should(BeClosed())
		Expect(b.Cancel(context.Background(), "timeout-cancel")).To(Succeed())

		Consistently(messageOf("timeout-cancel"), 2*time.Second, 100*time.Millisecond).Should(Equal("cancelled"))

		st, err := b.Status(context.Background(), "timeout-cancel")
		Expect(err).NotTo(HaveOccurred())
		Expect(st.Phase).To(Equal(builder.BuildError))
		Expect(st.Message).To(Equal("cancelled"))
	})

	It("rejects a timeout that is not a whole number of seconds", func() {
		_, err := auroraboot.New(GinkgoT().TempDir(), noopDeploy, s).WithTimeout(1500 * time.Millisecond)
		Expect(err).To(MatchError(ContainSubstring("whole number of seconds")))
	})
})
