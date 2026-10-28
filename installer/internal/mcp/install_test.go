package mcp

import (
	"errors"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/kairos-io/kairos/v4/installer/internal/disks"
	"github.com/kairos-io/kairos/v4/sdk/agentrun"
)

var _ = Describe("the install tool", func() {
	var installer *fakeInstaller

	BeforeEach(func() {
		installer = &fakeInstaller{agentBin: "/usr/bin/kairos-agent"}
	})

	// install repartitions a disk. Each of these is a way an agent could
	// destroy one by accident, and none of them may reach kairos-agent.
	DescribeTable("refuses to run",
		func(input installInput, wantText string) {
			session, _ := testServer(func(s *Server) { s.installer = installer })

			res := call(session, ToolInstall, input)
			Expect(res.IsError).To(BeTrue(), "the install was not refused: %s", resultText(res))
			Expect(resultText(res)).To(ContainSubstring(wantText))

			// The point of the refusal: nothing was installed.
			Expect(installer.calls).To(BeZero(), "the agent should not have been called")
		},
		Entry("without confirm",
			installInput{Device: "/dev/sda"}, "confirm was not true"),
		Entry("with no device at all",
			installInput{Confirm: true}, "no device was given"),
		Entry("on a device the machine does not have",
			installInput{Device: "/dev/nvme0n1", Confirm: true}, "not an installation candidate"),
		Entry("with a finish action that is not one of ours",
			installInput{Device: "/dev/sda", Confirm: true, FinishAction: "selfdestruct"}, "finish_action"),
		Entry("with cloud_config that is not YAML",
			installInput{Device: "/dev/sda", Confirm: true, CloudConfig: "\tnot: [valid"}, "not valid YAML"),
	)

	// A device that was a candidate when the agent last scanned, and is not one
	// now, must not be installed to on the strength of the stale answer.
	It("rechecks the device against the current disks", func() {
		session, _ := testServer(func(s *Server) {
			s.installer = installer
			// The disk the agent saw earlier has gone.
			s.scanDisks = func() ([]disks.Disk, error) {
				return []disks.Disk{{Path: "/dev/sdb", Size: "10.00 GiB"}}, nil
			}
		})

		res := call(session, ToolInstall, installInput{Device: "/dev/sda", Confirm: true})
		Expect(res.IsError).To(BeTrue(), "installing to a disk that is gone was not refused")
		Expect(resultText(res)).To(ContainSubstring("/dev/sdb"), "the refusal should say what the candidates are")
		Expect(installer.calls).To(BeZero())
	})

	It("succeeds and hands the agent a cloud-config", func() {
		installer.events = steps(agentrun.StepPartition, agentrun.StepActive, agentrun.StepDone)
		session, _ := testServer(func(s *Server) { s.installer = installer })

		res := call(session, ToolInstall, installInput{
			Device:       "/dev/sda",
			Confirm:      true,
			Source:       "oci:quay.io/kairos/ubuntu:24.04-core-amd64-generic-v3.5.0",
			FinishAction: FinishReboot,
		})
		Expect(res.IsError).To(BeFalse(), "the install failed: %s", resultText(res))

		out := decodeOutput[installOutput](res)
		Expect(out.Succeeded).To(BeTrue())
		Expect(strings.Join(out.StepsReached, ",")).To(Equal("partition,active,done"))

		Expect(installer.calls).To(Equal(1))
		Expect(installer.finish).To(Equal(FinishReboot), "finish action passed to the agent")

		// The agent is driven through a file, so what matters is what is in it.
		Expect(installer.config).To(HavePrefix("#cloud-config\n"))
		Expect(installer.config).To(ContainSubstring("device: /dev/sda"))
		Expect(installer.config).To(ContainSubstring("reboot: true"))
		Expect(installer.config).To(ContainSubstring("oci:quay.io/kairos/ubuntu"))
	})

	// An error the agent reports in its progress stream is the real cause, and
	// has to survive into the tool result rather than being replaced by a bare
	// exit status.
	It("reports the agent's own error", func() {
		installer.events = append(steps(agentrun.StepPartition),
			agentrun.ProgressEvent{Event: agentrun.EventError, Message: "no space left on device"})
		installer.err = errors.New("exit status 1")
		session, _ := testServer(func(s *Server) { s.installer = installer })

		res := call(session, ToolInstall, installInput{Device: "/dev/sda", Confirm: true})
		Expect(res.IsError).To(BeTrue(), "a failed install was reported as a success")

		out := decodeOutput[installOutput](res)
		Expect(out.Succeeded).To(BeFalse())
		Expect(out.Error).To(Equal("no space left on device"), "want the agent's own message")
		Expect(resultText(res)).To(ContainSubstring("partition"), "the failure should say how far the install got")
	})

	// A process exit with no error event still has to be reported.
	It("reports a bare exit failure", func() {
		installer.err = errors.New("exit status 127")
		session, _ := testServer(func(s *Server) { s.installer = installer })

		res := call(session, ToolInstall, installInput{Device: "/dev/sda", Confirm: true})
		Expect(res.IsError).To(BeTrue(), "a failed install was reported as a success")

		Expect(decodeOutput[installOutput](res).Error).To(Equal("exit status 127"))
	})

	// A retry after a successful install would wipe what was just written.
	It("refuses a second run after a success", func() {
		installer.events = steps(agentrun.StepDone)
		session, _ := testServer(func(s *Server) { s.installer = installer })

		first := call(session, ToolInstall, installInput{Device: "/dev/sda", Confirm: true})
		Expect(first.IsError).To(BeFalse(), "the first install failed: %s", resultText(first))

		second := call(session, ToolInstall, installInput{Device: "/dev/sda", Confirm: true})
		Expect(second.IsError).To(BeTrue(), "a second install was allowed")
		Expect(installer.calls).To(Equal(1))
	})

	// A failed install can be retried: the disk is already spoiled, and
	// refusing would leave the machine stuck with no way forward.
	It("can be retried after a failure", func() {
		installer.err = errors.New("exit status 1")
		session, _ := testServer(func(s *Server) { s.installer = installer })

		first := call(session, ToolInstall, installInput{Device: "/dev/sda", Confirm: true})
		Expect(first.IsError).To(BeTrue(), "the first install should have failed")
		retry := call(session, ToolInstall, installInput{Device: "/dev/sda", Confirm: true})
		Expect(retry.IsError).To(BeTrue(), "the retry should also have failed")

		Expect(installer.calls).To(Equal(2))
	})

	// The MCP mutex covers MCP calls only. An install started from the terminal
	// UI or the browser is refused by agentrun's process-wide guard, and that is
	// a refusal rather than a failure: no agent ran, so there is nothing to fix
	// and the answer is to wait.
	It("reports another frontend's install as a refusal", func() {
		installer.err = agentrun.ErrInstallInProgress
		session, srv := testServer(func(s *Server) { s.installer = installer })

		res := call(session, ToolInstall, installInput{Device: "/dev/sda", Confirm: true})
		Expect(res.IsError).To(BeTrue(), "an install refused by the shared guard was reported as a success")

		text := resultText(res)
		Expect(text).To(ContainSubstring("refusing to install"))
		Expect(text).To(ContainSubstring("another frontend"))

		out := decodeOutput[installOutput](res)
		Expect(out.Succeeded).To(BeFalse(), "succeeded should be false on an install that never started")
		Expect(out.Error).To(ContainSubstring(agentrun.ErrInstallInProgress.Error()))

		// Nothing was installed, so this server has not spent its one install:
		// the agent can call again once the other frontend is done.
		Expect(srv.installed).To(BeFalse(), "the server recorded an install that never ran")
	})
})

var _ = Describe("the debug bundle tool", func() {
	It("returns the bundle path and warns about its contents", func() {
		session, _ := testServer(nil)

		res := call(session, ToolDebugBundle, debugBundleInput{})
		Expect(res.IsError).To(BeFalse(), "collect_debug_bundle failed: %s", resultText(res))

		Expect(decodeOutput[debugBundleOutput](res).Path).To(Equal("/tmp/bundle.tar.gz"))
		Expect(resultText(res)).To(ContainSubstring("sensitive"), "the result should warn about the contents")
	})

	It("reports a failure as a tool error", func() {
		session, _ := testServer(func(s *Server) {
			s.generateBundle = func() (string, error) { return "", errors.New("no space") }
		})

		res := call(session, ToolDebugBundle, debugBundleInput{})
		Expect(res.IsError).To(BeTrue(), "a bundle failure should be a tool error")
	})
})
