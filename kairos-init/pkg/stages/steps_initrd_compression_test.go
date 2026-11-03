package stages_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/kairos-io/kairos/v4/kairos-init/pkg/bundled"
	"github.com/kairos-io/kairos/v4/kairos-init/pkg/config"
	"github.com/kairos-io/kairos/v4/kairos-init/pkg/stages"
	"github.com/kairos-io/kairos/v4/kairos-init/pkg/values"
	"github.com/kairos-io/kairos/v4/sdk/types/logger"
)

var _ = Describe("the compressor of the initramfs", func() {
	DescribeTable("per distribution, release and board model",
		func(distro values.Distro, version string, model values.Model, want string) {
			sis := values.System{Distro: distro, Version: version}
			Expect(stages.InitrdCompression(sis, model)).To(Equal(want))
		},
		// Hadron ships its own kernel on every board, so every model gets zstd.
		Entry("Hadron", values.Hadron, "0.6.3", values.Generic, "zstd"),
		Entry("Hadron with a version that does not parse", values.Hadron, "main", values.Generic, "zstd"),
		Entry("Hadron on a Raspberry Pi 4", values.Hadron, "0.6.3", values.Rpi4, "zstd"),

		// The release the table exists for: its dracut does not know zstd.
		Entry("Ubuntu 20.04", values.Ubuntu, "20.04", values.Generic, "xz"),
		Entry("Ubuntu 22.04", values.Ubuntu, "22.04", values.Generic, "zstd"),
		Entry("Ubuntu 24.04", values.Ubuntu, "24.04", values.Generic, "zstd"),
		Entry("Ubuntu 26.04", values.Ubuntu, "26.04", values.Generic, "zstd"),
		Entry("Debian 11", values.Debian, "11", values.Generic, "xz"),
		Entry("Debian 12", values.Debian, "12", values.Generic, "zstd"),
		Entry("Debian 13", values.Debian, "13", values.Generic, "zstd"),
		Entry("Fedora 42", values.Fedora, "42", values.Generic, "zstd"),
		Entry("Rocky Linux 8", values.RockyLinux, "8.10", values.Generic, "xz"),
		Entry("Rocky Linux 9", values.RockyLinux, "9.6", values.Generic, "zstd"),
		Entry("Rocky Linux 10", values.RockyLinux, "10.0", values.Generic, "zstd"),
		Entry("AlmaLinux 9", values.AlmaLinux, "9.6", values.Generic, "zstd"),
		Entry("openSUSE Leap 15.6", values.OpenSUSELeap, "15.6", values.Generic, "xz"),
		Entry("openSUSE Leap 16.0", values.OpenSUSELeap, "16.0", values.Generic, "zstd"),

		// A board model on another distribution boots the vendor's kernel.
		Entry("Ubuntu 22.04 on a Jetson", values.Ubuntu, "22.04", values.AgxOrin, "xz"),
		Entry("Ubuntu 24.04 on a Raspberry Pi 4", values.Ubuntu, "24.04", values.Rpi4, "xz"),
		Entry("Ubuntu 24.04 with no model set", values.Ubuntu, "24.04", values.Model(""), "zstd"),

		// Anything not listed, or not understood, keeps what it had.
		Entry("Oracle Linux 9", values.OracleLinux, "9.6", values.Generic, "xz"),
		Entry("Red Hat Enterprise Linux 9", values.RedHat, "9.6", values.Generic, "xz"),
		Entry("SLES 15", values.SLES, "15.6", values.Generic, "xz"),
		Entry("openSUSE Tumbleweed", values.OpenSUSETumbleweed, "20261201", values.Generic, "xz"),
		Entry("an unknown distribution", values.Unknown, "1", values.Generic, "xz"),
		Entry("no system at all", values.Distro(""), "", values.Generic, "xz"),
		Entry("Ubuntu with a version that does not parse", values.Ubuntu, "rolling", values.Generic, "xz"),
		Entry("Ubuntu with no version", values.Ubuntu, "", values.Generic, "xz"),
	)

	Describe("the dracut configuration kairos-init writes", func() {
		log := logger.NewKairosLogger("test", "fatal", true)
		var model string

		BeforeEach(func() {
			model = config.DefaultConfig.Model
			config.DefaultConfig.Model = string(values.Generic)
		})
		AfterEach(func() {
			config.DefaultConfig.Model = model
		})

		dracutConfig := func(sis values.System) string {
			result, err := stages.GetKairosInitramfsFilesStage(sis, log)
			Expect(err).ToNot(HaveOccurred())
			return fileByPath(result, bundled.DracutConfigPath).Content
		}

		It("asks for zstd on Hadron", func() {
			content := dracutConfig(values.System{Distro: values.Hadron, Family: values.HadronFamily, Version: "0.6.3"})
			Expect(content).To(ContainSubstring("\ncompress=\"zstd\"\n"))
			Expect(content).ToNot(ContainSubstring("xz"))
		})

		It("keeps xz on Ubuntu 20.04", func() {
			content := dracutConfig(values.System{Distro: values.Ubuntu, Family: values.DebianFamily, Version: "20.04"})
			Expect(content).To(ContainSubstring("\ncompress=\"xz\"\n"))
			Expect(content).ToNot(ContainSubstring("zstd"))
		})

		It("keeps xz for a board model of another distribution", func() {
			config.DefaultConfig.Model = string(values.AgxOrin)
			content := dracutConfig(values.System{Distro: values.Ubuntu, Family: values.DebianFamily, Version: "22.04"})
			Expect(content).To(ContainSubstring("\ncompress=\"xz\"\n"))
		})

		It("leaves no format verb in the file", func() {
			content := dracutConfig(values.System{Distro: values.Hadron, Family: values.HadronFamily, Version: "0.6.3"})
			Expect(content).ToNot(ContainSubstring("%"))
			Expect(content).To(ContainSubstring("add_dracutmodules+=\" livenet dmsquash-live immucore network \""))
		})
	})
})
