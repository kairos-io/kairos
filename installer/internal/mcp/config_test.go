package mcp

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("EnabledFromConfig", func() {
	// There is no other off-switch on a real boot: kairos-agent execs the
	// installer with a fixed argument list, so an operator only ever reaches
	// this through the config. The key an operator writes has to be the key
	// that is read, so this goes through a real agent.yaml rather than the
	// struct.
	DescribeTable("reads an agent config file",
		func(body string, want bool) {
			path := filepath.Join(GinkgoT().TempDir(), "agent.yaml")
			Expect(os.WriteFile(path, []byte(body), 0o644)).To(Succeed())

			Expect(EnabledFromConfig(path)).To(Equal(want), "for:\n%s", body)
		},
		Entry("disable", "mcp:\n  disable: true\n", false),
		Entry("disable written as false", "mcp:\n  disable: false\n", true),
		Entry("an mcp block that says nothing", "mcp: {}\n", true),
		// The whole point of sharing the web UI's listener: an operator who
		// turned the unauthenticated network installer off has turned this off
		// too, because there is no server left to hang the route on. So this
		// resolving to "enabled" is correct and costs that machine nothing.
		Entry("a config about something else entirely", "webui:\n  disable: true\n", true),
	)

	// An unbranded live image has no agent.yaml at all, which is the normal
	// case and must not be read as "do not serve".
	It("stays enabled when there is no config file at all", func() {
		missing := filepath.Join(GinkgoT().TempDir(), "there-is-no-agent.yaml")

		Expect(EnabledFromConfig(missing)).To(BeTrue(),
			"a missing agent.yaml switched MCP off, so an unbranded image loses it")
	})
})
