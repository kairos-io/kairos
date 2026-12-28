package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	sdkLogger "github.com/kairos-io/kairos/v4/sdk/types/logger"

	"github.com/kairos-io/kairos/v4/installer/internal/webui"
)

// testLogger keeps the MCP server's own output out of the test log. The sdk
// logger otherwise writes to journald or /var/log/kairos, neither of which a
// test should depend on being writable.
func testLogger() sdkLogger.KairosLogger {
	return sdkLogger.NewBufferLogger(&bytes.Buffer{})
}

// connectMCP opens a real MCP client session against the handler built from
// opts, served on a real listener.
func connectMCP(opts webui.Options) *mcp.ClientSession {
	opts.Logger = slog.New(slog.NewJSONHandler(io.Discard, nil))

	srv := httptest.NewServer(webui.NewHandler(opts))
	DeferCleanup(srv.Close)

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v1"}, nil)
	session, err := client.Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: srv.URL + webui.MCPPath}, nil)
	Expect(err).ToNot(HaveOccurred(), "connecting to MCP on the web UI's address")
	DeferCleanup(session.Close)

	return session
}

var _ = Describe("installer main", func() {
	var origLogPath string

	BeforeEach(func() {
		origLogPath = webUILogPath
		webUILogPath = filepath.Join(GinkgoT().TempDir(), "webui.log")
		DeferCleanup(func() { webUILogPath = origLogPath })
	})

	// The web UI shares a process with the TUI, and echo's default handler
	// writes JSON to stdout, which would land on top of the alt screen. So the
	// logger the TUI path hands echo has to go to a file, and when it cannot,
	// to nowhere, never back to stdout.
	Describe("webUILogger", func() {
		It("writes to its file", func() {
			webUILogPath = filepath.Join(GinkgoT().TempDir(), "logs", "webui.log")

			webUILogger().Info("hello from echo")

			content, err := os.ReadFile(webUILogPath)
			Expect(err).ToNot(HaveOccurred())
			Expect(string(content)).To(ContainSubstring("hello from echo"))
		})

		It("discards when its file is unwritable", func() {
			blocker := filepath.Join(GinkgoT().TempDir(), "notadir")
			Expect(os.WriteFile(blocker, nil, 0600)).To(Succeed())
			// MkdirAll cannot create a directory under a regular file, so both
			// the mkdir and the open fail and the logger has to fall back.
			webUILogPath = filepath.Join(blocker, "webui.log")

			// The only assertion available is that this does not panic and does
			// not write the file; anything reaching stdout would corrupt the TUI.
			Expect(func() { webUILogger().Info("hello from echo") }).ToNot(Panic())

			_, err := os.Stat(webUILogPath)
			Expect(err).To(HaveOccurred(), "expected no log file at %s", webUILogPath)
		})
	})

	// The installer forwards --source to kairos-agent, and the web UI is one of
	// its two frontends. A --no-tui boot pointed at a private registry has to
	// install from it, so the flag cannot stop at the TUI.
	It("carries the install source in both modes", func() {
		Expect(noTUIWebUIOptions("oci://foo:bar", testLogger()).Source).To(Equal("oci://foo:bar"),
			"--no-tui dropped the source")
		Expect(tuiWebUIOptions("oci://foo:bar", nil, testLogger()).Source).To(Equal("oci://foo:bar"),
			"the TUI's web UI dropped the source")
	})

	// The two modes differ only in where echo logs: to stdout when nothing owns
	// the terminal, to a file when the TUI does.
	It("sets the web UI logger only for the TUI mode", func() {
		Expect(noTUIWebUIOptions("", testLogger()).Logger).To(BeNil(),
			"--no-tui should leave echo on stdout, so it reaches the journal")
		Expect(tuiWebUIOptions("", nil, testLogger()).Logger).ToNot(BeNil(),
			"the TUI mode must keep echo off stdout")
	})

	// `q` on any TUI page returns from p.Run() and the deferred cancel() stops
	// echo, so main has to hold the server up while the browser has an install
	// running. Nothing re-execs the installer on an interactive boot.
	It("hands the TUI's web UI the activity handle", func() {
		activity := &webui.Activity{}
		Expect(tuiWebUIOptions("", activity, testLogger()).Activity).To(BeIdenticalTo(activity),
			"the TUI's web UI cannot report a browser-driven install back to main")
		// --no-tui has no terminal UI to quit, so there is nothing to wait for.
		Expect(noTUIWebUIOptions("", testLogger()).Activity).To(BeNil(),
			"--no-tui should not need an activity handle")
	})

	// The MCP endpoint is a route on the web UI's server now, so the only thing
	// main still decides about it is whether to hand the server a handler at
	// all. Both modes must, because a boot with only the HTTP installer up is
	// precisely the boot an agent has to drive, and that is the case that
	// regressed before.
	It("carries the MCP endpoint in both modes", func() {
		Expect(noTUIWebUIOptions("", testLogger()).MCP).ToNot(BeNil(),
			"--no-tui served the web UI without MCP, so nothing can drive that boot")
		Expect(tuiWebUIOptions("", nil, testLogger()).MCP).ToNot(BeNil(),
			"the interactive installer served the web UI without MCP")
	})

	// An agent reaching the installer has to find the endpoint on the web UI's
	// address, which is the whole point of mounting it there. This goes through
	// a real listener and a real MCP client rather than asserting on a struct
	// field.
	It("answers MCP on the web UI's own listener", func() {
		session := connectMCP(noTUIWebUIOptions("", testLogger()))

		tools, err := session.ListTools(context.Background(), nil)
		Expect(err).ToNot(HaveOccurred(), "listing tools")
		Expect(tools.Tools).ToNot(BeEmpty(), "the endpoint answered but advertised no tools")
	})

	// The source is a property of the boot, not of the frontend, so the MCP
	// endpoint both modes hand the web UI has to carry the one main was started
	// with. This drives a real MCP client against a real listener and reads the
	// answer back, because the bug it covers was main handing the handler no
	// source at all while the struct field next to it carried one.
	DescribeTable("MCP carries the install source",
		func(build func(source string) webui.Options) {
			const booted = "docker:quay.io/kairos/fedora:40-core-amd64-generic-v3.6.0"

			session := connectMCP(build(booted))

			res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_install_options"})
			Expect(err).ToNot(HaveOccurred(), "calling get_install_options")

			b, err := json.Marshal(res.StructuredContent)
			Expect(err).ToNot(HaveOccurred(), "re-encoding the tool output")
			var out struct {
				DefaultSource string `json:"default_source"`
			}
			Expect(json.Unmarshal(b, &out)).To(Succeed(), "decoding the tool output")

			Expect(out.DefaultSource).To(Equal(booted),
				"an agent-driven install would pull a different image than the TUI")
		},
		Entry("--no-tui", func(source string) webui.Options {
			return noTUIWebUIOptions(source, testLogger())
		}),
		Entry("interactive", func(source string) webui.Options {
			return tuiWebUIOptions(source, nil, testLogger())
		}),
	)
})
