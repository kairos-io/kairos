package state

import (
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/sys/unix"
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

	Describe("checkMicroVMInit", func() {
		It("goes ahead as pid 1 on the ramfs or tmpfs of an initramfs", func() {
			Expect(checkMicroVMInit(1, ramfsMagic)).To(Succeed())
			Expect(checkMicroVMInit(1, tmpfsMagic)).To(Succeed())
		})

		// An initramfs with an init of its own runs immucore as a child.
		It("refuses when immucore is not pid 1, and names --dry-run", func() {
			err := checkMicroVMInit(412, ramfsMagic)
			Expect(err).To(MatchError(ContainSubstring("pid 412")))
			Expect(err).To(MatchError(ContainSubstring("--dry-run")))
		})

		// 0x794c7630 is overlayfs: the root of a guest that already booted.
		It("refuses when / is not an initramfs", func() {
			Expect(checkMicroVMInit(1, 0x794c7630)).To(MatchError(ContainSubstring("not an initramfs")))
		})
	})

	Describe("loadMicroVMModules", func() {
		// standIn records what would have been handed to the kernel.
		standIn := func(answer func(name string) error) *[]string {
			var got []string
			previous := finitModule
			finitModule = func(f *os.File) error {
				got = append(got, filepath.Base(f.Name()))
				return answer(filepath.Base(f.Name()))
			}
			DeferCleanup(func() { finitModule = previous })
			return &got
		}
		modulesDir := func(names ...string) string {
			dir := GinkgoT().TempDir()
			for _, n := range names {
				Expect(os.WriteFile(filepath.Join(dir, n), []byte("module"), 0o644)).To(Succeed())
			}
			return dir
		}

		It("loads every module in the order of the file names", func() {
			got := standIn(func(string) error { return nil })
			dir := modulesDir("02-overlay.ko", "00-virtio_mmio.ko", "01-squashfs.ko")
			Expect(os.Mkdir(filepath.Join(dir, "03-a-directory"), 0o755)).To(Succeed())
			loaded, err := loadMicroVMModules(dir)
			Expect(err).ToNot(HaveOccurred())
			Expect(*got).To(Equal([]string{"00-virtio_mmio.ko", "01-squashfs.ko", "02-overlay.ko"}))
			Expect(loaded).To(Equal(*got))
		})

		// The initramfs of a kernel with the drivers built in has none.
		It("does nothing when the initramfs has no module directory", func() {
			got := standIn(func(string) error { return nil })
			loaded, err := loadMicroVMModules(filepath.Join(GinkgoT().TempDir(), "absent"))
			Expect(err).ToNot(HaveOccurred())
			Expect(loaded).To(BeEmpty())
			Expect(*got).To(BeEmpty())
		})

		It("carries on past a module the kernel already has", func() {
			got := standIn(func(name string) error {
				if name == "00-squashfs.ko" {
					return unix.EEXIST
				}
				return nil
			})
			_, err := loadMicroVMModules(modulesDir("00-squashfs.ko", "01-overlay.ko"))
			Expect(err).ToNot(HaveOccurred())
			Expect(*got).To(HaveLen(2))
		})

		// A module built for another kernel: nothing after it can work.
		It("stops at a module the kernel refuses, and names it", func() {
			got := standIn(func(name string) error {
				if name == "00-squashfs.ko" {
					return unix.ENOEXEC
				}
				return nil
			})
			_, err := loadMicroVMModules(modulesDir("00-squashfs.ko", "01-overlay.ko"))
			Expect(err).To(MatchError(ContainSubstring("00-squashfs.ko")))
			Expect(*got).To(HaveLen(1))
		})
	})

	Describe("microVMImageMountData", func() {
		It("passes nothing for squashfs, which has no journal", func() {
			Expect(microVMImageMountData("squashfs")).To(BeEmpty())
		})

		It("keeps ext4 and ext3 from replaying the journal", func() {
			Expect(microVMImageMountData("ext4")).To(Equal("noload"))
			Expect(microVMImageMountData("ext3")).To(Equal("noload"))
		})

		It("keeps xfs from recovering its log", func() {
			Expect(microVMImageMountData("xfs")).To(Equal("norecovery"))
		})

		It("does not hand noload to ext2, which the kernel rejects", func() {
			Expect(microVMImageMountData("ext2")).To(BeEmpty())
		})
	})

	Describe("isMountPoint", func() {
		// Asked before /dev and /sys are mounted, in an initramfs that has
		// no findmnt, so it must not need any program.
		It("sees the mount on /", func() {
			Expect(isMountPoint("/")).To(BeTrue())
		})

		It("does not count a plain directory", func() {
			Expect(isMountPoint(GinkgoT().TempDir())).To(BeFalse())
		})

		It("does not count a path that does not exist", func() {
			Expect(isMountPoint(filepath.Join(GinkgoT().TempDir(), "missing"))).To(BeFalse())
		})

		It("works with no findmnt on the PATH", func() {
			GinkgoT().Setenv("PATH", GinkgoT().TempDir())
			Expect(isMountPoint("/")).To(BeTrue())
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
