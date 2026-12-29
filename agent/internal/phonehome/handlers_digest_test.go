package phonehome

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("phonehome.require_digest", func() {
	digest := "sha256:" + strings.Repeat("ab", 32)

	DescribeTable("which upgrade sources count as named by digest",
		func(source string, accepted bool) {
			err := checkPinnedByDigest(source)
			if accepted {
				Expect(err).ToNot(HaveOccurred())
			} else {
				Expect(err).To(HaveOccurred())
			}
		},
		Entry("an oci: image by digest", "oci:quay.io/example/os@"+digest, true),
		Entry("a bare image by digest", "quay.io/example/os@"+digest, true),
		Entry("a tag and a digest, on a registry with a port", "oci:registry.example:5000/os:v1@"+digest, true),
		Entry("a docker: image by digest", "docker:quay.io/example/os@"+digest, true),
		Entry("an oci: image by tag", "oci:quay.io/example/os:v1", false),
		Entry("a bare image with no tag", "quay.io/example/os", false),
		Entry("a digest that is too short", "oci:quay.io/example/os@sha256:abcd", false),
		Entry("an artifact", "artifact:artifact-123", false),
		Entry("a directory", "dir:/run/os", false),
		Entry("an OCI archive", "ocifile:/run/os.tar", false),
		Entry("a file", "file:/run/os.img", false),
		Entry("no source", "", false),
	)

	Describe("in the default command handler", func() {
		var rec *commandRecorder
		var restoreExec, restoreReboot func()

		BeforeEach(func() {
			rec = &commandRecorder{}
			restoreExec = withRecordedCommands(rec.record)
			restoreReboot = withRebootScheduler(func() {})
		})
		AfterEach(func() {
			restoreExec()
			restoreReboot()
		})

		handler := func(requireDigest bool) CommandHandler {
			return DefaultCommandHandler("http://server.invalid", func() string { return "" },
				func(string) bool { return true }, nil, nil, &Config{RequireDigest: requireDigest})
		}

		It("refuses an upgrade by tag without running it", func() {
			_, err := handler(true)(CommandData{ID: "u1", Command: commandUpgrade,
				Args: map[string]string{argSource: "oci:quay.io/example/os:v1"}})

			Expect(err).To(HaveOccurred())
			Expect(rec.calls).To(BeEmpty())
		})

		It("refuses a recovery upgrade by tag without running it", func() {
			_, err := handler(true)(CommandData{ID: "u2", Command: commandUpgradeRecovery,
				Args: map[string]string{argSource: "oci:quay.io/example/os:v1"}})

			Expect(err).To(HaveOccurred())
			Expect(rec.calls).To(BeEmpty())
		})

		It("runs an upgrade by digest", func() {
			_, err := handler(true)(CommandData{ID: "u3", Command: commandUpgrade,
				Args: map[string]string{argSource: "oci:quay.io/example/os@" + digest}})

			Expect(err).ToNot(HaveOccurred())
			Expect(rec.calls).To(Equal([][]string{{"kairos-agent", "upgrade", "--source", "oci:quay.io/example/os@" + digest}}))
		})

		It("runs an upgrade by tag when it is not set", func() {
			_, err := handler(false)(CommandData{ID: "u4", Command: commandUpgrade,
				Args: map[string]string{argSource: "oci:quay.io/example/os:v1"}})

			Expect(err).ToNot(HaveOccurred())
			Expect(rec.calls).To(HaveLen(1))
		})
	})
})
