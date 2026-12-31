package bundled_test

import (
	"github.com/kairos-io/kairos/v4/kairos-init/pkg/bundled"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The agent config this file writes into Jetson images applies to install,
// upgrade and reset. A grub-entry-name in it is an explicit setting, which wins
// over the name the image sets, so every Jetson boot menu would say what it
// states whatever KAIROS_BOOT_NAME says.
var _ = Describe("12_nvidia.yaml", func() {
	It("does not set grub-entry-name, so the image's boot name applies on Jetson", func() {
		content, err := bundled.EmbeddedConfigs.ReadFile("cloudconfigs/12_nvidia.yaml")
		Expect(err).ToNot(HaveOccurred())
		Expect(string(content)).ToNot(ContainSubstring("grub-entry-name"))
	})
})
