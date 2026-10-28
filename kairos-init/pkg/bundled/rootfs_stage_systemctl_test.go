package bundled_test

import (
	"path"
	"strings"

	"github.com/kairos-io/kairos/v4/kairos-init/pkg/bundled"
	"github.com/mudler/yip/pkg/schema"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"
)

// machineIDCommitUnit is the unit that writes a transient /etc/machine-id to
// disk. The bundled cloud-configs manage that file themselves, and kairos-init
// masks the unit in the image.
const machineIDCommitUnit = "systemd-machine-id-commit.service"

// isRootfsStage reports whether a stage is run by immucore before the root of
// the system is assembled: rootfs, rootfs.before and rootfs.after.
func isRootfsStage(name string) bool {
	return name == "rootfs" || strings.HasPrefix(name, "rootfs.")
}

// bundledStages parses every bundled cloud-config and calls visit for each
// step with the file and stage it came from.
func bundledStages(visit func(file, stage string, step schema.Stage)) {
	entries, err := bundled.EmbeddedConfigs.ReadDir("cloudconfigs")
	Expect(err).ToNot(HaveOccurred())

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		raw, err := bundled.EmbeddedConfigs.ReadFile(path.Join("cloudconfigs", entry.Name()))
		Expect(err).ToNot(HaveOccurred(), entry.Name())

		var config schema.YipConfig
		Expect(yaml.Unmarshal(raw, &config)).To(Succeed(), entry.Name())

		for stage, steps := range config.Stages {
			for _, step := range steps {
				visit(entry.Name(), stage, step)
			}
		}
	}
}

var _ = Describe("systemctl in the bundled cloud-configs", func() {
	// immucore runs the rootfs stages in the root of the initramfs, before the
	// root of the system exists. yip's systemctl plugin runs the real
	// systemctl, which writes under /etc/systemd/system of the root it runs in
	// and asks the running init to reload. In a rootfs stage both are wasted:
	// the files are left behind when the boot switches root, and the init that
	// reloads is the one of the initramfs. The initramfs stage runs inside the
	// new root, where the files stay and systemctl does not reload anything.
	It("is not used in a rootfs stage", func() {
		var offenders []string
		bundledStages(func(file, stage string, step schema.Stage) {
			if !isRootfsStage(stage) {
				return
			}
			s := step.Systemctl
			if len(s.Enable)+len(s.Disable)+len(s.Mask)+len(s.Start)+len(s.Overrides) > 0 {
				offenders = append(offenders, file+": "+stage+": "+step.Name)
			}
			for _, command := range step.Commands {
				if strings.Contains(command, "systemctl ") {
					offenders = append(offenders, file+": "+stage+": "+step.Name)
				}
			}
		})
		Expect(offenders).To(BeEmpty(),
			"these steps change units from the root of the initramfs, which is discarded; move them to the initramfs stage")
	})

	// kairos-init masks the unit when it builds the image (GetServicesStage),
	// so no boot has to do it again.
	It("leaves the machine-id commit unit to the image build", func() {
		var steps []string
		bundledStages(func(file, stage string, step schema.Stage) {
			for _, unit := range step.Systemctl.Mask {
				if unit == machineIDCommitUnit {
					steps = append(steps, file+": "+stage+": "+step.Name)
				}
			}
			for _, command := range step.Commands {
				if strings.Contains(command, machineIDCommitUnit) {
					steps = append(steps, file+": "+stage+": "+step.Name)
				}
			}
		})
		Expect(steps).To(BeEmpty())
	})
})
