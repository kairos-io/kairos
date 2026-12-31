/*
   Copyright © 2021 SUSE LLC

   Licensed under the Apache License, Version 2.0 (the "License");
   you may not use this file except in compliance with the License.
   You may obtain a copy of the License at

       http://www.apache.org/licenses/LICENSE-2.0

   Unless required by applicable law or agreed to in writing, software
   distributed under the License is distributed on an "AS IS" BASIS,
   WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
   See the License for the specific language governing permissions and
   limitations under the License.
*/

package elemental_test

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	sc "syscall"
	"testing"

	"github.com/diskfs/go-diskfs"
	fileBackend "github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/partition/gpt"
	"github.com/gofrs/uuid"
	"github.com/google/go-containerregistry/pkg/crane"
	ggcrv1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	agentConfig "github.com/kairos-io/kairos/v4/agent/pkg/config"
	cnst "github.com/kairos-io/kairos/v4/agent/pkg/constants"
	"github.com/kairos-io/kairos/v4/agent/pkg/elemental"
	v1 "github.com/kairos-io/kairos/v4/agent/pkg/implementations/spec"
	"github.com/kairos-io/kairos/v4/agent/pkg/p2p"
	"github.com/kairos-io/kairos/v4/agent/pkg/partitioner"
	"github.com/kairos-io/kairos/v4/agent/pkg/sshimage"
	"github.com/kairos-io/kairos/v4/agent/pkg/utils"
	fsutils "github.com/kairos-io/kairos/v4/agent/pkg/utils/fs"
	v1mock "github.com/kairos-io/kairos/v4/agent/tests/mocks"
	sdkConstants "github.com/kairos-io/kairos/v4/sdk/constants"
	ghwMock "github.com/kairos-io/kairos/v4/sdk/ghw/mocks"
	sdkConfig "github.com/kairos-io/kairos/v4/sdk/types/config"
	sdkImages "github.com/kairos-io/kairos/v4/sdk/types/images"
	Collector "github.com/kairos-io/kairos/v4/sdk/types/logger"
	SdkPartitions "github.com/kairos-io/kairos/v4/sdk/types/partitions"
	"github.com/kairos-io/kairos/v4/sdk/types/platform"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/sanity-io/litter"
	"github.com/twpayne/go-vfs/v5/vfst"
	"golang.org/x/sys/unix"
)

func TestElementalSuite(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Elemental test suite")
}

// countOpenFDsForPath returns how many of this process's open file
// descriptors currently point at the given path. partitioner.NewDisk() opens
// the install target device via diskfs.Open, so comparing this count before
// and after a PartitionAndFormatDevice call tells us whether that handle was
// released. Returns -1 (and the caller should skip) when the technique is not
// available, e.g. non-Linux platforms without /proc.
func countOpenFDsForPath(path string) int {
	if runtime.GOOS != "linux" {
		return -1
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		real = path
	}
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return -1
	}
	count := 0
	for _, e := range entries {
		target, err := os.Readlink(filepath.Join("/proc/self/fd", e.Name()))
		if err != nil {
			continue
		}
		if target == real {
			count++
		}
	}
	return count
}

// noResolveExtractor hides the DigestResolver of the extractor it wraps.
type noResolveExtractor struct{ sdkImages.ImageExtractor }

// busyMounter fails the first busy Unmount calls with the error umount(8)
// gives for a target in use, then unmounts through the wrapped mounter.
// err, when set, is returned instead of the busy error.
type busyMounter struct {
	*v1mock.ErrorMounter
	busy  int
	err   error
	calls int
}

func (b *busyMounter) Unmount(target string) error {
	b.calls++
	if b.err != nil {
		return b.err
	}
	if b.calls <= b.busy {
		return fmt.Errorf("unmount failed: exit status 32\nUnmounting arguments: %s\nOutput: umount: %s: target is busy.\n", target, target)
	}
	return b.ErrorMounter.Unmount(target)
}

var _ = Describe("Elemental", Label("elemental"), func() {
	var config *sdkConfig.Config
	var runner *v1mock.FakeRunner
	var logger Collector.KairosLogger
	var syscall *v1mock.FakeSyscall
	var cl *v1mock.FakeHTTPClient
	var mounter *v1mock.ErrorMounter
	var fs *vfst.TestFS
	var cleanup func()
	var extractor *v1mock.FakeImageExtractor
	var memLog *bytes.Buffer
	var devLoopInt int

	BeforeEach(func() {
		memLog = &bytes.Buffer{}
		logger = Collector.NewBufferLogger(memLog)
		logger.SetLevel("debug")
		runner = v1mock.NewFakeRunner()
		syscall = &v1mock.FakeSyscall{}
		devLoopInt = 44
		syscall.SideEffectSyscall = func(trap, a1, a2, a3 uintptr) (r1, r2 uintptr, err sc.Errno) {
			// Trap the call for getting a free loop device number
			if trap == sc.SYS_IOCTL && a2 == unix.LOOP_CTL_GET_FREE {
				// This is a "get free loop device" syscall
				// We return 44 so it gets the /dev/loop44 because we are cool like that
				// Also we can check below that indeed it set that device as expected
				return uintptr(devLoopInt), 0, sc.Errno(syscall.ReturnValue)
			}
			return 0, 0, sc.Errno(syscall.ReturnValue)
		}
		mounter = v1mock.NewErrorMounter()
		cl = &v1mock.FakeHTTPClient{}
		fs, cleanup, _ = vfst.NewTestFS(map[string]interface{}{
			"/dev/loop-control":                    "",
			fmt.Sprintf("/dev/loop%d", devLoopInt): "",
		})
		extractor = v1mock.NewFakeImageExtractor(logger)
		config = agentConfig.NewConfig(
			agentConfig.WithFs(fs),
			agentConfig.WithRunner(runner),
			agentConfig.WithLogger(logger),
			agentConfig.WithMounter(mounter),
			agentConfig.WithSyscall(syscall),
			agentConfig.WithClient(cl),
			agentConfig.WithImageExtractor(extractor),
		)
	})
	AfterEach(func() { cleanup() })
	Describe("MountRWPartition", Label("mount"), func() {
		var el *elemental.Elemental
		var parts SdkPartitions.ElementalPartitions
		BeforeEach(func() {
			spec := &v1.InstallSpec{}
			parts = agentConfig.NewInstallElementalPartitions(logger, spec)

			err := fsutils.MkdirAll(fs, "/some", cnst.DirPerm)
			Expect(err).ToNot(HaveOccurred())
			_, err = fs.Create("/some/device")
			Expect(err).ToNot(HaveOccurred())

			parts.OEM.Path = "/dev/device1"

			el = elemental.NewElemental(config)
		})

		It("Mounts and umounts a partition with RW", func() {
			umount, err := el.MountRWPartition(parts.OEM)
			Expect(err).To(BeNil())
			lst, _ := mounter.List()
			Expect(len(lst)).To(Equal(1))
			Expect(lst[0].Opts).To(Equal([]string{"rw"}))

			Expect(umount()).ShouldNot(HaveOccurred())
			lst, _ = mounter.List()
			Expect(len(lst)).To(Equal(0))
		})
		It("Remounts a partition with RW", func() {
			err := el.MountPartition(parts.OEM)
			Expect(err).To(BeNil())
			lst, _ := mounter.List()
			Expect(len(lst)).To(Equal(1))

			umount, err := el.MountRWPartition(parts.OEM)
			Expect(err).To(BeNil())
			lst, _ = mounter.List()
			// fake mounter is not merging remounts it just appends
			Expect(len(lst)).To(Equal(2))
			Expect(lst[1].Opts).To(Equal([]string{"remount", "rw"}))

			Expect(umount()).ShouldNot(HaveOccurred())
			// This went to syscall so it wont appears on the mounter list
			Expect(syscall.WasMountCalledWith(parts.OEM.MountPoint, parts.OEM.MountPoint, "", unix.MS_REMOUNT|unix.MS_RDONLY|unix.MS_BIND, "")).To(BeTrue())
		})
		It("Fails to mount a partition", func() {
			mounter.ErrorOnMount = true
			_, err := el.MountRWPartition(parts.OEM)
			Expect(err).Should(HaveOccurred())
		})
		It("Fails to remount a partition", func() {
			err := el.MountPartition(parts.OEM)
			Expect(err).To(BeNil())
			lst, _ := mounter.List()
			Expect(len(lst)).To(Equal(1))

			mounter.ErrorOnMount = true
			_, err = el.MountRWPartition(parts.OEM)
			Expect(err).Should(HaveOccurred())
			lst, _ = mounter.List()
			Expect(len(lst)).To(Equal(1))
		})
	})
	Describe("MountPartitions", Label("MountPartitions", "disk", "partition", "mount"), func() {
		var el *elemental.Elemental
		var parts SdkPartitions.ElementalPartitions
		BeforeEach(func() {
			spec := &v1.InstallSpec{}
			parts = agentConfig.NewInstallElementalPartitions(logger, spec)

			err := fsutils.MkdirAll(fs, "/some", cnst.DirPerm)
			Expect(err).ToNot(HaveOccurred())
			_, err = fs.Create("/some/device")
			Expect(err).ToNot(HaveOccurred())

			parts.OEM.Path = "/dev/device2"
			parts.Recovery.Path = "/dev/device3"
			parts.State.Path = "/dev/device4"
			parts.Persistent.Path = "/dev/device5"

			el = elemental.NewElemental(config)
		})

		It("Mounts disk partitions", func() {
			err := el.MountPartitions(parts.PartitionsByMountPoint(false))
			Expect(err).To(BeNil())
			lst, _ := mounter.List()
			Expect(len(lst)).To(Equal(4))
		})

		It("Mounts disk partitions excluding recovery", func() {
			err := el.MountPartitions(parts.PartitionsByMountPoint(false, parts.Recovery))
			Expect(err).To(BeNil())
			lst, _ := mounter.List()
			for _, i := range lst {
				Expect(i.Path).NotTo(Equal("/dev/device3"))
			}
		})

		It("Fails if some partition resists to mount ", func() {
			mounter.ErrorOnMount = true
			err := el.MountPartitions(parts.PartitionsByMountPoint(false))
			Expect(err).NotTo(BeNil())
		})

		It("Fails if oem partition is not found ", func() {
			parts.OEM.Path = ""
			err := el.MountPartitions(parts.PartitionsByMountPoint(false))
			Expect(err).NotTo(BeNil())
		})
	})
	Describe("UnmountPartitions", Label("UnmountPartitions", "disk", "partition", "unmount"), func() {
		var el *elemental.Elemental
		var parts SdkPartitions.ElementalPartitions
		BeforeEach(func() {
			spec := &v1.InstallSpec{}
			parts = agentConfig.NewInstallElementalPartitions(logger, spec)

			err := fsutils.MkdirAll(fs, "/some", cnst.DirPerm)
			Expect(err).ToNot(HaveOccurred())
			_, err = fs.Create("/some/device")
			Expect(err).ToNot(HaveOccurred())

			parts.OEM.Path = "/dev/device2"
			parts.Recovery.Path = "/dev/device3"
			parts.State.Path = "/dev/device4"
			parts.Persistent.Path = "/dev/device5"

			el = elemental.NewElemental(config)
			err = el.MountPartitions(parts.PartitionsByMountPoint(false))
			Expect(err).ToNot(HaveOccurred())
		})

		It("Unmounts disk partitions", func() {
			err := el.UnmountPartitions(parts.PartitionsByMountPoint(true))
			Expect(err).To(BeNil())
			lst, _ := mounter.List()
			Expect(len(lst)).To(Equal(0))
		})

		It("Fails to unmount disk partitions", func() {
			mounter.ErrorOnUnmount = true
			err := el.UnmountPartitions(parts.PartitionsByMountPoint(true))
			Expect(err).NotTo(BeNil())
		})

		It("Retries unmounting a busy partition", func() {
			DeferCleanup(elemental.SetUnmountBusyDelay(0))
			busy := &busyMounter{ErrorMounter: mounter, busy: 3}
			config.Mounter = busy
			Expect(el.UnmountPartition(parts.State)).To(Succeed())
			Expect(busy.calls).To(Equal(4))
			notMnt, _ := mounter.IsLikelyNotMountPoint(parts.State.MountPoint)
			Expect(notMnt).To(BeTrue())
		})
	})
	Describe("MountImage", Label("MountImage", "mount", "image"), func() {
		var el *elemental.Elemental
		var img *sdkImages.Image
		BeforeEach(func() {
			el = elemental.NewElemental(config)
			img = &sdkImages.Image{MountPoint: "/some/mountpoint", File: "/image.file"}
			Expect(fs.WriteFile("/image.file", []byte{}, cnst.FilePerm)).To(Succeed())
		})

		It("Mounts file system image", func() {
			err := el.MountImage(img)
			Expect(err).To(BeNil())
			Expect(img.LoopDevice).To(Equal(fmt.Sprintf("/dev/loop%d", devLoopInt)), litter.Sdump(img))
		})

		It("Fails to set a loop device", Label("loop"), func() {
			// Return error on syscall call
			syscall.ReturnValue = 10
			Expect(el.MountImage(img)).NotTo(BeNil())
			Expect(img.LoopDevice).To(Equal(""))
		})

		It("Fails to mount a loop device", Label("loop"), func() {
			unloopCalled := false
			syscall.SideEffectSyscall = func(trap, a1, a2, a3 uintptr) (r1, r2 uintptr, err sc.Errno) {
				if trap == sc.SYS_IOCTL && a2 == unix.LOOP_CTL_GET_FREE {
					return uintptr(devLoopInt), 0, 0
				}
				if trap == sc.SYS_IOCTL && a2 == unix.LOOP_CLR_FD {
					unloopCalled = true
				}
				return 0, 0, 0
			}
			mounter.ErrorOnMount = true
			Expect(el.MountImage(img)).NotTo(BeNil())
			Expect(unloopCalled).To(BeTrue())
			Expect(img.LoopDevice).To(Equal(""))
		})

		It("Reports mount and loop cleanup errors", Label("loop"), func() {
			syscall.SideEffectSyscall = func(trap, a1, a2, a3 uintptr) (r1, r2 uintptr, err sc.Errno) {
				if trap == sc.SYS_IOCTL && a2 == unix.LOOP_CTL_GET_FREE {
					return uintptr(devLoopInt), 0, 0
				}
				if trap == sc.SYS_IOCTL && a2 == unix.LOOP_CLR_FD {
					return 0, 0, sc.EIO
				}
				return 0, 0, 0
			}
			mounter.ErrorOnMount = true

			err := el.MountImage(img)

			Expect(err).To(MatchError(And(
				ContainSubstring("mount error"),
				ContainSubstring("input/output error"),
			)))
			Expect(img.LoopDevice).To(Equal(""))
		})
	})
	Describe("UnmountImage", Label("UnmountImage", "mount", "image"), func() {
		var el *elemental.Elemental
		var img *sdkImages.Image
		BeforeEach(func() {
			el = elemental.NewElemental(config)
			img = &sdkImages.Image{MountPoint: "/some/mountpoint", File: "/image.file"}
			Expect(fs.WriteFile("/image.file", []byte{}, cnst.FilePerm)).To(Succeed())
			Expect(el.MountImage(img)).To(BeNil())
			Expect(img.LoopDevice).To(Equal(fmt.Sprintf("/dev/loop%d", devLoopInt)))
		})

		It("Unmounts file system image", func() {
			Expect(el.UnmountImage(img)).To(BeNil())
			Expect(img.LoopDevice).To(Equal(""))
		})

		It("Fails to unmount a mountpoint", func() {
			mounter.ErrorOnUnmount = true
			Expect(el.UnmountImage(img)).NotTo(BeNil())
		})

		It("Fails to unset a loop device", Label("loop"), func() {
			syscall.ReturnValue = 10
			Expect(el.UnmountImage(img)).NotTo(BeNil())
		})

		Context("when the mountpoint is busy", func() {
			BeforeEach(func() {
				DeferCleanup(elemental.SetUnmountBusyDelay(0))
			})

			It("Retries until the unmount succeeds", func() {
				busy := &busyMounter{ErrorMounter: mounter, busy: 3}
				config.Mounter = busy
				Expect(el.UnmountImage(img)).To(Succeed())
				Expect(busy.calls).To(Equal(4))
				Expect(img.LoopDevice).To(Equal(""))
			})

			It("Gives up after a bounded number of attempts", func() {
				busy := &busyMounter{ErrorMounter: mounter, busy: elemental.UnmountBusyAttempts + 10}
				config.Mounter = busy
				err := el.UnmountImage(img)
				Expect(err).To(MatchError(ContainSubstring("target is busy")))
				Expect(busy.calls).To(Equal(elemental.UnmountBusyAttempts))
				Expect(img.LoopDevice).NotTo(BeEmpty())
			})

			It("Retries on a plain EBUSY error", func() {
				busy := &busyMounter{ErrorMounter: mounter, err: sc.EBUSY}
				config.Mounter = busy
				Expect(el.UnmountImage(img)).To(MatchError(sc.EBUSY))
				Expect(busy.calls).To(Equal(elemental.UnmountBusyAttempts))
			})

			It("Does not retry other errors", func() {
				busy := &busyMounter{ErrorMounter: mounter, err: errors.New("unmount failed: exit status 32\nOutput: umount: /x: not mounted.")}
				config.Mounter = busy
				Expect(el.UnmountImage(img)).To(MatchError(ContainSubstring("not mounted")))
				Expect(busy.calls).To(Equal(1))
			})
		})
	})
	Describe("CreateFileSystemImage", Label("CreateFileSystemImage", "image"), func() {
		var el *elemental.Elemental
		var img *sdkImages.Image
		BeforeEach(func() {
			img = &sdkImages.Image{
				Label:      cnst.ActiveLabel,
				Size:       32,
				File:       filepath.Join(cnst.StateDir, "cOS", cnst.ActiveImgFile),
				FS:         cnst.LinuxImgFs,
				MountPoint: cnst.ActiveDir,
				Source:     sdkImages.NewDirSrc(cnst.IsoBaseTree),
			}
			_ = fsutils.MkdirAll(fs, cnst.IsoBaseTree, cnst.DirPerm)
			el = elemental.NewElemental(config)
		})

		It("Creates a new file system image", func() {
			_, err := fs.Stat(img.File)
			Expect(err).NotTo(BeNil())
			err = el.CreateFileSystemImage(img)
			Expect(err).To(BeNil())
			stat, err := fs.Stat(img.File)
			Expect(err).To(BeNil())
			Expect(stat.Size()).To(Equal(int64(32 * 1024 * 1024)))
		})

		It("Fails formatting a file system image", Label("format"), func() {
			runner.ReturnError = errors.New("run error")
			_, err := fs.Stat(img.File)
			Expect(err).NotTo(BeNil())
			err = el.CreateFileSystemImage(img)
			Expect(err).NotTo(BeNil())
			_, err = fs.Stat(img.File)
			Expect(err).NotTo(BeNil())
		})
	})
	Describe("FormatPartition", Label("FormatPartition", "partition", "format"), func() {
		It("Reformats an already existing partition", func() {
			el := elemental.NewElemental(config)
			part := &SdkPartitions.Partition{
				Path:            "/dev/device1",
				FS:              "ext4",
				FilesystemLabel: "MY_LABEL",
			}
			Expect(el.FormatPartition(part)).To(BeNil())
		})

	})
	Describe("PartitionAndFormatDevice", Label("PartitionAndFormatDevice", "partition", "format"), func() {
		var cInit *v1mock.FakeCloudInitRunner
		var install *v1.InstallSpec
		var err error
		var el *elemental.Elemental
		var tmpDir string

		BeforeEach(func() {
			cInit = &v1mock.FakeCloudInitRunner{ExecStages: []string{}, Error: false}
			config.CloudInitRunner = cInit
			tmpDir, err = os.MkdirTemp("", "elements-*")
			Expect(err).To(BeNil())
			Expect(os.RemoveAll(filepath.Join(tmpDir, "/test.img"))).ToNot(HaveOccurred())
			// at least 2Gb in size as state is set to 1G
			_, err = fileBackend.CreateFromPath(filepath.Join(tmpDir, "/test.img"), 2*1024*1024*1024)
			Expect(err).ToNot(HaveOccurred())
			config.Install.Device = filepath.Join(tmpDir, "/test.img")
			install, err = agentConfig.NewInstallSpec(config)
			Expect(err).ToNot(HaveOccurred())
			install.Target = filepath.Join(tmpDir, "/test.img")
			el = elemental.NewElemental(config)
		})

		AfterEach(func() {
			Expect(os.RemoveAll(tmpDir)).ToNot(HaveOccurred())
		})

		It("Successfully creates partitions and formats them, EFI boot", func() {
			install.PartTable = sdkConstants.GPT
			install.Firmware = sdkConstants.EFI
			Expect(install.Partitions.SetFirmwarePartitions(sdkConstants.EFI, sdkConstants.GPT)).To(BeNil())
			Expect(el.PartitionAndFormatDevice(install)).To(BeNil())
			disk, err := fileBackend.OpenFromPath(filepath.Join(tmpDir, "/test.img"), true)
			defer disk.Close()
			table, err := gpt.Read(disk, int(diskfs.SectorSize512), int(diskfs.SectorSize512))
			Expect(err).ToNot(HaveOccurred())
			// check that its type GPT
			Expect(table.Type()).To(Equal("gpt"))
			// Expect the disk UUID to be constant
			Expect(strings.ToLower(table.UUID())).To(Equal(strings.ToLower(cnst.DiskUUID)))
			// 5 partitions (boot, oem, recovery, state and persistent)
			Expect(len(table.GetPartitions())).To(Equal(5))
			// Cast the boot partition into specific type to check the type and such
			part := table.GetPartitions()[0]
			partition, ok := part.(*gpt.Partition)
			Expect(ok).To(BeTrue())
			// Should be efi type
			Expect(partition.Type).To(Equal(gpt.EFISystemPartition))
			// should have boot label
			Expect(partition.Name).To(Equal(cnst.EfiPartName))
			// Should have predictable UUID
			Expect(strings.ToLower(partition.UUID())).To(Equal(strings.ToLower(uuid.NewV5(uuid.NamespaceURL, cnst.EfiLabel).String())))
			// Check the rest have the proper types
			for i := 1; i < len(table.GetPartitions()); i++ {
				part := table.GetPartitions()[i]
				partition, ok := part.(*gpt.Partition)
				Expect(ok).To(BeTrue())
				// all of them should have the Linux fs type
				Expect(partition.Type).To(Equal(gpt.LinuxFilesystem))
			}
		})
		Describe("EFI system partition check", func() {
			var restore func()

			BeforeEach(func() {
				restore = elemental.SetPartLabelDevice(func(name string) (string, error) {
					return "/dev/" + name, nil
				})
			})

			AfterEach(func() { restore() })

			It("fails when the formatted ESP is FAT32 with too few clusters for UEFI", func() {
				install.PartTable = sdkConstants.GPT
				install.Firmware = sdkConstants.EFI
				Expect(install.Partitions.SetFirmwarePartitions(sdkConstants.EFI, sdkConstants.GPT)).To(BeNil())
				// mkfs.vfat output on a 4096-byte-sector device: 16346 clusters
				Expect(fs.WriteFile("/dev/efi", partitioner.FAT32BootSector(16346), 0o644)).To(Succeed())

				err := el.PartitionAndFormatDevice(install)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("UEFI firmware will not mount the EFI system partition on /dev/efi"))
			})

			It("succeeds when the formatted ESP is a FAT32 volume UEFI accepts", func() {
				install.PartTable = sdkConstants.GPT
				install.Firmware = sdkConstants.EFI
				Expect(install.Partitions.SetFirmwarePartitions(sdkConstants.EFI, sdkConstants.GPT)).To(BeNil())
				Expect(fs.WriteFile("/dev/efi", partitioner.FAT32BootSector(65525), 0o644)).To(Succeed())

				Expect(el.PartitionAndFormatDevice(install)).To(Succeed())
			})

			It("does not check an extra partition named efi that is not FAT", func() {
				install.PartTable = sdkConstants.GPT
				install.Firmware = sdkConstants.BIOS
				Expect(install.Partitions.SetFirmwarePartitions(sdkConstants.BIOS, sdkConstants.GPT)).To(BeNil())
				install.ExtraPartitions = SdkPartitions.PartitionList{
					{Name: sdkConstants.EfiPartName, FilesystemLabel: "DATA", FS: "ext4", Size: 64},
				}
				// an ext4 volume starts with a zeroed boot block
				Expect(fs.WriteFile("/dev/efi", make([]byte, 1024), 0o644)).To(Succeed())

				Expect(el.PartitionAndFormatDevice(install)).To(Succeed())
			})

			It("does not check a FAT extra partition with another name", func() {
				install.PartTable = sdkConstants.GPT
				install.Firmware = sdkConstants.EFI
				Expect(install.Partitions.SetFirmwarePartitions(sdkConstants.EFI, sdkConstants.GPT)).To(BeNil())
				install.ExtraPartitions = SdkPartitions.PartitionList{
					{Name: "data", FilesystemLabel: "DATA", FS: sdkConstants.EfiFs, Size: 64},
				}
				Expect(fs.WriteFile("/dev/efi", partitioner.FAT32BootSector(65525), 0o644)).To(Succeed())
				Expect(fs.WriteFile("/dev/data", partitioner.FAT32BootSector(16346), 0o644)).To(Succeed())

				Expect(el.PartitionAndFormatDevice(install)).To(Succeed())
			})
		})
		Describe("device-mapper target", func() {
			var restoreLabel func()
			var restoreDM func()

			BeforeEach(func() {
				restoreDM = func() {}
				restoreLabel = elemental.SetPartLabelDevice(func(name string) (string, error) {
					return "/dev/" + name, nil
				})
				install.PartTable = sdkConstants.GPT
				install.Firmware = sdkConstants.BIOS
				Expect(install.Partitions.SetFirmwarePartitions(sdkConstants.BIOS, sdkConstants.GPT)).To(BeNil())
			})

			AfterEach(func() {
				restoreDM()
				restoreLabel()
			})

			It("creates the partition devices with kpartx after udev settles", func() {
				restoreDM = elemental.SetIsDeviceMapper(func(string) bool { return true })
				Expect(el.PartitionAndFormatDevice(install)).To(Succeed())
				Expect(runner.Cmds()).To(ContainElements(
					[]string{"udevadm", "settle"},
					[]string{"kpartx", "-a", install.Target},
				))
				cmds := runner.Cmds()
				kpartx := -1
				for idx, cmd := range cmds {
					if len(cmd) > 0 && cmd[0] == "kpartx" {
						kpartx = idx
					}
				}
				Expect(kpartx).To(BeNumerically(">", 0))
				Expect(kpartx).To(BeNumerically("<", len(cmds)-1))
				Expect(cmds[kpartx-1]).To(Equal([]string{"udevadm", "settle"}))
				Expect(cmds[kpartx+1]).To(Equal([]string{"udevadm", "settle"}))
				for _, cmd := range cmds[:kpartx] {
					Expect(cmd[0]).ToNot(HavePrefix("mkfs"))
				}
			})

			It("fails when kpartx fails", func() {
				restoreDM = elemental.SetIsDeviceMapper(func(string) bool { return true })
				runner.SideEffect = func(cmd string, args ...string) ([]byte, error) {
					if cmd == "kpartx" {
						return []byte("device busy"), errors.New("exit status 1")
					}
					return []byte{}, nil
				}
				err := el.PartitionAndFormatDevice(install)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("device-mapper disk " + install.Target))
				for _, cmd := range runner.Cmds() {
					Expect(cmd[0]).ToNot(HavePrefix("mkfs"))
				}
			})

			It("does not run kpartx on another disk", func() {
				restoreDM = elemental.SetIsDeviceMapper(func(string) bool { return false })
				Expect(el.PartitionAndFormatDevice(install)).To(Succeed())
				for _, cmd := range runner.Cmds() {
					Expect(cmd[0]).ToNot(Equal("kpartx"))
				}
			})
		})
		It("Preserves PARTLABEL on an extra partition when persistent has a fixed size (kairos-io/kairos#4257)", func() {
			// Re-create a bigger backing file: the default 2GiB one is not
			// large enough to hold the state/recovery defaults plus a fixed
			// persistent + a fixed extra partition.
			imgPath := filepath.Join(tmpDir, "/test.img")
			Expect(os.RemoveAll(imgPath)).ToNot(HaveOccurred())
			_, err = fileBackend.CreateFromPath(imgPath, 8*1024*1024*1024)
			Expect(err).ToNot(HaveOccurred())

			install.PartTable = sdkConstants.GPT
			install.Firmware = sdkConstants.EFI
			Expect(install.Partitions.SetFirmwarePartitions(sdkConstants.EFI, sdkConstants.GPT)).To(BeNil())

			// This is the config from the bug report, scaled down: both
			// persistent and the extra partition have a fixed size, so the
			// extra is written to disk as the LAST partition with a fixed
			// size instead of expanding to fill.
			install.Partitions.Persistent.Size = 1024
			install.ExtraPartitions = SdkPartitions.PartitionList{
				{
					Name:            "data_partition",
					FilesystemLabel: "SYSTEM_DATA",
					FS:              "ext4",
					Size:            1024,
				},
			}

			Expect(el.PartitionAndFormatDevice(install)).To(BeNil())

			disk, err := fileBackend.OpenFromPath(imgPath, true)
			Expect(err).ToNot(HaveOccurred())
			defer disk.Close()
			table, err := gpt.Read(disk, int(diskfs.SectorSize512), int(diskfs.SectorSize512))
			Expect(err).ToNot(HaveOccurred())

			var data *gpt.Partition
			var persistent *gpt.Partition
			for _, raw := range table.GetPartitions() {
				p := raw.(*gpt.Partition)
				switch p.Name {
				case "data_partition":
					data = p
				case sdkConstants.PersistentPartName:
					persistent = p
				}
			}

			Expect(data).ToNot(BeNil(),
				"extra partition data_partition missing from on-disk GPT — PARTLABEL will not resolve via /dev/disk/by-partlabel")
			Expect(data.Name).To(Equal("data_partition"))

			const sectorSize uint64 = 512
			const mib = uint64(1024 * 1024)
			dataBytes := (data.End - data.Start + 1) * sectorSize
			Expect(dataBytes).To(BeNumerically("<=", 1024*mib),
				"extra data_partition grew beyond its configured 1024 MiB size")

			Expect(persistent).ToNot(BeNil())
			persistentBytes := (persistent.End - persistent.Start + 1) * sectorSize
			Expect(persistentBytes).To(Equal(1024*mib),
				"persistent should keep its configured 1024 MiB size")
		})
		It("Refuses config when persistent + extras exceed target disk size", func() {
			// 4 GiB disk is not enough to hold state/recovery defaults plus a
			// 3 GiB persistent + 3 GiB extra partition. Sanitize() must
			// catch it before we go anywhere near the partitioner.
			imgPath := filepath.Join(tmpDir, "/test.img")
			Expect(os.RemoveAll(imgPath)).ToNot(HaveOccurred())
			_, err = fileBackend.CreateFromPath(imgPath, 4*1024*1024*1024)
			Expect(err).ToNot(HaveOccurred())

			install.PartTable = sdkConstants.GPT
			install.Firmware = sdkConstants.EFI
			Expect(install.Partitions.SetFirmwarePartitions(sdkConstants.EFI, sdkConstants.GPT)).To(BeNil())

			install.Partitions.Persistent.Size = 3 * 1024
			install.ExtraPartitions = SdkPartitions.PartitionList{
				{
					Name:            "data_partition",
					FilesystemLabel: "SYSTEM_DATA",
					FS:              "ext4",
					Size:            3 * 1024,
				},
			}

			// Sanitize can't consult a ghw fixture in this test, so
			// checkPartitionsFitTargetDisk is skipped there — exercise
			// the disk-open path instead by going straight to
			// PartitionAndFormatDevice on a too-small image.
			err = el.PartitionAndFormatDevice(install)
			if err == nil {
				// Not failing outright means partitions ended up outside
				// the disk. Read the GPT back and confirm the corruption
				// so the test names the exact failure mode.
				disk, dErr := fileBackend.OpenFromPath(imgPath, true)
				Expect(dErr).ToNot(HaveOccurred())
				defer disk.Close()
				table, tErr := gpt.Read(disk, int(diskfs.SectorSize512), int(diskfs.SectorSize512))
				Expect(tErr).ToNot(HaveOccurred())
				diskSectors := uint64(4*1024*1024*1024) / 512
				for _, raw := range table.GetPartitions() {
					p := raw.(*gpt.Partition)
					if p.Name == "" {
						continue
					}
					Expect(p.End).To(BeNumerically("<", diskSectors),
						fmt.Sprintf("partition %q end=%d overflows disk sector count %d — GPT is corrupted",
							p.Name, p.End, diskSectors))
				}
				Fail("PartitionAndFormatDevice accepted a layout larger than the target disk; " +
					"kairos-io/kairos#4257: silent overflow corrupts the on-disk GPT and drops PARTLABELs")
			}
			Expect(err).To(HaveOccurred())
		})
		It("Writes a partition-fit-checkable disk when persistent + extras fit", func() {
			// Positive control for the previous case: same layout but
			// on a disk that can actually hold everything.
			imgPath := filepath.Join(tmpDir, "/test.img")
			Expect(os.RemoveAll(imgPath)).ToNot(HaveOccurred())
			_, err = fileBackend.CreateFromPath(imgPath, 12*1024*1024*1024)
			Expect(err).ToNot(HaveOccurred())

			install.PartTable = sdkConstants.GPT
			install.Firmware = sdkConstants.EFI
			Expect(install.Partitions.SetFirmwarePartitions(sdkConstants.EFI, sdkConstants.GPT)).To(BeNil())

			install.Partitions.Persistent.Size = 3 * 1024
			install.ExtraPartitions = SdkPartitions.PartitionList{
				{
					Name:            "data_partition",
					FilesystemLabel: "SYSTEM_DATA",
					FS:              "ext4",
					Size:            3 * 1024,
				},
			}

			Expect(el.PartitionAndFormatDevice(install)).To(BeNil())
		})
		It("Successfully creates partitions and formats them, BIOS boot", func() {
			install.PartTable = sdkConstants.GPT
			install.Firmware = sdkConstants.BIOS
			Expect(install.Partitions.SetFirmwarePartitions(sdkConstants.BIOS, sdkConstants.GPT)).To(BeNil())
			Expect(el.PartitionAndFormatDevice(install)).To(BeNil())
			disk, err := fileBackend.OpenFromPath(filepath.Join(tmpDir, "/test.img"), true)
			defer disk.Close()
			Expect(err).ToNot(HaveOccurred())
			table, err := gpt.Read(disk, int(diskfs.SectorSize512), int(diskfs.SectorSize512))
			Expect(err).ToNot(HaveOccurred())
			// check that its type GPT
			Expect(table.Type()).To(Equal("gpt"))
			// Expect the disk UUID to be constant
			Expect(strings.ToLower(table.UUID())).To(Equal(strings.ToLower(cnst.DiskUUID)))
			// 5 partitions (boot, oem, recovery, state and persistent)
			Expect(len(table.GetPartitions())).To(Equal(5))
			// Cast the boot partition into specific type to check the type and such
			part := table.GetPartitions()[0]
			partition, ok := part.(*gpt.Partition)
			Expect(ok).To(BeTrue())
			// Should be BIOS boot type
			Expect(partition.Type).To(Equal(gpt.BIOSBoot))
			// should have boot label
			Expect(partition.Name).To(Equal(cnst.BiosPartName))
			// Should have predictable UUID
			Expect(strings.ToLower(partition.UUID())).To(Equal(strings.ToLower(uuid.NewV5(uuid.NamespaceURL, cnst.EfiLabel).String())))
			for i := 1; i < len(table.GetPartitions()); i++ {
				part := table.GetPartitions()[i]
				partition, ok := part.(*gpt.Partition)
				Expect(ok).To(BeTrue())
				// all of them should have the Linux fs type
				Expect(partition.Type).To(Equal(gpt.LinuxFilesystem))
			}
		})
		It("defaults an extra partition with no fs set to ext2", func() {
			install.PartTable = sdkConstants.GPT
			install.Firmware = sdkConstants.EFI
			Expect(install.Partitions.SetFirmwarePartitions(sdkConstants.EFI, sdkConstants.GPT)).To(BeNil())
			install.ExtraPartitions = SdkPartitions.PartitionList{
				&SdkPartitions.Partition{
					Name:            "data_partition",
					FilesystemLabel: "SYSTEM_DATA",
					Size:            100,
				},
			}
			runner.ClearCmds()
			Expect(el.PartitionAndFormatDevice(install)).To(BeNil())

			disk, err := fileBackend.OpenFromPath(filepath.Join(tmpDir, "/test.img"), true)
			Expect(err).ToNot(HaveOccurred())
			defer disk.Close()
			table, err := gpt.Read(disk, int(diskfs.SectorSize512), int(diskfs.SectorSize512))
			Expect(err).ToNot(HaveOccurred())
			// The extra partition is created, on top of the 5 default ones
			Expect(len(table.GetPartitions())).To(Equal(6))
			names := []string{}
			for _, p := range table.GetPartitions() {
				names = append(names, p.(*gpt.Partition).Name)
			}
			Expect(names).To(ContainElement("data_partition"))
			Expect(runner.IncludesCmds([][]string{{"mkfs.ext2", "-L", "SYSTEM_DATA"}})).To(Succeed())
		})
		It("leaves extra partitions with noformat filesystem values unformatted", func() {
			install.PartTable = sdkConstants.GPT
			install.Firmware = sdkConstants.EFI
			Expect(install.Partitions.SetFirmwarePartitions(sdkConstants.EFI, sdkConstants.GPT)).To(BeNil())
			install.ExtraPartitions = SdkPartitions.PartitionList{
				&SdkPartitions.Partition{Name: "dash_partition", FS: "-", Size: 100},
				&SdkPartitions.Partition{Name: "none_partition", FS: "none", Size: 100},
				&SdkPartitions.Partition{Name: "noformat_partition", FS: "noformat", Size: 100},
			}
			runner.ClearCmds()
			Expect(el.PartitionAndFormatDevice(install)).To(BeNil())

			for _, fs := range []string{"-", "none", "noformat"} {
				Expect(runner.IncludesCmds([][]string{{"mkfs." + fs}})).To(HaveOccurred())
			}
		})
		It("does not leak the disk file descriptor when NewPartitionTable fails (kairos-io/kairos#4610)", func() {
			if runtime.GOOS != "linux" {
				Skip("fd accounting via /proc/self/fd is Linux-only")
			}
			// An invalid partition table type makes disk.NewPartitionTable
			// fail immediately, which is the first error return after
			// partitioner.NewDisk has already opened the target device.
			install.PartTable = "not-a-real-partition-table-type"

			before := countOpenFDsForPath(install.Target)
			Expect(before).To(BeNumerically(">=", 0))

			err := el.PartitionAndFormatDevice(install)
			Expect(err).To(MatchError(ContainSubstring("invalid partition type")))

			after := countOpenFDsForPath(install.Target)
			Expect(after).To(Equal(before),
				"the disk fd opened by partitioner.NewDisk must be closed before returning an error")
		})
	})
	Describe("DeployImage", Label("DeployImage"), func() {
		var el *elemental.Elemental
		var img *sdkImages.Image
		var cmdFail string
		BeforeEach(func() {
			sourceDir, err := fsutils.TempDir(fs, "", "elemental")
			Expect(err).ShouldNot(HaveOccurred())
			destDir, err := fsutils.TempDir(fs, "", "elemental")
			Expect(err).ShouldNot(HaveOccurred())
			cmdFail = ""
			el = elemental.NewElemental(config)
			img = &sdkImages.Image{
				FS:         cnst.LinuxImgFs,
				Size:       16,
				Source:     sdkImages.NewDirSrc(sourceDir),
				MountPoint: destDir,
				File:       filepath.Join(destDir, "image.img"),
				Label:      "some_label",
			}
			runner.SideEffect = func(cmd string, args ...string) ([]byte, error) {
				if cmdFail == cmd {
					return []byte{}, errors.New("Command failed")
				}
				switch cmd {
				default:
					GinkgoWriter.Println(fmt.Sprintf("Command %s called but we dont catch it", cmd))
					return []byte{}, nil
				}
			}
		})
		It("Deploys an image from a directory and leaves it mounted", func() {
			Expect(el.DeployImage(img, true)).To(BeNil())
		})
		It("Deploys an image from a directory and leaves it unmounted", func() {
			Expect(el.DeployImage(img, false)).To(BeNil())
		})
		It("Passes the excludes to the image extractor for a docker source", Label("docker"), func() {
			img.Source = sdkImages.NewDockerSrc("docker/image:latest")
			_, err := el.DeployImage(img, true, "/var/lib/foo", "/home")
			Expect(err).ToNot(HaveOccurred())
			Expect(extractor.WasCalledWithExtractCall(v1mock.ExtractCall{
				ImageRef:    "docker/image:latest",
				Destination: img.MountPoint,
				PlatformRef: config.Platform.String(),
				Excludes:    []string{"/var/lib/foo", "/home"},
			})).To(BeTrue(), fmt.Sprintf("%+v", extractor.ClientCalls))
		})
		It("Deploys an squashfs image from a directory", func() {
			img.FS = cnst.SquashFs
			Expect(el.DeployImage(img, false)).To(BeNil())
			// The source is a temp directory with a random suffix, so assert
			// the arguments that are fixed. There is no -comp: Sanitize drops
			// the compression options unless squash-no-compression is off.
			Expect(squashfsArgs(runner)).To(Equal([]string{img.File, "-b", "1024k"}))
		})
		It("Keeps the squashfs tree until UnmountImage when left mounted", func() {
			img.FS = cnst.SquashFs
			mountPoint := img.MountPoint
			_, err := el.DeployImage(img, true)
			Expect(err).To(BeNil())
			Expect(squashfsArgs(runner)).To(BeNil())

			tree := img.MountPoint
			Expect(tree).ToNot(Equal(mountPoint))
			Expect(fsutils.Exists(fs, filepath.Join(tree, "tmp"))).To(BeTrue())
			Expect(fs.WriteFile(filepath.Join(tree, "added.file"), []byte("x"), cnst.FilePerm)).To(Succeed())

			runner.SideEffect = func(cmd string, args ...string) ([]byte, error) {
				if cmd == "mksquashfs" {
					Expect(args[0]).To(Equal(tree))
					Expect(fsutils.Exists(fs, filepath.Join(tree, "added.file"))).To(BeTrue())
				}
				return []byte{}, nil
			}
			Expect(el.UnmountImage(img)).To(Succeed())
			Expect(squashfsArgs(runner)).To(Equal([]string{img.File, "-b", "1024k"}))
			Expect(fsutils.Exists(fs, tree)).To(BeFalse())
			Expect(img.MountPoint).To(Equal(mountPoint))

			runner.ClearCmds()
			Expect(el.UnmountImage(img)).To(Succeed())
			Expect(squashfsArgs(runner)).To(BeNil())
		})
		It("Drops the squashfs tree without building it on DiscardImage", func() {
			img.FS = cnst.SquashFs
			mountPoint := img.MountPoint
			_, err := el.DeployImage(img, true)
			Expect(err).To(BeNil())
			tree := img.MountPoint
			Expect(tree).ToNot(Equal(mountPoint))
			Expect(fsutils.Exists(fs, tree)).To(BeTrue())

			Expect(el.DiscardImage(img)).To(Succeed())
			Expect(squashfsArgs(runner)).To(BeNil())
			Expect(fsutils.Exists(fs, tree)).To(BeFalse())
			Expect(fsutils.Exists(fs, img.File)).To(BeFalse())
			Expect(img.MountPoint).To(Equal(mountPoint))

			Expect(el.UnmountImage(img)).To(Succeed())
			Expect(squashfsArgs(runner)).To(BeNil())
		})
		It("Unmounts a mounted image on DiscardImage", func() {
			_, err := el.DeployImage(img, true)
			Expect(err).To(BeNil())
			Expect(img.LoopDevice).ToNot(BeEmpty())
			notMnt, _ := mounter.IsLikelyNotMountPoint(img.MountPoint)
			Expect(notMnt).To(BeFalse())

			Expect(el.DiscardImage(img)).To(Succeed())
			Expect(img.LoopDevice).To(BeEmpty())
			notMnt, _ = mounter.IsLikelyNotMountPoint(img.MountPoint)
			Expect(notMnt).To(BeTrue())
		})
		It("Removes the squashfs tree when building it on UnmountImage fails", func() {
			img.FS = cnst.SquashFs
			_, err := el.DeployImage(img, true)
			Expect(err).To(BeNil())
			tree := img.MountPoint

			cmdFail = "mksquashfs"
			Expect(el.UnmountImage(img)).ToNot(Succeed())
			Expect(fsutils.Exists(fs, tree)).To(BeFalse())
		})
		It("Removes the squashfs tree when deploying it fails", func() {
			staging := "/staging"
			Expect(fsutils.MkdirAll(fs, staging, cnst.DirPerm)).To(Succeed())
			if old, ok := os.LookupEnv("TMPDIR"); ok {
				DeferCleanup(os.Setenv, "TMPDIR", old)
			} else {
				DeferCleanup(os.Unsetenv, "TMPDIR")
			}
			Expect(os.Setenv("TMPDIR", staging)).To(Succeed())

			img.FS = cnst.SquashFs
			mountPoint := img.MountPoint
			cmdFail = "rsync"
			_, err := el.DeployImage(img, true)
			Expect(err).NotTo(BeNil())
			Expect(img.MountPoint).To(Equal(mountPoint))
			entries, err := fs.ReadDir(staging)
			Expect(err).To(BeNil())
			Expect(entries).To(BeEmpty())
		})
		It("Deploys a file image and mounts it", func() {
			sourceImg := "/source.img"
			_, err := fs.Create(sourceImg)
			Expect(err).To(BeNil())
			destDir, err := fsutils.TempDir(fs, "", "elemental")
			Expect(err).To(BeNil())
			img.Source = sdkImages.NewFileSrc(sourceImg)
			img.MountPoint = destDir
			Expect(el.DeployImage(img, true)).To(BeNil())
		})
		It("Deploys a file image and fails to mount it", func() {
			sourceImg := "/source.img"
			_, err := fs.Create(sourceImg)
			Expect(err).To(BeNil())
			destDir, err := fsutils.TempDir(fs, "", "elemental")
			Expect(err).To(BeNil())
			img.Source = sdkImages.NewFileSrc(sourceImg)
			img.MountPoint = destDir
			mounter.ErrorOnMount = true
			_, err = el.DeployImage(img, true)
			Expect(err).NotTo(BeNil())
		})
		It("Deploys a file image and fails to label it", func() {
			sourceImg := "/source.img"
			_, err := fs.Create(sourceImg)
			Expect(err).To(BeNil())
			destDir, err := fsutils.TempDir(fs, "", "elemental")
			Expect(err).To(BeNil())
			img.Source = sdkImages.NewFileSrc(sourceImg)
			img.MountPoint = destDir
			cmdFail = "tune2fs"
			_, err = el.DeployImage(img, true)
			Expect(err).NotTo(BeNil())
		})
		Describe("with an ssh source", Label("ssh"), func() {
			var sshSrc *sdkImages.ImageSource
			var fetched []string
			BeforeEach(func() {
				var err error
				sshSrc, err = sdkImages.NewSrcFromURI("ssh://root@node1:2222/active")
				Expect(err).ToNot(HaveOccurred())
				config.SSHSource = &sdkImages.SSHSourceOptions{IdentityFile: "/k", KnownHostsFile: "/kh"}
				fetched = nil
				DeferCleanup(elemental.SetFetchSSH(func(_ context.Context, o sshimage.Options, t sdkImages.SSHTarget, dst *os.File) (sshimage.Header, error) {
					fetched = append(fetched, t.Addr()+"|"+o.IdentityFile+"|"+o.KnownHostsFile)
					_, err := dst.WriteString("image")
					return sshimage.Header{}, err
				}))
				destDir, err := fsutils.TempDir(fs, "", "elemental")
				Expect(err).To(BeNil())
				img.Source = sshSrc
				img.MountPoint = destDir
			})
			It("downloads straight into the image file, labels and mounts it", func() {
				_, err := el.DeployImage(img, true)
				Expect(err).To(BeNil())
				Expect(fetched).To(Equal([]string{"node1:2222|/k|/kh"}))
				b, err := fs.ReadFile(img.File)
				Expect(err).To(BeNil())
				Expect(string(b)).To(Equal("image"))
				// a ready made filesystem is not created again
				for _, c := range runner.Cmds() {
					Expect(c[0]).ToNot(HavePrefix("mkfs"))
				}
				Expect(runner.CmdsMatch([][]string{{"tune2fs", "-L", img.Label, img.File}})).To(BeNil())
			})
			It("does not leave a file behind when the download fails", func() {
				DeferCleanup(elemental.SetFetchSSH(func(_ context.Context, _ sshimage.Options, _ sdkImages.SSHTarget, dst *os.File) (sshimage.Header, error) {
					_, _ = dst.WriteString("part")
					return sshimage.Header{}, sshimage.ErrVerification
				}))
				_, err := el.DeployImage(img, true)
				Expect(err).To(MatchError(sshimage.ErrVerification))
				exists, _ := fsutils.Exists(fs, img.File)
				Expect(exists).To(BeFalse())
			})
			It("fetches with the defaults of ssh when no options were read", func() {
				config.SSHSource = nil
				_, err := el.DeployImage(img, true)
				Expect(err).To(BeNil())
				Expect(fetched).To(Equal([]string{"node1:2222||"}))
			})
		})
		It("Fails creating the squashfs filesystem", func() {
			cmdFail = "mksquashfs"
			img.FS = cnst.SquashFs
			_, err := el.DeployImage(img, false)
			Expect(err).NotTo(BeNil())
			Expect(squashfsArgs(runner)).To(Equal([]string{img.File, "-b", "1024k"}))
		})
		It("Fails formatting the image", func() {
			cmdFail = "mkfs.ext2"
			_, err := el.DeployImage(img, true)
			Expect(err).NotTo(BeNil())
		})
		Describe("with a p2p source", Label("p2p"), func() {
			var p2pSrc *sdkImages.ImageSource
			var fetched []p2p.FetchConfig
			BeforeEach(func() {
				var err error
				p2pSrc, err = sdkImages.NewSrcFromURI("p2p://10.0.0.2,10.0.0.3/active")
				Expect(err).ToNot(HaveOccurred())
				config.P2PSource = &sdkImages.P2POptions{Experimental: true, Bind: "10.0.0.9", Allow: []string{"10.0.0.0/24"}, UploadLimit: 100}
				fetched = nil
				DeferCleanup(elemental.SetFetchP2PForTest(func(_ context.Context, c p2p.FetchConfig) (*p2p.Result, error) {
					fetched = append(fetched, c)
					Expect(fs.WriteFile(c.DestPath, []byte("image"), 0o600)).To(Succeed())
					return &p2p.Result{Size: 5, Peers: []p2p.PeerStat{{Addr: "10.0.0.2", Bytes: 5, Chunks: 1}}}, nil
				}))
				destDir, err := fsutils.TempDir(fs, "", "elemental")
				Expect(err).To(BeNil())
				img.Source = p2pSrc
				img.MountPoint = destDir
			})
			It("downloads straight into the image file, labels and mounts it", func() {
				_, err := el.DeployImage(img, true)
				Expect(err).To(BeNil())
				Expect(fetched).To(HaveLen(1))
				Expect(fetched[0].DestPath).To(Equal(img.File))
				Expect(fetched[0].Target.Peers).To(Equal([]string{"10.0.0.2:42069", "10.0.0.3:42069"}))
				Expect(fetched[0].Target.Image).To(Equal("active"))
				Expect(fetched[0].NetConfig.ListenHost).To(Equal("10.0.0.9"))
				Expect(fetched[0].NetConfig.UploadBytesPerSec).To(Equal(100 * 1024))
				Expect(fetched[0].NetConfig.Allow).To(HaveLen(1))
				// the install never offers the image to others: that is the seeding service's job
				Expect(fetched[0].Serve).To(BeFalse())
				Expect(fetched[0].Auth.Insecure).To(BeFalse())
				// a ready made filesystem is not created again
				for _, c := range runner.Cmds() {
					Expect(c[0]).ToNot(HavePrefix("mkfs"))
				}
				Expect(runner.CmdsMatch([][]string{{"tune2fs", "-L", img.Label, img.File}})).To(BeNil())
			})
			It("hands the limits and the insecure opt in of the block to the fetch", func() {
				config.P2PSource.Insecure = true
				config.P2PSource.MaxImageSize = 100
				_, err := el.DeployImage(img, true)
				Expect(err).To(BeNil())
				Expect(fetched[0].Auth.Insecure).To(BeTrue())
				Expect(fetched[0].Auth.MaxImageSize).To(BeEquivalentTo(100 << 20))
			})
			It("fetches with the defaults when no options were read", func() {
				config.P2PSource = nil
				_, err := el.DeployImage(img, true)
				Expect(err).To(BeNil())
				Expect(fetched[0].NetConfig.ListenHost).To(BeEmpty())
			})
			It("fails the deployment when the fetch fails, and never labels or mounts", func() {
				DeferCleanup(elemental.SetFetchP2PForTest(func(context.Context, p2p.FetchConfig) (*p2p.Result, error) {
					return nil, errors.New("sha256 mismatch")
				}))
				_, err := el.DeployImage(img, true)
				Expect(err).To(MatchError(ContainSubstring("sha256 mismatch")))
				Expect(runner.CmdsMatch([][]string{{"tune2fs", "-L", img.Label, img.File}})).ToNot(BeNil())
			})
		})
		It("Fails mounting the image", func() {
			mounter.ErrorOnMount = true
			_, err := el.DeployImage(img, true)
			Expect(err).NotTo(BeNil())
		})
		It("Fails unmounting the image after copying", func() {
			mounter.ErrorOnUnmount = true
			_, err := el.DeployImage(img, false)
			Expect(err).NotTo(BeNil())
		})
	})
	Describe("DumpSource", Label("dump"), func() {
		var e *elemental.Elemental
		var destDir string
		BeforeEach(func() {
			var err error
			e = elemental.NewElemental(config)
			destDir, err = fsutils.TempDir(fs, "", "elemental")
			Expect(err).ShouldNot(HaveOccurred())
		})
		It("Copies files from a directory source", func() {
			rsyncCount := 0
			src := ""
			dest := ""
			runner.SideEffect = func(cmd string, args ...string) ([]byte, error) {
				if cmd == cnst.Rsync {
					rsyncCount += 1
					src = args[len(args)-2]
					dest = args[len(args)-1]

				}
				return []byte{}, nil
			}
			_, err := e.DumpSource("/dest", sdkImages.NewDirSrc("/source"))
			Expect(err).ShouldNot(HaveOccurred())
			Expect(rsyncCount).To(Equal(1))
			Expect(src).To(HaveSuffix("/source/"))
			Expect(dest).To(HaveSuffix("/dest/"))
		})
		It("Unpacks a docker image to target", Label("docker"), func() {
			_, err := e.DumpSource(destDir, sdkImages.NewDockerSrc("docker/image:latest"))
			Expect(err).To(BeNil())
		})
		It("Unpacks a docker image to target with cosign validation", Label("docker", "cosign"), func() {
			config.Cosign = true
			_, err := e.DumpSource(destDir, sdkImages.NewDockerSrc("docker/image:latest"))
			Expect(err).To(BeNil())
			Expect(extractor.ResolveCalls).To(Equal([]string{"docker/image:latest"}))
		})
		It("Verifies and extracts the digest the tag resolved to, not the tag", Label("docker", "cosign"), func() {
			config.Cosign = true
			_, err := e.DumpSource(destDir, sdkImages.NewDockerSrc("docker/image:latest"))
			Expect(err).To(BeNil())
			pinned := "index.docker.io/docker/image@" + v1mock.FakeDigest
			Expect(runner.CmdsMatch([][]string{{"cosign", "verify", pinned}})).To(BeNil())
			Expect(extractor.ClientCalls).To(HaveLen(1))
			Expect(extractor.ClientCalls[0].ImageRef).To(Equal(pinned))
		})
		It("Keeps the registry and port of the source when pinning", Label("docker", "cosign"), func() {
			config.Cosign = true
			_, err := e.DumpSource(destDir, sdkImages.NewDockerSrc("localhost:5000/a/b:v1"))
			Expect(err).To(BeNil())
			pinned := "localhost:5000/a/b@" + v1mock.FakeDigest
			Expect(runner.CmdsMatch([][]string{{"cosign", "verify", pinned}})).To(BeNil())
			Expect(extractor.ClientCalls[0].ImageRef).To(Equal(pinned))
		})
		It("Does not resolve the tag when cosign is off", Label("docker"), func() {
			_, err := e.DumpSource(destDir, sdkImages.NewDockerSrc("docker/image:latest"))
			Expect(err).To(BeNil())
			Expect(extractor.ResolveCalls).To(BeEmpty())
			Expect(extractor.ClientCalls[0].ImageRef).To(Equal("docker/image:latest"))
		})
		It("Verifies a reference that already is a digest as given", Label("docker", "cosign"), func() {
			config.Cosign = true
			ref := "docker.io/docker/image@sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
			_, err := e.DumpSource(destDir, sdkImages.NewDockerSrc(ref))
			Expect(err).To(BeNil())
			Expect(extractor.ResolveCalls).To(BeEmpty())
			Expect(runner.CmdsMatch([][]string{{"cosign", "verify", ref}})).To(BeNil())
			Expect(extractor.ClientCalls[0].ImageRef).To(Equal(ref))
		})
		It("Fails without verifying or extracting when the tag does not resolve", Label("docker", "cosign"), func() {
			config.Cosign = true
			extractor.DigestSideEffect = func(string) (string, error) { return "", errors.New("resolve error") }
			_, err := e.DumpSource(destDir, sdkImages.NewDockerSrc("docker/image:latest"))
			Expect(err).To(MatchError(ContainSubstring("resolve error")))
			Expect(runner.Cmds()).To(BeEmpty())
			Expect(extractor.ClientCalls).To(BeEmpty())
		})
		It("Fails when the extractor cannot resolve digests", Label("docker", "cosign"), func() {
			config.Cosign = true
			config.ImageExtractor = noResolveExtractor{extractor}
			_, err := e.DumpSource(destDir, sdkImages.NewDockerSrc("docker/image:latest"))
			Expect(err).To(HaveOccurred())
			Expect(runner.Cmds()).To(BeEmpty())
			Expect(extractor.ClientCalls).To(BeEmpty())
		})
		It("Fails cosign validation", Label("cosign"), func() {
			runner.ReturnError = errors.New("cosign error")
			config.Cosign = true
			_, err := e.DumpSource(destDir, sdkImages.NewDockerSrc("docker/image:latest"))
			Expect(err).NotTo(BeNil())
			Expect(runner.CmdsMatch([][]string{{"cosign", "verify", "index.docker.io/docker/image@" + v1mock.FakeDigest}})).To(BeNil())
			Expect(extractor.ClientCalls).To(BeEmpty())
		})
		It("Unpacks a docker save archive to target", Label("docker"), func() {
			runner.ClearCmds()
			runner.SideEffect = realRunner

			archivePath := saveRootfsImage(GinkgoT().TempDir(), "docker")
			target := GinkgoT().TempDir()

			_, err := e.DumpSource(target, sdkImages.NewOCIFileSrc(archivePath))
			Expect(err).To(BeNil())
			Expect(os.ReadFile(filepath.Join(target, "etc", "os-release"))).To(Equal([]byte("NAME=\"Kairos\"\n")))
		})

		It("Refuses a docker save archive built for another platform, and leaves the target alone", Label("docker"), func() {
			runner.ClearCmds()
			runner.SideEffect = realRunner

			dir := GinkgoT().TempDir()
			img := rootfsImageFor(dir, "linux", "arm64")
			archivePath := filepath.Join(dir, "docker.tar")
			Expect(crane.Save(img, "kairos:test", archivePath)).To(Succeed())

			amd64, err := platform.NewPlatform("linux", "amd64")
			Expect(err).ToNot(HaveOccurred())
			config.Platform = amd64

			target := GinkgoT().TempDir()
			_, err = elemental.NewElemental(config).DumpSource(target, sdkImages.NewOCIFileSrc(archivePath))
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("linux/arm64"))
			Expect(err.Error()).To(ContainSubstring("linux/amd64"))
			Expect(os.ReadDir(target)).To(BeEmpty())
		})

		It("Unpacks a docker save archive built for this run's platform", Label("docker"), func() {
			runner.ClearCmds()
			runner.SideEffect = realRunner

			dir := GinkgoT().TempDir()
			img := rootfsImageFor(dir, "linux", "arm64")
			archivePath := filepath.Join(dir, "docker.tar")
			Expect(crane.Save(img, "kairos:test", archivePath)).To(Succeed())

			arm64, err := platform.NewPlatform("linux", "arm64")
			Expect(err).ToNot(HaveOccurred())
			config.Platform = arm64

			target := GinkgoT().TempDir()
			_, err = elemental.NewElemental(config).DumpSource(target, sdkImages.NewOCIFileSrc(archivePath))
			Expect(err).To(BeNil())
			Expect(os.ReadFile(filepath.Join(target, "etc", "os-release"))).To(Equal([]byte("NAME=\"Kairos\"\n")))
		})

		It("Unpacks an OCI layout archive to target", Label("docker"), func() {
			runner.ClearCmds()
			runner.SideEffect = realRunner

			archivePath := saveRootfsImage(GinkgoT().TempDir(), "oci")
			target := GinkgoT().TempDir()

			_, err := e.DumpSource(target, sdkImages.NewOCIFileSrc(archivePath))
			Expect(err).To(BeNil())
			Expect(os.ReadFile(filepath.Join(target, "etc", "os-release"))).To(Equal([]byte("NAME=\"Kairos\"\n")))
		})

		DescribeTable("Applies --exclude-path to an OCI archive the same way as to a registry image", Label("docker"),
			func(exclude string, gone, kept []string) {
				runner.ClearCmds()
				runner.SideEffect = realRunner

				archivePath := saveTreeImage(GinkgoT().TempDir(),
					"etc/", "etc/a.conf", "etc/b.conf",
					"var/", "var/lib/", "var/lib/foo/", "var/lib/foo/data", "var/lib/bar",
				)
				target := GinkgoT().TempDir()

				_, err := e.DumpSource(target, sdkImages.NewOCIFileSrc(archivePath), exclude)
				Expect(err).To(BeNil())
				for _, p := range gone {
					Expect(filepath.Join(target, p)).ToNot(BeAnExistingFile(), "%s should be excluded by %q", p, exclude)
				}
				for _, p := range kept {
					Expect(filepath.Join(target, p)).To(BeAnExistingFile(), "%s should survive %q", p, exclude)
				}
			},
			Entry("/var/lib/foo", "/var/lib/foo",
				[]string{"var/lib/foo", "var/lib/foo/data"}, []string{"var/lib/bar", "etc/a.conf"}),
			Entry("var/lib/foo", "var/lib/foo",
				[]string{"var/lib/foo", "var/lib/foo/data"}, []string{"var/lib/bar", "etc/a.conf"}),
			Entry("etc/*", "etc/*",
				[]string{"etc/a.conf", "etc/b.conf"}, []string{"etc", "var/lib/foo/data"}),
			Entry("/etc/a.conf", "/etc/a.conf",
				[]string{"etc/a.conf"}, []string{"etc/b.conf", "var/lib/foo/data"}),
		)

		It("Anchors --exclude-path to the source root for a directory source", func() {
			var args []string
			runner.SideEffect = func(cmd string, a ...string) ([]byte, error) {
				if cmd == cnst.Rsync {
					args = a
				}
				return []byte{}, nil
			}
			_, err := e.DumpSource("/dest", sdkImages.NewDirSrc("/source"), "var/lib/foo", "/etc/a.conf", "etc/*/")
			Expect(err).ShouldNot(HaveOccurred())
			Expect(args).To(ContainElements("--exclude=/var/lib/foo", "--exclude=/etc/a.conf", "--exclude=/etc/*"))
			Expect(args).ToNot(ContainElement("--exclude=var/lib/foo"))
		})

		It("Refuses an archive that holds no image, and leaves the target alone", Label("docker"), func() {
			runner.ClearCmds()
			runner.SideEffect = realRunner

			dir := GinkgoT().TempDir()
			Expect(os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("not an image"), 0644)).To(Succeed())
			archivePath := filepath.Join(dir, "plain.tar")
			Expect(exec.Command("tar", "-cf", archivePath, "-C", dir, "notes.txt").Run()).To(Succeed())

			target := GinkgoT().TempDir()
			_, err := e.DumpSource(target, sdkImages.NewOCIFileSrc(archivePath))
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring(archivePath))
			Expect(os.ReadDir(target)).To(BeEmpty())
		})

		It("Picks the image built for this run's platform out of a multi-architecture layout", Label("docker"), func() {
			// This is the shape a containerd-backed `docker save` of a
			// multi-architecture tag writes: index.json holds a nested index,
			// and that index one manifest per platform. Nothing reaches the
			// nested-index branch or the platform selection otherwise.
			runner.ClearCmds()
			runner.SideEffect = realRunner

			archivePath, bodies := saveMultiArchImage(GinkgoT().TempDir(), "linux/amd64", "linux/arm64")
			target := GinkgoT().TempDir()

			arm64, err := platform.NewPlatform("linux", "arm64")
			Expect(err).ToNot(HaveOccurred())
			config.Platform = arm64

			_, err = elemental.NewElemental(config).DumpSource(target, sdkImages.NewOCIFileSrc(archivePath))
			Expect(err).To(BeNil())
			Expect(os.ReadFile(filepath.Join(target, "etc", "os-release"))).
				To(Equal([]byte(bodies["linux/arm64"])), "the amd64 image must not land on an arm64 node")
		})

		It("Refuses a layout whose only image is for another platform", Label("docker"), func() {
			// A single non-matching descriptor used to be kept as the sole
			// candidate and returned, which fills the slot with a rootfs for
			// the wrong architecture and reports success.
			runner.ClearCmds()
			runner.SideEffect = realRunner

			archivePath, _ := saveMultiArchImage(GinkgoT().TempDir(), "linux/amd64")
			target := GinkgoT().TempDir()

			arm64, err := platform.NewPlatform("linux", "arm64")
			Expect(err).ToNot(HaveOccurred())
			config.Platform = arm64

			_, err = elemental.NewElemental(config).DumpSource(target, sdkImages.NewOCIFileSrc(archivePath))
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("linux/arm64"))
			Expect(os.ReadDir(target)).To(BeEmpty())
		})

		It("Unpacks a layout that lists one image under two tags", Label("docker"), func() {
			// `docker save img:v1 img:latest` writes one index entry per tag,
			// both at the same digest and both without a platform. Counting
			// them separately made the ambiguity error fire on a layout that
			// holds a single image.
			runner.ClearCmds()
			runner.SideEffect = realRunner

			dir := GinkgoT().TempDir()
			img := rootfsImage(dir, "layer.tar", "NAME=\"Kairos\"\n")

			layoutDir := filepath.Join(dir, "two-tags-layout")
			path, err := layout.Write(layoutDir, empty.Index)
			Expect(err).ToNot(HaveOccurred())
			Expect(path.AppendImage(img, layout.WithAnnotations(map[string]string{
				"org.opencontainers.image.ref.name": "kairos:v1",
			}))).To(Succeed())
			Expect(path.AppendImage(img, layout.WithAnnotations(map[string]string{
				"org.opencontainers.image.ref.name": "kairos:latest",
			}))).To(Succeed())

			archivePath := filepath.Join(dir, "two-tags.tar")
			Expect(exec.Command("tar", "-cf", archivePath, "-C", layoutDir, ".").Run()).To(Succeed())

			target := GinkgoT().TempDir()
			_, err = elemental.NewElemental(config).DumpSource(target, sdkImages.NewOCIFileSrc(archivePath))
			Expect(err).To(BeNil())
			Expect(os.ReadFile(filepath.Join(target, "etc", "os-release"))).To(Equal([]byte("NAME=\"Kairos\"\n")))
		})

		It("Copies image file to target", func() {
			sourceImg := "/source.img"
			destFile := filepath.Join(destDir, "active.img")
			_, err := fs.Create(sourceImg)
			Expect(err).To(BeNil())
			_, err = e.DumpSource(destFile, sdkImages.NewFileSrc(sourceImg))
			Expect(err).To(BeNil())
			// A file source is copied in process by utils.CopyFile. rsync is
			// only reached for a directory source, so nothing is shelled out
			// here and the assertion is on the file that landed.
			Expect(runner.IncludesCmds([][]string{{cnst.Rsync}})).NotTo(BeNil())
			_, err = fs.Stat(destFile)
			Expect(err).To(BeNil())
		})
		It("Fails to copy, source file is not present", func() {
			_, err := e.DumpSource("whatever", sdkImages.NewFileSrc("/source.img"))
			Expect(err).NotTo(BeNil())
		})
	})
	Describe("CheckActiveDeployment", Label("check"), func() {
		It("deployment found", func() {
			ghwTest := ghwMock.GhwMock{}
			disk := SdkPartitions.Disk{Name: "device", Partitions: []*SdkPartitions.Partition{
				{
					Name:            "device1",
					FilesystemLabel: cnst.ActiveLabel,
				},
			}}
			ghwTest.AddDisk(disk)
			ghwTest.CreateDevices()

			runner.ReturnValue = []byte(
				fmt.Sprintf(
					`{"blockdevices": [{"label": "%s", "type": "loop", "path": "/some/device"}]}`,
					cnst.ActiveLabel,
				),
			)
			e := elemental.NewElemental(config)
			Expect(e.CheckActiveDeployment([]string{cnst.ActiveLabel, cnst.PassiveLabel})).To(BeTrue())

			ghwTest.Clean()
		})

		It("Should not error out", func() {
			runner.ReturnValue = []byte("")
			e := elemental.NewElemental(config)
			Expect(e.CheckActiveDeployment([]string{cnst.ActiveLabel, cnst.PassiveLabel})).To(BeFalse())
		})
	})
	Describe("SelinuxRelabel", Label("SelinuxRelabel", "selinux"), func() {
		var policyFile string
		var relabelCmd []string
		BeforeEach(func() {
			// to mock the existance of setfiles command on non selinux hosts
			err := fsutils.MkdirAll(fs, "/usr/sbin", cnst.DirPerm)
			Expect(err).ShouldNot(HaveOccurred())
			sbin, err := fs.RawPath("/usr/sbin")
			Expect(err).ShouldNot(HaveOccurred())

			path := os.Getenv("PATH")
			os.Setenv("PATH", fmt.Sprintf("%s:%s", sbin, path))
			_, err = fs.Create("/usr/sbin/setfiles")
			Expect(err).ShouldNot(HaveOccurred())
			err = fs.Chmod("/usr/sbin/setfiles", 0777)
			Expect(err).ShouldNot(HaveOccurred())

			// to mock SELinux policy files
			policyFile = filepath.Join(cnst.SELinuxTargetedPolicyPath, "policy.31")
			err = fsutils.MkdirAll(fs, filepath.Dir(cnst.SELinuxTargetedContextFile), cnst.DirPerm)
			Expect(err).ShouldNot(HaveOccurred())
			_, err = fs.Create(cnst.SELinuxTargetedContextFile)
			Expect(err).ShouldNot(HaveOccurred())
			err = fsutils.MkdirAll(fs, cnst.SELinuxTargetedPolicyPath, cnst.DirPerm)
			Expect(err).ShouldNot(HaveOccurred())
			_, err = fs.Create(policyFile)
			Expect(err).ShouldNot(HaveOccurred())

			relabelCmd = []string{
				"setfiles", "-c", policyFile, "-e", "/dev", "-e", "/proc", "-e", "/sys",
				"-F", cnst.SELinuxTargetedContextFile, "/",
			}
		})
		It("does nothing if the context file is not found", func() {
			err := fs.Remove(cnst.SELinuxTargetedContextFile)
			Expect(err).ShouldNot(HaveOccurred())

			c := elemental.NewElemental(config)
			Expect(c.SelinuxRelabel("/", true)).To(BeNil())
			Expect(runner.CmdsMatch([][]string{})).To(BeNil())
		})
		It("does nothing if the policy file is not found", func() {
			err := fs.Remove(policyFile)
			Expect(err).ShouldNot(HaveOccurred())

			c := elemental.NewElemental(config)
			Expect(c.SelinuxRelabel("/", true)).To(BeNil())
			Expect(runner.CmdsMatch([][]string{})).To(BeNil())
		})
		It("relabels the current root", func() {
			c := elemental.NewElemental(config)
			Expect(c.SelinuxRelabel("", true)).To(BeNil())
			Expect(runner.CmdsMatch([][]string{relabelCmd})).To(BeNil())

			runner.ClearCmds()
			Expect(c.SelinuxRelabel("/", true)).To(BeNil())
			Expect(runner.CmdsMatch([][]string{relabelCmd})).To(BeNil())
		})
		It("fails to relabel the current root", func() {
			runner.ReturnError = errors.New("setfiles failure")
			c := elemental.NewElemental(config)
			Expect(c.SelinuxRelabel("", true)).NotTo(BeNil())
			Expect(runner.CmdsMatch([][]string{relabelCmd})).To(BeNil())
		})
		It("ignores relabel failures", func() {
			runner.ReturnError = errors.New("setfiles failure")
			c := elemental.NewElemental(config)
			Expect(c.SelinuxRelabel("", false)).To(BeNil())
			Expect(runner.CmdsMatch([][]string{relabelCmd})).To(BeNil())
		})
		It("relabels the given root-tree path", func() {
			contextFile := filepath.Join("/root", cnst.SELinuxTargetedContextFile)
			err := fsutils.MkdirAll(fs, filepath.Dir(contextFile), cnst.DirPerm)
			Expect(err).ShouldNot(HaveOccurred())
			_, err = fs.Create(contextFile)
			Expect(err).ShouldNot(HaveOccurred())
			policyFile = filepath.Join("/root", policyFile)
			err = fsutils.MkdirAll(fs, filepath.Join("/root", cnst.SELinuxTargetedPolicyPath), cnst.DirPerm)
			Expect(err).ShouldNot(HaveOccurred())
			_, err = fs.Create(policyFile)
			Expect(err).ShouldNot(HaveOccurred())

			relabelCmd = []string{
				"setfiles", "-c", policyFile, "-F", "-r", "/root", contextFile, "/root",
			}

			c := elemental.NewElemental(config)
			Expect(c.SelinuxRelabel("/root", true)).To(BeNil())
			Expect(runner.CmdsMatch([][]string{relabelCmd})).To(BeNil())
		})
	})
	Describe("LabelStateImage", Label("LabelStateImage", "selinux"), func() {
		var stateDir string
		BeforeEach(func() {
			// to mock the existence of the chcon command on non selinux hosts
			err := fsutils.MkdirAll(fs, "/usr/sbin", cnst.DirPerm)
			Expect(err).ShouldNot(HaveOccurred())
			sbin, err := fs.RawPath("/usr/sbin")
			Expect(err).ShouldNot(HaveOccurred())

			// PATH is replaced, not prepended: a host that ships its own
			// chcon would otherwise keep satisfying CommandExists after the
			// mock is removed, and "does nothing if chcon is not available"
			// would run the command it asserts never runs.
			origPath := os.Getenv("PATH")
			os.Setenv("PATH", sbin)
			DeferCleanup(func() {
				os.Setenv("PATH", origPath)
			})
			_, err = fs.Create("/usr/sbin/chcon")
			Expect(err).ShouldNot(HaveOccurred())
			err = fs.Chmod("/usr/sbin/chcon", 0o777)
			Expect(err).ShouldNot(HaveOccurred())

			stateDir = filepath.Join(cnst.RunningStateDir, "cOS")
			err = fsutils.MkdirAll(fs, stateDir, cnst.DirPerm)
			Expect(err).ShouldNot(HaveOccurred())
		})
		It("labels a state image as boot_t", func() {
			imgFile := filepath.Join(stateDir, cnst.PassiveImgFile)
			_, err := fs.Create(imgFile)
			Expect(err).ShouldNot(HaveOccurred())

			c := elemental.NewElemental(config)
			c.LabelStateImage(imgFile)
			Expect(runner.CmdsMatch([][]string{
				{"chcon", "system_u:object_r:boot_t:s0", imgFile},
			})).To(BeNil())
		})
		It("does nothing if the image does not exist", func() {
			c := elemental.NewElemental(config)
			c.LabelStateImage(filepath.Join(stateDir, cnst.PassiveImgFile))
			Expect(runner.CmdsMatch([][]string{})).To(BeNil())
		})
		It("does nothing if chcon is not available", func() {
			imgFile := filepath.Join(stateDir, cnst.PassiveImgFile)
			_, err := fs.Create(imgFile)
			Expect(err).ShouldNot(HaveOccurred())
			err = fs.Remove("/usr/sbin/chcon")
			Expect(err).ShouldNot(HaveOccurred())

			c := elemental.NewElemental(config)
			c.LabelStateImage(imgFile)
			Expect(runner.CmdsMatch([][]string{})).To(BeNil())
		})
		It("does not raise on chcon failure", func() {
			imgFile := filepath.Join(stateDir, cnst.PassiveImgFile)
			_, err := fs.Create(imgFile)
			Expect(err).ShouldNot(HaveOccurred())
			runner.ReturnError = errors.New("chcon failure")

			c := elemental.NewElemental(config)
			c.LabelStateImage(imgFile)
			Expect(runner.CmdsMatch([][]string{
				{"chcon", "system_u:object_r:boot_t:s0", imgFile},
			})).To(BeNil())
		})
	})
	Describe("GetIso", Label("GetIso", "iso"), func() {
		var e *elemental.Elemental
		BeforeEach(func() {
			e = elemental.NewElemental(config)
		})
		It("Gets the iso and returns the temporary where it is stored", func() {
			tmpDir, err := fsutils.TempDir(fs, "", "elemental-test")
			Expect(err).To(BeNil())
			err = fs.WriteFile(fmt.Sprintf("%s/fake.iso", tmpDir), []byte("Hi"), cnst.FilePerm)
			Expect(err).To(BeNil())
			iso := fmt.Sprintf("%s/fake.iso", tmpDir)
			isoDir, err := e.GetIso(iso)
			Expect(err).To(BeNil())
			// Confirm that the iso is stored in isoDir
			fsutils.Exists(fs, filepath.Join(isoDir, "cOs.iso"))
		})
		It("Fails if it cant find the iso", func() {
			iso := "http://whatever"
			cl.Error = true
			e := elemental.NewElemental(config)
			_, err := e.GetIso(iso)
			Expect(err).ToNot(BeNil())
		})
		It("Fails if it cannot mount the iso", func() {
			mounter.ErrorOnMount = true
			tmpDir, err := fsutils.TempDir(fs, "", "elemental-test")
			Expect(err).To(BeNil())
			err = fs.WriteFile(fmt.Sprintf("%s/fake.iso", tmpDir), []byte("Hi"), cnst.FilePerm)
			Expect(err).To(BeNil())
			iso := fmt.Sprintf("%s/fake.iso", tmpDir)
			_, err = e.GetIso(iso)
			Expect(err).ToNot(BeNil())
			Expect(err.Error()).To(ContainSubstring("mount error"))
		})
	})
	Describe("UpdateSourcesFormDownloadedISO", Label("iso"), func() {
		var e *elemental.Elemental
		var activeImg, recoveryImg *sdkImages.Image
		BeforeEach(func() {
			activeImg, recoveryImg = nil, nil
			e = elemental.NewElemental(config)
		})
		It("updates active image", func() {
			activeImg = &sdkImages.Image{}
			err := e.UpdateSourcesFormDownloadedISO("/some/dir", activeImg, recoveryImg)
			Expect(err).ShouldNot(HaveOccurred())
			Expect(activeImg.Source.IsDir()).To(BeTrue())
			Expect(activeImg.Source.Value()).To(Equal("/some/dir/rootfs"))
			Expect(recoveryImg).To(BeNil())
		})
		It("updates active and recovery image", func() {
			activeImg = &sdkImages.Image{File: "activeFile"}
			recoveryImg = &sdkImages.Image{}
			err := e.UpdateSourcesFormDownloadedISO("/some/dir", activeImg, recoveryImg)
			Expect(err).ShouldNot(HaveOccurred())
			Expect(recoveryImg.Source.IsFile()).To(BeTrue())
			Expect(recoveryImg.Source.Value()).To(Equal("activeFile"))
			Expect(recoveryImg.Label).To(Equal(cnst.SystemLabel))
			Expect(activeImg.Source.IsDir()).To(BeTrue())
			Expect(activeImg.Source.Value()).To(Equal("/some/dir/rootfs"))
		})
		It("updates recovery only image", func() {
			recoveryImg = &sdkImages.Image{}
			isoMnt := "/some/dir/iso"
			err := fsutils.MkdirAll(fs, isoMnt, cnst.DirPerm)
			Expect(err).ShouldNot(HaveOccurred())
			recoverySquash := filepath.Join(isoMnt, cnst.RecoverySquashFile)
			_, err = fs.Create(recoverySquash)
			Expect(err).ShouldNot(HaveOccurred())
			err = e.UpdateSourcesFormDownloadedISO("/some/dir", activeImg, recoveryImg)
			Expect(err).ShouldNot(HaveOccurred())
			Expect(recoveryImg.Source.IsFile()).To(BeTrue())
			Expect(recoveryImg.Source.Value()).To(Equal(recoverySquash))
			Expect(activeImg).To(BeNil())
		})
		It("fails to update recovery from active file", func() {
			recoveryImg = &sdkImages.Image{}
			err := e.UpdateSourcesFormDownloadedISO("/some/dir", activeImg, recoveryImg)
			Expect(err).Should(HaveOccurred())
		})
	})
	Describe("CloudConfig", Label("CloudConfig", "cloud-config"), func() {
		var e *elemental.Elemental
		BeforeEach(func() {
			e = elemental.NewElemental(config)
		})
		It("Copies the cloud config file", func() {
			testString := "In a galaxy far far away..."
			cloudInit := []string{"/config.yaml"}
			err := fs.WriteFile(cloudInit[0], []byte(testString), cnst.FilePerm)
			Expect(err).To(BeNil())
			Expect(err).To(BeNil())

			err = e.CopyCloudConfig(cloudInit)
			Expect(err).To(BeNil())
			configFilePath := fmt.Sprintf("%s/90_custom.yaml", cnst.OEMDir)
			copiedFile, err := fs.ReadFile(configFilePath)
			Expect(err).To(BeNil())
			Expect(copiedFile).To(ContainSubstring(testString))
			stat, err := fs.Stat(configFilePath)
			Expect(err).To(BeNil())
			Expect(int(stat.Mode().Perm())).To(Equal(cnst.ConfigPerm))

		})
		It("names the last cloud config so it sorts last with ten or more entries", func() {
			var cloudInit []string
			for i := 0; i < 11; i++ {
				path := fmt.Sprintf("/config%d.yaml", i)
				Expect(fs.WriteFile(path, []byte(fmt.Sprintf("entry %d", i)), cnst.FilePerm)).To(Succeed())
				cloudInit = append(cloudInit, path)
			}
			Expect(fsutils.MkdirAll(fs, cnst.OEMDir, cnst.DirPerm)).To(Succeed())

			Expect(e.CopyCloudConfig(cloudInit)).To(Succeed())

			entries, err := fs.ReadDir(cnst.OEMDir)
			Expect(err).ToNot(HaveOccurred())
			var inLexicalOrder, inListOrder []string
			for i, entry := range entries {
				content, err := fs.ReadFile(filepath.Join(cnst.OEMDir, entry.Name()))
				Expect(err).ToNot(HaveOccurred())
				inLexicalOrder = append(inLexicalOrder, string(content))
				inListOrder = append(inListOrder, fmt.Sprintf("entry %d", i))
			}
			Expect(inLexicalOrder).To(Equal(inListOrder))
		})
		It("Doesnt do anything if the config file is not set", func() {
			err := e.CopyCloudConfig([]string{})
			Expect(err).To(BeNil())
		})
	})
	Describe("SetDefaultGrubEntry", Label("SetDefaultGrubEntry", "grub"), func() {
		It("Sets the default grub entry without issues", func() {
			el := elemental.NewElemental(config)
			Expect(config.Fs.Mkdir("/tmp", cnst.DirPerm)).To(BeNil())
			Expect(el.SetDefaultGrubEntry("/tmp", "/imgMountpoint", "dio")).To(BeNil())
			varsParsed, err := utils.ReadPersistentVariables(filepath.Join("/tmp", cnst.GrubOEMEnv), config)
			Expect(err).To(BeNil())
			Expect(varsParsed["default_menu_entry"]).To(Equal("dio"))
		})
		It("does nothing on empty default entry and no /etc/kairos-release", func() {
			el := elemental.NewElemental(config)
			Expect(config.Fs.Mkdir("/mountpoint", cnst.DirPerm)).To(BeNil())
			Expect(el.SetDefaultGrubEntry("/mountpoint", "/imgMountPoint", "")).To(BeNil())
			_, err := utils.ReadPersistentVariables(filepath.Join("/tmp", cnst.GrubEnv), config)
			// Because it didnt do anything due to the entry being empty, the file should not be there
			Expect(err).ToNot(BeNil())
			_, err = config.Fs.Stat(filepath.Join("/tmp", cnst.GrubOEMEnv))
			Expect(err).ToNot(BeNil())
		})
		It("loads /etc/kairos-release on empty default entry", func() {
			err := fsutils.MkdirAll(config.Fs, "/imgMountPoint/etc", cnst.DirPerm)
			Expect(err).ShouldNot(HaveOccurred())
			err = config.Fs.WriteFile("/imgMountPoint/etc/kairos-release", []byte("GRUB_ENTRY_NAME=test"), cnst.FilePerm)
			Expect(err).ShouldNot(HaveOccurred())
			Expect(config.Fs.Mkdir("/mountpoint", cnst.DirPerm)).To(BeNil())

			el := elemental.NewElemental(config)
			Expect(el.SetDefaultGrubEntry("/mountpoint", "/imgMountPoint", "")).To(BeNil())
			varsParsed, err := utils.ReadPersistentVariables(filepath.Join("/mountpoint", cnst.GrubOEMEnv), config)
			Expect(err).To(BeNil())
			Expect(varsParsed["default_menu_entry"]).To(Equal("test"))

		})
		Describe("with the name the image sets", func() {
			var el *elemental.Elemental
			writeRelease := func(file, content string) {
				Expect(fsutils.MkdirAll(config.Fs, "/imgMountPoint/etc", cnst.DirPerm)).To(Succeed())
				Expect(config.Fs.WriteFile("/imgMountPoint/etc/"+file, []byte(content), cnst.FilePerm)).To(Succeed())
			}
			defaultEntry := func() string {
				vars, err := utils.ReadPersistentVariables(filepath.Join("/mountpoint", cnst.GrubOEMEnv), config)
				Expect(err).ToNot(HaveOccurred())
				return vars["default_menu_entry"]
			}
			BeforeEach(func() {
				Expect(config.Fs.Mkdir("/mountpoint", cnst.DirPerm)).To(Succeed())
				el = elemental.NewElemental(config)
			})

			It("prefers KAIROS_BOOT_NAME over GRUB_ENTRY_NAME", func() {
				writeRelease("kairos-release", "GRUB_ENTRY_NAME=old\nKAIROS_BOOT_NAME=new\n")
				Expect(el.SetDefaultGrubEntry("/mountpoint", "/imgMountPoint", "")).To(Succeed())
				Expect(defaultEntry()).To(Equal("new"))
			})
			It("asks os-release when kairos-release sets neither key", func() {
				writeRelease("kairos-release", "KAIROS_FLAVOR=hadron\n")
				writeRelease("os-release", "GRUB_ENTRY_NAME=FromOS\n")
				Expect(el.SetDefaultGrubEntry("/mountpoint", "/imgMountPoint", "")).To(Succeed())
				Expect(defaultEntry()).To(Equal("FromOS"))
			})
			// This is what install, upgrade and reset pass for
			// install.grub-entry-name, upgrade.grub-entry-name and
			// reset.grub-entry-name.
			It("lets an explicit name win over the image", func() {
				writeRelease("kairos-release", "KAIROS_BOOT_NAME=FromImage\n")
				Expect(el.SetDefaultGrubEntry("/mountpoint", "/imgMountPoint", "Explicit")).To(Succeed())
				Expect(defaultEntry()).To(Equal("Explicit"))
			})
			It("writes nothing when the image sets no name", func() {
				writeRelease("kairos-release", "KAIROS_FLAVOR=hadron\n")
				Expect(el.SetDefaultGrubEntry("/mountpoint", "/imgMountPoint", "")).To(Succeed())
				_, err := config.Fs.Stat(filepath.Join("/mountpoint", cnst.GrubOEMEnv))
				Expect(err).To(HaveOccurred())
			})
		})
		It("Fails setting grubenv", func() {
			el := elemental.NewElemental(config)
			Expect(el.SetDefaultGrubEntry("nonexisting", "nonexisting", "default_entry")).NotTo(BeNil())
		})
	})
	Describe("FindKernelInitrd", Label("find"), func() {
		BeforeEach(func() {
			err := fsutils.MkdirAll(fs, "/path/boot", cnst.DirPerm)
			Expect(err).ShouldNot(HaveOccurred())
		})
		It("finds kernel and initrd files", func() {
			_, err := fs.Create("/path/boot/initrd")
			Expect(err).ShouldNot(HaveOccurred())

			_, err = fs.Create("/path/boot/vmlinuz")
			Expect(err).ShouldNot(HaveOccurred())

			el := elemental.NewElemental(config)
			k, i, err := el.FindKernelInitrd("/path")
			Expect(err).ShouldNot(HaveOccurred())
			Expect(k).To(Equal("/path/boot/vmlinuz"))
			Expect(i).To(Equal("/path/boot/initrd"))
		})
		It("fails if no initrd is found", func() {
			_, err := fs.Create("/path/boot/vmlinuz")
			Expect(err).ShouldNot(HaveOccurred())

			el := elemental.NewElemental(config)
			_, _, err = el.FindKernelInitrd("/path")
			Expect(err).Should(HaveOccurred())
		})
		It("fails if no kernel is found", func() {
			_, err := fs.Create("/path/boot/initrd")
			Expect(err).ShouldNot(HaveOccurred())

			el := elemental.NewElemental(config)
			_, _, err = el.FindKernelInitrd("/path")
			Expect(err).Should(HaveOccurred())
		})
	})
	Describe("DeactivateDevices", Label("blkdeactivate"), func() {
		It("calls blkdeactivat", func() {
			el := elemental.NewElemental(config)
			err := el.DeactivateDevices("/dev/sda")
			Expect(err).ShouldNot(HaveOccurred())
			Expect(runner.CmdsMatch([][]string{{
				"blkdeactivate", "--lvmoptions", "retry,wholevg",
				"--dmoptions", "force,retry", "--errors",
			}})).To(BeNil())
		})
		It("keeps a device-mapper target alive instead of calling blkdeactivate", func() {
			defer elemental.SetIsDeviceMapper(func(string) bool { return true })()
			el := elemental.NewElemental(config)
			Expect(el.DeactivateDevices("/dev/mapper/mpatha")).To(Succeed())
			Expect(runner.CmdsMatch([][]string{{"kpartx", "-d", "/dev/mapper/mpatha"}})).To(BeNil())
		})
		It("does not fail on a device-mapper target when kpartx -d fails", func() {
			defer elemental.SetIsDeviceMapper(func(string) bool { return true })()
			runner.ReturnError = errors.New("kpartx failure")
			el := elemental.NewElemental(config)
			Expect(el.DeactivateDevices("/dev/mapper/mpatha")).To(Succeed())
			for _, cmd := range runner.Cmds() {
				Expect(cmd[0]).ToNot(Equal("blkdeactivate"))
			}
		})
	})
})

// squashfsArgs returns the mksquashfs arguments after the source directory.
// DeployImage builds that directory with a random suffix, so a spec can only
// assert on the destination and the options that follow it.
func squashfsArgs(runner *v1mock.FakeRunner) []string {
	for _, cmd := range runner.Cmds() {
		if cmd[0] == "mksquashfs" {
			return cmd[2:]
		}
	}
	return nil
}

// realRunner lets a spec that needs a command to have actually run use the fake
// runner for its bookkeeping and the host for the work.
func realRunner(command string, args ...string) ([]byte, error) {
	return exec.Command(command, args...).CombinedOutput()
}

// saveRootfsImage writes a one layer image carrying /etc/os-release into dir,
// in the layout named by format, and returns the path of the archive.
//
//	"docker" is what `docker save` writes on an engine with its own image
//	store: manifest.json at the root of the archive.
//	"oci" is what it writes when the engine is backed by containerd:
//	oci-layout, index.json and blobs/.
func saveRootfsImage(dir, format string) string {
	GinkgoHelper()

	img := rootfsImage(dir, "layer.tar", "NAME=\"Kairos\"\n")

	archivePath := filepath.Join(dir, format+".tar")
	if format == "docker" {
		Expect(crane.Save(img, "kairos:test", archivePath)).To(Succeed())
		return archivePath
	}

	layoutDir := filepath.Join(dir, "layout")
	path, err := layout.Write(layoutDir, empty.Index)
	Expect(err).ToNot(HaveOccurred())
	Expect(path.AppendImage(img)).To(Succeed())
	Expect(exec.Command("tar", "-cf", archivePath, "-C", layoutDir, ".").Run()).To(Succeed())

	return archivePath
}

// saveTreeImage writes an OCI layout archive of a one layer image holding
// paths, owned by the current user. A path ending in "/" is a directory,
// anything else a file.
func saveTreeImage(dir string, paths ...string) string {
	GinkgoHelper()

	layerPath := filepath.Join(dir, "tree.tar")
	layerFile, err := os.Create(layerPath)
	Expect(err).ToNot(HaveOccurred())
	writer := tar.NewWriter(layerFile)
	for _, p := range paths {
		hdr := &tar.Header{Name: p, Uid: os.Getuid(), Gid: os.Getgid()}
		var body []byte
		if strings.HasSuffix(p, "/") {
			hdr.Typeflag = tar.TypeDir
			hdr.Mode = 0755
		} else {
			body = []byte(p)
			hdr.Typeflag = tar.TypeReg
			hdr.Mode = 0644
			hdr.Size = int64(len(body))
		}
		Expect(writer.WriteHeader(hdr)).To(Succeed())
		_, err = writer.Write(body)
		Expect(err).ToNot(HaveOccurred())
	}
	Expect(writer.Close()).To(Succeed())
	Expect(layerFile.Close()).To(Succeed())

	layer, err := tarball.LayerFromFile(layerPath)
	Expect(err).ToNot(HaveOccurred())
	img, err := mutate.AppendLayers(empty.Image, layer)
	Expect(err).ToNot(HaveOccurred())

	layoutDir := filepath.Join(dir, "tree-layout")
	path, err := layout.Write(layoutDir, empty.Index)
	Expect(err).ToNot(HaveOccurred())
	Expect(path.AppendImage(img)).To(Succeed())
	archivePath := filepath.Join(dir, "tree.tar.oci")
	Expect(exec.Command("tar", "-cf", archivePath, "-C", layoutDir, ".").Run()).To(Succeed())

	return archivePath
}

// rootfsImage builds a one layer image whose /etc/os-release holds osRelease,
// so a spec can tell two images of the same shape apart by what lands in the
// target.
func rootfsImage(dir, layerName, osRelease string) ggcrv1.Image {
	GinkgoHelper()

	layerPath := filepath.Join(dir, layerName)
	layerFile, err := os.Create(layerPath)
	Expect(err).ToNot(HaveOccurred())

	writer := tar.NewWriter(layerFile)
	body := []byte(osRelease)
	Expect(writer.WriteHeader(&tar.Header{
		Name: "etc/os-release", Mode: 0644, Size: int64(len(body)), Typeflag: tar.TypeReg,
		// The suite has to be able to restore this ownership without being root.
		Uid: os.Getuid(), Gid: os.Getgid(),
	})).To(Succeed())
	_, err = writer.Write(body)
	Expect(err).ToNot(HaveOccurred())
	Expect(writer.Close()).To(Succeed())
	Expect(layerFile.Close()).To(Succeed())

	layer, err := tarball.LayerFromFile(layerPath)
	Expect(err).ToNot(HaveOccurred())
	img, err := mutate.AppendLayers(empty.Image, layer)
	Expect(err).ToNot(HaveOccurred())

	return img
}

// rootfsImageFor is rootfsImage with the OS and architecture recorded in the
// image config, as a build for that platform would.
func rootfsImageFor(dir, osName, arch string) ggcrv1.Image {
	GinkgoHelper()

	img := rootfsImage(dir, "layer.tar", "NAME=\"Kairos\"\n")
	cfg, err := img.ConfigFile()
	Expect(err).ToNot(HaveOccurred())
	cfg = cfg.DeepCopy()
	cfg.OS = osName
	cfg.Architecture = arch
	img, err = mutate.ConfigFile(img, cfg)
	Expect(err).ToNot(HaveOccurred())

	return img
}

// saveMultiArchImage writes the archive a containerd-backed `docker save` of a
// multi-architecture tag produces: an OCI layout whose index.json holds one
// nested index, and that index one image manifest per platform. Each image
// carries its own architecture in /etc/os-release, so the spec can name which
// one was unpacked. The returned paths are the archive and the os-release body
// of each platform, keyed by "os/arch".
func saveMultiArchImage(dir string, platforms ...string) (string, map[string]string) {
	GinkgoHelper()

	bodies := map[string]string{}
	addendums := []mutate.IndexAddendum{}
	for i, p := range platforms {
		parts := strings.SplitN(p, "/", 2)
		Expect(parts).To(HaveLen(2), "platform %q is not os/arch", p)

		body := fmt.Sprintf("NAME=\"Kairos\"\nARCH=%q\n", parts[1])
		bodies[p] = body

		img := rootfsImage(dir, fmt.Sprintf("layer-%d.tar", i), body)
		addendums = append(addendums, mutate.IndexAddendum{
			Add: img,
			Descriptor: ggcrv1.Descriptor{
				Platform: &ggcrv1.Platform{OS: parts[0], Architecture: parts[1]},
			},
		})
	}

	nested := mutate.AppendManifests(empty.Index, addendums...)

	layoutDir := filepath.Join(dir, "multiarch-layout")
	path, err := layout.Write(layoutDir, empty.Index)
	Expect(err).ToNot(HaveOccurred())
	Expect(path.AppendIndex(nested)).To(Succeed())

	archivePath := filepath.Join(dir, "multiarch.tar")
	Expect(exec.Command("tar", "-cf", archivePath, "-C", layoutDir, ".").Run()).To(Succeed())

	return archivePath, bodies
}
