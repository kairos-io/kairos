/*
   Copyright © 2022 SUSE LLC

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

package action_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	fileBackend "github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/partition/gpt"
	"github.com/kairos-io/kairos/v4/agent/pkg/action"
	agentConfig "github.com/kairos-io/kairos/v4/agent/pkg/config"
	"github.com/kairos-io/kairos/v4/agent/pkg/constants"
	"github.com/kairos-io/kairos/v4/agent/pkg/elemental"
	v1 "github.com/kairos-io/kairos/v4/agent/pkg/implementations/spec"
	fsutils "github.com/kairos-io/kairos/v4/agent/pkg/utils/fs"
	v1mock "github.com/kairos-io/kairos/v4/agent/tests/mocks"
	"github.com/kairos-io/kairos/v4/sdk/collector"
	ghwMock "github.com/kairos-io/kairos/v4/sdk/ghw/mocks"
	"github.com/kairos-io/kairos/v4/sdk/imagesum"
	sdkBundles "github.com/kairos-io/kairos/v4/sdk/types/bundles"
	sdkConfig "github.com/kairos-io/kairos/v4/sdk/types/config"
	sdkImages "github.com/kairos-io/kairos/v4/sdk/types/images"
	sdkInstall "github.com/kairos-io/kairos/v4/sdk/types/install"
	sdkLogger "github.com/kairos-io/kairos/v4/sdk/types/logger"
	sdkPartitions "github.com/kairos-io/kairos/v4/sdk/types/partitions"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/twpayne/go-vfs/v5"
	"github.com/twpayne/go-vfs/v5/vfst"
)

var _ = Describe("Install action tests", func() {
	var config *sdkConfig.Config
	var runner *v1mock.FakeRunner
	var fs vfs.FS
	var logger sdkLogger.KairosLogger
	var mounter *v1mock.ErrorMounter
	var syscall *v1mock.FakeSyscall
	var cl *v1mock.FakeHTTPClient
	var cloudInit *v1mock.FakeCloudInitRunner
	var cleanup func()
	var memLog *bytes.Buffer
	var ghwTest ghwMock.GhwMock
	var extractor *v1mock.FakeImageExtractor

	BeforeEach(func() {
		runner = v1mock.NewFakeRunner()
		syscall = &v1mock.FakeSyscall{}
		mounter = v1mock.NewErrorMounter()
		cl = &v1mock.FakeHTTPClient{}
		memLog = &bytes.Buffer{}
		logger = sdkLogger.NewBufferLogger(memLog)
		extractor = v1mock.NewFakeImageExtractor(logger)
		logger.SetLevel("debug")
		var err error
		// create fake files needed for the loop device to "work"
		fs, cleanup, err = vfst.NewTestFS(map[string]interface{}{
			"/dev/loop-control": "",
			"/dev/loop0":        "",
		})
		Expect(err).Should(BeNil())

		cloudInit = &v1mock.FakeCloudInitRunner{}
		config = agentConfig.NewConfig(
			agentConfig.WithFs(fs),
			agentConfig.WithRunner(runner),
			agentConfig.WithLogger(logger),
			agentConfig.WithMounter(mounter),
			agentConfig.WithSyscall(syscall),
			agentConfig.WithClient(cl),
			agentConfig.WithCloudInitRunner(cloudInit),
			agentConfig.WithImageExtractor(extractor),
		)
		config.Install = &sdkInstall.Install{}
		config.Bundles = sdkBundles.Bundles{}
		config.Collector = collector.Config{}
	})

	AfterEach(func() {
		cleanup()
	})

	Describe("Install Action", Label("install"), func() {
		var device, cmdFail, tmpdir string
		var err error
		var spec *v1.InstallSpec
		var installer *action.InstallAction
		var prevPartitionDevice func(disk string, part *gpt.Partition) (string, error)

		BeforeEach(func() {
			// The target is an image file, so the host has no partition
			// devices for it.
			prevPartitionDevice = elemental.PartitionDevice
			elemental.PartitionDevice = func(_ string, part *gpt.Partition) (string, error) {
				return "/dev/" + part.Name, nil
			}
			tmpdir, err = os.MkdirTemp("", "install-*")
			Expect(err).Should(BeNil())
			device = filepath.Join(tmpdir, "test.img")
			Expect(os.RemoveAll(device)).Should(Succeed())
			// at least 2Gb in size as state is set to 1G

			_, err = fileBackend.CreateFromPath(device, 2*1024*1024*1024)
			Expect(err).ToNot(HaveOccurred())

			config.Install.Device = device
			err = fsutils.MkdirAll(fs, filepath.Dir(device), constants.DirPerm)
			Expect(err).To(BeNil())
			_, err = fs.Create(device)
			Expect(err).ShouldNot(HaveOccurred())

			cmdFail = ""
			runner.SideEffect = func(cmd string, args ...string) ([]byte, error) {
				// Match cmdFail against the whole command line, not only the
				// binary name, so a spec can fail one invocation of a binary
				// the install runs several times -- the tune2fs that labels
				// each image is run once per image.
				full := strings.TrimSpace(cmd + " " + strings.Join(args, " "))
				regexCmd := regexp.MustCompile(cmdFail)
				if cmdFail != "" && regexCmd.MatchString(full) {
					return []byte{}, fmt.Errorf("failed on %s", full)
				}
				switch cmd {
				case "lsblk":
					return []byte(`{
"blockdevices":
    [
        {"label": "COS_ACTIVE", "type": "loop", "path": "/some/loop0"},
        {"label": "COS_OEM", "type": "part", "path": "/some/device1"},
        {"label": "COS_RECOVERY", "type": "part", "path": "/some/device2"},
        {"label": "COS_STATE", "type": "part", "path": "/some/device3"},
        {"label": "COS_PERSISTENT", "type": "part", "path": "/some/device4"}
    ]
}`), nil
				default:
					return []byte{}, nil
				}
			}
			// Need to create the IsoBaseTree, like if we are booting from iso
			err = fsutils.MkdirAll(fs, constants.IsoBaseTree, constants.DirPerm)
			Expect(err).To(BeNil())

			spec, err = agentConfig.NewInstallSpec(config)
			Expect(err).ToNot(HaveOccurred())
			Expect(spec.Sanitize()).To(Succeed())
			spec.Active.Size = 16

			grubCfg := filepath.Join(spec.Active.MountPoint, constants.GrubConf)
			err = fsutils.MkdirAll(fs, filepath.Dir(grubCfg), constants.DirPerm)
			Expect(err).To(BeNil())
			_, err = fs.Create(grubCfg)
			Expect(err).To(BeNil())
			// Create fake grub dir in rootfs and fake grub binaries
			err = fsutils.MkdirAll(fs, filepath.Join(spec.Active.MountPoint, "sbin"), constants.DirPerm)
			Expect(err).To(BeNil())
			f, err := fs.Create(filepath.Join(spec.Active.MountPoint, "sbin", "grub2-install"))
			Expect(err).To(BeNil())
			Expect(f.Chmod(0755)).ToNot(HaveOccurred())
			err = fsutils.MkdirAll(fs, filepath.Join(spec.Active.MountPoint, "usr", "lib", "grub", "i386-pc"), constants.DirPerm)
			Expect(err).To(BeNil())
			_, err = fs.Create(filepath.Join(spec.Active.MountPoint, "usr", "lib", "grub", "i386-pc", "modinfo.sh"))
			Expect(err).To(BeNil())

			mainDisk := sdkPartitions.Disk{
				Name: "device",
				Partitions: []*sdkPartitions.Partition{
					{
						Name:            "device1",
						FilesystemLabel: "COS_GRUB",
						FS:              "ext4",
					},
					{
						Name:            "device2",
						FilesystemLabel: "COS_STATE",
						FS:              "ext4",
					},
					{
						Name:            "device3",
						FilesystemLabel: "COS_PERSISTENT",
						FS:              "ext4",
					},
					{
						Name:            "device4",
						FilesystemLabel: "COS_ACTIVE",
						FS:              "ext4",
					},
					{
						Name:            "device5",
						FilesystemLabel: "COS_PASSIVE",
						FS:              "ext4",
					},
					{
						Name:            "device5",
						FilesystemLabel: "COS_RECOVERY",
						FS:              "ext4",
					},
					{
						Name:            "device6",
						FilesystemLabel: "COS_OEM",
						FS:              "ext4",
					},
				},
			}
			ghwTest = ghwMock.GhwMock{}
			ghwTest.AddDisk(mainDisk)
			ghwTest.CreateDevices()

			installer = action.NewInstallAction(config, spec)
		})
		AfterEach(func() {
			if CurrentSpecReport().Failed() {
				GinkgoWriter.Print(memLog.String())
			}
			Expect(os.RemoveAll(device)).ToNot(HaveOccurred())
			ghwTest.Clean()
			Expect(os.RemoveAll(tmpdir)).ToNot(HaveOccurred())
			elemental.PartitionDevice = prevPartitionDevice
		})

		It("Records a valid sha256 next to every image and the policy when create is on", Label("imagesum"), func() {
			yes := true
			config.ImageChecksum = imagesum.Config{Create: &yes, Verify: imagesum.Warn}
			spec.Target = device
			Expect(installer.Run()).To(Succeed())
			for _, img := range []string{spec.Active.File, spec.Passive.File, spec.Recovery.File} {
				r, err := imagesum.Check(fs, img)
				Expect(err).ToNot(HaveOccurred(), img)
				Expect(r.Result).To(Equal(imagesum.OK), "checksum of %s: %s", img, r.Result)
			}
			for _, img := range []string{spec.Active.File, spec.Recovery.File} {
				p, found, err := imagesum.ReadPolicy(fs, filepath.Dir(img))
				Expect(err).ToNot(HaveOccurred())
				Expect(found).To(BeTrue(), filepath.Dir(img))
				Expect(p.Verify).To(Equal(imagesum.Warn))
			}
		})

		It("Writes no checksums and no policy by default", Label("imagesum"), func() {
			spec.Target = device
			Expect(installer.Run()).To(Succeed())
			for _, img := range []string{spec.Active.File, spec.Passive.File, spec.Recovery.File} {
				_, found, err := imagesum.Read(fs, img)
				Expect(err).ToNot(HaveOccurred())
				Expect(found).To(BeFalse(), img)
			}
			_, found, err := imagesum.ReadPolicy(fs, filepath.Dir(spec.Active.File))
			Expect(err).ToNot(HaveOccurred())
			Expect(found).To(BeFalse())
		})

		It("Successfully installs", func() {
			spec.Target = device
			Expect(installer.Run()).To(BeNil())
		})

		It("Sets the executable /run/cos/ejectcd so systemd can eject the cd on restart", func() {
			_ = fsutils.MkdirAll(fs, "/usr/lib/systemd/system-shutdown", constants.DirPerm)
			_, err := fs.Stat("/usr/lib/systemd/system-shutdown/eject")
			Expect(err).To(HaveOccurred())
			// Override cmdline to return like we are booting from cd
			_ = fsutils.MkdirAll(fs, "/proc", constants.DirPerm)
			Expect(fs.WriteFile("/proc/cmdline", []byte("cdroot"), constants.FilePerm)).ToNot(HaveOccurred())

			spec.Target = device
			config.EjectCD = true
			Expect(installer.Run()).To(BeNil())
			_, err = fs.Stat("/usr/lib/systemd/system-shutdown/eject")
			Expect(err).ToNot(HaveOccurred())
			file, err := fs.ReadFile("/usr/lib/systemd/system-shutdown/eject")
			Expect(err).ToNot(HaveOccurred())
			Expect(file).To(ContainSubstring(constants.EjectScript))
		})

		It("Warns when the eject script cannot be written", func() {
			// Do not create the /usr/lib/systemd/system-shutdown dir so the write fails
			// Override cmdline to return like we are booting from cd
			_ = fsutils.MkdirAll(fs, "/proc", constants.DirPerm)
			Expect(fs.WriteFile("/proc/cmdline", []byte("cdroot"), constants.FilePerm)).ToNot(HaveOccurred())

			spec.Target = device
			config.EjectCD = true
			Expect(installer.Run()).To(BeNil())
			_, err = fs.Stat("/usr/lib/systemd/system-shutdown/eject")
			Expect(err).To(HaveOccurred())
			Expect(memLog.String()).To(ContainSubstring("Could not write eject script"))
		})

		It("Successfully installs without formatting picking the pre-configured device", Label("no-format", "disk"), func() {
			spec.NoFormat = true
			spec.Force = true
			spec.Target = ""
			Expect(installer.Run()).To(BeNil())
			// The ghw mock disk contains a COS_STATE partition, so the device should be detected
			Expect(spec.Target).To(Equal("/dev/device"))
			Expect(memLog.String()).To(ContainSubstring("using pre-configured device"))
		})

		It("ejectcd does nothing if we are not booting from cd", func() {
			_ = fsutils.MkdirAll(fs, "/usr/lib/systemd/system-shutdown", constants.DirPerm)
			_, err := fs.Stat("/usr/lib/systemd/system-shutdown/eject")
			Expect(err).To(HaveOccurred())
			spec.Target = device
			config.EjectCD = true
			Expect(installer.Run()).To(BeNil())
			_, err = fs.Stat("/usr/lib/systemd/system-shutdown/eject")
			Expect(err).To(HaveOccurred())
		})

		It("Successfully installs despite hooks failure", Label("hooks"), func() {
			cloudInit.Error = true
			spec.Target = device
			Expect(installer.Run()).To(BeNil())
		})

		It("Successfully installs without formatting despite detecting a previous installation", Label("no-format", "disk"), func() {
			spec.NoFormat = true
			spec.Force = true
			spec.Target = device
			Expect(installer.Run()).To(BeNil())
		})

		It("Successfully installs a docker image", Label("docker"), func() {
			spec.Target = device
			spec.Active.Source = sdkImages.NewDockerSrc("my/image:latest")
			Expect(installer.Run()).To(BeNil())
		})

		It("Successfully installs and adds remote cloud-config", Label("cloud-config"), func() {
			spec.Target = device
			spec.CloudInit = []string{"http://my.config.org"}
			fsutils.MkdirAll(fs, constants.OEMDir, constants.DirPerm)
			_, err := fs.Create(filepath.Join(constants.OEMDir, "90_custom.yaml"))
			Expect(err).ShouldNot(HaveOccurred())
			Expect(installer.Run()).To(BeNil())
			Expect(cl.WasGetCalledWith("http://my.config.org")).To(BeTrue())
		})

		It("Fails if disk doesn't exist", Label("disk"), func() {
			spec.Target = "nonexistingdisk"
			Expect(installer.Run()).NotTo(BeNil())
		})

		It("Fails if some hook fails and strict is set", Label("strict"), func() {
			spec.Target = device
			config.Strict = true
			cloudInit.Error = true
			Expect(installer.Run()).NotTo(BeNil())
		})

		It("Fails on the after-install-chroot hook when strict", Label("strict"), func() {
			// Stages read the cmdline, so it needs to exist for the other stages to pass
			_ = fsutils.MkdirAll(fs, "/proc", constants.DirPerm)
			Expect(fs.WriteFile("/proc/cmdline", []byte("foo"), constants.FilePerm)).ToNot(HaveOccurred())
			spec.Target = device
			config.Strict = true
			config.CloudInitRunner = &stageFailCloudInitRunner{failStage: constants.AfterInstallChrootHook}
			Expect(installer.Run()).NotTo(BeNil())
		})

		It("Fails on the after-install hook when strict", Label("strict"), func() {
			// Stages read the cmdline, so it needs to exist for the other stages to pass
			_ = fsutils.MkdirAll(fs, "/proc", constants.DirPerm)
			Expect(fs.WriteFile("/proc/cmdline", []byte("foo"), constants.FilePerm)).ToNot(HaveOccurred())
			spec.Target = device
			config.Strict = true
			config.CloudInitRunner = &stageFailCloudInitRunner{failStage: constants.AfterInstallHook}
			Expect(installer.Run()).NotTo(BeNil())
		})

		It("Fails to set the default grub entry", Label("grub"), func() {
			spec.Target = device
			spec.GrubDefEntry = "Kairos"
			// Make the grub env file a directory so writing the default entry fails
			Expect(fsutils.MkdirAll(fs, filepath.Join(spec.Partitions.State.MountPoint, constants.GrubOEMEnv), constants.DirPerm)).ToNot(HaveOccurred())
			Expect(installer.Run()).NotTo(BeNil())
		})

		It("Fails to install from ISO if the ISO is not found", Label("iso"), func() {
			// Remove the ISO base tree so the mounted ISO is not found
			err = fs.RemoveAll(constants.IsoBaseTree)
			spec.Iso = "http://nonexistingiso"
			spec.Target = device
			cl.Error = true
			Expect(installer.Run()).NotTo(BeNil())
			Expect(cl.WasGetCalledWith("http://nonexistingiso")).To(BeTrue())
		})

		// fillIsoRootfs makes the mounted ISO rootfs hold a file of the given
		// size, as the squashfs of a real ISO would.
		fillIsoRootfs := func(size int) {
			mounter.OnMount = func(_ string, target string) error {
				if filepath.Base(target) != "rootfs" {
					return nil
				}
				return fs.WriteFile(filepath.Join(target, "payload"), make([]byte, size), constants.FilePerm)
			}
		}

		It("Fails to install from ISO as rsync can't find the temporary root tree", Label("iso"), func() {
			fillIsoRootfs(1024)
			fs.Create("cOS.iso")
			spec.Iso = "http://cOS.iso"
			spec.Target = device
			err := installer.Run()
			Expect(err).To(BeNil())
			Expect(spec.Active.Source.Value()).To(ContainSubstring("/rootfs"))
			Expect(spec.Active.Source.IsDir()).To(BeTrue())
		})

		It("Unmounts the downloaded ISO and its rootfs after installing from ISO", Label("iso"), func() {
			fillIsoRootfs(1024)
			fs.Create("cOS.iso")
			spec.Iso = "http://cOS.iso"
			spec.Target = device
			Expect(installer.Run()).To(BeNil())
			isoDir := filepath.Dir(spec.Active.Source.Value())
			mnts, err := mounter.List()
			Expect(err).To(BeNil())
			for _, m := range mnts {
				Expect(m.Path).ToNot(HavePrefix(isoDir + "/"))
			}
		})

		It("Removes the downloaded ISO temp dir even when unmounting it fails", Label("iso"), func() {
			fillIsoRootfs(1024)
			fs.Create("cOS.iso")
			spec.Iso = "http://cOS.iso"
			spec.Target = device
			mounter.ErrorOnUnmount = true
			Expect(installer.Run()).NotTo(BeNil())
			isoDir := filepath.Dir(spec.Active.Source.Value())
			Expect(isoDir).To(ContainSubstring("elemental"))
			_, err := fs.Stat(isoDir)
			Expect(err).To(HaveOccurred())
		})

		It("Sizes the images and partitions from the downloaded ISO before partitioning", Label("iso"), func() {
			// 5MiB of data in the ISO rootfs is measured as 105MiB.
			fillIsoRootfs(5 * 1024 * 1024)
			fs.Create("cOS.iso")
			spec.Iso = "http://cOS.iso"
			spec.Target = device
			// Sizes calculated earlier from the live media, not from the ISO
			spec.Active.Size = 3072
			spec.Passive.Size = 3072
			spec.Recovery.Size = 3072
			spec.Partitions.State.Size = 10216
			spec.Partitions.Recovery.Size = 6344
			Expect(installer.Run()).To(Succeed())
			Expect(spec.Active.Size).To(Equal(uint(105)))
			Expect(spec.Passive.Size).To(Equal(uint(105)))
			Expect(spec.Recovery.Size).To(Equal(uint(105)))
			Expect(spec.Partitions.State.Size).To(Equal(uint(105*3 + 1000)))
			Expect(spec.Partitions.Recovery.Size).To(Equal(uint(105*2 + 200)))
			Expect(memLog.String()).To(ContainSubstring("Setting state partition size to 1315MiB"))
		})

		It("Keeps the sizes set in the config as minimums when installing from ISO", Label("iso"), func() {
			fillIsoRootfs(5 * 1024 * 1024)
			config.Collector = collector.Config{Values: collector.ConfigValues{
				"install": collector.ConfigValues{
					"system":     collector.ConfigValues{"size": 150},
					"partitions": collector.ConfigValues{"recovery": collector.ConfigValues{"size": 450}},
				},
			}}
			fs.Create("cOS.iso")
			spec.Iso = "http://cOS.iso"
			spec.Target = device
			spec.Active.Size = 3072
			Expect(installer.Run()).To(Succeed())
			Expect(spec.Active.Size).To(Equal(uint(150)))
			Expect(spec.Passive.Size).To(Equal(uint(105)))
			Expect(spec.Recovery.Size).To(Equal(uint(105)))
			Expect(spec.Partitions.State.Size).To(Equal(uint(150*2 + 105 + 1000)))
			Expect(spec.Partitions.Recovery.Size).To(Equal(uint(450)))
		})

		It("Stops before partitioning if the sizes from the downloaded ISO do not fit the disk", Label("iso"), func() {
			// 5MiB of data in the ISO rootfs is measured as 105MiB, which needs
			// a state partition of 1315MiB. Present a 1GiB disk.
			fillIsoRootfs(5 * 1024 * 1024)
			ghwTest.Clean()
			ghwTest = ghwMock.GhwMock{}
			ghwTest.AddDisk(sdkPartitions.Disk{Name: "smalldisk", SizeBytes: 1024 * 1024 * 1024 / 512})
			ghwTest.CreateDevices()
			fs.Create("cOS.iso")
			spec.Iso = "http://cOS.iso"
			spec.Target = "/dev/smalldisk"
			err := installer.Run()
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("does not fit in the target disk"))
			for _, cmd := range runner.Cmds() {
				Expect(cmd[0]).ToNot(Equal("blkdeactivate"))
			}
		})

		It("Stops before partitioning if the downloaded ISO cannot be measured", Label("iso"), func() {
			// Nothing is put in the ISO rootfs, so there is nothing to measure
			fs.Create("cOS.iso")
			spec.Iso = "http://cOS.iso"
			spec.Target = device
			spec.Active.Size = 3072
			spec.Partitions.State.Size = 10216
			err := installer.Run()
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("sizing the images from the downloaded ISO"))
			Expect(spec.Active.Size).To(Equal(uint(3072)))
			Expect(spec.Partitions.State.Size).To(Equal(uint(10216)))
			for _, cmd := range runner.Cmds() {
				Expect(cmd[0]).ToNot(Equal("blkdeactivate"))
			}
		})

		Describe("Without formatting, the existing partitions are checked against the images", Label("no-format", "disk"), func() {
			var restore func()
			var total, available, allocated int64
			noImagesWritten := func() {
				for _, cmd := range runner.Cmds() {
					Expect(cmd[0]).ToNot(HavePrefix("mkfs"))
					Expect(cmd[0]).ToNot(Equal("blkdeactivate"))
				}
			}

			BeforeEach(func() {
				spec.NoFormat = true
				spec.Force = true
				spec.Target = device
				spec.Active.Size = 1000
				spec.Passive.Size = 1000
				spec.Recovery.Size = 1000
				total, available, allocated = 100*1024*1024*1024, 100*1024*1024*1024, 0
				restore = action.SetSpaceProbes(
					func(string) (int64, int64, error) { return total, available, nil },
					func(string) int64 { return allocated },
				)
			})
			AfterEach(func() { restore() })

			It("installs when the partitions have room", func() {
				Expect(installer.Run()).To(Succeed())
			})

			It("stops before writing anything when the state partition is smaller than active and passive", func() {
				total = 1500 * 1024 * 1024
				err := installer.Run()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("the existing state partition is too small"))
				noImagesWritten()
			})

			It("stops when the partitions are big enough but have no free space left", func() {
				total = 4000 * 1024 * 1024
				available = 500 * 1024 * 1024
				err := installer.Run()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("the existing state partition has not enough free space"))
				noImagesWritten()
			})

			It("counts the images it replaces as free space", func() {
				total = 4000 * 1024 * 1024
				available = 500 * 1024 * 1024
				allocated = 800 * 1024 * 1024
				Expect(installer.Run()).To(Succeed())
			})

			It("installs a partition that only fits the current images", func() {
				total = 2100 * 1024 * 1024
				available = 2100 * 1024 * 1024
				Expect(installer.Run()).To(Succeed())
			})

			It("lets the install go on when a partition cannot be measured", func() {
				restore()
				restore = action.SetSpaceProbes(
					func(string) (int64, int64, error) { return 0, 0, fmt.Errorf("no such device") },
					func(string) int64 { return 0 },
				)
				Expect(installer.Run()).To(Succeed())
				Expect(memLog.String()).To(ContainSubstring("Not checking the state partition"))
			})
		})

		It("Fails to install without formatting if a previous install is detected", Label("no-format", "disk"), func() {
			spec.NoFormat = true
			spec.Force = false
			spec.Target = device
			Expect(installer.Run()).NotTo(BeNil())
		})

		It("Fails to mount partitions", Label("disk", "mount"), func() {
			spec.Target = device
			mounter.ErrorOnMount = true
			Expect(installer.Run()).NotTo(BeNil())
		})

		It("Fails on blkdeactivate errors", Label("disk", "partitions"), func() {
			spec.Target = device
			cmdFail = "blkdeactivate"
			Expect(installer.Run()).NotTo(BeNil())
		})

		It("Fails to unmount partitions", Label("disk", "partitions"), func() {
			spec.Target = device
			mounter.ErrorOnUnmount = true
			Expect(installer.Run()).NotTo(BeNil())
		})

		It("Fails to create a filesystem image", Label("disk", "image"), func() {
			spec.Target = device
			config.Fs = vfs.NewReadOnlyFS(fs)
			Expect(installer.Run()).NotTo(BeNil())
		})

		It("Fails if luet fails to unpack image", Label("image", "luet", "unpack"), func() {
			spec.Target = device
			extractor.SideEffect = func(imageRef, destination, platformRef string) error {
				return fmt.Errorf("error")
			}
			spec.Active.Source = sdkImages.NewDockerSrc("my/image:latest")
			Expect(installer.Run()).NotTo(BeNil())
		})

		It("Fails if requested remote cloud config can't be downloaded", Label("cloud-config"), func() {
			spec.Target = device
			spec.CloudInit = []string{"http://my.config.org"}
			cl.Error = true
			Expect(installer.Run()).NotTo(BeNil())
			Expect(cl.WasGetCalledWith("http://my.config.org")).To(BeTrue())
		})

		It("Fails to find grub2-install", Label("grub"), func() {
			spec.Target = device
			err := config.Fs.Remove(filepath.Join(spec.Active.MountPoint, "sbin", "grub2-install"))
			Expect(err).To(BeNil())
			Expect(installer.Run()).NotTo(BeNil())
			// The install gives up before invoking the bootloader, so the disk
			// is never left carrying a half-written GRUB.
			Expect(runner.IncludesCmds([][]string{{"grub2-install"}})).NotTo(BeNil())
		})

		It("Runs grub-install chrooted into the source rootfs with relative paths", Label("grub", "chroot"), func() {
			spec.Target = device
			Expect(installer.Run()).To(BeNil())
			// grub-install must run inside a chroot of the active mountpoint so it
			// resolves its loader and shared libraries from the installation
			// source instead of from the host liveCD. Inside the chroot the binary
			// and the grub modules directory are addressed with paths relative to
			// the rootfs (no /run/cos/active prefix), while the boot directory is
			// bind-mounted in and kept at its original path.
			Expect(runner.IncludesCmds([][]string{
				{"/sbin/grub2-install", "--directory=/usr/lib/grub/i386-pc", "--boot-directory=/run/cos/state", "--target=i386-pc"},
			})).To(BeNil())
			// the host-prefixed invocation must not happen anymore
			Expect(runner.IncludesCmds([][]string{
				{filepath.Join(spec.Active.MountPoint, "sbin", "grub2-install")},
			})).NotTo(BeNil())
		})

		It("Fails copying Passive image", Label("copy", "active"), func() {
			spec.Target = device
			cmdFail = "tune2fs -L " + constants.PassiveLabel
			Expect(installer.Run()).NotTo(BeNil())
			Expect(runner.MatchMilestones([][]string{{"tune2fs", "-L", constants.PassiveLabel}})).To(BeNil())
		})
		It("Fails if there is no grub2 artifacts", Label("grub"), func() {
			spec.Target = device
			err := config.Fs.Remove(filepath.Join(spec.Active.MountPoint, "usr", "lib", "grub", "i386-pc", "modinfo.sh"))
			Expect(err).To(BeNil())
			Expect(installer.Run()).NotTo(BeNil())
			// The install gives up before invoking the bootloader, so the disk
			// is never left carrying a half-written GRUB.
			Expect(runner.IncludesCmds([][]string{{"grub2-install"}})).NotTo(BeNil())
		})
	})
})
