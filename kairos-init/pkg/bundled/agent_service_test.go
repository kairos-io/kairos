package bundled_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/kairos-io/kairos/v4/kairos-init/pkg/bundled"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"
)

// The initramfs stage writes and enables kairos-agent.service in the root the
// system starts from, so systemd starts the agent by itself. The boot stage
// used to write and enable it a second time on every boot, and systemctl
// enable on a running system makes PID 1 reload every unit. These specs keep
// the boot stage a fallback that is skipped once the unit is enabled.
var _ = Describe("the agent unit in the shipped cloud-config", func() {
	const (
		unit    = "/etc/systemd/system/kairos-agent.service"
		enabled = "/etc/systemd/system/multi-user.target.wants/kairos-agent.service"
	)

	type stage struct {
		If                 string   `yaml:"if"`
		OnlyServiceManager string   `yaml:"only_service_manager"`
		Commands           []string `yaml:"commands"`
		Files              []struct {
			Path    string `yaml:"path"`
			Content string `yaml:"content"`
		} `yaml:"files"`
	}

	load := func(phase string) stage {
		raw, err := bundled.EmbeddedConfigs.ReadFile("cloudconfigs/02_agent.yaml")
		Expect(err).ToNot(HaveOccurred())
		var c struct {
			Stages map[string][]stage `yaml:"stages"`
		}
		Expect(yaml.Unmarshal(raw, &c)).To(Succeed())
		Expect(c.Stages[phase]).To(HaveLen(1), "phase %s of 02_agent.yaml", phase)
		return c.Stages[phase][0]
	}

	// holds runs the condition of the stage the way yip does, with sh, after
	// pointing the absolute paths in it at a scratch root.
	holds := func(condition, root string) bool {
		script := strings.ReplaceAll(condition, `"/`, `"`+root+`/`)
		Expect(script).ToNot(Equal(condition), "the condition has no quoted absolute path to relocate")
		err := exec.Command("sh", "-c", script).Run()
		if err == nil {
			return true
		}
		Expect(err).To(BeAssignableToTypeOf(&exec.ExitError{}))
		return false
	}

	It("is written and enabled in the initramfs stage", func() {
		st := load("initramfs")
		Expect(st.OnlyServiceManager).To(Equal("systemd"))
		Expect(st.Files).To(HaveLen(1))
		Expect(st.Files[0].Path).To(Equal(unit))
		// The path the boot stage tests is the link that enabling a unit
		// wanted by multi-user.target creates.
		Expect(st.Files[0].Content).To(ContainSubstring("WantedBy=multi-user.target"))
		Expect(st.Commands).To(ConsistOf("systemctl enable kairos-agent"))
		Expect(st.If).ToNot(ContainSubstring(enabled))
	})

	It("is still written, enabled and started by the boot stage as a fallback", func() {
		st := load("boot")
		Expect(st.OnlyServiceManager).To(Equal("systemd"))
		Expect(st.Files).To(HaveLen(1))
		Expect(st.Files[0].Path).To(Equal(unit))
		Expect(st.Commands).To(ConsistOf(
			"systemctl start --no-block kairos-agent",
			"systemctl enable kairos-agent",
		))
	})

	Describe("the condition of the boot stage", func() {
		var root, condition string

		BeforeEach(func() {
			root = GinkgoT().TempDir()
			condition = load("boot").If
			Expect(condition).To(ContainSubstring(`"` + enabled + `"`))
			Expect(os.MkdirAll(filepath.Join(root, filepath.Dir(enabled)), 0o755)).To(Succeed())
			Expect(os.MkdirAll(filepath.Join(root, "run/cos"), 0o755)).To(Succeed())
		})

		It("holds when the unit is not enabled", func() {
			Expect(holds(condition, root)).To(BeTrue())
		})

		It("does not hold once the initramfs stage enabled the unit", func() {
			Expect(os.Symlink(unit, filepath.Join(root, enabled))).To(Succeed())
			Expect(holds(condition, root)).To(BeFalse())
		})

		It("does not hold in recovery mode", func() {
			Expect(os.WriteFile(filepath.Join(root, "run/cos/recovery_mode"), nil, 0o644)).To(Succeed())
			Expect(holds(condition, root)).To(BeFalse())
		})
	})
})
