package stages_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/kairos-io/kairos/v4/kairos-init/pkg/stages"
	"github.com/kairos-io/kairos/v4/kairos-init/pkg/values"
	"github.com/kairos-io/kairos/v4/sdk/types/logger"
)

var _ = Describe("the services stage", func() {
	log := logger.NewKairosLogger("test", "info", true)

	// Kairos restores or generates /etc/machine-id at boot (00_rootfs.yaml),
	// so systemd must not commit a transient one to disk. The mask is written
	// into the image here; a boot-time mask in the rootfs stage was written in
	// the root of the initramfs and lost at switch root.
	It("masks the machine-id commit unit under systemd", func() {
		var masked []string
		for _, st := range stages.GetServicesStage(values.System{}, log) {
			for _, unit := range st.Systemctl.Mask {
				if unit == "systemd-machine-id-commit.service" {
					Expect(st.OnlyIfServiceManager).To(Equal("systemd"), "the unit only exists under systemd")
					masked = append(masked, st.Name)
				}
			}
		}
		Expect(masked).To(HaveLen(1))
	})
})
