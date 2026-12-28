package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kairos-io/kairos/v4/installer/internal/disks"
	"github.com/kairos-io/kairos/v4/installer/prereqs"
	"github.com/kairos-io/kairos/v4/sdk/agentrun"
	sdkLogger "github.com/kairos-io/kairos/v4/sdk/types/logger"
)

// fakeInstaller records what it was asked to install and replays a scripted
// progress stream instead of repartitioning anything.
type fakeInstaller struct {
	agentBin string
	events   []agentrun.ProgressEvent
	err      error

	calls   int
	cfgPath string
	config  string
	source  string
	finish  string
}

func (f *fakeInstaller) ResolveAgentBin() string { return f.agentBin }

func (f *fakeInstaller) Run(agentBin, cfgPath, source, finishAction string, onEvent func(agentrun.ProgressEvent), _ func(string)) error {
	f.calls++
	f.cfgPath = cfgPath
	f.source = source
	f.finish = finishAction

	// Read the config back off disk: what the agent would actually get.
	if b, err := os.ReadFile(cfgPath); err == nil {
		f.config = string(b)
	}

	for _, ev := range f.events {
		onEvent(ev)
	}

	return f.err
}

func steps(names ...string) []agentrun.ProgressEvent {
	out := make([]agentrun.ProgressEvent, 0, len(names))
	for _, n := range names {
		out = append(out, agentrun.ProgressEvent{Event: agentrun.EventStep, Step: n})
	}
	return out
}

// newFakeServer builds a Server with every outside dependency replaced, so no
// test can reach a real disk.
func newFakeServer(configure func(*Server)) *Server {
	GinkgoHelper()

	s := &Server{
		log: sdkLogger.NewKairosLogger("test", "fatal", true),
		scanDisks: func() ([]disks.Disk, error) {
			return []disks.Disk{
				{Path: "/dev/sda", SizeBytes: 20 << 30, Size: "20.00 GiB", Model: "TESTDISK"},
			}, nil
		},
		gatherChecks:   func(string) ([]prereqs.Check, error) { return nil, nil },
		applyDecisions: func([]prereqs.Decision, string) ([]prereqs.ApplyResult, error) { return nil, nil },
		installer:      &fakeInstaller{agentBin: "/usr/bin/kairos-agent"},
		generateBundle: func() (string, error) { return "/tmp/bundle.tar.gz", nil },
	}

	dir := GinkgoT().TempDir()
	s.writeCloudConfig = func(content string) (string, func(), error) {
		path := filepath.Join(dir, "install.yaml")
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			return "", nil, err
		}
		return path, func() {}, nil
	}

	if configure != nil {
		configure(s)
	}

	return s
}

// testServer wires a fake Server to a client over the in-memory transport, to
// drive it through the real protocol without an HTTP round trip.
func testServer(configure func(*Server)) (*mcp.ClientSession, *Server) {
	GinkgoHelper()

	s := newFakeServer(configure)

	ctx := context.Background()
	clientTransport, serverTransport := mcp.NewInMemoryTransports()

	serverSession, err := s.MCPServer().Connect(ctx, serverTransport, nil)
	Expect(err).ToNot(HaveOccurred(), "connecting the server")
	DeferCleanup(func() { serverSession.Close() })

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v1"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	Expect(err).ToNot(HaveOccurred(), "connecting the client")
	DeferCleanup(func() { session.Close() })

	return session, s
}

func call(session *mcp.ClientSession, name string, args any) *mcp.CallToolResult {
	GinkgoHelper()

	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	Expect(err).ToNot(HaveOccurred(), "calling %s", name)

	return res
}

func resultText(res *mcp.CallToolResult) string {
	GinkgoHelper()

	var parts []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}

	return strings.Join(parts, "\n")
}

func decodeOutput[T any](res *mcp.CallToolResult) T {
	GinkgoHelper()

	var out T
	b, err := json.Marshal(res.StructuredContent)
	Expect(err).ToNot(HaveOccurred(), "re-encoding the structured output")
	Expect(json.Unmarshal(b, &out)).To(Succeed(), "decoding the structured output")

	return out
}

var _ = Describe("the MCP tools", func() {
	// Every tool the server advertises has to be callable, or a client
	// discovers a tool it cannot use.
	It("advertises exactly the expected tools, each with a description", func() {
		session, _ := testServer(nil)

		res, err := session.ListTools(context.Background(), nil)
		Expect(err).ToNot(HaveOccurred(), "listing tools")

		want := []string{
			ToolListDisks, ToolListPrerequisites, ToolApplyPrerequisites,
			ToolInstallOptions, ToolInstall, ToolDebugBundle,
		}

		got := []string{}
		for _, tool := range res.Tools {
			got = append(got, tool.Name)
			Expect(tool.Description).ToNot(BeEmpty(),
				"%s has no description, so a client cannot tell what it does", tool.Name)
		}

		Expect(got).To(ConsistOf(want))
	})

	// The install tool has to be marked destructive, which is the only signal a
	// client has that it must not be called speculatively.
	It("annotates install as destructive", func() {
		session, _ := testServer(nil)

		res, err := session.ListTools(context.Background(), nil)
		Expect(err).ToNot(HaveOccurred(), "listing tools")

		for _, tool := range res.Tools {
			if tool.Name != ToolInstall {
				continue
			}
			Expect(tool.Annotations).ToNot(BeNil(), "install carries no annotations")
			Expect(tool.Annotations.DestructiveHint).ToNot(BeNil())
			Expect(*tool.Annotations.DestructiveHint).To(BeTrue(), "install is not annotated as destructive")
			Expect(tool.Annotations.ReadOnlyHint).To(BeFalse(), "install is annotated read-only")
			return
		}

		Fail("install is not advertised")
	})

	Describe("list_disks", func() {
		It("describes the candidate disks", func() {
			session, _ := testServer(nil)

			res := call(session, ToolListDisks, listDisksInput{})
			Expect(res.IsError).To(BeFalse(), "list_disks failed: %s", resultText(res))

			out := decodeOutput[listDisksOutput](res)
			Expect(out.Disks).To(HaveLen(1))
			Expect(out.Disks[0].Path).To(Equal("/dev/sda"))
			text := resultText(res)
			Expect(text).To(ContainSubstring("/dev/sda"))
			Expect(text).To(ContainSubstring("20.00 GiB"))
		})

		It("says there is nothing to install to when no disk qualifies", func() {
			session, _ := testServer(func(s *Server) {
				s.scanDisks = func() ([]disks.Disk, error) { return nil, nil }
			})

			res := call(session, ToolListDisks, listDisksInput{})
			Expect(res.IsError).To(BeFalse(), "no candidates is not an error: %s", resultText(res))
			Expect(resultText(res)).To(ContainSubstring("No disk"))
		})

		It("reports a scan failure as a tool error carrying the cause", func() {
			session, _ := testServer(func(s *Server) {
				s.scanDisks = func() ([]disks.Disk, error) { return nil, errors.New("ghw exploded") }
			})

			res := call(session, ToolListDisks, listDisksInput{})
			Expect(res.IsError).To(BeTrue(), "a scan failure should be a tool error")
			Expect(resultText(res)).To(ContainSubstring("ghw exploded"))
		})
	})

	Describe("list_prerequisites", func() {
		It("lists the checks and says which are blocking", func() {
			session, _ := testServer(func(s *Server) {
				s.gatherChecks = func(string) ([]prereqs.Check, error) {
					return []prereqs.Check{
						{ID: "diskwipe", Title: "Wipe the LVM", Severity: prereqs.SeverityWarning, Blocking: true},
					}, nil
				}
			})

			res := call(session, ToolListPrerequisites, listPrerequisitesInput{})
			Expect(res.IsError).To(BeFalse(), "list_prerequisites failed: %s", resultText(res))

			out := decodeOutput[listPrerequisitesOutput](res)
			Expect(out.Checks).To(HaveLen(1))
			Expect(out.Checks[0].ID).To(Equal("diskwipe"))
			Expect(resultText(res)).To(ContainSubstring("blocking"))
		})

		// Gather returns the checks it did collect alongside the error from a
		// failing plugin. Throwing the good ones away would hide the machine's
		// real state, but the call is still a tool error so the caller does not
		// read it as a pass.
		It("keeps the checks it collected despite a plugin error", func() {
			session, _ := testServer(func(s *Server) {
				s.gatherChecks = func(string) ([]prereqs.Check, error) {
					return []prereqs.Check{{ID: "arch", Title: "Architecture"}}, errors.New("plugin returned junk")
				}
			})

			res := call(session, ToolListPrerequisites, listPrerequisitesInput{})
			Expect(res.IsError).To(BeTrue(), "a failing check plugin should be a tool error")
			out := decodeOutput[listPrerequisitesOutput](res)
			Expect(out.Checks).To(HaveLen(1), "want the one check that parsed")
			Expect(out.Error).To(ContainSubstring("plugin returned junk"))
			Expect(resultText(res)).To(ContainSubstring("plugin returned junk"))
		})

		// A plugin that crashes on the checks event yields no checks at all.
		// That must not look like "nothing to report".
		It("reports a crashing plugin as a tool error", func() {
			session, _ := testServer(func(s *Server) {
				s.gatherChecks = func(string) ([]prereqs.Check, error) {
					return nil, errors.New("check plugin tui-check-crash failed: exit status 1")
				}
			})

			res := call(session, ToolListPrerequisites, listPrerequisitesInput{})
			Expect(res.IsError).To(BeTrue(), "a crashing check plugin should be a tool error")
			out := decodeOutput[listPrerequisitesOutput](res)
			Expect(out.Checks).To(BeEmpty())
			Expect(out.Error).To(ContainSubstring("tui-check-crash"))
			Expect(resultText(res)).To(ContainSubstring("tui-check-crash"))
		})
	})

	Describe("apply_prerequisites", func() {
		It("refuses to apply no decisions", func() {
			session, _ := testServer(nil)

			res := call(session, ToolApplyPrerequisites, applyPrerequisitesInput{})
			Expect(res.IsError).To(BeTrue(), "applying nothing should be a tool error")
		})

		It("hands the decisions to the plugin and reports its message", func() {
			var got []prereqs.Decision
			session, _ := testServer(func(s *Server) {
				s.applyDecisions = func(d []prereqs.Decision, _ string) ([]prereqs.ApplyResult, error) {
					got = d
					return []prereqs.ApplyResult{{ID: "diskwipe", Success: true, Message: "wiped"}}, nil
				}
			})

			res := call(session, ToolApplyPrerequisites, applyPrerequisitesInput{
				Decisions: []prereqs.Decision{{ID: "diskwipe", Prompt: prereqs.PromptConfirm, Confirmed: true}},
			})
			Expect(res.IsError).To(BeFalse(), "apply_prerequisites failed: %s", resultText(res))

			Expect(got).To(HaveLen(1))
			Expect(got[0].ID).To(Equal("diskwipe"))
			Expect(got[0].Confirmed).To(BeTrue())
			Expect(resultText(res)).To(ContainSubstring("wiped"))
		})

		It("reports a plugin error and keeps the results it got", func() {
			session, _ := testServer(func(s *Server) {
				s.applyDecisions = func([]prereqs.Decision, string) ([]prereqs.ApplyResult, error) {
					return []prereqs.ApplyResult{{ID: "arch", Success: true}}, errors.New("check plugin tui-check-crash failed: exit status 1")
				}
			})

			res := call(session, ToolApplyPrerequisites, applyPrerequisitesInput{
				Decisions: []prereqs.Decision{{ID: "diskwipe", Prompt: prereqs.PromptConfirm, Confirmed: true}},
			})
			Expect(res.IsError).To(BeTrue(), "a failing check plugin should be a tool error")
			out := decodeOutput[applyPrerequisitesOutput](res)
			Expect(out.Results).To(HaveLen(1))
			Expect(out.Results[0].ID).To(Equal("arch"))
			Expect(out.Error).To(ContainSubstring("tui-check-crash"))
			Expect(resultText(res)).To(ContainSubstring("tui-check-crash"))
		})
	})

	Describe("get_install_options", func() {
		It("describes what an install needs", func() {
			session, _ := testServer(nil)

			res := call(session, ToolInstallOptions, installOptionsInput{})
			Expect(res.IsError).To(BeFalse(), "get_install_options failed: %s", resultText(res))

			out := decodeOutput[installOptionsOutput](res)
			Expect(out.AgentBinary).To(Equal("/usr/bin/kairos-agent"))
			Expect(out.RequiresConfirm).To(BeTrue(), "install always requires confirmation")
			Expect(out.Steps).To(HaveLen(len(agentrun.Steps)), "want the agentrun vocabulary")
			Expect(out.Disks).To(HaveLen(1), "want the one candidate")
		})

		It("is a tool error when there is no agent binary", func() {
			session, _ := testServer(func(s *Server) {
				s.installer = &fakeInstaller{agentBin: ""}
			})

			res := call(session, ToolInstallOptions, installOptionsInput{})
			Expect(res.IsError).To(BeTrue(), "no agent binary should be a tool error")
			Expect(resultText(res)).To(ContainSubstring("kairos-agent"))
		})
	})
})
