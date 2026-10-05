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
	"os"
	"path/filepath"

	"github.com/foxboron/go-uefi/efi/attributes"
	agentConfig "github.com/kairos-io/kairos/v4/agent/pkg/config"
	"github.com/kairos-io/kairos/v4/agent/pkg/constants"
	v1 "github.com/kairos-io/kairos/v4/agent/pkg/implementations/spec"
	"github.com/kairos-io/kairos/v4/agent/pkg/state"
	fsutils "github.com/kairos-io/kairos/v4/agent/pkg/utils/fs"
	v1mock "github.com/kairos-io/kairos/v4/agent/tests/mocks"
	"github.com/kairos-io/kairos/v4/internal/testartifacts"
	"github.com/kairos-io/kairos/v4/sdk/collector"
	sdkConfig "github.com/kairos-io/kairos/v4/sdk/types/config"
	sdkImages "github.com/kairos-io/kairos/v4/sdk/types/images"
	sdkLogger "github.com/kairos-io/kairos/v4/sdk/types/logger"
	sdkPartitions "github.com/kairos-io/kairos/v4/sdk/types/partitions"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/twpayne/go-vfs/v5"
	"github.com/twpayne/go-vfs/v5/vfst"
)

var _ = Describe("Uki upgrade action", func() {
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
	var spec *v1.UpgradeUkiSpec
	var upgrader *UpgradeAction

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

		oldLockPath := upgradeLockPath
		upgradeLockPath = filepath.Join(GinkgoT().TempDir(), "upgrade.lock")
		DeferCleanup(func() { upgradeLockPath = oldLockPath })

		var err error
		fs, cleanup, err = vfst.NewTestFS(map[string]interface{}{})
		Expect(err).ToNot(HaveOccurred())

		Expect(fsutils.MkdirAll(fs, "/efi/EFI/Kairos", constants.DirPerm)).To(Succeed())
		Expect(fsutils.MkdirAll(fs, "/source", constants.DirPerm)).To(Succeed())
		// The KAIROS_INIT_VERSION downgrade gate reads this on the
		// running system side of the compare; the target side is
		// stubbed by tests that get far enough to hit prepareFinalize.
		Expect(fsutils.MkdirAll(fs, "/etc", constants.DirPerm)).To(Succeed())
		Expect(fs.WriteFile(constants.KairosReleaseFile, []byte(`KAIROS_INIT_VERSION="v4.3.0"`+"\n"), 0o644)).To(Succeed())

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

		spec = &v1.UpgradeUkiSpec{
			Active: sdkImages.Image{
				Source: sdkImages.NewDirSrc("/source"),
			},
			EfiPartition: &sdkPartitions.Partition{
				FilesystemLabel: "COS_GRUB",
				FS:              "vfat",
				MountPoint:      "/efi",
				Path:            "/dev/device1",
				Name:            "efi",
			},
		}
		upgrader = NewUpgradeAction(config, spec)
	})

	AfterEach(func() {
		if CurrentSpecReport().Failed() {
			GinkgoWriter.Print(memLog.String())
		}
		cleanup()
	})

	It("refuses to run while another upgrade holds the lock", func() {
		release, err := lockUpgrade(upgradeLockPath)
		Expect(err).ToNot(HaveOccurred())
		defer release()

		err = upgrader.Run()

		Expect(err).To(MatchError(ContainSubstring("another upgrade is running")))
		Expect(extractor.ClientCalls).To(BeEmpty())
	})

	It("fails when the EFI partition can not be remounted RW", func() {
		mounter.ErrorOnMount = true
		err := upgrader.Run()
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("mount"))
	})

	It("fails the active upgrade when the artifact has no valid signature", func() {
		// strict mode also surfaces the pre-upgrade stage errors, so the test
		// fs needs the cmdline every stage reads, otherwise the run stops at
		// the before-upgrade hook rather than at the signature check
		Expect(fsutils.MkdirAll(fs, "/proc", constants.DirPerm)).To(Succeed())
		Expect(fs.WriteFile("/proc/cmdline", []byte(""), os.ModePerm)).To(Succeed())
		config.Strict = true
		// the source contains no artifact, so the signature check fails before
		// any artifact rotation happens
		err := upgrader.Run()
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("does not exist"))
	})

	Describe("a refused active upgrade", func() {
		BeforeEach(func() {
			spec.Active.Source = sdkImages.NewDockerSrc("example.com/untrusted:latest")
			// The image carries its own boot loader and an artifact that has
			// no valid signature.
			extractor.SideEffect = func(_, destination, _ string) error {
				// The real extractor does not create the directory it extracts into.
				if _, err := fs.Stat(destination); err != nil {
					return err
				}
				if err := fsutils.MkdirAll(fs, filepath.Join(destination, "EFI", "BOOT"), constants.DirPerm); err != nil {
					return err
				}
				if err := fsutils.MkdirAll(fs, filepath.Join(destination, "EFI", "Kairos"), constants.DirPerm); err != nil {
					return err
				}
				if err := fs.WriteFile(filepath.Join(destination, "EFI", "BOOT", "BOOTX64.EFI"), []byte("loader from the refused image"), os.ModePerm); err != nil {
					return err
				}
				return fs.WriteFile(filepath.Join(destination, "EFI", "Kairos", UnassignedArtifactRole+".efi"), []byte("not a signed efi"), os.ModePerm)
			}
			Expect(fsutils.MkdirAll(fs, "/efi/EFI/BOOT", constants.DirPerm)).To(Succeed())
			Expect(fs.WriteFile("/efi/EFI/BOOT/BOOTX64.EFI", []byte("installed loader"), os.ModePerm)).To(Succeed())
			Expect(fs.WriteFile("/efi/EFI/Kairos/active.efi", []byte("installed active"), os.ModePerm)).To(Succeed())
		})

		It("leaves the boot loader and the installed entries as they were", func() {
			err := upgrader.Run()
			Expect(err).To(HaveOccurred())

			loader, err := fs.ReadFile("/efi/EFI/BOOT/BOOTX64.EFI")
			Expect(err).ToNot(HaveOccurred())
			Expect(string(loader)).To(Equal("installed loader"))

			active, err := fs.ReadFile("/efi/EFI/Kairos/active.efi")
			Expect(err).ToNot(HaveOccurred())
			Expect(string(active)).To(Equal("installed active"))
		})

		It("leaves nothing of the refused image on the EFI partition", func() {
			Expect(upgrader.Run()).ToNot(Succeed())

			var leftovers []string
			Expect(fsutils.WalkDirFs(fs, "/efi", func(path string, info os.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if !info.IsDir() {
					leftovers = append(leftovers, path)
				}
				return nil
			})).To(Succeed())
			Expect(leftovers).To(ConsistOf("/efi/EFI/BOOT/BOOTX64.EFI", "/efi/EFI/Kairos/active.efi"))
		})
	})

	It("fails when the source can not be dumped", func() {
		spec.Active.Source = sdkImages.NewEmptySrc()
		err := upgrader.Run()
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("unknown image source type"))
	})

	It("reads the node's KAIROS_INIT_VERSION under HOST_DIR when running under Kubernetes", func() {
		// kairos-operator runs the upgrade in a pod whose image is the
		// target image, with the node's root mounted at HOST_DIR. The
		// container's own /etc/kairos-release is the target's, so the
		// downgrade gate has to read the node's copy under HOST_DIR.
		GinkgoT().Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")
		GinkgoT().Setenv("HOST_DIR", "/host")
		Expect(fsutils.MkdirAll(fs, "/host/etc", constants.DirPerm)).To(Succeed())
		Expect(fs.WriteFile("/host/etc/kairos-release", []byte(`KAIROS_INIT_VERSION="v4.3.0"`+"\n"), 0o644)).To(Succeed())
		Expect(fs.WriteFile(constants.KairosReleaseFile, []byte(`KAIROS_INIT_VERSION="v4.2.0"`+"\n"), 0o644)).To(Succeed())

		origExtract := extractFromInitrd
		extractFromInitrd = func(_ string, extractions map[string]string) ([]string, error) {
			found := []string{}
			for src, dst := range extractions {
				var body []byte
				if src == constants.KairosReleaseFile {
					body = []byte(`KAIROS_INIT_VERSION="v4.2.0"` + "\n")
				}
				if err := os.WriteFile(dst, body, 0o644); err != nil {
					return found, err
				}
				found = append(found, src)
			}
			return found, nil
		}
		DeferCleanup(func() { extractFromInitrd = origExtract })

		stage, err := upgrader.prepareFinalize("/efi/EFI/Kairos/" + UnassignedArtifactRole + ".efi")
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("refusing to upgrade"))
		Expect(stage).To(BeNil())
	})

	It("reads the node's own KAIROS_INIT_VERSION when chrooted into the node under Kubernetes", func() {
		// The documented Trusted Boot upgrade through kairos-operator runs
		// `chroot /host kairos-agent upgrade` from a pod. The pod's
		// environment survives the chroot, so the agent sees
		// KUBERNETES_SERVICE_HOST, but HOST_DIR does not exist inside the
		// chroot and /etc/kairos-release is already the node's file.
		GinkgoT().Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")
		GinkgoT().Setenv("HOST_DIR", "/host")
		Expect(fs.WriteFile(constants.KairosReleaseFile, []byte(`KAIROS_INIT_VERSION="v4.3.0"`+"\n"), 0o644)).To(Succeed())

		origExtract := extractFromInitrd
		extractFromInitrd = func(_ string, extractions map[string]string) ([]string, error) {
			found := []string{}
			for src, dst := range extractions {
				var body []byte
				if src == constants.KairosReleaseFile {
					body = []byte(`KAIROS_INIT_VERSION="v4.2.0"` + "\n")
				}
				if err := os.WriteFile(dst, body, 0o644); err != nil {
					return found, err
				}
				found = append(found, src)
			}
			return found, nil
		}
		DeferCleanup(func() { extractFromInitrd = origExtract })

		stage, err := upgrader.prepareFinalize("/efi/EFI/Kairos/" + UnassignedArtifactRole + ".efi")
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("refusing to upgrade"))
		Expect(stage).To(BeNil())
	})

	Describe("with a validly signed artifact in place", func() {
		var signed []byte

		BeforeEach(func() {
			// redirect the efivars lookup to the test fs and install a db that
			// contains the certificate which signed the test artifact
			Expect(fsutils.MkdirAll(fs, "/sys/firmware/efi/efivars", constants.DirPerm)).To(Succeed())
			signer, err := testartifacts.NewKeyPair("uki upgrade test signer")
			Expect(err).ToNot(HaveOccurred())
			signed, err = testartifacts.SignPE(testartifacts.MinimalPE(testartifacts.PEOptions{}), signer)
			Expect(err).ToNot(HaveOccurred())
			db, err := testartifacts.CertDBVar(signer.Cert)
			Expect(err).ToNot(HaveOccurred())
			Expect(fs.WriteFile(filepath.Join("/sys/firmware/efi/efivars", testartifacts.SignatureDBVarName("db")), db, os.ModePerm)).To(Succeed())
			oldEfivars := attributes.Efivars
			rawEfivars, err := fs.(*vfst.TestFS).RawPath("/sys/firmware/efi/efivars")
			Expect(err).ToNot(HaveOccurred())
			attributes.Efivars = rawEfivars
			DeferCleanup(func() {
				attributes.Efivars = oldEfivars
			})

			// the source carries the signed artifact as the unassigned role
			spec.Active.Source = sdkImages.NewDockerSrc("example.com/signed:latest")
			extractor.SideEffect = func(_, destination, _ string) error {
				// The real extractor does not create the directory it extracts into.
				if _, err := fs.Stat(destination); err != nil {
					return err
				}
				if err := fsutils.MkdirAll(fs, filepath.Join(destination, "EFI", "Kairos"), constants.DirPerm); err != nil {
					return err
				}
				return fs.WriteFile(filepath.Join(destination, "EFI", "Kairos", UnassignedArtifactRole+".efi"), signed, os.ModePerm)
			}

			// Skip the signer-match check for these rotation-edge tests;
			// they intentionally corrupt / overwrite active.efi to trigger
			// specific rotation failures, so a real signer-match would
			// short-circuit before the test's actual failure path. The
			// signer-match rule itself has its own coverage.
			origSigner := requireSameSignerAsBootedFn
			requireSameSignerAsBootedFn = func(*sdkConfig.Config, string) error { return nil }
			DeferCleanup(func() { requireSameSignerAsBootedFn = origSigner })

			// The signed test .efi is not a real Kairos UKI, so its
			// .initrd cannot be walked by the production extractor.
			// Stub extractFromInitrd for the length of this Describe so
			// prepareFinalize returns a valid stage (target's
			// kairos-release satisfies the downgrade gate) and control
			// flows on to the rotation logic these tests are about.
			origExtract := extractFromInitrd
			extractFromInitrd = func(_ string, extractions map[string]string) ([]string, error) {
				found := []string{}
				for src, dst := range extractions {
					var body []byte
					if src == constants.KairosReleaseFile {
						body = []byte(`KAIROS_INIT_VERSION="v4.3.0"` + "\n")
					}
					if err := os.WriteFile(dst, body, 0o644); err != nil {
						return found, err
					}
					found = append(found, src)
				}
				return found, nil
			}
			DeferCleanup(func() { extractFromInitrd = origExtract })
		})

		Describe("that comes with a boot loader", func() {
			// artifactWithLoader makes the source carry the signed artifact and
			// the given boot loader.
			artifactWithLoader := func(loader []byte) {
				extractor.SideEffect = func(_, destination, _ string) error {
					for _, dir := range []string{"EFI/Kairos", "EFI/BOOT"} {
						if err := fsutils.MkdirAll(fs, filepath.Join(destination, dir), constants.DirPerm); err != nil {
							return err
						}
					}
					if err := fs.WriteFile(filepath.Join(destination, "EFI", "BOOT", "BOOTX64.EFI"), loader, os.ModePerm); err != nil {
						return err
					}
					return fs.WriteFile(filepath.Join(destination, "EFI", "Kairos", UnassignedArtifactRole+".efi"), signed, os.ModePerm)
				}
			}

			BeforeEach(func() {
				Expect(fsutils.MkdirAll(fs, "/efi/EFI/BOOT", constants.DirPerm)).To(Succeed())
				Expect(fs.WriteFile("/efi/EFI/BOOT/BOOTX64.EFI", []byte("installed loader"), os.ModePerm)).To(Succeed())
			})

			It("refuses a boot loader that is not signed by a key in the db and replaces nothing", func() {
				artifactWithLoader([]byte("a loader nobody signed"))

				err := upgrader.Run()

				Expect(err).To(HaveOccurred())
				loader, err := fs.ReadFile("/efi/EFI/BOOT/BOOTX64.EFI")
				Expect(err).ToNot(HaveOccurred())
				Expect(string(loader)).To(Equal("installed loader"))
				exists, err := fsutils.Exists(fs, "/efi/EFI/Kairos/"+UnassignedArtifactRole+".efi")
				Expect(err).ToNot(HaveOccurred())
				Expect(exists).To(BeFalse())
			})

			It("replaces the boot loader when it is signed by a key in the db", func() {
				artifactWithLoader(signed)

				// the run fails later, removing the unassigned set through real OS paths
				_ = upgrader.Run()

				loader, err := fs.ReadFile("/efi/EFI/BOOT/BOOTX64.EFI")
				Expect(err).ToNot(HaveOccurred())
				Expect(loader).To(Equal(signed))
			})
		})

		It("installs the new artifact as active and fails removing the unassigned set", func() {
			// the signature check passes and the new artifact is installed as
			// active, but removing the unassigned artifacts goes through the
			// real OS paths and fails
			err := upgrader.Run()
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("removing artifact set"))

			exists, _ := fsutils.Exists(fs, "/efi/EFI/Kairos/active.efi")
			Expect(exists).To(BeTrue())
		})

		It("refuses to rotate when the EFI partition can not hold both copies", func() {
			// An active set that does not fit in the free space, so copying it
			// over passive cannot fit. Sparse, so it costs nothing.
			Expect(fs.WriteFile("/efi/EFI/Kairos/active.efi", []byte("old active"), os.ModePerm)).To(Succeed())
			Expect(fs.Truncate("/efi/EFI/Kairos/active.efi", tooBigFor(fs, "/efi"))).To(Succeed())
			Expect(fs.WriteFile("/efi/EFI/Kairos/passive.efi", []byte("old passive"), os.ModePerm)).To(Succeed())

			err := upgrader.Run()
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("not enough space on the EFI partition"))

			// The entry the machine can still boot was left alone
			content, err := fs.ReadFile("/efi/EFI/Kairos/passive.efi")
			Expect(err).ToNot(HaveOccurred())
			Expect(string(content)).To(Equal("old passive"))
		})

		It("fails rotating the current active artifact to passive", func() {
			// deleting the previous active artifact goes through the real OS
			// paths and fails
			Expect(fs.WriteFile("/efi/EFI/Kairos/active.efi", []byte("old active"), os.ModePerm)).To(Succeed())

			err := upgrader.Run()
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("installing the new artifacts as active"))

			// the old active was still rotated to passive
			content, err := fs.ReadFile("/efi/EFI/Kairos/passive.efi")
			Expect(err).ToNot(HaveOccurred())
			Expect(string(content)).To(Equal("old active"))
		})

		Describe("when the target was built with an older kairos-init", func() {
			BeforeEach(func() {
				// Same stub as the parent, but the target's
				// kairos-release carries a KAIROS_INIT_VERSION
				// older than the running system's v4.3.0, so
				// prepareFinalize reaches RefuseIfTargetIsDowngrade
				// and refuses. Ginkgo runs this BeforeEach after
				// the parent's, so this assignment is the one in
				// effect, and the parent's DeferCleanup restores
				// the production function either way.
				origExtract := extractFromInitrd
				extractFromInitrd = func(_ string, extractions map[string]string) ([]string, error) {
					found := []string{}
					for src, dst := range extractions {
						var body []byte
						if src == constants.KairosReleaseFile {
							body = []byte(`KAIROS_INIT_VERSION="v4.2.0"` + "\n")
						}
						if err := os.WriteFile(dst, body, 0o644); err != nil {
							return found, err
						}
						found = append(found, src)
					}
					return found, nil
				}
				DeferCleanup(func() { extractFromInitrd = origExtract })
			})

			It("refuses the upgrade and leaves the installed artifacts untouched", func() {
				Expect(fs.WriteFile("/efi/EFI/Kairos/active.efi", []byte("old active"), os.ModePerm)).To(Succeed())
				Expect(fs.WriteFile("/efi/EFI/Kairos/passive.efi", []byte("old passive"), os.ModePerm)).To(Succeed())

				err := upgrader.Run()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("refusing to upgrade"))
				// Both versions are named, so the user can tell
				// which image to rebuild.
				Expect(err.Error()).To(ContainSubstring(`"v4.2.0"`))
				Expect(err.Error()).To(ContainSubstring(`"v4.3.0"`))

				// The gate runs before the rotation, so the entries
				// the machine can still boot are exactly as they
				// were. Together with the assertion on the error
				// above, this is what fails if prepareFinalize is
				// ever moved below the rotation in Run(): the
				// refusal would then arrive with passive.efi
				// already overwritten.
				active, err := fs.ReadFile("/efi/EFI/Kairos/active.efi")
				Expect(err).ToNot(HaveOccurred())
				Expect(string(active)).To(Equal("old active"))

				passive, err := fs.ReadFile("/efi/EFI/Kairos/passive.efi")
				Expect(err).ToNot(HaveOccurred())
				Expect(string(passive)).To(Equal("old passive"))
			})
		})
	})

	Describe("the documented upgrade stages", func() {
		// The GRUB upgrade runs before-upgrade and after-upgrade, and
		// docs/architecture/cloud-init.md does not mark either of them as GRUB
		// only, so a Trusted Boot upgrade has to run them as well. See
		// kairos-io/kairos#4806.

		It("runs before-upgrade on an active upgrade", func() {
			// the source holds no artifact, so the run fails at the signature
			// check, long after the hook is due
			Expect(upgrader.Run()).ToNot(Succeed())

			Expect(cloudInit.ExecStages).To(ContainElement(constants.BeforeUpgradeHook))
		})

		It("runs before-upgrade on a recovery upgrade", func() {
			spec.Entry = constants.BootEntryRecovery
			Expect(spec.RecoveryUpgrade()).To(BeTrue())

			Expect(upgrader.Run()).ToNot(Succeed())

			Expect(cloudInit.ExecStages).To(ContainElement(constants.BeforeUpgradeHook))
		})

		It("runs before-upgrade on a single entry upgrade", func() {
			spec.Entry = "kairos-uki-test-nonexistent-entry"

			Expect(upgrader.Run()).ToNot(Succeed())

			Expect(cloudInit.ExecStages).To(ContainElement(constants.BeforeUpgradeHook))
		})

		It("runs before-upgrade only once the EFI partition is mounted RW", func() {
			// the stage writes to the ESP, so it is no use before the remount
			mounter.ErrorOnMount = true

			Expect(upgrader.Run()).ToNot(Succeed())

			Expect(cloudInit.ExecStages).ToNot(ContainElement(constants.BeforeUpgradeHook))
		})

		It("does not run after-upgrade when the new artifact was not written", func() {
			Expect(upgrader.Run()).ToNot(Succeed())

			Expect(cloudInit.ExecStages).ToNot(ContainElement(constants.AfterUpgradeHook))
		})
	})

	It("fails a single entry upgrade when the target entry is not installed", func() {
		spec.Entry = "kairos-uki-test-nonexistent-entry"
		err := upgrader.Run()
		Expect(err).To(HaveOccurred())
	})

	// The early size check counts the files of an interrupted upgrade as free
	// space, so every flavor has to remove them before it uses the partition.
	DescribeTable("removes the staging directory an interrupted upgrade left",
		func(entry string) {
			spec.Entry = entry
			stale := "/efi/" + constants.UkiUpgradeStagingDir + "/EFI/Kairos"
			Expect(fsutils.MkdirAll(fs, stale, constants.DirPerm)).To(Succeed())
			Expect(fs.WriteFile(stale+"/norole.efi", []byte("left behind"), os.ModePerm)).To(Succeed())

			// the entry is not installed, so the upgrade fails after it has
			// made room
			Expect(upgrader.Run()).ToNot(Succeed())

			exists, err := fsutils.Exists(fs, "/efi/"+constants.UkiUpgradeStagingDir)
			Expect(err).ToNot(HaveOccurred())
			Expect(exists).To(BeFalse())
		},
		Entry("a recovery upgrade", constants.BootEntryRecovery),
		Entry("a single entry upgrade", "kairos-uki-test-nonexistent-entry"),
		Entry("an active upgrade", ""),
	)

	It("fails a recovery upgrade when the recovery entry is not installed", func() {
		spec.Entry = constants.BootEntryRecovery
		Expect(spec.RecoveryUpgrade()).To(BeTrue())
		err := upgrader.Run()
		Expect(err).To(HaveOccurred())
	})

	Describe("the state file", func() {
		const persistentDir = "/usr/local"

		BeforeEach(func() {
			Expect(fsutils.MkdirAll(fs, persistentDir, constants.DirPerm)).To(Succeed())
			orig := persistentMountPointFn
			persistentMountPointFn = func(*sdkConfig.Config) string { return persistentDir }
			DeferCleanup(func() { persistentMountPointFn = orig })
		})

		load := func() *state.KairosState {
			s, err := state.Load(fs, state.Path(persistentDir))
			Expect(err).ToNot(HaveOccurred())
			return s
		}

		It("records an active upgrade", func() {
			upgrader.recordState()

			s := load()
			Expect(s.LastActiveUpgrade).ToNot(Equal(state.NeverValue))
			Expect(s.LastActiveSource).To(Equal(spec.Active.Source.String()))
			Expect(s.LastRecoveryUpgrade).To(Equal(state.NeverValue))
		})

		It("records a recovery upgrade", func() {
			spec.Entry = constants.BootEntryRecovery

			upgrader.recordState()

			s := load()
			Expect(s.LastRecoveryUpgrade).ToNot(Equal(state.NeverValue))
			Expect(s.LastRecoverySource).To(Equal(spec.Active.Source.String()))
			Expect(s.LastActiveUpgrade).To(Equal(state.NeverValue))
		})

		It("does not record a single entry upgrade", func() {
			spec.Entry = "kairos-uki-test-entry"

			upgrader.recordState()

			exists, err := fsutils.Exists(fs, state.Path(persistentDir))
			Expect(err).ToNot(HaveOccurred())
			Expect(exists).To(BeFalse())
		})

		It("skips the write when persistent is not mounted", func() {
			persistentMountPointFn = func(*sdkConfig.Config) string { return "" }

			upgrader.recordState()

			exists, err := fsutils.Exists(fs, state.Path(persistentDir))
			Expect(err).ToNot(HaveOccurred())
			Expect(exists).To(BeFalse())
		})

		It("only warns when the state file can not be written", func() {
			Expect(fs.WriteFile("/not-a-dir", []byte{}, 0o644)).To(Succeed())
			persistentMountPointFn = func(*sdkConfig.Config) string { return "/not-a-dir" }

			upgrader.recordState()

			Expect(memLog.String()).To(ContainSubstring("failed to update kairos state file"))
		})
	})
})
