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

package action

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"time"

	hook "github.com/kairos-io/kairos/v4/agent/internal/agent/hooks"
	"github.com/kairos-io/kairos/v4/agent/pkg/config"
	cnst "github.com/kairos-io/kairos/v4/agent/pkg/constants"
	"github.com/kairos-io/kairos/v4/agent/pkg/elemental"
	v1 "github.com/kairos-io/kairos/v4/agent/pkg/implementations/spec"
	"github.com/kairos-io/kairos/v4/agent/pkg/progress"
	"github.com/kairos-io/kairos/v4/agent/pkg/state"
	"github.com/kairos-io/kairos/v4/agent/pkg/utils"
	"github.com/kairos-io/kairos/v4/sdk/agentrun"
	events "github.com/kairos-io/kairos/v4/sdk/bus"
	sdkConstants "github.com/kairos-io/kairos/v4/sdk/constants"
	sdkConfig "github.com/kairos-io/kairos/v4/sdk/types/config"
)

func (i *InstallAction) installHook(hook string, chroot bool) error {
	if chroot {
		extraMounts := map[string]string{}
		persistent := i.spec.Partitions.Persistent
		if persistent != nil && persistent.MountPoint != "" {
			extraMounts[persistent.MountPoint] = cnst.UsrLocalPath
		}
		oem := i.spec.Partitions.OEM
		if oem != nil && oem.MountPoint != "" {
			extraMounts[oem.MountPoint] = cnst.OEMPath
		}
		return ChrootHook(i.cfg, hook, i.spec.Active.MountPoint, extraMounts)
	}
	return Hook(i.cfg, hook)
}

type InstallAction struct {
	cfg  *sdkConfig.Config
	spec *v1.InstallSpec
}

func recordInstallState(cfg *sdkConfig.Config, spec *v1.InstallSpec) {
	mount := cnst.PersistentDir
	if spec.Partitions.Persistent != nil && spec.Partitions.Persistent.MountPoint != "" {
		mount = spec.Partitions.Persistent.MountPoint
	}
	if err := state.RecordInstall(cfg.Fs, mount, spec.Active.Source.String(), time.Now); err != nil {
		cfg.Logger.Warnf("failed to update kairos state file: %s", err)
	}
}

func NewInstallAction(cfg *sdkConfig.Config, spec *v1.InstallSpec) *InstallAction {
	return &InstallAction{cfg: cfg, spec: spec}
}

// Run will install the system from a given configuration
//
// It does not emit the progress failure event for the error it returns. Every
// error from here travels up to the agent CLI, which emits one for whatever
// ended the run, so there is a single emitter and the failures that happen
// before this action is built get an event too.
// nolint:gocyclo // Install is a long linear pipeline (partitions, mounts, cloud-init stages, image copy, bootloader, kcrypt, cleanup) each of which can fail; the branches follow the installer flow rather than any splittable concern.
func (i InstallAction) Run() (err error) {
	e := elemental.NewElemental(i.cfg)
	cleanup := utils.NewCleanStack()
	defer func() { err = cleanup.Cleanup(err) }()

	// Run pre-install stage
	_ = utils.RunStage(i.cfg, "kairos-install.pre")
	events.RunHookScript("/usr/bin/kairos-agent.install.pre.hook") //nolint:errcheck

	// Set installation sources from a downloaded ISO

	if i.spec.Iso != "" {
		tmpDir, err := e.GetIso(i.spec.Iso)
		if err != nil {
			return err
		}
		cleanup.Push(func() error {
			// Remove the temp dir even when an unmount fails, so a busy mount
			// does not also leave the downloaded ISO behind.
			return errors.Join(e.UnmountIso(tmpDir), i.cfg.Fs.RemoveAll(tmpDir))
		})
		err = e.UpdateSourcesFormDownloadedISO(tmpDir, &i.spec.Active, &i.spec.Recovery)
		if err != nil {
			return err
		}
		// The image and partition sizes were calculated from the sources
		// the ISO just replaced, so size them again before partitioning.
		if err = config.ResizeInstallSpecForSource(i.cfg, i.spec); err != nil {
			return fmt.Errorf("sizing the images from the downloaded ISO: %w", err)
		}
		// The new sizes can push the partitions past the end of the disk.
		// Refuse before the disk is touched, a formatting install is about
		// to wipe it.
		if !i.spec.NoFormat {
			if err = i.spec.CheckDiskPlan(); err != nil {
				return fmt.Errorf("the disk plan after sizing from the downloaded ISO: %w", err)
			}
		}
	}

	if i.spec.NoFormat {
		i.cfg.Logger.Infof("NoFormat is true, skipping format and partitioning")
		// Check force flag against current device
		labels := []string{i.spec.Active.Label, i.spec.Recovery.Label}
		if e.CheckActiveDeployment(labels) && !i.spec.Force {
			return fmt.Errorf("use `force` flag to run an installation over the current running deployment")
		}

		if i.spec.Target == "" || i.spec.Target == "auto" {
			// This needs to run after the pre-install stage to give the user the
			// opportunity to prepare the target disk in the pre-install stage.
			device, err := config.DetectPreConfiguredDevice(i.cfg.Logger)
			if err != nil {
				return fmt.Errorf("no target device specified and no device found: %s", err)
			}
			i.cfg.Logger.Infof("No target device specified, using pre-configured device: %s", device)
			i.spec.Target = device
		}
	} else {
		// Deactivate any active volume on target
		progress.EmitStep(agentrun.StepPartition)
		err = e.DeactivateDevices(i.spec.Target)
		if err != nil {
			return err
		}
		// Partition device
		err = e.PartitionAndFormatDevice(i.spec)
		if err != nil {
			return err
		}
	}

	err = e.MountPartitions(i.spec.Partitions.PartitionsByMountPoint(false))
	if err != nil {
		return err
	}
	cleanup.Push(func() error {
		return e.UnmountPartitions(i.spec.Partitions.PartitionsByMountPoint(true))
	})

	// An install without formatting takes the partitions as they are, so
	// check the images fit them before anything is written.
	if i.spec.NoFormat {
		if err = checkPartitionsFitImages(i.cfg, i.spec); err != nil {
			return err
		}
	}

	// Before install hook happens after partitioning but before the image OS is applied
	progress.EmitStep(agentrun.StepBeforeInstall)
	err = i.installHook(cnst.BeforeInstallHook, false)
	if err != nil {
		return err
	}

	// Check if we should fail the installation by checking the sentinel file FailInstallationFileSentinel
	if toFail, err := utils.CheckFailedInstallation(cnst.FailInstallationFileSentinel); toFail {
		return err
	}

	// Deploy active image
	progress.EmitStep(agentrun.StepActive)
	_, err = e.DeployImage(&i.spec.Active, true)
	if err != nil {
		return err
	}
	cleanup.Push(func() error { return e.UnmountImage(&i.spec.Active) })
	activeID := measureRootfsID(i.cfg, &i.spec.Active)

	// Label the image as boot_t: it was just created and does not carry a
	// label yet, so boot-time components can access it.
	e.LabelStateImage(i.spec.Active.File)

	// Create extra dirs in rootfs as afterwards this will be impossible due to RO system
	createExtraDirsInRootfs(i.cfg, i.spec.ExtraDirsRootfs, i.spec.Active.MountPoint)

	// Copy cloud-config if any
	if err = e.CopyCloudConfig(i.spec.CloudInit); err != nil {
		return err
	}

	// Install grub
	progress.EmitStep(agentrun.StepBootloader)
	grub := utils.NewGrub(i.cfg)
	err = grub.Install(
		i.spec.Target,
		i.spec.Active.MountPoint,
		i.spec.Partitions.State.MountPoint,
		i.spec.GrubConf,
		i.spec.Tty,
		i.spec.Firmware == sdkConstants.EFI,
		i.spec.Partitions.State.FilesystemLabel,
	)
	if err != nil {
		return err
	}
	if i.spec.Firmware == sdkConstants.EFI {
		i.writeEFIBootEntry()
	}

	// Relabel SELinux
	binds := map[string]string{}
	if mnt, _ := utils.IsMounted(i.cfg, i.spec.Partitions.Persistent); mnt {
		binds[i.spec.Partitions.Persistent.MountPoint] = cnst.UsrLocalPath
	}
	if mnt, _ := utils.IsMounted(i.cfg, i.spec.Partitions.OEM); mnt {
		binds[i.spec.Partitions.OEM.MountPoint] = cnst.OEMPath
	}
	err = utils.ChrootedCallback(
		i.cfg, i.spec.Active.MountPoint, binds, func() error { return e.SelinuxRelabel("/", true) },
	)
	if err != nil {
		return err
	}

	err = i.installHook(cnst.AfterInstallChrootHook, true)
	if err != nil {
		return err
	}

	// Installation rebrand (only grub for now)
	err = e.SetDefaultGrubEntry(
		i.spec.Partitions.State.MountPoint,
		i.spec.Active.MountPoint,
		i.spec.GrubDefEntry,
	)
	if err != nil {
		return err
	}

	// Unmount active image
	err = e.UnmountImage(&i.spec.Active)
	if err != nil {
		return err
	}
	recordImageSum(i.cfg, i.spec.Active.File)
	recordRootfsID(i.cfg, i.spec.Active.File, activeID)
	// Install Recovery
	progress.EmitStep(agentrun.StepRecovery)
	_, err = e.DeployImage(&i.spec.Recovery, false)
	if err != nil {
		return err
	}
	recordImageSum(i.cfg, i.spec.Recovery.File)
	// Install Passive
	progress.EmitStep(agentrun.StepPassive)
	_, err = e.DeployImage(&i.spec.Passive, false)
	if err != nil {
		return err
	}
	// passive.img is created after SelinuxRelabel runs, so label it here
	e.LabelStateImage(i.spec.Passive.File)
	recordImageSum(i.cfg, i.spec.Passive.File)
	recordChecksumPolicy(i.cfg, i.spec.Active.File, i.spec.Recovery.File)
	// passive.img is a copy of active.img, so it holds the same release.
	recordRootfsID(i.cfg, i.spec.Passive.File, activeID)

	err = hook.Run(*i.cfg, i.spec, hook.PostInstall...)
	if err != nil {
		return err
	}

	progress.EmitStep(agentrun.StepAfterInstall)
	err = i.installHook(cnst.AfterInstallHook, false)
	if err != nil {
		return err
	}

	recordInstallState(i.cfg, i.spec)

	// Do not reboot/poweroff on cleanup errors
	err = cleanup.Cleanup(err)
	if err != nil {
		return err
	}

	// If we want to eject the cd, create the required executable so the cd is ejected at shutdown
	out, _ := i.cfg.Fs.ReadFile("/proc/cmdline")
	bootedFromCD := strings.Contains(string(out), "cdroot")

	if i.cfg.EjectCD && bootedFromCD {
		i.cfg.Logger.Infof("Writing eject script")
		err = i.cfg.Fs.WriteFile("/usr/lib/systemd/system-shutdown/eject", []byte(cnst.EjectScript), 0744)
		if err != nil {
			i.cfg.Logger.Warnf("Could not write eject script, cdrom wont be ejected automatically: %s", err)
		}
	}

	_ = utils.RunStage(i.cfg, "kairos-install.after")
	_ = events.RunHookScript("/usr/bin/kairos-agent.install.after.hook") //nolint:errcheck

	if err = hook.Run(*i.cfg, i.spec, hook.FinishInstall...); err != nil {
		return err
	}
	progress.EmitStep(agentrun.StepDone)
	return nil
}

// writeEFIBootEntry gives the installed disk a UEFI boot entry, first in
// BootOrder (see WriteEFIBootEntry). The GRUB install alone leaves the disk
// bootable only through the removable-media path, which a firmware with
// other entries in its boot list may never try. A failure only warns: that
// path still works on every firmware that tries it.
func (i *InstallAction) writeEFIBootEntry() {
	efi := i.spec.Partitions.EFI
	if efi == nil || efi.Path == "" {
		i.cfg.Logger.Warnf("Not writing a UEFI boot entry: the EFI partition has no device path")
		return
	}
	loader := RemovableMediaLoader(cnst.GetFallBackEfi(i.cfg.Arch))
	name := efiBootEntryName(i.cfg, i.spec.Active.MountPoint, i.spec.GrubDefEntry)
	var out strings.Builder
	if err := WriteEFIBootEntry(efiBootEntryPaths(), efi.Path, loader, name, &out); err != nil {
		i.cfg.Logger.Warnf("Could not write a UEFI boot entry, the firmware can still boot %s: %s", loader, err)
		return
	}
	i.cfg.Logger.Infof("UEFI boot entry: %s", strings.TrimSpace(out.String()))
}

// efiBootEntryPaths is a variable so a test can keep the install action away
// from the machine's own firmware variables.
var efiBootEntryPaths = DefaultEFIBootEntryPaths

// efiBootEntryName is the name the firmware's boot menu shows: the GRUB menu
// name (install.grub-entry-name, else GRUB_ENTRY_NAME from the image's
// kairos-release or os-release, as SetDefaultGrubEntry reads it), else
// constants.GrubDefEntry.
func efiBootEntryName(cfg *sdkConfig.Config, imgMountPoint, configured string) string {
	if configured != "" {
		return configured
	}
	for _, f := range []string{"kairos-release", "os-release"} {
		env, err := utils.LoadEnvFile(cfg.Fs, filepath.Join(imgMountPoint, "etc", f))
		if err == nil && env["GRUB_ENTRY_NAME"] != "" {
			return env["GRUB_ENTRY_NAME"]
		}
	}
	return cnst.GrubDefEntry
}
