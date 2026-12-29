package uki

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kairos-io/kairos/v4/agent/pkg/action"
	"github.com/kairos-io/kairos/v4/agent/pkg/constants"
	"github.com/kairos-io/kairos/v4/agent/pkg/elemental"
	v1 "github.com/kairos-io/kairos/v4/agent/pkg/implementations/spec"
	agentState "github.com/kairos-io/kairos/v4/agent/pkg/state"
	elementalUtils "github.com/kairos-io/kairos/v4/agent/pkg/utils"
	fsutils "github.com/kairos-io/kairos/v4/agent/pkg/utils/fs"
	"github.com/kairos-io/kairos/v4/agent/pkg/utils/partitions"
	events "github.com/kairos-io/kairos/v4/sdk/bus"
	sdkConstants "github.com/kairos-io/kairos/v4/sdk/constants"
	"github.com/kairos-io/kairos/v4/sdk/signatures"
	"github.com/kairos-io/kairos/v4/sdk/state"
	sdkConfig "github.com/kairos-io/kairos/v4/sdk/types/config"
	sdkFs "github.com/kairos-io/kairos/v4/sdk/types/fs"
	"github.com/kairos-io/kairos/v4/sdk/utils"
	"github.com/rs/zerolog"
	"github.com/twpayne/go-vfs/v5"
)

type UpgradeAction struct {
	cfg  *sdkConfig.Config
	spec *v1.UpgradeUkiSpec
	// efiDir is where the EFI partition is mounted. Empty means
	// constants.UkiEfiDir.
	efiDir string
}

func NewUpgradeAction(cfg *sdkConfig.Config, spec *v1.UpgradeUkiSpec) *UpgradeAction {
	return &UpgradeAction{cfg: cfg, spec: spec}
}

func (i *UpgradeAction) Run() (err error) {
	e := elemental.NewElemental(i.cfg)
	cleanup := utils.NewCleanStack()
	defer func() { err = cleanup.Cleanup(err) }()

	// Two upgrades would share the staging directory and the files they replace.
	release, err := lockUpgrade(upgradeLockPath)
	if err != nil {
		return err
	}
	cleanup.Push(release)

	// Run pre-install stage
	if err = elementalUtils.RunStage(i.cfg, "kairos-uki-upgrade.pre"); err != nil {
		i.cfg.Logger.Errorf("running kairos-uki-upgrade.pre stage: %s", err.Error())
	}

	if err = events.RunHookScript("/usr/bin/kairos-agent.uki.upgrade.pre.hook"); err != nil {
		i.cfg.Logger.Errorf("running kairos-uki-upgrade.pre hook script: %s", err.Error())
	}

	// REMOUNT /efi as RW (its RO by default)
	umount, err := e.MountRWPartition(i.spec.EfiPartition)
	if err != nil {
		i.cfg.Logger.Errorf("remounting efi as RW: %s", err.Error())
		return err
	}
	cleanup.Push(umount)

	// before-upgrade runs once the ESP is mounted RW and before any artifact
	// is written, which is where the GRUB path runs it too. It has to be here
	// rather than inside writeArtifacts so that a recovery or single entry
	// upgrade gets it as well.
	if err = Hook(i.cfg, constants.BeforeUpgradeHook); err != nil {
		i.cfg.Logger.Errorf("running before-upgrade hook: %s", err.Error())
		return err
	}

	if toFail, err := elementalUtils.CheckFailedUpgrade(constants.FailUpgradeFileSentinel); toFail {
		i.cfg.Logger.Errorf("aborting upgrade: %s", err)
		return err
	}

	if err = i.writeArtifacts(e, cleanup); err != nil {
		return err
	}

	if err = Hook(i.cfg, constants.AfterUpgradeHook); err != nil {
		i.cfg.Logger.Errorf("running after-upgrade hook: %s", err.Error())
		return err
	}

	i.recordState()

	// Only for the flavors that are not the active upgrade. An active upgrade
	// ends inside writeArtifacts in runFinalizeStep, and the target agent's
	// RunFinalize runs this stage and this hook script itself, so running them
	// here as well would run a user stage twice on every upgrade. Recovery and
	// single entry upgrades (both of which carry an Entry) never reach
	// finalize, so for those two this is the only place the stage runs.
	if i.spec.Entry != "" {
		if err = elementalUtils.RunStage(i.cfg, "kairos-uki-upgrade.after"); err != nil {
			i.cfg.Logger.Errorf("running kairos-uki-upgrade.after stage: %s", err.Error())
		}

		if err = events.RunHookScript("/usr/bin/kairos-agent.uki.upgrade.after.hook"); err != nil {
			i.cfg.Logger.Errorf("running kairos-uki-upgrade.after hook script: %s", err.Error())
		}
	}

	return nil
}

// persistentMountPointFn returns where the persistent partition is mounted on
// the running system, or an empty string when it is not mounted.
var persistentMountPointFn = func(cfg *sdkConfig.Config) string {
	parts, _ := partitions.GetAllPartitions(&cfg.Logger)
	persistent := v1.NewElementalPartitionsFromList(parts).Persistent
	if persistent == nil {
		persistent = partitions.GetPartitionViaDM(cfg.Fs, sdkConstants.PersistentLabel)
	}
	if persistent == nil {
		return ""
	}
	return persistent.MountPoint
}

// recordState records an active or a recovery upgrade in the state file on
// the persistent partition. A single entry upgrade replaces neither, so it is
// not recorded. A failure is only logged: the upgrade itself is done.
func (i *UpgradeAction) recordState() {
	if i.spec.Entry != "" && !i.spec.RecoveryUpgrade() {
		return
	}
	mount := persistentMountPointFn(i.cfg)
	if mount == "" {
		i.cfg.Logger.Debug("persistent partition not available, skipping kairos state file update")
		return
	}
	source := i.spec.Active.Source.String()
	var err error
	if i.spec.RecoveryUpgrade() {
		err = agentState.RecordRecoveryUpgrade(i.cfg.Fs, mount, source, time.Now)
	} else {
		err = agentState.RecordActiveUpgrade(i.cfg.Fs, mount, source, time.Now)
	}
	if err != nil {
		i.cfg.Logger.Warnf("failed to update kairos state file: %s", err)
	}
}

// writeArtifacts puts the new artifact set on the already RW mounted ESP. It
// returns to Run so the after-upgrade hook runs for every upgrade flavor,
// including the recovery and single entry ones that used to return straight
// out of Run. The kairos-uki-upgrade.after stage is not run from Run for an
// active upgrade: that flavor ends here in runFinalizeStep, and the target
// agent's RunFinalize runs the stage itself.
func (i *UpgradeAction) writeArtifacts(e *elemental.Elemental, cleanup *utils.CleanStack) error {
	var err error

	// The staging directory of an earlier, interrupted upgrade still holds
	// files. The size check that ran before this counts them as free space, so
	// every flavor removes them before it uses the partition.
	stagingDir := filepath.Join(constants.UkiEfiDir, constants.UkiUpgradeStagingDir)
	if err = i.cfg.Fs.RemoveAll(stagingDir); err != nil {
		return fmt.Errorf("removing a staging directory left by an earlier upgrade: %w", err)
	}

	// When upgrading recovery or single entries, we don't want to replace loader.conf or any other
	// files, thus we take a simpler approach and only install the new efi file
	// and the relevant conf
	if i.spec.RecoveryUpgrade() {
		i.cfg.Logger.Infof("installing entry: recovery")
		return i.installRecovery()
	}

	if i.spec.Entry != "" { // single entry upgrade
		i.cfg.Logger.Infof("installing entry: %s", i.spec.Entry)
		return i.installEntry(i.spec.Entry)
	}

	i.cfg.Logger.Infof("installing entry: active")

	// The source is unpacked next to the installed files, not over them. The
	// image carries the boot loader and loader.conf as well as the artifact set,
	// and a refused upgrade must not have replaced any of them. Whatever way this
	// function ends, the staging directory goes away: after a refusal it holds
	// the refused image, and after a promotion it is empty.
	cleanup.Push(func() error { return i.cfg.Fs.RemoveAll(stagingDir) })
	// The image extractor writes into a directory that already exists.
	if err = fsutils.MkdirAll(i.cfg.Fs, stagingDir, constants.DirPerm); err != nil {
		return fmt.Errorf("creating the staging directory: %w", err)
	}

	// We copy first and then rotate, so the sizes that matter are only known
	// once the new set is on disk. The check runs after the dump below and
	// before the rotation, in checkSpaceForUpgradeRotation.

	// Dump artifact to the staging dir
	_, err = e.DumpSource(stagingDir, i.spec.Active.Source)
	if err != nil {
		i.cfg.Logger.Errorf("dumping the source: %s", err.Error())
		return err
	}

	noroleEfi := filepath.Join(stagingDir, "EFI", "Kairos", fmt.Sprintf("%s.efi", UnassignedArtifactRole))

	// Check if the upgrade artifact contains the proper signature before copying
	err = signatures.CheckArtifactSignatureIsValid(i.cfg.Fs, noroleEfi, i.cfg.Logger)
	if err != nil {
		i.cfg.Logger.Logger.Error().Err(err).Msg("Checking signature before upgrading")
		i.cfg.Logger.Logger.Warn().Msg("Upgrade artifact signature does not match, upgrading to this source would result in an unbootable active system.\n" +
			"Check the upgrade source and confirm that its signed with a valid key, that key is in the machine DB and it has not been blacklisted.")
		return err
	}

	// Above check answers "signed by SOMETHING in DB". For an upgrade
	// that is not enough: DB commonly holds several unrelated CAs, and
	// any of them being trusted for boot does not mean any of them
	// should be trusted to swap the Kairos system in place. The bar
	// for an upgrade is stricter: the new .efi must be signed by the
	// same cert that signs the currently-booted one, so an attacker
	// with a different-but-DB-trusted key cannot substitute a
	// malicious kairos-agent (which we would then extract from the
	// .initrd and exec below). Refuse on mismatch.
	if err := requireSameSignerAsBootedFn(i.cfg, noroleEfi); err != nil {
		return err
	}

	// The image also carries the boot loader that starts the machine and any
	// other EFI binary, and they are about to replace the installed ones. The
	// firmware rejects a binary it does not trust, and a loader it rejects
	// leaves nothing to boot, recovery entry included.
	if err = checkStagedBinariesAreSigned(i.cfg, stagingDir, noroleEfi); err != nil {
		return err
	}

	// Extract the target's kairos binary + its kairos-release from the
	// staged norole.efi's .initrd, run the KAIROS_INIT_VERSION
	// downgrade gate against it, and stage the extracted binary for the
	// post-rotation handoff. Doing this BEFORE anything leaves the staging
	// directory means a refused upgrade leaves the ESP identical to
	// how we found it, which is kairos-io/kairos#4917's "abort before the first
	// write" line.
	stage, err := i.prepareFinalize(noroleEfi)
	if err != nil {
		return err
	}
	cleanup.Push(func() error { return os.RemoveAll(stage.tempDir) })

	// The rotation deletes passive and then active before it writes anything in
	// their place, so a copy that runs out of room part way leaves nothing to
	// boot. Check that both copies fit while the staged set is still on disk.
	if err = checkSpaceForUpgradeRotation(i.cfg.Fs, constants.UkiEfiDir, i.cfg.Logger); err != nil {
		i.cfg.Logger.Errorf("checking space on the EFI partition: %s", err.Error())
		return err
	}

	// Every check has passed, so the unpacked image can take its place on the
	// partition: the boot loader and loader.conf it carries, and the norole set
	// the rotation below starts from.
	if err = promoteStaged(i.cfg.Fs, stagingDir, constants.UkiEfiDir); err != nil {
		i.cfg.Logger.Errorf("moving the staged upgrade onto the EFI partition: %s", err.Error())
		return fmt.Errorf("moving the staged upgrade onto the EFI partition: %w", err)
	}

	// Rotate first
	err = overwriteArtifactSetRole(i.cfg.Fs, constants.UkiEfiDir, "active", "passive", i.cfg.Logger)
	if err != nil {
		i.cfg.Logger.Errorf("rotating active to passive: %s", err.Error())
		return fmt.Errorf("rotating active to passive: %w", err)
	}

	// Install the new artifacts as "active"
	err = overwriteArtifactSetRole(i.cfg.Fs, constants.UkiEfiDir, UnassignedArtifactRole, "active", i.cfg.Logger)
	if err != nil {
		i.cfg.Logger.Errorf("installing the new artifacts as active: %s", err.Error())
		return fmt.Errorf("installing the new artifacts as active: %w", err)
	}

	if err = removeArtifactSetWithRole(i.cfg.Fs, constants.UkiEfiDir, UnassignedArtifactRole); err != nil {
		i.cfg.Logger.Errorf("removing artifact set: %s", err.Error())
		return fmt.Errorf("removing artifact set: %w", err)
	}

	// Format-writing work (sort key, boot assessment, default boot entry,
	// loader.conf key cleanup, EFI key upgrades, kairos-uki-upgrade.after
	// stage/hook) runs from the target's own kairos-agent, which was
	// staged out of the norole.efi's .initrd above, so a change to any
	// of those file shapes ships with the image that owns them.
	return i.runFinalizeStep(stage)
}

// checkStagedBinariesAreSigned checks that every EFI binary under stagingDir,
// except the artifact that was checked already, is signed by a key in the
// machine's db.
func checkStagedBinariesAreSigned(cfg *sdkConfig.Config, stagingDir, checked string) error {
	return fsutils.WalkDirFs(cfg.Fs, stagingDir, func(path string, info os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.EqualFold(filepath.Ext(path), ".efi") || path == checked {
			return nil
		}
		if err := signatures.CheckArtifactSignatureIsValid(cfg.Fs, path, cfg.Logger); err != nil {
			rel, _ := filepath.Rel(stagingDir, path)
			return fmt.Errorf("the upgrade source carries %s, which the machine would not boot: %w", rel, err)
		}
		return nil
	})
}

// finalizeStage holds the outputs of prepareFinalize: a temp dir on the
// host holding the extracted target binary + its kairos-release, and the
// FinalizeContext the target agent will read via its --context-file flag.
type finalizeStage struct {
	tempDir        string
	extractedAgent string
	ctx            action.FinalizeContext
}

// requireSameSignerAsBootedFn enforces the signer-match rule described at
// the call site in Run. A package-level var so tests exercising the
// surrounding UKI rotation / cleanup logic can swap in a no-op instead
// of hand-building a valid signed active.efi + DB under vfs.
var requireSameSignerAsBootedFn = requireSameSignerAsBooted

// requireSameSignerAsBooted refuses the upgrade if noroleEfi's Authenticode
// signer is not the same cert that verifies the .efi the machine is
// currently booted from. Being signed by "anything in DB" is not the
// bar for an upgrade — see the block comment at the call site in Run
// and the doc on signatures.VerifyingDBCert. Called BEFORE rotation
// so a refusal leaves the ESP unchanged.
//
// The reference file is picked from the current UKI boot role rather
// than assumed to be active.efi: fallback boots from passive.efi or
// recovery.efi are a normal state that upgrades still have to work
// from, and comparing to active.efi in that case would enforce the
// stale slot's key instead of the actually running one.
func requireSameSignerAsBooted(cfg *sdkConfig.Config, noroleEfi string) error {
	role, err := currentUkiBootRole(cfg.Fs, cfg.Logger.Logger)
	if err != nil {
		return fmt.Errorf("cannot identify the current UKI boot role for the signer-match check: %w", err)
	}
	bootedEfi := filepath.Join(constants.UkiEfiDir, "EFI", "Kairos", role+".efi")

	bootedCert, err := signatures.VerifyingDBCert(cfg.Fs, bootedEfi)
	if err != nil {
		return fmt.Errorf("cannot identify the signer of the currently-booted %s: %w", bootedEfi, err)
	}
	targetCert, err := signatures.VerifyingDBCert(cfg.Fs, noroleEfi)
	if err != nil {
		return fmt.Errorf("cannot identify the signer of %s: %w", noroleEfi, err)
	}
	if !signatures.SameSigner(bootedCert, targetCert) {
		return fmt.Errorf(
			"refusing to upgrade: %s is signed by %q but the currently-booted %s is signed by %q; "+
				"an upgrade must be signed by the same key that signed the running system, "+
				"having both keys in the machine DB is not sufficient",
			noroleEfi, targetCert.Subject.String(),
			bootedEfi, bootedCert.Subject.String(),
		)
	}
	return nil
}

// currentUkiBootRole returns the UKI loader-entry name of the .efi this
// machine is currently booted from: "active", "passive" or "recovery", or the
// name of an entry added with --boot-entry. It uses kairos-sdk state.DetectBoot,
// which reads systemd-boot's LoaderEntrySelected from efivarfs, the only
// reliable source under UKI because the boot role does not appear on the kernel
// cmdline the way it does with GRUB. A boot state that is not an installed
// entry (LiveCD, AutoReset) returns an error rather than default to active, so
// a refusal is preferred over comparing against the wrong slot's key.
func currentUkiBootRole(fs sdkFs.KairosFS, logger zerolog.Logger) (string, error) {
	switch b := state.DetectBoot(logger); b {
	case state.Active:
		return "active", nil
	case state.Passive:
		return "passive", nil
	case state.Recovery:
		return "recovery", nil
	case state.Unknown:
		// Unknown is what a custom entry looks like. It is accepted only when
		// the entry has an artifact of its own on the partition.
		entry, err := state.SelectedUKIEntry(logger)
		if err != nil {
			return "", fmt.Errorf("cannot identify the selected boot entry: %w", err)
		}
		return installedEntryName(fs, constants.UkiEfiDir, entry)
	default:
		return "", fmt.Errorf("cannot pick a signer-reference .efi from boot state %q", b)
	}
}

// installedEntryName returns entry when it names an artifact on the EFI
// partition at efiDir.
func installedEntryName(fs sdkFs.KairosFS, efiDir, entry string) (string, error) {
	if entry == "" || entry != filepath.Base(entry) {
		return "", fmt.Errorf("%q is not the name of a boot entry", entry)
	}
	if _, err := fs.Stat(filepath.Join(efiDir, "EFI", "Kairos", entry+".efi")); err != nil {
		return "", fmt.Errorf("the selected boot entry %q has no artifact on the EFI partition: %w", entry, err)
	}
	return entry, nil
}

// extractFromInitrd is what prepareFinalize uses to pull files out of the
// target's .initrd. A package-level var so tests exercising the
// surrounding UKI rotation logic can swap in a no-op instead of
// hand-building a real signed .efi + initrd fixture.
var extractFromInitrd = ExtractFromInitrd

// prepareFinalize extracts the target's kairos multi-call binary and its
// /etc/kairos-release from noroleEfi's .initrd into a host temp dir, then
// runs the KAIROS_INIT_VERSION downgrade gate against the extracted
// release file. On success the returned finalizeStage carries paths the caller
// exec's after rotation. On failure the caller is responsible for
// cleaning up the norole set on the ESP; this function only cleans up
// the temp dir it created (via os.RemoveAll on the error return).
//
// Runs BEFORE rotation so a refusal leaves the ESP unchanged.
func (i *UpgradeAction) prepareFinalize(noroleEfi string) (*finalizeStage, error) {
	tempDir, err := utils.MkdirExecTemp("kairos-uki-finalize-*")
	if err != nil {
		return nil, fmt.Errorf("creating temp dir for target agent extraction: %w", err)
	}
	cleanupTempDir := func() { _ = os.RemoveAll(tempDir) }

	extractedAgent := filepath.Join(tempDir, "kairos-agent")
	extractedRelease := filepath.Join(tempDir, "kairos-release")
	found, err := extractFromInitrd(noroleEfi, map[string]string{
		"/usr/bin/kairos":           extractedAgent,
		constants.KairosReleaseFile: extractedRelease,
	})
	if err != nil {
		cleanupTempDir()
		return nil, fmt.Errorf("reading .initrd of %s: %w", noroleEfi, err)
	}
	if !containsPath(found, "/usr/bin/kairos") {
		cleanupTempDir()
		return nil, fmt.Errorf("target %s carries no /usr/bin/kairos in its .initrd; refusing upgrade (kairos-io/kairos#4917)", noroleEfi)
	}
	if !containsPath(found, constants.KairosReleaseFile) {
		cleanupTempDir()
		return nil, fmt.Errorf("target %s carries no %s in its .initrd; refusing upgrade (kairos-io/kairos#4917)", noroleEfi, constants.KairosReleaseFile)
	}
	current, err := action.ReadKairosInitVersionFromFs(i.cfg.Fs, action.CurrentKairosReleaseFile(i.cfg.Fs))
	if err != nil {
		cleanupTempDir()
		return nil, fmt.Errorf("reading current KAIROS_INIT_VERSION: %w", err)
	}
	target, err := action.ReadKairosInitVersionFromDisk(extractedRelease)
	if err != nil {
		cleanupTempDir()
		return nil, fmt.Errorf("reading target KAIROS_INIT_VERSION from extracted %s: %w", extractedRelease, err)
	}
	if err := action.RefuseIfTargetIsDowngrade(current, target); err != nil {
		cleanupTempDir()
		return nil, err
	}
	if err := os.Chmod(extractedAgent, 0o755); err != nil {
		cleanupTempDir()
		return nil, fmt.Errorf("chmod extracted target agent: %w", err)
	}

	return &finalizeStage{
		tempDir:        tempDir,
		extractedAgent: extractedAgent,
		ctx:            i.buildFinalizeContext(),
	}, nil
}

// runFinalizeStep exec's the pre-extracted target kairos-agent (see
// prepareFinalize) against the FinalizeContext written into the stage's
// temp dir. Runtime failure of the target agent is propagated, not
// retried: by this point the target has likely rewritten loader.conf
// keys / sort keys / boot assessment, and an inline retry with the
// older host code would double-write. Downgrade / capability-missing
// refusals were already handled up in prepareFinalize before rotation.
func (i *UpgradeAction) runFinalizeStep(stage *finalizeStage) error {
	ctxPath := filepath.Join(stage.tempDir, "context.json")
	// stage.tempDir came from os.MkdirTemp and the target agent reads
	// --context-file as a real path, so the context goes on the host
	// filesystem, like the extraction and the chmod that put the binary
	// beside it. cfg.Fs is the ESP's view and is not where this belongs.
	if err := action.WriteFinalizeContext(vfs.OSFS, ctxPath, stage.ctx); err != nil {
		return fmt.Errorf("writing finalize context: %w", err)
	}

	i.cfg.Logger.Infof("Handing off upgrade finalize to target kairos-agent (%s)", stage.extractedAgent)
	out, err := i.cfg.Runner.Run(stage.extractedAgent, "upgrade-finalize", "--context-file", ctxPath)
	if len(out) > 0 {
		i.cfg.Logger.Infof("upgrade-finalize output: %s", string(out))
	}
	return err
}

// buildFinalizeContext packs the fields uki.RunFinalize (and the target's
// upgrade-finalize subcommand) need out of the spec into a serializable
// FinalizeContext.
func (i *UpgradeAction) buildFinalizeContext() action.FinalizeContext {
	return action.FinalizeContext{
		Mode:            action.UpgradeModeUki,
		Arch:            i.cfg.Arch,
		RecoveryUpgrade: i.spec.RecoveryUpgrade(),
		UkiEntry:        i.spec.Entry,
		EFIPartition: &action.SerializedPartition{
			Path:            i.spec.EfiPartition.Path,
			Name:            i.spec.EfiPartition.Name,
			MountPoint:      i.spec.EfiPartition.MountPoint,
			FS:              i.spec.EfiPartition.FS,
			FilesystemLabel: i.spec.EfiPartition.FilesystemLabel,
		},
	}
}

func containsPath(paths []string, want string) bool {
	for _, p := range paths {
		if p == want {
			return true
		}
	}
	return false
}

func (i *UpgradeAction) installEntry(entry string) error {
	efiDir := i.efiDir
	if efiDir == "" {
		efiDir = constants.UkiEfiDir
	}
	targetEntryFile := filepath.Join(efiDir, "EFI", "kairos", fmt.Sprintf("%s.efi", entry))
	if _, err := i.cfg.Fs.Stat(targetEntryFile); err != nil {
		return fmt.Errorf("could not stat target efi file for entry %s: %s", entry, err)
	}

	// The dump below writes through i.cfg.Fs, so the directory it writes into
	// has to be created on the same filesystem. Reading it back with os would
	// only agree with the dump because cfg.Fs is rooted at / in production.
	tmpDir, err := fsutils.TempDir(i.cfg.Fs, "", "kairos-uki-entry-")
	if err != nil {
		i.cfg.Logger.Errorf("creating a tmp dir: %s", err.Error())
		return fmt.Errorf("creating a tmp dir: %w", err)
	}
	defer func() { _ = i.cfg.Fs.RemoveAll(tmpDir) }()

	// Dump artifact to tmp dir
	e := elemental.NewElemental(i.cfg)
	_, err = e.DumpSource(tmpDir, i.spec.Active.Source)
	if err != nil {
		i.cfg.Logger.Errorf("dumping the source to the tmp dir: %s", err.Error())
		return err
	}

	// An entry the machine can boot has to meet the same bar as an active
	// upgrade, so the artifact is checked before it replaces anything.
	stagedEfi := filepath.Join(tmpDir, "EFI", "kairos", UnassignedArtifactRole+".efi")
	if err = signatures.CheckArtifactSignatureIsValid(i.cfg.Fs, stagedEfi, i.cfg.Logger); err != nil {
		i.cfg.Logger.Errorf("checking the signature of the artifact for entry %s: %s", entry, err.Error())
		return err
	}
	if err = requireSameSignerAsBootedFn(i.cfg, stagedEfi); err != nil {
		return err
	}

	err = copyFile(i.cfg.Fs, stagedEfi, targetEntryFile)
	if err != nil {
		i.cfg.Logger.Errorf("copying efi files: %s", err.Error())
		return err
	}

	targetConfPath := filepath.Join(efiDir, "loader", "entries", fmt.Sprintf("%s.conf", entry))
	err = copyFile(
		i.cfg.Fs,
		filepath.Join(tmpDir, "loader", "entries", UnassignedArtifactRole+".conf"),
		targetConfPath)
	if err != nil {
		i.cfg.Logger.Errorf("copying conf files: %s", err.Error())
		return err
	}
	err = replaceRoleInKey(i.cfg.Fs, targetConfPath, "efi", UnassignedArtifactRole, entry, i.cfg.Logger)
	if err != nil {
		// Maybe a newer system where we use the "uki" key instead of "efi"
		if err := replaceRoleInKey(i.cfg.Fs, targetConfPath, "uki", UnassignedArtifactRole, entry, i.cfg.Logger); err != nil {
			i.cfg.Logger.Errorf("replacing role in in key %s: %s", "uki", err.Error())
			return err
		}
	}

	return nil
}

// installRecovery replaces the "recovery" role efi and conf files with
// the UnassignedArtifactRole efi and loader files from dir
func (i *UpgradeAction) installRecovery() error {
	if err := i.installEntry("recovery"); err != nil {
		return err
	}

	efiDir := i.efiDir
	if efiDir == "" {
		efiDir = constants.UkiEfiDir
	}
	targetConfPath := filepath.Join(efiDir, "loader", "entries", "recovery.conf")
	err := replaceConfTitle(i.cfg.Fs, targetConfPath, "recovery")
	if err != nil {
		i.cfg.Logger.Errorf("replacing conf title: %s", err.Error())
		return err
	}

	return nil
}
