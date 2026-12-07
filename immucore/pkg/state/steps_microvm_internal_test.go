package state

import (
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the microvm boot mode", func() {
	Describe("MicroVMRootDevice", func() {
		It("returns the device of root=", func() {
			Expect(MicroVMRootDevice("console=ttyS0 root=/dev/vda ro rd.immucore.microvm")).To(Equal("/dev/vda"))
		})

		It("takes the last root= word, as the kernel does", func() {
			Expect(MicroVMRootDevice("root=/dev/vda root=/dev/vdb")).To(Equal("/dev/vdb"))
		})

		It("refuses a command line with no root=", func() {
			_, err := MicroVMRootDevice("ro rd.immucore.microvm")
			Expect(err).To(MatchError(ContainSubstring("no root=")))
		})

		// There is no udev in the initramfs, so nothing can turn these into
		// a device node.
		DescribeTable("refuses a root that is not a device path",
			func(root string) {
				_, err := MicroVMRootDevice("root=" + root + " rd.immucore.microvm")
				Expect(err).To(MatchError(ContainSubstring("needs a device path")))
			},
			Entry("a label", "LABEL=COS_ACTIVE"),
			Entry("a UUID", "UUID=0b3c5f5e-6b0e-4b0c-9c57-6a4a3f4d2a11"),
			Entry("a live label", "live:CDLABEL=COS_LIVE"),
		)
	})

	Describe("MicroVMRootFSType", func() {
		It("is squashfs unless the command line says otherwise", func() {
			Expect(MicroVMRootFSType("root=/dev/vda ro")).To(Equal("squashfs"))
		})

		It("follows rootfstype=", func() {
			Expect(MicroVMRootFSType("root=/dev/vda rootfstype=erofs ro")).To(Equal("erofs"))
		})
	})

	Describe("waitForDevice", func() {
		It("returns at once for a path that is there", func() {
			dev := filepath.Join(GinkgoT().TempDir(), "vda")
			Expect(os.WriteFile(dev, nil, 0o600)).To(Succeed())
			Expect(waitForDevice(dev, time.Second)).To(Succeed())
		})

		It("sees a path that shows up while it waits", func() {
			dev := filepath.Join(GinkgoT().TempDir(), "vda")
			go func() {
				defer GinkgoRecover()
				time.Sleep(20 * time.Millisecond)
				Expect(os.WriteFile(dev, nil, 0o600)).To(Succeed())
			}()
			Expect(waitForDevice(dev, 2*time.Second)).To(Succeed())
		})

		It("names the device when it never shows up", func() {
			dev := filepath.Join(GinkgoT().TempDir(), "vda")
			Expect(waitForDevice(dev, 10*time.Millisecond)).To(MatchError(ContainSubstring(dev)))
		})
	})

	Describe("MicroVMPivoted", func() {
		It("is false in the initramfs and true once the image's immucore runs", func() {
			GinkgoT().Setenv("IMMUCORE_MICROVM_PIVOTED", "")
			Expect(MicroVMPivoted()).To(BeFalse())
			GinkgoT().Setenv("IMMUCORE_MICROVM_PIVOTED", "1")
			Expect(MicroVMPivoted()).To(BeTrue())
		})
	})
})
