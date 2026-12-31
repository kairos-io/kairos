/*
Copyright © 2026 Kairos authors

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

package uki

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"

	agentConfig "github.com/kairos-io/kairos/v4/agent/pkg/config"
	"github.com/kairos-io/kairos/v4/agent/pkg/constants"
	v1 "github.com/kairos-io/kairos/v4/agent/pkg/implementations/spec"
	"github.com/kairos-io/kairos/v4/agent/pkg/progress"
	fsutils "github.com/kairos-io/kairos/v4/agent/pkg/utils/fs"
	v1mock "github.com/kairos-io/kairos/v4/agent/tests/mocks"
	"github.com/kairos-io/kairos/v4/sdk/agentrun"
	"github.com/kairos-io/kairos/v4/sdk/collector"
	ghwMock "github.com/kairos-io/kairos/v4/sdk/ghw/mocks"
	sdkConfig "github.com/kairos-io/kairos/v4/sdk/types/config"
	sdkImages "github.com/kairos-io/kairos/v4/sdk/types/images"
	sdkLogger "github.com/kairos-io/kairos/v4/sdk/types/logger"
	sdkPartitions "github.com/kairos-io/kairos/v4/sdk/types/partitions"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/twpayne/go-vfs/v5"
	"github.com/twpayne/go-vfs/v5/vfst"
)

var _ = Describe("Uki install action", func() {
	var config *sdkConfig.Config
	var fs vfs.FS
	var logger sdkLogger.KairosLogger
	var runner *v1mock.FakeRunner
	var mounter *v1mock.ErrorMounter
	var syscallMock *v1mock.FakeSyscall
	var client *v1mock.FakeHTTPClient
	var cloudInit *v1mock.FakeCloudInitRunner
	var extractor *v1mock.FakeImageExtractor
	var cleanup func()
	var memLog *bytes.Buffer
	var spec *v1.InstallUkiSpec
	var installer *InstallAction

	BeforeEach(func() {
		runner = v1mock.NewFakeRunner()
		syscallMock = &v1mock.FakeSyscall{}
		mounter = v1mock.NewErrorMounter()
		client = &v1mock.FakeHTTPClient{}
		memLog = &bytes.Buffer{}
		logger = sdkLogger.NewBufferLogger(memLog)
		logger.SetLevel("debug")
		extractor = v1mock.NewFakeImageExtractor(logger)
		cloudInit = &v1mock.FakeCloudInitRunner{}

		var err error
		fs, cleanup, err = vfst.NewTestFS(map[string]interface{}{})
		Expect(err).ToNot(HaveOccurred())

		Expect(fsutils.MkdirAll(fs, "/source/EFI/BOOT", constants.DirPerm)).To(Succeed())
		Expect(fs.WriteFile("/source/EFI/BOOT/bootx64.efi", []byte("efi data"), os.ModePerm)).To(Succeed())
		Expect(fsutils.MkdirAll(fs, "/efi", constants.DirPerm)).To(Succeed())

		config = agentConfig.NewConfig(
			agentConfig.WithFs(fs),
			agentConfig.WithRunner(runner),
			agentConfig.WithLogger(logger),
			agentConfig.WithMounter(mounter),
			agentConfig.WithSyscall(syscallMock),
			agentConfig.WithClient(client),
			agentConfig.WithCloudInitRunner(cloudInit),
			agentConfig.WithImageExtractor(extractor),
		)
		config.Collector = collector.Config{}

		spec = &v1.InstallUkiSpec{
			Target:   "/dev/device",
			NoFormat: true,
			Active: sdkImages.Image{
				Source: sdkImages.NewDirSrc("/source"),
			},
		}
		spec.Partitions.EFI = &sdkPartitions.Partition{
			FilesystemLabel: "COS_GRUB",
			FS:              "vfat",
			MountPoint:      "/efi",
			Path:            "/dev/device1",
			Name:            "efi",
		}
		installer = NewInstallAction(config, spec)
	})

	AfterEach(func() {
		if CurrentSpecReport().Failed() {
			GinkgoWriter.Print(memLog.String())
		}
		cleanup()
	})

	It("installs successfully when skipping format", func() {
		Expect(installer.Run()).To(Succeed())
		// the default EFI dir structure was created
		exists, _ := fsutils.Exists(fs, constants.EfiDir+"/EFI/BOOT")
		Expect(exists).To(BeTrue())
	})

	It("detects a pre-configured device when target is auto and no-format is set", func() {
		mainDisk := sdkPartitions.Disk{
			Name: "device",
			Partitions: []*sdkPartitions.Partition{
				{
					Name:            "device1",
					FilesystemLabel: "COS_STATE",
					FS:              "ext4",
				},
			},
		}
		ghwTest := ghwMock.GhwMock{}
		ghwTest.AddDisk(mainDisk)
		ghwTest.CreateDevices()
		defer ghwTest.Clean()

		spec.Target = "auto"
		Expect(installer.Run()).To(Succeed())
		Expect(spec.Target).To(Equal("/dev/device"))
	})

	It("continues with an empty target when no pre-configured device is found", func() {
		// ghw is pointed to a fake env where no COS_STATE partition exists, so
		// DetectPreConfiguredDevice returns an empty device and no error
		ghwTest := ghwMock.GhwMock{}
		ghwTest.AddDisk(sdkPartitions.Disk{Name: "vdevice"})
		ghwTest.CreateDevices()
		defer ghwTest.Clean()

		spec.Target = ""
		Expect(installer.Run()).To(Succeed())
		Expect(spec.Target).To(BeEmpty())
	})

	It("fails when partitions can not be mounted", func() {
		mounter.ErrorOnMount = true
		err := installer.Run()
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("mount"))
	})

	It("fails when deactivating devices fails", func() {
		spec.NoFormat = false
		runner.ReturnError = errors.New("blkdeactivate failure")
		err := installer.Run()
		Expect(err).To(HaveOccurred())
	})

	It("fails the before-install hook in strict mode", func() {
		// without /proc/cmdline in the test fs every stage errors out, which
		// is fatal in strict mode once the before-install hook runs
		config.Strict = true
		err := installer.Run()
		Expect(err).To(HaveOccurred())
	})

	It("fails when the device can not be partitioned", func() {
		spec.NoFormat = false
		spec.Target = "/dev/uki-test-nonexistent-device"
		err := installer.Run()
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("does not exist"))
	})

	It("fails when the cloud config can not be copied", func() {
		spec.CloudInit = []string{"/uki-test-missing-cloud-config.yaml"}
		err := installer.Run()
		Expect(err).To(HaveOccurred())
	})

	It("fails when the EFI directories can not be created", func() {
		// a file in the way of the default EFI dir makes MkdirAll fail
		Expect(fsutils.MkdirAll(fs, "/run/cos", constants.DirPerm)).To(Succeed())
		Expect(fs.WriteFile(constants.EfiDir, []byte("not a dir"), os.ModePerm)).To(Succeed())

		err := installer.Run()
		Expect(err).To(HaveOccurred())
	})

	It("fails when the source can not be dumped", func() {
		spec.Active.Source = sdkImages.NewEmptySrc()
		err := installer.Run()
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("unknown image source type"))
	})

	It("fails when the post-install hooks fail", func() {
		// grub options force the Finish hook to write the OEM grubenv file,
		// which fails because a directory is in its place
		config.Install.GrubOptions = map[string]string{"foo": "bar"}
		Expect(fsutils.MkdirAll(fs, "/oem/grubenv", constants.DirPerm)).To(Succeed())
		err := installer.Run()
		Expect(err).To(HaveOccurred())
	})

	It("reads a conf file in the EFI partition from the configured filesystem", func() {
		Expect(fsutils.MkdirAll(fs, "/efi/loader/entries", constants.DirPerm)).To(Succeed())
		Expect(fs.WriteFile("/efi/loader/entries/foo.conf", []byte("cmdline test\n"), os.ModePerm)).To(Succeed())

		Expect(installer.Run()).To(Succeed())
	})

	It("fails when a conf file in the EFI partition can not be parsed", func() {
		// a .conf whose contents got replaced by newline-free garbage makes
		// the reader fail on bufio.ErrTooLong rather than on open
		Expect(fsutils.MkdirAll(fs, "/efi/loader/entries", constants.DirPerm)).To(Succeed())
		Expect(fs.WriteFile("/efi/loader/entries/foo.conf", bytes.Repeat([]byte("x"), 128*1024), os.ModePerm)).To(Succeed())

		err := installer.Run()
		Expect(err).To(HaveOccurred())
	})

	Describe("with an EFI partition carrying conf files", func() {
		var efiDir string

		writeConf := func(path, content string) {
			Expect(fs.WriteFile(path, []byte(content), os.ModePerm)).To(Succeed())
		}

		BeforeEach(func() {
			efiDir = GinkgoT().TempDir()
			Expect(fsutils.MkdirAll(fs, efiDir+"/loader/entries", constants.DirPerm)).To(Succeed())
			Expect(fsutils.MkdirAll(fs, efiDir+"/EFI/kairos", constants.DirPerm)).To(Succeed())
			spec.Partitions.EFI.MountPoint = efiDir
		})

		It("skips entries and rotates the unassigned artifacts to all roles", func() {
			spec.SkipEntries = []string{"interactive-install"}
			writeConf(efiDir+"/loader/entries/skipme.conf",
				"title Kairos\ncmdline foo interactive-install bar\nefi /EFI/kairos/skipme.efi\n")
			writeConf(efiDir+"/loader/entries/keep.conf",
				"title Kairos\ncmdline console=tty1\n")
			writeConf(efiDir+"/loader/entries/nocmd.conf", "title Kairos\n")
			// referenced by skipme.conf
			Expect(fs.WriteFile(efiDir+"/EFI/kairos/skipme.efi", []byte("data"), os.ModePerm)).To(Succeed())
			// the unassigned artifact the install rotates into every role
			writeConf(efiDir+"/EFI/kairos/"+UnassignedArtifactRole+".efi", "artifact")

			Expect(installer.Run()).To(Succeed())

			// the skipped entry and its efi file are gone
			exists, _ := fsutils.Exists(fs, efiDir+"/loader/entries/skipme.conf")
			Expect(exists).To(BeFalse())
			exists, _ = fsutils.Exists(fs, efiDir+"/EFI/kairos/skipme.efi")
			Expect(exists).To(BeFalse())
			// the kept entry got a boot assessment
			exists, _ = fsutils.Exists(fs, efiDir+"/loader/entries/keep+3.conf")
			Expect(exists).To(BeTrue())
			// the unassigned artifact was installed under every role
			for _, role := range []string{"active", "passive", "recovery", "statereset"} {
				exists, _ = fsutils.Exists(fs, efiDir+"/EFI/kairos/"+role+".efi")
				Expect(exists).To(BeTrue(), role)
			}
		})

		It("skips entries whose conf uses the type 2 uki key", func() {
			// AuroraBoot has written "uki" instead of "efi" since go-ukify
			// v0.5.0, and the efi->uki migration only runs on upgrade, so an
			// install only ever sees this form.
			spec.SkipEntries = []string{"install-mode-interactive"}
			writeConf(efiDir+"/loader/entries/interactive.conf",
				"title Kairos\nsort-key interactive-0\nuki /EFI/kairos/interactive.efi\nprofile 0\ncmdline install-mode-interactive\n")
			// referenced by the conf above
			Expect(fs.WriteFile(efiDir+"/EFI/kairos/interactive.efi", []byte("data"), os.ModePerm)).To(Succeed())
			// the unassigned artifact the install rotates into every role
			writeConf(efiDir+"/EFI/kairos/"+UnassignedArtifactRole+".efi", "artifact")

			Expect(installer.Run()).To(Succeed())

			exists, _ := fsutils.Exists(fs, efiDir+"/loader/entries/interactive.conf")
			Expect(exists).To(BeFalse(), "conf of the skipped entry")
			exists, _ = fsutils.Exists(fs, efiDir+"/EFI/kairos/interactive.efi")
			Expect(exists).To(BeFalse(), "efi of the skipped entry")
		})

		It("refuses to install when the EFI partition can not hold a copy per role", func() {
			// An unassigned set that does not fit in the free space, so the four
			// role copies cannot fit either. Sparse, so it costs nothing to
			// create.
			writeConf(efiDir+"/EFI/kairos/"+UnassignedArtifactRole+".efi", "artifact")
			Expect(fs.Truncate(efiDir+"/EFI/kairos/"+UnassignedArtifactRole+".efi", tooBigFor(fs, efiDir))).To(Succeed())

			err := installer.Run()
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("not enough space on the EFI partition"))

			// no role was written, so the partition is not left holding half
			// an install
			for _, role := range []string{"active", "passive", "recovery", "statereset"} {
				exists, _ := fsutils.Exists(fs, efiDir+"/EFI/kairos/"+role+".efi")
				Expect(exists).To(BeFalse(), role)
			}
		})

		It("rewrites the artifact set conf for every role", func() {
			writeConf(efiDir+"/EFI/kairos/"+UnassignedArtifactRole+".conf",
				"title Kairos\nefi /EFI/kairos/"+UnassignedArtifactRole+".efi\n")
			writeConf(efiDir+"/EFI/kairos/"+UnassignedArtifactRole+".efi", "artifact")

			Expect(installer.Run()).To(Succeed())

			// AddBootAssessment renames each entry with a +3 suffix once the
			// set is in place, so that is the name on the partition.
			for role, title := range map[string]string{
				"active":     "title Kairos\n",
				"passive":    "title Kairos" + constants.PassiveBootSuffix + "\n",
				"recovery":   "title Kairos" + constants.RecoveryBootSuffix + "\n",
				"statereset": "title Kairos" + constants.StateResetBootSuffix + "\n",
			} {
				content, err := fs.ReadFile(efiDir + "/EFI/kairos/" + role + "+3.conf")
				Expect(err).ToNot(HaveOccurred(), role)
				Expect(string(content)).To(ContainSubstring("efi /EFI/kairos/"+role+".efi"), role)
				Expect(string(content)).To(ContainSubstring(title), role)
			}
		})

		It("removes the unassigned artifacts once every role is installed", func() {
			writeConf(efiDir+"/EFI/kairos/"+UnassignedArtifactRole+".efi", "artifact")

			Expect(installer.Run()).To(Succeed())

			exists, err := fsutils.Exists(fs, efiDir+"/EFI/kairos/"+UnassignedArtifactRole+".efi")
			Expect(err).ToNot(HaveOccurred())
			Expect(exists).To(BeFalse())
		})
	})

	Describe("SkipEntry", func() {
		BeforeEach(func() {
			Expect(fsutils.MkdirAll(fs, "/efi/EFI/kairos", constants.DirPerm)).To(Succeed())
			Expect(fsutils.MkdirAll(fs, "/efi/loader/entries", constants.DirPerm)).To(Succeed())
		})

		It("removes the efi file and its conf", func() {
			Expect(fs.WriteFile("/efi/EFI/kairos/interactive.efi", []byte("data"), os.ModePerm)).To(Succeed())
			Expect(fs.WriteFile("/efi/loader/entries/interactive.conf", []byte("data"), os.ModePerm)).To(Succeed())

			conf := map[string]string{"efi": "/EFI/kairos/interactive.efi"}
			Expect(installer.SkipEntry("/efi/loader/entries/interactive.conf", conf)).To(Succeed())

			exists, _ := fsutils.Exists(fs, "/efi/EFI/kairos/interactive.efi")
			Expect(exists).To(BeFalse())
			exists, _ = fsutils.Exists(fs, "/efi/loader/entries/interactive.conf")
			Expect(exists).To(BeFalse())
		})

		It("fails when the efi file does not exist", func() {
			conf := map[string]string{"efi": "/EFI/kairos/missing.efi"}
			Expect(installer.SkipEntry("/efi/loader/entries/missing.conf", conf)).ToNot(Succeed())
		})

		It("removes the uki file and its conf", func() {
			Expect(fs.WriteFile("/efi/EFI/kairos/interactive.efi", []byte("data"), os.ModePerm)).To(Succeed())
			Expect(fs.WriteFile("/efi/loader/entries/interactive.conf", []byte("data"), os.ModePerm)).To(Succeed())

			conf := map[string]string{"uki": "/EFI/kairos/interactive.efi"}
			Expect(installer.SkipEntry("/efi/loader/entries/interactive.conf", conf)).To(Succeed())

			exists, _ := fsutils.Exists(fs, "/efi/EFI/kairos/interactive.efi")
			Expect(exists).To(BeFalse())
			exists, _ = fsutils.Exists(fs, "/efi/loader/entries/interactive.conf")
			Expect(exists).To(BeFalse())
		})

		It("prefers the efi key when a conf carries both", func() {
			Expect(fs.WriteFile("/efi/EFI/kairos/type1.efi", []byte("data"), os.ModePerm)).To(Succeed())
			Expect(fs.WriteFile("/efi/EFI/kairos/type2.efi", []byte("data"), os.ModePerm)).To(Succeed())
			Expect(fs.WriteFile("/efi/loader/entries/interactive.conf", []byte("data"), os.ModePerm)).To(Succeed())

			conf := map[string]string{"efi": "/EFI/kairos/type1.efi", "uki": "/EFI/kairos/type2.efi"}
			Expect(installer.SkipEntry("/efi/loader/entries/interactive.conf", conf)).To(Succeed())

			exists, _ := fsutils.Exists(fs, "/efi/EFI/kairos/type1.efi")
			Expect(exists).To(BeFalse())
			exists, _ = fsutils.Exists(fs, "/efi/EFI/kairos/type2.efi")
			Expect(exists).To(BeTrue())
		})

		It("fails when the uki file does not exist", func() {
			conf := map[string]string{"uki": "/EFI/kairos/missing.efi"}
			Expect(installer.SkipEntry("/efi/loader/entries/missing.conf", conf)).ToNot(Succeed())
		})

		It("does nothing when the conf has neither an efi nor a uki key", func() {
			Expect(fs.WriteFile("/efi/loader/entries/nokey.conf", []byte("data"), os.ModePerm)).To(Succeed())

			Expect(installer.SkipEntry("/efi/loader/entries/nokey.conf", map[string]string{})).To(Succeed())

			// nothing to remove the artifact for, so the conf stays too
			exists, _ := fsutils.Exists(fs, "/efi/loader/entries/nokey.conf")
			Expect(exists).To(BeTrue())
		})
	})

	Describe("progress steps", func() {
		var out *bytes.Buffer

		steps := func() []string {
			var got []string
			for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
				if line == "" {
					continue
				}
				var ev agentrun.ProgressEvent
				Expect(json.Unmarshal([]byte(line), &ev)).To(Succeed())
				if ev.Event == agentrun.EventStep {
					got = append(got, ev.Step)
				}
			}
			return got
		}

		BeforeEach(func() {
			out = &bytes.Buffer{}
			orig := progress.Output
			progress.Output = out
			DeferCleanup(func() { progress.Output = orig })
			GinkgoT().Setenv(agentrun.EnvProgress, "1")
		})

		It("emits the steps a UKI install runs, in contract order", func() {
			Expect(installer.Run()).To(Succeed())
			Expect(steps()).To(Equal([]string{
				agentrun.StepBeforeInstall,
				agentrun.StepActive,
				agentrun.StepBootloader,
				agentrun.StepAfterInstall,
				agentrun.StepDone,
			}))
		})

		It("emits partition when it formats the disk and no done on failure", func() {
			spec.NoFormat = false
			runner.ReturnError = errors.New("blkdeactivate failure")
			Expect(installer.Run()).ToNot(Succeed())
			Expect(steps()).To(Equal([]string{agentrun.StepPartition}))
		})

		It("stops at the step that failed", func() {
			Expect(fsutils.MkdirAll(fs, "/efi/loader/entries", constants.DirPerm)).To(Succeed())
			// a line longer than the conf reader accepts, so the entry walk fails
			Expect(fs.WriteFile("/efi/loader/entries/foo.conf", bytes.Repeat([]byte("x"), 128*1024), os.ModePerm)).To(Succeed())
			Expect(installer.Run()).ToNot(Succeed())
			Expect(steps()).To(Equal([]string{
				agentrun.StepBeforeInstall,
				agentrun.StepActive,
				agentrun.StepBootloader,
			}))
		})

		It("emits nothing when the env var is unset", func() {
			GinkgoT().Setenv(agentrun.EnvProgress, "")
			Expect(installer.Run()).To(Succeed())
			Expect(out.String()).To(BeEmpty())
		})
	})

	Describe("Hook", func() {
		It("ignores hook errors when not in strict mode", func() {
			cloudInit.Error = true
			config.Strict = false
			Expect(Hook(config, constants.AfterInstallHook)).To(Succeed())
		})

		It("fails on hook errors when in strict mode", func() {
			cloudInit.Error = true
			config.Strict = true
			Expect(Hook(config, constants.AfterInstallHook)).ToNot(Succeed())
		})
	})
})
