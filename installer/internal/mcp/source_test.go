package mcp

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	sdkLogger "github.com/kairos-io/kairos/v4/sdk/types/logger"
)

const bootedSource = "docker:quay.io/kairos/fedora:40-core-amd64-generic-v3.6.0"

var _ = Describe("the install source", func() {
	var installer *fakeInstaller

	BeforeEach(func() {
		installer = &fakeInstaller{agentBin: "/usr/bin/kairos-agent"}
	})

	// The boot pins the image with `kairos-installer --source`, and the TUI and
	// the web UI both install it. An install driven over MCP has to install the
	// same one, or the machine comes up on a different image than the console
	// would have given it, with nothing reporting that it happened.
	It("is the one the boot pinned when the caller names none", func() {
		session, _ := testServer(func(s *Server) {
			s.source = bootedSource
			s.installer = installer
		})

		res := call(session, ToolInstall, installInput{Device: "/dev/sda", Confirm: true})
		Expect(res.IsError).To(BeFalse(), "the install was refused: %s", resultText(res))

		// Layer one: the argument handed to kairos-agent, which becomes --source.
		Expect(installer.source).To(Equal(bootedSource), "the source the agent was run with")

		// Layer two: the cloud-config written to disk, checked separately
		// because either one alone would install the wrong image if the other
		// were right.
		Expect(installer.config).To(ContainSubstring("source: " + bootedSource))

		// And it is reported back, so the caller can see what it installed.
		out := decodeOutput[installOutput](res)
		Expect(out.CloudConfig).To(ContainSubstring(bootedSource))
	})

	// The schema says an explicit source is "passed through to kairos-agent", so
	// the fallback must not take it over.
	It("is the caller's when the caller names one", func() {
		const asked = "oci://my.registry/images/kairos:custom"

		session, _ := testServer(func(s *Server) {
			s.source = bootedSource
			s.installer = installer
		})

		res := call(session, ToolInstall, installInput{Device: "/dev/sda", Confirm: true, Source: asked})
		Expect(res.IsError).To(BeFalse(), "the install was refused: %s", resultText(res))

		Expect(installer.source).To(Equal(asked), "the source the agent was run with")
		Expect(installer.config).ToNot(ContainSubstring(bootedSource))
		Expect(installer.config).To(ContainSubstring("source: " + asked))
	})

	// A boot that pinned nothing must keep pinning nothing. Writing an empty
	// source in would override the one kairos-agent resolves for itself, which
	// turns a working install into a broken one.
	It("is left out when neither the boot nor the caller named one", func() {
		session, _ := testServer(func(s *Server) { s.installer = installer })

		res := call(session, ToolInstall, installInput{Device: "/dev/sda", Confirm: true})
		Expect(res.IsError).To(BeFalse(), "the install was refused: %s", resultText(res))

		Expect(installer.source).To(BeEmpty())
		Expect(installer.config).ToNot(ContainSubstring("source:"))
	})

	// An agent decides what to pass by reading get_install_options first, so
	// the default it will get has to be visible there rather than only in prose.
	It("is reported by get_install_options as the default when the boot pinned one", func() {
		session, _ := testServer(func(s *Server) { s.source = bootedSource })

		res := call(session, ToolInstallOptions, installOptionsInput{})
		Expect(res.IsError).To(BeFalse(), "get_install_options failed: %s", resultText(res))

		Expect(decodeOutput[installOptionsOutput](res).DefaultSource).To(Equal(bootedSource))
	})

	It("is reported by get_install_options as empty when the boot pinned none", func() {
		session, _ := testServer(nil)

		res := call(session, ToolInstallOptions, installOptionsInput{})
		Expect(res.IsError).To(BeFalse(), "get_install_options failed: %s", resultText(res))

		Expect(decodeOutput[installOptionsOutput](res).DefaultSource).To(BeEmpty())
	})

	// The wiring the bug was in: main hands a source to Handler, and it has to
	// reach the Server the tools run against.
	It("is carried by New onto the server", func() {
		log := sdkLogger.NewKairosLogger("test", "fatal", true)

		Expect(New(log, bootedSource).source).To(Equal(bootedSource))
		Expect(New(log, "").source).To(BeEmpty(), "New should not invent a source from none")
	})
})
