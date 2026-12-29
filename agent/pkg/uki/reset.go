package uki

import (
	"fmt"
	"path/filepath"

	"github.com/kairos-io/kairos/v4/agent/pkg/action"
	"github.com/kairos-io/kairos/v4/agent/pkg/constants"
	"github.com/kairos-io/kairos/v4/agent/pkg/elemental"
	v1 "github.com/kairos-io/kairos/v4/agent/pkg/implementations/spec"
	"github.com/kairos-io/kairos/v4/agent/pkg/state"
	elementalUtils "github.com/kairos-io/kairos/v4/agent/pkg/utils"
	events "github.com/kairos-io/kairos/v4/sdk/bus"
	sdkConfig "github.com/kairos-io/kairos/v4/sdk/types/config"
	"github.com/kairos-io/kairos/v4/sdk/types/images"
	"github.com/kairos-io/kairos/v4/sdk/utils"
)

type ResetAction struct {
	cfg  *sdkConfig.Config
	spec *v1.ResetUkiSpec
}

func NewResetAction(cfg *sdkConfig.Config, spec *v1.ResetUkiSpec) *ResetAction {
	return &ResetAction{cfg: cfg, spec: spec}
}

func (r *ResetAction) Run() (err error) {
	// Run pre-install stage
	if err = elementalUtils.RunStage(r.cfg, "kairos-uki-reset.pre"); err != nil {
		r.cfg.Logger.Errorf("running kairos-uki-reset.pre stage: %s", err.Error())
	}
	if err = events.RunHookScript("/usr/bin/kairos-agent.uki.reset.pre.hook"); err != nil {
		r.cfg.Logger.Errorf("running kairos-uki-reset.pre hook script: %s", err.Error())
	}

	e := elemental.NewElemental(r.cfg)
	cleanup := utils.NewCleanStack()
	defer func() { err = cleanup.Cleanup(err) }()

	// At this point, both partitions are unlocked but they might not be mounted, like persistent
	// And the /dev/disk/by-label are not pointing to the proper ones
	// We need to manually trigger udev to make sure the symlinks are correct
	_, err = utils.SH("udevadm trigger --type=all || udevadm trigger")
	_, err = utils.SH("udevadm settle")

	// Check every partition this reset formats before formatting any of
	// them, so a reset that cannot end in the state the configuration
	// demands stops while nothing has been destroyed.
	err = action.PreflightResetFormats(r.cfg, r.spec.Partitions.Persistent, r.spec.Partitions.OEM, r.spec.FormatPersistent, r.spec.FormatOEM)
	if err != nil {
		return err
	}

	if r.spec.FormatPersistent {
		persistent := r.spec.Partitions.Persistent
		if persistent != nil {
			// Same as the non-UKI reset: the audit trail rides over the
			// format, and a failure to preserve it is a warning rather than a
			// reason to leave the machine half reset.
			stash, sErr := action.StashAuditLog(r.cfg, persistent)
			if sErr != nil {
				r.cfg.Logger.Warnf("could not preserve %s across the reset: %s", constants.AuditLogPath, sErr)
			}
			stateStash, sErr := action.StashStateFile(r.cfg, persistent)
			if sErr != nil {
				r.cfg.Logger.Warnf("could not preserve %s across the reset: %s", state.FileName, sErr)
			}

			// Nothing mounts the persistent partition on a UKI recovery boot,
			// but the stash above does while it reads, so the format needs the
			// same unmount the GRUB path does. It is a no-op on a partition
			// that is not mounted.
			err = e.UnmountPartition(persistent)
			if err != nil {
				r.cfg.Logger.Errorf("unmounting persistent partition: %s", err.Error())
				return err
			}

			err = e.FormatPartition(persistent)
			if err != nil {
				r.cfg.Logger.Errorf("formatting persistent partition: %s", err.Error())
				return err
			}

			// Same as the non-UKI reset: when the configuration lists
			// persistent as encrypted (explicitly, or through the UKI
			// default), the format above must not leave it plaintext.
			// Encrypt before restoring the audit trail, since encrypting
			// LUKS-formats the partition and would destroy it. Fail closed.
			err = action.ResetEncryptFn(r.cfg, persistent)
			if err != nil {
				r.cfg.Logger.Errorf("re-encrypting persistent partition: %s", err.Error())
				return err
			}

			if rErr := action.RestoreAuditLog(r.cfg, persistent, stash); rErr != nil {
				r.cfg.Logger.Warnf("could not restore %s after the reset: %s", constants.AuditLogPath, rErr)
			}
			if rErr := action.RestoreStateFile(r.cfg, persistent, stateStash); rErr != nil {
				r.cfg.Logger.Warnf("could not restore %s after the reset: %s", state.FileName, rErr)
			}
		}
	}

	// Reformat OEM
	if r.spec.FormatOEM {
		oem := r.spec.Partitions.OEM
		if oem != nil {
			err = e.UnmountPartition(oem)
			if err != nil {
				return err
			}
			err = e.FormatPartition(oem)
			if err != nil {
				r.cfg.Logger.Errorf("formatting OEM partition: %s", err.Error())
				return err
			}

			// Same as persistent: re-encrypt OEM before remounting it when
			// the configuration lists it, which on UKI is the default.
			err = action.ResetEncryptFn(r.cfg, oem)
			if err != nil {
				r.cfg.Logger.Errorf("re-encrypting OEM partition: %s", err.Error())
				return err
			}

			// Mount it back, as oem is mounted during recovery, keep everything as is
			err = e.MountPartition(oem)
			if err != nil {
				return err
			}
		}
	}

	// Before reset hook happens once partitions are already formatted and
	// mounted and before deploying the OS image, the same place the GRUB path
	// runs it.
	err = Hook(r.cfg, constants.BeforeResetHook)
	if err != nil {
		r.cfg.Logger.Errorf("running before-reset hook: %s", err.Error())
		return err
	}

	// REMOUNT /efi as RW (its RO by default)
	umount, err := e.MountRWPartition(r.spec.Partitions.EFI)
	if err != nil {
		r.cfg.Logger.Errorf("mounting EFI partition as RW: %s", err.Error())
		return err
	}
	cleanup.Push(umount)

	// Copy "recovery" to "active"
	err = overwriteArtifactSetRole(r.cfg.Fs, constants.UkiEfiDir, "recovery", "active", r.cfg.Logger)
	if err != nil {
		r.cfg.Logger.Errorf("copying recovery to active: %s", err.Error())
		return fmt.Errorf("copying recovery to active: %w", err)
	}

	// add sort key to all files
	err = AddSystemdConfSortKey(r.cfg.Fs, r.spec.Partitions.EFI.MountPoint, r.cfg.Logger)
	if err != nil {
		r.cfg.Logger.Warnf("adding sort key: %s", err.Error())
	}

	// Add boot assessment to files by appending +3 to the name
	err = elementalUtils.AddBootAssessment(r.cfg.Fs, r.spec.Partitions.EFI.MountPoint, r.cfg.Logger)
	if err != nil {
		r.cfg.Logger.Warnf("adding boot assesment: %s", err.Error())
	}

	// SelectBootEntry sets the default boot entry to the selected entry
	err = action.SelectBootEntry(r.cfg, "cos")
	// Should we fail? Or warn?
	if err != nil {
		r.cfg.Logger.Errorf("selecting boot entry : %s", err.Error())
		return err
	}

	// Remove any default keys in the loader.conf that might cause issues
	// Do it with reset in case the source contains an older default key
	err = removeDefaultKeysFromLoaderConf(r.cfg.Fs, r.spec.Partitions.EFI.MountPoint, r.cfg.Logger)

	err = Hook(r.cfg, constants.AfterResetHook)
	if err != nil {
		r.cfg.Logger.Errorf("running after install hook: %s", err.Error())
		return err
	}

	action.RecordResetState(r.cfg, r.spec.Partitions.Persistent, recoverySource())

	if err = elementalUtils.RunStage(r.cfg, "kairos-uki-reset.after"); err != nil {
		r.cfg.Logger.Errorf("running kairos-uki-reset.after stage: %s", err.Error())
	}

	if err = events.RunHookScript("/usr/bin/kairos-agent.uki.reset.after.hook"); err != nil {
		r.cfg.Logger.Errorf("running kairos-uki-reset.after hook script: %s", err.Error())
	}

	// Do not reboot/poweroff on cleanup errors
	err = cleanup.Cleanup(err)
	if err != nil {
		r.cfg.Logger.Errorf("running cleanup: %s", err.Error())
		return err
	}
	return nil
}

// recoverySource is the image a UKI reset puts back as active: the recovery
// artifact on the EFI partition.
func recoverySource() string {
	return images.NewFileSrc(filepath.Join(constants.UkiEfiDir, "EFI", "Kairos", "recovery.efi")).String()
}
