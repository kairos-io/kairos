package disks

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("disks", func() {
	Describe("excluded", func() {
		// Virtual devices are never installation targets. A frontend that
		// offered one would let a person, or an agent, install onto a ramdisk.
		DescribeTable("virtual devices",
			func(name string) {
				Expect(excluded(name)).To(BeTrue(), "%s is offered as an installation target", name)
			},
			Entry("loop0", "loop0"),
			Entry("loop12", "loop12"),
			Entry("ram0", "ram0"),
			Entry("sr0", "sr0"),
			Entry("zram0", "zram0"),
		)

		DescribeTable("real disks",
			func(name string) {
				Expect(excluded(name)).To(BeFalse(), "%s is not offered as an installation target", name)
			},
			Entry("sda", "sda"),
			Entry("nvme0n1", "nvme0n1"),
			Entry("vda", "vda"),
			Entry("mmcblk0", "mmcblk0"),
		)
	})

	Describe("model", func() {
		// ghw says "unknown" rather than nothing when the kernel does not
		// report a model, which reads as a disk whose model is called "unknown".
		DescribeTable("drops ghw's placeholder",
			func(in string) {
				Expect(model(in)).To(BeEmpty())
			},
			Entry("lowercase", "unknown"),
			Entry("capitalised", "Unknown"),
			Entry("padded", " unknown "),
			Entry("empty", ""),
		)

		It("returns the trimmed model", func() {
			Expect(model(" Samsung SSD 990 PRO ")).To(Equal("Samsung SSD 990 PRO"))
		})
	})

	Describe("HumanSize", func() {
		It("formats bytes as GiB", func() {
			Expect(HumanSize(20 << 30)).To(Equal("20.00 GiB"))
		})
	})
})
