package hook

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/kairos-io/kairos/v4/agent/pkg/constants"
	installer "github.com/kairos-io/kairos/v4/agent/pkg/extensions"
	v1 "github.com/kairos-io/kairos/v4/agent/pkg/implementations/spec"
	internalutils "github.com/kairos-io/kairos/v4/agent/pkg/utils"
	fsutils "github.com/kairos-io/kairos/v4/agent/pkg/utils/fs"
	"github.com/kairos-io/kairos/v4/sdk/machine"
	sdkConfig "github.com/kairos-io/kairos/v4/sdk/types/config"
	extensiontypes "github.com/kairos-io/kairos/v4/sdk/types/extensions"
	sdkSpec "github.com/kairos-io/kairos/v4/sdk/types/spec"
	"github.com/kairos-io/kairos/v4/sdk/utils"
	"github.com/mudler/yip/pkg/schema"
)

// PersistentExtensionsDir is where the extensions of the installed system are
// staged from the live media.
//
// On a running node extensions live in /var/lib/kairos/extensions, which
// immucore bind mounts from the persistent partition. The bind source is
// derived from the path by replacing the separators and appending `.bind`, so
// while installing, with the persistent partition mounted at /usr/local, the
// same directory is reachable here. immucore's first-boot sync into the bind
// directory is an `rsync -aquAX` with no --delete, so what we stage survives it.
const PersistentExtensionsDir = constants.UsrLocalPath + "/.state/var-lib-kairos.bind/extensions"

// InvalidDeclarationError marks a declaration the agent could not read at
// all, as opposed to an extension it read and then failed to fetch or stage.
//
// The two are different failures and the install treats them differently. A
// fetch can fail because a registry is briefly down, which is the transient
// case fail_on_bundles_errors exists to let an operator tolerate. A
// declaration that does not parse will never resolve itself, and the agent
// cannot know what was meant, so tolerating it installs a node that is
// silently missing everything that was asked for. That is the failure mode
// this path exists to close, so it fails the install whatever
// fail_on_bundles_errors says.
type InvalidDeclarationError struct {
	Err error
}

func (e *InvalidDeclarationError) Error() string {
	return fmt.Sprintf("invalid extension declaration: %s", e.Err)
}

func (e *InvalidDeclarationError) Unwrap() error { return e.Err }

// IsInvalidDeclaration reports whether err came from a declaration the agent
// could not read. The hooks that tolerate extension failures under
// fail_on_bundles_errors call it to not tolerate this one.
func IsInvalidDeclaration(err error) bool {
	var invalid *InvalidDeclarationError
	return errors.As(err, &invalid)
}

// DeclaredExtensions resolves which extensions this install was asked for,
// from the cloud config when it names any and from the kernel command line
// otherwise.
//
// The cloud config wins. An operator who wrote `install.extensions` named a
// source deliberately, and the command line is filled in by whatever built the
// boot: letting the build override the operator would make a baked-in default
// silently beat an explicit choice. It is all-or-nothing rather than a merge,
// because the two are alternative answers to the same question and a union
// would install a set neither side asked for.
//
// The command line route exists for netboot, where there is no cloud config to
// carry the declaration and no live media to sweep. See
// kairos-io/kairos#5040.
//
// An unparseable value is an InvalidDeclarationError rather than a skip: an
// extension that was asked for and silently not installed is the failure mode
// this whole path exists to close.
func DeclaredExtensions(c sdkConfig.Config) (extensiontypes.Extensions, error) {
	if c.Install != nil && len(c.Install.Extensions) > 0 {
		return c.Install.Extensions, nil
	}

	if c.Fs == nil {
		return nil, nil
	}
	cmdline, err := c.Fs.ReadFile("/proc/cmdline")
	if err != nil {
		// No /proc/cmdline is normal off a booted system, in a test and in a
		// container. It means nothing was declared there, not that the
		// install should fail.
		c.Logger.Logger.Debug().Err(err).Msg("Could not read the kernel command line, no extensions declared there")
		return nil, nil
	}

	declared, err := extensiontypes.ParseCmdline(string(cmdline))
	if err != nil {
		return nil, &InvalidDeclarationError{Err: err}
	}
	if len(declared) > 0 {
		c.Logger.Logger.Info().Int("extensions", len(declared)).
			Str("key", extensiontypes.CmdlineKey).
			Msg("Extensions declared on the kernel command line")
	}
	return declared, nil
}

// permissiveImagePolicy is a systemd image policy that accepts an extension
// however it is protected, including not at all. It spells out every flag
// rather than using systemd's `open` alias so a typo fails at review instead
// of at boot: it is the same set (see systemd.image-policy(7)).
const permissiveImagePolicy = "root=verity+signed+encrypted+unprotected+absent:usr=verity+signed+encrypted+unprotected+absent"

// ExtensionsPostInstall installs the extensions declared under
// install.extensions, plus the ones shipped on the live media, onto the system
// being installed.
//
// It writes the non-UKI layout, so only the GRUB install runs it. Under UKI
// extensions live in the EFI partition instead, and SysExtPostInstall writes
// them there from FinishUKIInstall.
type ExtensionsPostInstall struct{}

func (ExtensionsPostInstall) Run(c sdkConfig.Config, _ sdkSpec.Spec) error {
	declared, err := DeclaredExtensions(c)
	if err != nil {
		return err
	}
	// Read the media before mounting anything, so that an install with
	// nothing to do still touches no partition.
	onMedia, err := LiveMediaExtensions(c)
	if err != nil {
		return fmt.Errorf("looking for extensions on the live media: %w", err)
	}
	if len(declared) == 0 && len(onMedia) == 0 {
		return nil
	}
	c.Logger.Logger.Info().Int("declared", len(declared)).Int("on_media", len(onMedia)).Msg("Running ExtensionsPostInstall hook")

	if err := installOnPersistent(c, declared, true); err != nil {
		return err
	}

	c.Logger.Logger.Info().Msg("Finish ExtensionsPostInstall hook")
	return nil
}

// ExtensionsPostReset installs the extensions declared under
// install.extensions again after a reset formatted the persistent partition,
// which is where ExtensionsPostInstall put them.
//
// Only the GRUB reset runs it: under UKI the extensions live in the EFI
// partition, which a reset does not format. There is no live media on a
// reset, so only the declared extensions are installed.
//
// A failure is logged and the reset still succeeds, the same contract the
// install follows, unless fail_on_bundles_errors is set or the declaration
// could not be read at all.
type ExtensionsPostReset struct{}

func (ExtensionsPostReset) Run(c sdkConfig.Config, spec sdkSpec.Spec) error {
	reset, ok := spec.(*v1.ResetSpec)
	if !ok || reset == nil || !reset.FormatPersistent || internalutils.IsUki() {
		return nil
	}

	err := installDeclaredAfterReset(c)
	if err != nil {
		c.Logger.Logger.Warn().Err(err).Msg("could not install the declared extensions after the reset")
		if c.FailOnBundleErrors || IsInvalidDeclaration(err) {
			return err
		}
	}
	return nil
}

func installDeclaredAfterReset(c sdkConfig.Config) error {
	declared, err := DeclaredExtensions(c)
	if err != nil {
		return err
	}
	if len(declared) == 0 {
		return nil
	}
	c.Logger.Logger.Info().Int("declared", len(declared)).Msg("Running ExtensionsPostReset hook")

	// The reset may have just encrypted and unlocked persistent again, so
	// let udev settle on the mapper before resolving the label.
	_, _ = utils.SH("udevadm trigger --type=all || udevadm trigger")

	if err := installOnPersistent(c, declared, false); err != nil {
		return err
	}

	c.Logger.Logger.Info().Msg("Finish ExtensionsPostReset hook")
	return nil
}

// installOnPersistent mounts the persistent partition at /usr/local, installs
// declared into PersistentExtensionsDir, optionally stages the extensions on
// the live media next to them, and enables everything for boot.
func installOnPersistent(c sdkConfig.Config, declared extensiontypes.Extensions, stageLiveMedia bool) error {
	// An earlier hook may have left these mounted; start from a known state.
	_ = machine.Umount(constants.PersistentDir) //nolint:errcheck

	if err := machine.Mount(constants.PersistentLabel, constants.UsrLocalPath); err != nil {
		return fmt.Errorf("mounting the persistent partition to install extensions: %w", err)
	}
	defer func() {
		if err := machine.Umount(constants.UsrLocalPath); err != nil {
			c.Logger.Errorf("could not unmount persistent partition: %s", err)
		}
	}()

	if err := fsutils.MkdirAll(c.Fs, PersistentExtensionsDir, 0755); err != nil {
		return fmt.Errorf("creating %s: %w", PersistentExtensionsDir, err)
	}
	installed, err := installer.InstallDeclared(&c, declared, PersistentExtensionsDir)
	if err != nil {
		return err
	}
	if stageLiveMedia {
		staged, err := StageLiveMediaExtensions(c, installed, PersistentExtensionsDir)
		if err != nil {
			return fmt.Errorf("staging the extensions on the live media: %w", err)
		}
		installed = append(installed, staged...)
	}
	return EnableExtensionsForBoot(c, PersistentExtensionsDir, installed)
}

// BootStatesEnabledOnInstall are the boot states an extension declared under
// install.extensions is enabled for. It is active and passive, and not
// recovery, so that it matches the UKI layout, where SysExtPostInstall writes
// into active.efi.extra.d and passive.efi.extra.d and nowhere else.
var BootStatesEnabledOnInstall = []string{constants.BootActive, constants.BootPassive}

// EnableExtensionsForBoot enables the named extensions of dir by linking each
// one into the per boot state sub-directory that immucore reads.
//
// Staging the image is not enough on its own. immucore looks only at
// <dir>/<boot state> when it populates /run/extensions, so an extension that
// is only in dir is never merged, systemd-sysext.service does not even start
// (all four of its ConditionDirectoryNotEmpty= fail) and the node boots
// without it. This is the step `kairos-agent sysext enable` performs on a
// running node, done here for what the install declared.
//
// The links are relative because the directory is written through the
// persistent partition mounted at /usr/local and read back at
// /var/lib/kairos/extensions. A relative link resolves under both.
func EnableExtensionsForBoot(c sdkConfig.Config, dir string, names []string) error {
	var images []string
	for _, name := range names {
		if filepath.Ext(name) != ".raw" {
			// immucore links only .raw entries, so anything else would be
			// a link nothing ever follows.
			c.Logger.Logger.Warn().Str("extension", name).Msg("Not enabling an extension that is not a .raw image")
			continue
		}
		images = append(images, name)
	}
	if len(images) == 0 {
		return nil
	}

	for _, bootState := range BootStatesEnabledOnInstall {
		stateDir := filepath.Join(dir, bootState)
		if err := fsutils.MkdirAll(c.Fs, stateDir, 0755); err != nil {
			return fmt.Errorf("creating %s: %w", stateDir, err)
		}
		for _, name := range images {
			link := filepath.Join(stateDir, name)
			// A re-run of the installer must not trip over the link it
			// left behind, and the image it points at may have changed.
			if err := c.Fs.Remove(link); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("replacing %s: %w", link, err)
			}
			if err := c.Fs.Symlink(filepath.Join("..", name), link); err != nil {
				return fmt.Errorf("enabling %s for %s: %w", name, bootState, err)
			}
			c.Logger.Logger.Info().Str("extension", name).Str("boot_state", bootState).Msg("Enabled extension")
		}
	}
	return nil
}

// installDeclaredExtensionsToEFI stages the declared extensions into the UKI
// extension directories. It is called by SysExtPostInstall, with the EFI
// partition already mounted and both directories already created.
//
// The download goes to a temporary directory first: the same image has to end
// up in both the active and the passive directory, and pulling it twice would
// double the transfer for no gain.
func installDeclaredExtensionsToEFI(c sdkConfig.Config, targets ...string) ([]string, error) {
	declared, err := DeclaredExtensions(c)
	if err != nil {
		return nil, err
	}
	if len(declared) == 0 {
		return nil, nil
	}
	c.Logger.Logger.Info().Int("extensions", len(declared)).Msg("Installing declared extensions into the EFI partition")

	staging, err := fsutils.TempDir(c.Fs, "", "kairos-extensions-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = c.Fs.RemoveAll(staging) }()

	installed, err := installer.InstallDeclared(&c, declared, staging)
	if err != nil {
		return nil, err
	}

	for _, name := range installed {
		for _, target := range targets {
			if err := fsutils.Copy(c.Fs, filepath.Join(staging, name), filepath.Join(target, name)); err != nil {
				return installed, fmt.Errorf("copying extension %s to %s: %w", name, target, err)
			}
			c.Logger.Debugf("copied %s to %s", name, target)
		}
	}
	return installed, nil
}

// ExtensionSignaturePolicy relaxes the systemd image policy when
// `extensions.ignore_signatures` is set.
//
// systemd refuses an extension that does not satisfy the policy on the
// systemd-sysext and systemd-confext units, which kairos-init sets to require
// a signature under Trusted Boot and dm-verity otherwise. Extensions published
// to a catalog are not signed, so on such a node they are downloaded, enabled
// and then silently not merged. This is the opt-out, written as a cloud config
// to /oem so that it also survives an upgrade, the same way SSHHardening does.
//
// The drop-in is named to sort after kairos-init's own (`kairos.conf`,
// `kairos-uki.conf`), because the last drop-in to set ExecStart is the one
// that counts.
type ExtensionSignaturePolicy struct{}

func (ExtensionSignaturePolicy) Run(c sdkConfig.Config, _ sdkSpec.Spec) error {
	if !c.Extensions.IgnoreSignatures {
		return nil
	}
	c.Logger.Logger.Warn().Msg("extensions.ignore_signatures is set: extensions will be merged without a signature systemd can verify")

	if err := machine.Mount("COS_OEM", constants.OEMPath); err != nil {
		return err
	}
	defer func() {
		_ = machine.Umount(constants.OEMPath)
	}()

	return saveCloudConfig(c.Fs, "extensions_ignore_signatures", IgnoreSignaturesCloudConfig())
}

// IgnoreSignaturesCloudConfig is the cloud config ExtensionSignaturePolicy
// writes. It is exported so a test can read what gets installed without
// mounting anything.
func IgnoreSignaturesCloudConfig() schema.YipConfig {
	var files []schema.File
	for _, command := range []string{"systemd-sysext", "systemd-confext"} {
		files = append(files, schema.File{
			Path:        fmt.Sprintf("/etc/systemd/system/%s.service.d/zz-kairos-ignore-signatures.conf", command),
			Permissions: 0o644,
			Owner:       0,
			Group:       0,
			Content: fmt.Sprintf(`# Managed by kairos-agent (extensions.ignore_signatures: true).
# Accepts an extension however it is protected, including not at all.
[Service]
ExecStart=
ExecStart=%[1]s refresh --image-policy="%[2]s"
ExecReload=
ExecReload=%[1]s refresh --image-policy="%[2]s"
`, command, permissiveImagePolicy),
		})
	}

	return schema.YipConfig{
		Stages: map[string][]schema.Stage{
			"boot": {
				{
					Name:  "Ignore extension signatures",
					Files: files,
					Commands: []string{
						// The units have already started with the strict
						// policy by the time the boot stage runs, so pick the
						// drop-in up and merge again rather than waiting for
						// the next boot.
						"systemctl daemon-reload",
						"systemctl restart systemd-sysext systemd-confext || true",
					},
				},
			},
		},
	}
}

// LiveExtensionSuffix is the file name suffix that marks an extension image
// shipped on the live media. It is the same suffix the sysext tooling and the
// catalog use, so an image published to a catalog can be dropped on an ISO
// unchanged.
const LiveExtensionSuffix = ".sysext.raw"

// LiveMediaExtensions lists the extension images shipped on the live media.
//
// AuroraBoot lands an `iso.overlay_iso` tree at the ISO root, and the ISO root
// is mounted at constants.LiveDir while the installer runs, on both the GRUB
// and the UKI flow. So dropping a `<name>.sysext.raw` next to the ISO's
// config.yaml is how an artifact ships an extension with no network at install
// time.
//
// A missing directory is not an error: an install that did not boot from
// removable media has no live directory at all.
func LiveMediaExtensions(c sdkConfig.Config) ([]string, error) {
	if _, err := c.Fs.Stat(constants.LiveDir); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var found []string
	err := fsutils.WalkDirFs(c.Fs, constants.LiveDir, func(path string, info fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		if strings.HasSuffix(info.Name(), LiveExtensionSuffix) {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return found, nil
}

// StageLiveMediaExtensions copies every extension image found on the live
// media into each of targets, and returns the file names it copied.
//
// A name already in skip is left alone: the config declared it, so it has been
// installed already and re-copying it would only risk replacing a resolved
// image with whatever happens to sit on the media under the same name.
//
// Each target directory has to exist. A copy that fails is reported and the
// sweep moves on, unless FailOnBundleErrors is set, which is the same contract
// the rest of the post-install hooks follow.
func StageLiveMediaExtensions(c sdkConfig.Config, skip []string, targets ...string) ([]string, error) {
	paths, err := LiveMediaExtensions(c)
	if err != nil {
		return nil, err
	}

	skipped := map[string]bool{}
	for _, name := range skip {
		skipped[name] = true
	}

	var staged []string
	for _, path := range paths {
		name := filepath.Base(path)
		if skipped[name] {
			c.Logger.Logger.Debug().Str("extension", name).Msg("Not staging a live media extension the config already declared")
			continue
		}

		copied := true
		for _, target := range targets {
			dst := filepath.Join(target, name)
			if err := fsutils.Copy(c.Fs, path, dst); err != nil {
				c.Logger.Errorf("failed to copy %s to %s: %s", path, target, err)
				if c.FailOnBundleErrors {
					return staged, err
				}
				copied = false
				break
			}
			c.Logger.Debugf("copied %s to %s", path, target)
		}
		if copied {
			staged = append(staged, name)
		}
	}
	return staged, nil
}
