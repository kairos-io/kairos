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

package constants

import (
	"errors"
	"os"
	"strings"

	"github.com/gofrs/uuid"

	sdkConstants "github.com/kairos-io/kairos/v4/sdk/constants"
)

const (
	GrubConf                     = "/etc/cos/grub.cfg"
	GrubOEMEnv                   = "grub_oem_env"
	GrubEnv                      = "grubenv" // grubenv is a file used by grub to store environment variables. Goes into OEM so its runtime modifiable
	GrubDefEntry                 = "Kairos"
	DefaultTty                   = "tty1"
	BiosPartName                 = "bios"
	EfiLabel                     = "COS_GRUB"
	EfiPartName                  = "efi"
	ActiveLabel                  = "COS_ACTIVE"
	PassiveLabel                 = "COS_PASSIVE"
	SystemLabel                  = "COS_SYSTEM"
	RecoveryLabel                = "COS_RECOVERY"
	RecoveryPartName             = "recovery"
	StateLabel                   = "COS_STATE"
	StatePartName                = "state"
	PersistentLabel              = "COS_PERSISTENT"
	PersistentPartName           = "persistent"
	OEMLabel                     = "COS_OEM"
	OEMPartName                  = "oem"
	MountBinary                  = "/usr/bin/mount"
	EfiDevice                    = "/sys/firmware/efi"
	LinuxImgFs                   = "ext2"
	SquashFs                     = "squashfs"
	HTTPTimeout                  = 60
	LiveDir                      = "/run/initramfs/live"
	RecoveryDir                  = "/run/cos/recovery"
	StateDir                     = "/run/cos/state"
	OEMDir                       = "/run/cos/oem"
	PersistentDir                = "/run/cos/persistent"
	ActiveDir                    = "/run/cos/active"
	TransitionDir                = "/run/cos/transition"
	EfiDir                       = "/run/cos/efi"
	RecoverySquashFile           = "recovery.squashfs"
	IsoRootFile                  = "rootfs.squashfs"
	ActiveImgFile                = "active.img"
	PassiveImgFile               = "passive.img"
	RecoveryImgFile              = "recovery.img"
	IsoBaseTree                  = "/run/rootfsbase"
	AfterInstallChrootHook       = "after-install-chroot"
	AfterInstallHook             = "after-install"
	BeforeInstallHook            = "before-install"
	AfterResetChrootHook         = "after-reset-chroot"
	AfterResetHook               = "after-reset"
	BeforeResetHook              = "before-reset"
	AfterUpgradeChrootHook       = "after-upgrade-chroot"
	AfterUpgradeHook             = "after-upgrade"
	BeforeUpgradeHook            = "before-upgrade"
	FirstBootHook                = "first-boot"
	TransitionImgFile            = "transition.img"
	RunningStateDir              = "/run/initramfs/cos-state" // TODO: converge this constant with StateDir/RecoveryDir in dracut module from cos-toolkit
	RunningRecoveryStateDir      = "/run/initramfs/isoscan"   // TODO: converge this constant with StateDir/RecoveryDir in dracut module from cos-toolkit
	FailInstallationFileSentinel = "/run/cos/fail_installation"
	FailUpgradeFileSentinel      = "/run/cos/fail_upgrade"
	ActiveImgName                = "active"
	PassiveImgName               = "passive"
	RecoveryImgName              = "recovery"
	StateResetImgName            = "statereset"
	UsrLocalPath                 = "/usr/local"
	OEMPath                      = "/oem"
	BootEntryRecovery            = "recovery"
	BootEntryActive              = "cos"

	// AuditLogStatePath is where immucore keeps the backing directory of the
	// /var/log/audit bind, relative to the root of the persistent partition.
	// A reset formats that partition, so the audit trail has to be carried
	// over it by hand.
	//
	// The .state part is the default value of PERSISTENT_STATE_TARGET, which
	// immucore reads out of the booted system's cos-layout.env. A reset runs
	// from recovery and never mounts the partition that file lives on, so an
	// installation that overrides the target puts its audit trail somewhere
	// this path does not reach. That is why StashAuditLog logs the path it
	// looked at when it finds nothing: "no trail" and "wrong path" read the
	// same from here otherwise.
	AuditLogStatePath = ".state/var-log-audit.bind"
	// AuditLogPath is the path the directory above is bound onto, used for
	// logging.
	AuditLogPath = "/var/log/audit"
	// AuditLogDirPerm is the mode the restored directory gets, which is the
	// mode the bind then exposes at AuditLogPath. auditd keeps its trail
	// readable by root only.
	AuditLogDirPerm = 0o700

	// SELinux targeted policy paths.
	SELinuxTargetedPath        = "/etc/selinux/targeted"
	SELinuxTargetedContextFile = SELinuxTargetedPath + "/contexts/files/file_contexts"
	SELinuxTargetedPolicyPath  = SELinuxTargetedPath + "/policy"

	// Default directory and file fileModes.
	DirPerm        = os.ModeDir | os.ModePerm
	FilePerm       = 0666
	ConfigPerm     = 0640 // Used for config files that contain secrets or other sensitive data
	NoWriteDirPerm = 0555 | os.ModeDir
	TempDirPerm    = os.ModePerm | os.ModeSticky | os.ModeDir

	// Eject script.
	EjectScript = "#!/bin/sh\n/usr/bin/eject -rmF"

	ArchAmd64   = "amd64"
	Archx86     = "x86_64"
	ArchArm64   = "arm64"
	ArchRiscv64 = "riscv64"
	SignedShim  = "shim.efi"
	Rsync       = "rsync"

	UkiEfiDir = "/efi"
	// UkiUpgradeStagingDir is the directory on the EFI partition where an
	// upgrade source is unpacked until it has been checked. Its name starts
	// with a dot so that nothing reads it as a boot entry.
	UkiUpgradeStagingDir = ".kairos-upgrade-staging"
	// UkiUpgradeBackupDir holds the files an upgrade replaces until it has
	// replaced them all, so that a failure part way can put them back.
	UkiUpgradeBackupDir = ".kairos-upgrade-backup"
	UkiMaxEntries       = 3

	// Upgrade-finalize handoff constants. See the block comment on
	// UpgradeAction.handoffFinalizeToTarget for the shape of the handoff.

	// TargetKairosAgentPath is the path of the kairos-agent binary inside
	// the deployed target rootfs. The host uses it as the exec target for
	// the upgrade-finalize handoff after chrooting into the target.
	TargetKairosAgentPath = "/usr/bin/kairos-agent"

	// KairosReleaseFile is where KAIROS_* env-style keys (including
	// KAIROS_VERSION) live on a Kairos-built rootfs. Read from the running
	// system's path to get the current version, or from
	// <target-rootfs>/etc/kairos-release (or a copy extracted from a UKI
	// .initrd) to get the target's version for the downgrade gate.
	KairosReleaseFile = "/etc/kairos-release"

	// UpgradeFinalizeContextPath is the path inside the target rootfs at
	// which the host writes the JSON-serialized FinalizeContext for the
	// target agent's upgrade-finalize subcommand to read back. The file is
	// written on the mounted transition image and does not persist past
	// the transition-to-active rename.
	UpgradeFinalizeContextPath = "/tmp/kairos-upgrade-finalize.json"

	// HandoffHostPrefix is where the host filesystem is bind-mounted inside
	// the target chroot for the upgrade-finalize handoff. Mirrors the /host
	// convention system-upgrade-controller uses under Kubernetes so the
	// target agent's --host-dir plumbing works the same in both settings.
	HandoffHostPrefix = "/host"

	// Boot labeling.
	PassiveBootSuffix    = " (fallback)"
	RecoveryBootSuffix   = " recovery"
	StateResetBootSuffix = " state reset (auto)"

	// Boot state slugs used by the sysext/confext CLI to identify which
	// boot entry to touch, and by boot-entry parsing for grub / systemd-boot
	// entry file prefixes. Keep the strings stable; grub, systemd-boot and
	// existing installations all key on these names.
	BootActive   = "active"
	BootPassive  = "passive"
	BootRecovery = "recovery"
	BootCommon   = "common"

	// Error.
	UpgradeNoSourceError           = "could not find a proper source for the upgrade.\nThis can be configured in the cloud config files under the 'upgrade.system.uri' key or via cmdline using the '--source' flag"
	UpgradeRecoveryNoSourceError   = "could not find a proper source for the recovery upgrade.\nThis can be configured in the cloud config files under the 'upgrade.recovery-system.uri' key or via cmdline using the '--source' flag"
	MultipleEntriesAssessmentError = "multiple boot entries found for %s"
	NoBootAssessmentWarning        = "No boot assessment found in current boot entry config file"
)

// Deprecated: use sdkConstants.DefaultWebUIListenAddress. This package is
// importable outside the repo, so the constant stays as an alias rather than
// breaking an out-of-tree build. Remove it at a major version.
const DefaultWebUIListenAddress = sdkConstants.DefaultWebUIListenAddress

func UkiDefaultMenuEntries() []string {
	return []string{"cos", "fallback", "recovery", "statereset"}
}

func UkiDefaultSkipEntries() []string {
	return []string{"interactive-install", "install-mode-interactive"}
}

func GetCloudInitPaths() []string {
	return []string{"/system/oem", "/oem/", "/usr/local/cloud-config/"}
}

// GetDefaultSquashfsOptions returns the default options to use when creating a squashfs.
func GetDefaultSquashfsOptions() []string {
	return []string{"-b", "1024k"}
}

func GetDefaultSquashfsCompressionOptions() []string {
	return []string{"-comp", "gzip"}
}

func GetFallBackEfi(arch string) string {
	switch arch {
	case ArchArm64:
		return "bootaa64.efi"
	case ArchRiscv64:
		return "BOOTRISCV64.EFI"
	default:
		return "bootx64.efi"
	}
}

// GetSystemdBootFallBackEfi returns the name of the systemd-boot binary that a
// UKI image carries in EFI/BOOT on its ESP, for the given architecture.
//
// This is not GetFallBackEfi. That one names the file the agent itself writes
// on the GRUB path, under EFI/boot, and it spells amd64 and arm64 in lower
// case. The file named here is written by AuroraBoot's build-uki, which spells
// all three names in upper case (AuroraBoot/pkg/constants EfiFallbackNamex86,
// EfiFallbackNameArm and EfiFallbackNameRiscv64). An ESP is vfat and vfat
// lookups ignore case, so the two helpers reach the same file on every
// architecture. Keep them as two helpers anyway: they describe two different
// writers, and only this one is the name to use when reading an ESP that a UKI
// build produced.
func GetSystemdBootFallBackEfi(arch string) string {
	switch arch {
	case ArchArm64:
		return "BOOTAA64.EFI"
	case ArchRiscv64:
		return "BOOTRISCV64.EFI"
	default:
		return "BOOTX64.EFI"
	}
}

// GetGrubFonts returns the default font files for grub.
func GetGrubFonts() []string {
	return []string{"ascii.pf2", "euro.pf2", "unicode.pf2"}
}

// GetGrubModules returns the default module files for grub.
func GetGrubModules() []string {
	return []string{"loopback.mod", "squash4.mod", "xzio.mod", "gzio.mod", "regexp.mod"}
}

// GetYipConfigDirs returns all the directories where "yip" configuration might
// live. These include the directories were we store our system overlay files:
// https://github.com/kairos-io/packages/tree/main/packages/static/kairos-overlay-files/files/system/oem
func GetYipConfigDirs() []string {
	return append(GetUserConfigDirs(), "/system/oem")
}

// GetUserConfigDirs returns all the directories that might have configuration
// supplied by the user. They are in an order which allows the users to override
// baked-in configuration (e.g. in livecd, under /run/initramfs/live) with
// configuration coming from datasource (e.g. a datasource cdrom, written under /oem).
// That's why writable paths are last.
func GetUserConfigDirs() []string {
	return []string{
		"/run/initramfs/live",
		"/etc/kairos", // Default system configuration file https://github.com/kairos-io/kairos/issues/2221
		"/usr/local/cloud-config",
		"/oem",
	}
}

func BaseBootTitle(title string) string {
	if strings.HasSuffix(title, RecoveryBootSuffix) {
		return strings.TrimSuffix(title, RecoveryBootSuffix)
	} else if strings.HasSuffix(title, PassiveBootSuffix) {
		return strings.TrimSuffix(title, PassiveBootSuffix)
	} else if strings.HasSuffix(title, StateResetBootSuffix) {
		return strings.TrimSuffix(title, StateResetBootSuffix)
	}
	return title
}

func BootTitleForRole(role, title string) (string, error) {
	switch role {
	case ActiveImgName:
		return BaseBootTitle(title), nil
	case PassiveImgName:
		return BaseBootTitle(title) + PassiveBootSuffix, nil
	case RecoveryImgName:
		return BaseBootTitle(title) + RecoveryBootSuffix, nil
	case StateResetImgName:
		return BaseBootTitle(title) + StateResetBootSuffix, nil
	default:
		return "", errors.New("invalid role")
	}
}

// DiskUUID is the static UUID for main disk identification.
// SourceDirExcludes are the paths, relative to the root of a directory source,
// that are not part of the system being installed or upgraded. They are left
// out of the copy and out of the size calculation.
var SourceDirExcludes = []string{"/mnt", "/proc", "/sys", "/dev", "/tmp", "/host", "/run"}

var DiskUUID = uuid.NewV5(uuid.NamespaceURL, "KAIROS_DISK").String()
