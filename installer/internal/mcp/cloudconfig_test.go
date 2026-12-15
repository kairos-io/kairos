package mcp

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"gopkg.in/yaml.v3"
)

func installBlock(doc string) map[string]any {
	GinkgoHelper()

	var parsed map[string]any
	Expect(yaml.Unmarshal([]byte(doc), &parsed)).To(Succeed(), "the rendered config does not parse:\n%s", doc)

	install, ok := parsed["install"].(map[string]any)
	Expect(ok).To(BeTrue(), "no install block in:\n%s", doc)

	return install
}

var _ = Describe("renderCloudConfig", func() {
	It("renders the device, source and reboot as an install block", func() {
		got, err := renderCloudConfig("/dev/sda", "oci:quay.io/kairos/test:v1", FinishReboot, "")
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(HavePrefix("#cloud-config\n"))

		install := installBlock(got)
		Expect(install).To(HaveKeyWithValue("device", "/dev/sda"))
		Expect(install).To(HaveKeyWithValue("source", "oci:quay.io/kairos/test:v1"))
		Expect(install).To(HaveKeyWithValue("reboot", true))
		Expect(install).ToNot(HaveKeyWithValue("poweroff", true), "poweroff is set as well as reboot")
	})

	It("renders poweroff without reboot", func() {
		got, err := renderCloudConfig("/dev/sda", "", FinishPoweroff, "")
		Expect(err).ToNot(HaveOccurred())

		install := installBlock(got)
		Expect(install).To(HaveKeyWithValue("poweroff", true))
		Expect(install).ToNot(HaveKeyWithValue("reboot", true), "reboot is set as well as poweroff")
	})

	// An install with no users would fail the agent's own validation, so say so
	// rather than leaving the agent to hit it.
	It("says no users when none were asked for", func() {
		got, err := renderCloudConfig("/dev/sda", "", FinishNone, "")
		Expect(err).ToNot(HaveOccurred())

		// nousers is the key kairos-agent's own validation reads
		// (agent/pkg/config/config.go), so it is the key that has to be written.
		Expect(installBlock(got)).To(HaveKeyWithValue("nousers", true), "nousers is not set:\n%s", got)
	})

	// The caller's own YAML is what makes this useful: users, SSH keys and yip
	// stages are not modelled here and must pass straight through.
	It("merges the caller's YAML", func() {
		extra := `
stages:
  network:
    - users:
        kairos:
          groups: [admin]
          ssh_authorized_keys: ["github:someone"]
`

		got, err := renderCloudConfig("/dev/sda", "", FinishNone, extra)
		Expect(err).ToNot(HaveOccurred())

		Expect(got).To(ContainSubstring("github:someone"), "the caller's SSH key was dropped")
		install := installBlock(got)
		Expect(install).To(HaveKeyWithValue("device", "/dev/sda"), "want the confirmed device")
		// The caller asked for a user, so do not also declare there are none.
		Expect(install).ToNot(HaveKeyWithValue("nousers", true), "nousers is set even though the caller created a user:\n%s", got)
	})

	// The device is the parameter that was confirmed. A cloud_config that names
	// another one must not be able to move the install there.
	It("cannot be redirected by the caller's YAML", func() {
		extra := "install:\n  device: /dev/sdb\n  reboot: true\n"

		got, err := renderCloudConfig("/dev/sda", "", FinishNone, extra)
		Expect(err).ToNot(HaveOccurred())

		install := installBlock(got)
		Expect(install).To(HaveKeyWithValue("device", "/dev/sda"), "the caller's YAML redirected the install")
		Expect(got).ToNot(ContainSubstring("/dev/sdb"), "the other device is still in the config")
		Expect(install).To(HaveKeyWithValue("reboot", false), "the caller's YAML changed the finish action")
	})

	// reboot and poweroff are omitempty, so the confirmed finish action renders
	// no key at all when it is "none". Unless it is written back explicitly, the
	// caller's own value is what the machine ends up obeying.
	DescribeTable("keeps the finish action out of the caller's reach",
		func(extra, finish string, reboot, poweroff bool) {
			got, err := renderCloudConfig("/dev/sda", "", finish, extra)
			Expect(err).ToNot(HaveOccurred())

			install := installBlock(got)
			Expect(install).To(HaveKeyWithValue("reboot", reboot), "for finish action %q:\n%s", finish, got)
			Expect(install).To(HaveKeyWithValue("poweroff", poweroff), "for finish action %q:\n%s", finish, got)
		},
		Entry("poweroff asked for in the YAML, finish action none",
			"install:\n  poweroff: true\n", FinishNone, false, false),
		Entry("reboot asked for in the YAML, finish action none",
			"install:\n  reboot: true\n", FinishNone, false, false),
		Entry("reboot asked for in the YAML, finish action poweroff",
			"install:\n  reboot: true\n", FinishPoweroff, false, true),
		Entry("poweroff asked for in the YAML, finish action reboot",
			"install:\n  poweroff: true\n", FinishReboot, true, false),
	)

	// An omitted source is the one key the caller's YAML may still set: writing
	// an empty string in its place would override the source kairos-agent
	// resolves for itself. A source that was passed still wins.
	It("lets the caller's source stand only when none was given", func() {
		extra := "install:\n  source: oci:quay.io/kairos/from-yaml:v1\n"

		got, err := renderCloudConfig("/dev/sda", "", FinishNone, extra)
		Expect(err).ToNot(HaveOccurred())
		Expect(installBlock(got)).To(HaveKeyWithValue("source", "oci:quay.io/kairos/from-yaml:v1"),
			"an omitted source must not blank out the caller's")

		got, err = renderCloudConfig("/dev/sda", "oci:quay.io/kairos/confirmed:v1", FinishNone, extra)
		Expect(err).ToNot(HaveOccurred())
		Expect(installBlock(got)).To(HaveKeyWithValue("source", "oci:quay.io/kairos/confirmed:v1"),
			"want the source the tool was called with")
	})

	// Install options this tool does not model still have to be settable, or the
	// agent cannot do anything the TUI can.
	It("keeps other install keys", func() {
		extra := "install:\n  grub-entry-name: Kairos\n  skip-copy-kcrypt: true\n"

		got, err := renderCloudConfig("/dev/sda", "", FinishNone, extra)
		Expect(err).ToNot(HaveOccurred())

		install := installBlock(got)
		Expect(install).To(HaveKeyWithValue("grub-entry-name", "Kairos"))
		Expect(install).To(HaveKeyWithValue("device", "/dev/sda"))
	})

	It("rejects broken YAML", func() {
		_, err := renderCloudConfig("/dev/sda", "", FinishNone, "\tnot: [valid")
		Expect(err).To(HaveOccurred(), "expected an error for YAML that does not parse")
	})
})
