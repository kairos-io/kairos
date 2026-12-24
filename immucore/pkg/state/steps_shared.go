package state

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hashicorp/go-multierror"
	cnst "github.com/kairos-io/kairos/v4/immucore/internal/constants"
	internalUtils "github.com/kairos-io/kairos/v4/immucore/internal/utils"
	"github.com/kairos-io/kairos/v4/immucore/pkg/op"
	"github.com/kairos-io/kairos/v4/immucore/pkg/schema"
	sdkConstants "github.com/kairos-io/kairos/v4/sdk/constants"
	"github.com/kairos-io/kairos/v4/sdk/kcrypt"
	"github.com/kairos-io/kairos/v4/sdk/kcrypt/lookup"
	"github.com/kairos-io/kairos/v4/sdk/state"
	"github.com/spectrocloud-labs/herd"
)

// Shared steps for all the workflows

// WriteSentinelDagStep sets the sentinel file to identify the boot mode.
// This is used by several things to know in which state they are, for example cloud configs.
func (s *State) WriteSentinelDagStep(g *herd.Graph, deps ...string) error {
	return g.Add(cnst.OpSentinel,
		herd.WithDeps(deps...),
		TimedCallback(cnst.OpSentinel, func(_ context.Context) error {
			var sentinel string

			internalUtils.KLog.Logger.Debug().Msg("Will now create /run/cos if not exists")
			err := internalUtils.CreateIfNotExists(sdkConstants.SentinelDir)
			if err != nil {
				internalUtils.KLog.Logger.Err(err).Msg("failed to create /run/cos")
				return err
			}

			internalUtils.KLog.Logger.Debug().Msg("Will now create the runtime object")
			runtime, err := state.NewRuntimeWithLogger(internalUtils.KLog.Logger)
			if err != nil {
				return err
			}
			internalUtils.KLog.Logger.Debug().Msg("Bootstate: " + string(runtime.BootState))

			switch runtime.BootState {
			case state.Active:
				sentinel = "active_mode"
			case state.Passive:
				sentinel = "passive_mode"
			case state.Recovery:
				sentinel = "recovery_mode"
			case state.AutoReset:
				sentinel = "autoreset_mode"
			case state.LiveCD:
				sentinel = "live_mode"
			case state.MicroVM:
				sentinel = cnst.MicroVMSentinelName
			case state.Unknown:
				sentinel = string(state.Unknown)
			default:
				sentinel = string(state.Unknown)
			}

			internalUtils.KLog.Logger.Debug().Str("BootState", string(runtime.BootState)).Msg("The BootState was")

			internalUtils.KLog.Logger.Info().Str("to", sentinel).Msg("Setting sentinel file")
			err = os.WriteFile(filepath.Join(sdkConstants.SentinelDir, sentinel), []byte("1"), os.ModePerm)
			if err != nil {
				return err
			}

			// In-RAM boots also get an additive sentinel so tooling can tell
			// them apart from a regular Active install. The BootState sentinel
			// above is already active_mode (kairos-sdk forces BootState=Active
			// when kairos.ram is present) so existing gates keep firing.
			//
			// A microvm boot gets neither this one nor the uki one below,
			// whatever else is on the command line: it has one sentinel.
			microVM := runtime.BootState == state.MicroVM
			if s.InRAM && !microVM {
				internalUtils.KLog.Logger.Info().Str("to", cnst.InRAMSentinelName).Msg("Setting in-RAM sentinel file")
				if err = os.WriteFile(filepath.Join(sdkConstants.SentinelDir, cnst.InRAMSentinelName), []byte("1"), os.ModePerm); err != nil {
					return err
				}
			}

			// Write-protected media gets its own additive sentinel, for the same
			// reason as the in-RAM one: the BootState sentinel above is still
			// active_mode, so existing gates keep firing, and a stage that must
			// not touch the disk has something to gate on. The shipped
			// 00_rootfs.yaml uses it to skip growing the persistent partition,
			// which otherwise opens the whole disk O_RDWR on every boot.
			if s.WriteProtected {
				internalUtils.KLog.Logger.Info().Str("to", cnst.WriteProtectedSentinelName).Msg("Setting read-only media sentinel file")
				if err = os.WriteFile(filepath.Join(sdkConstants.SentinelDir, cnst.WriteProtectedSentinelName), []byte("1"), os.ModePerm); err != nil {
					return err
				}
			}

			// Let's add a uki sentinel as well! In-RAM UKI boots come from
			// removable/network media but must behave like an installed
			// Active system, so they get uki_boot_mode, never
			// uki_install_mode (which would fire the installer stages).
			ukiInstallMedium := false
			cmdline, err := os.ReadFile(internalUtils.GetHostProcCmdline())
			if err != nil {
				return fmt.Errorf("reading kernel cmdline: %w", err)
			}
			if !microVM && strings.Contains(string(cmdline), "rd.immucore.uki") {
				bootedFromInstall := state.EfiBootFromInstall(internalUtils.KLog.Logger)
				ukiSentinel := internalUtils.UkiSentinel(bootedFromInstall, s.InRAM)
				internalUtils.KLog.Logger.Info().Str("to", ukiSentinel).Msg("Setting sentinel file")
				if err := os.WriteFile(filepath.Join(sdkConstants.SentinelDir, ukiSentinel), []byte("1"), os.ModePerm); err != nil {
					return err
				}
				ukiInstallMedium = internalUtils.UkiInstallMedium(bootedFromInstall, s.InRAM)
			}

			// Translate this boot's install intent into sentinels too, so that
			// the installer cloud-config gates on a file on every medium
			// rather than grepping /proc/cmdline on the GRUB path and reading
			// a file on Trusted Boot. See kairos-io/kairos#5459.
			for _, sentinel := range state.InstallIntentSentinels(
				string(cmdline), ukiInstallMedium, runtime.BootState == state.LiveCD) {
				internalUtils.KLog.Logger.Info().Str("to", sentinel).Msg("Setting install intent sentinel file")
				if err := os.WriteFile(filepath.Join("/run/cos/", sentinel), []byte("1"), os.ModePerm); err != nil {
					return err
				}
			}

			return nil
		}))
}

// RootfsStageDagStep will add the rootfs stage.
func (s *State) RootfsStageDagStep(g *herd.Graph, opts ...herd.OpOption) error {
	return g.Add(cnst.OpRootfsHook, append(opts, TimedCallback(cnst.OpRootfsHook, s.RunStageOp("rootfs")))...)
}

// InitramfsStageDagStep will add the rootfs stage.
func (s *State) InitramfsStageDagStep(g *herd.Graph, opts ...herd.OpOption) error {
	return g.Add(cnst.OpInitramfsHook, append(opts, TimedCallback(cnst.OpInitramfsHook, s.RunStageOp("initramfs")))...)
}

// RunStageOp runs elemental run-stage stage. If its rootfs its special as it needs som symlinks
// If its uki we don't symlink as we already have everything in the sysroot.
func (s *State) RunStageOp(stage string) func(context.Context) error {
	return func(_ context.Context) error {
		switch stage {
		case "rootfs":
			if !internalUtils.RootIsFinal() {
				if _, err := os.Stat("/system"); os.IsNotExist(err) {
					err = os.Symlink("/sysroot/system", "/system")
					if err != nil {
						internalUtils.KLog.Logger.Err(err).Msg("creating symlink")
					}
				}
				if _, err := os.Stat("/oem"); os.IsNotExist(err) {
					err = os.Symlink("/sysroot/oem", "/oem")
					if err != nil {
						internalUtils.KLog.Logger.Err(err).Msg("creating symlink")
					}
				}
			}

			internalUtils.KLog.Logger.Info().Msg("Running rootfs stage")
			_ = internalUtils.RunStage("rootfs")
			return nil
		case "initramfs":
			// Not sure if it will work under UKI where the s.Rootdir is the current root already
			internalUtils.KLog.Logger.Info().Msg("Running initramfs stage")
			if internalUtils.RootIsFinal() {
				_ = internalUtils.RunStage("initramfs")
				return nil
			} else {
				chroot := internalUtils.NewChroot(s.Rootdir)
				return chroot.RunCallback(func() error {
					_ = internalUtils.RunStage("initramfs")
					return nil
				})
			}

		default:
			return errors.New("no stage that we know off")
		}
	}
}

// LoadEnvLayoutDagStep will add the stage to load from cos-layout.env and fill the proper CustomMounts, OverlayDirs and BindMounts.
func (s *State) LoadEnvLayoutDagStep(g *herd.Graph, opts ...herd.OpOption) error {
	return g.Add(cnst.OpLoadConfig,
		append(opts, herd.WithDeps(cnst.OpRootfsHook),
			TimedCallback(cnst.OpLoadConfig, func(_ context.Context) error {
				if s.CustomMounts == nil {
					s.CustomMounts = map[string]string{}
				}

				env, err := internalUtils.ReadEnv("/run/cos/cos-layout.env")
				if err != nil {
					internalUtils.KLog.Logger.Err(err).Msg("Reading env")
					return err
				}
				// populate from env here
				s.OverlayDirs = internalUtils.CleanupSlice(strings.Split(env["RW_PATHS"], " "))
				// Append default RW_Paths if list is empty, otherwise we won't boot properly
				if len(s.OverlayDirs) == 0 {
					s.OverlayDirs = cnst.DefaultRWPaths()
				}

				// Remove any duplicates
				s.OverlayDirs = internalUtils.UniqueSlice(internalUtils.CleanupSlice(s.OverlayDirs))

				s.BindMounts = strings.Split(env["PERSISTENT_STATE_PATHS"], " ")
				// Add custom bind mounts
				s.BindMounts = append(s.BindMounts, strings.Split(env["CUSTOM_BIND_MOUNTS"], " ")...)

				// Same but with distro specific ones
				specificEnv, err := internalUtils.ReadEnv("/run/cos/extra-layout.env")
				if err != nil && os.IsNotExist(err) {
					// Just log the error, we don't care if it does not exist
					internalUtils.KLog.Logger.Debug().Msg("No extra env from /run/cos/extra-layout.env")
				} else {
					// If the specific env has PERSISTENT_STATE_PATHS, we append it to the BindMounts
					internalUtils.KLog.Logger.Debug().Str("specific_env", specificEnv["PERSISTENT_STATE_PATHS"]).Msg("Reading specific env for persistent state paths")
					s.BindMounts = append(s.BindMounts, internalUtils.CleanupSlice(strings.Split(specificEnv["PERSISTENT_STATE_PATHS"], " "))...)
				}

				// The audit trail has to be on the persistent partition on
				// every install, not only on the ones whose cloud-config
				// happens to name it, so the path is always on the list. An
				// installation that also lists it is deduplicated below.
				//
				// Being an ordinary entry of the list mounts it in the
				// initramfs, before switch_root, so it is in place before any
				// service in the booted system starts. What the dedicated step
				// this replaced added on top is gone: there is no
				// Requires=/After= on a mount unit any more, so a bind that
				// fails appends no fstab entry and the booted system has no
				// mount at all. auditd then writes to the ephemeral directory
				// with nothing but immucore's bind error in the boot log to say
				// so.
				s.BindMounts = append(s.BindMounts, cnst.AuditLogPath)

				// Remove any duplicates
				s.BindMounts = internalUtils.UniqueSlice(internalUtils.CleanupSlice(s.BindMounts))

				// Load Overlay config
				overlayConfig := env["OVERLAY"]
				if overlayConfig != "" {
					s.OverlayBase = overlayConfig
				}

				s.StateDir = env["PERSISTENT_STATE_TARGET"]
				if s.StateDir == "" {
					s.StateDir = cnst.PersistentStateTarget
				}

				s.CowBase = internalUtils.CowSpec(env["WRITE_PROTECTED_COW"])
				if s.CowBase == "" {
					s.CowBase = internalUtils.GetCowBase(s.OverlayBase)
				}

				// Parse custom mounts also from cmdline (rd.cos.mount=)
				// Parse custom mounts also from cmdline (rd.immucore.mount=)
				// Parse custom mounts also from env file (VOLUMES)
				for _, v := range append(append(internalUtils.ReadCMDLineArg("rd.cos.mount="), internalUtils.ReadCMDLineArg("rd.immucore.mount=")...), strings.Split(env["VOLUMES"], " ")...) {
					if v == "" {
						continue
					}
					disk, path, err := parseCustomMount(v)
					if err != nil {
						internalUtils.KLog.Logger.Error().Err(err).Msg("Skipping custom mount")
						continue
					}
					s.CustomMounts[disk] = path
				}

				return nil
			}))...)
}

// parseCustomMount splits a VOLUMES, rd.immucore.mount= or rd.cos.mount= entry
// into the device and its mountpoint. It splits on the last colon, so a device
// path that carries a colon, like /dev/disk/by-path/pci-0000:00:1f.2-ata-1-part5,
// keeps it. LABEL:<label>:<mountpoint> is refused rather than mounted from a
// literal "LABEL:<label>" source: a device is written LABEL=<label> or UUID=<uuid>.
func parseCustomMount(entry string) (string, string, error) {
	for _, key := range []string{"LABEL", "UUID"} {
		if strings.HasPrefix(entry, key+":") {
			return "", "", fmt.Errorf("invalid custom mount %q: a device is written %s=<value>:<mountpoint>", entry, key)
		}
	}
	resolved := internalUtils.ParseMount(entry)
	i := strings.LastIndex(resolved, ":")
	if i <= 0 || !strings.HasPrefix(resolved[i+1:], "/") {
		return "", "", fmt.Errorf("invalid custom mount %q: want <device>:<absolute mountpoint>", entry)
	}
	return resolved[:i], resolved[i+1:], nil
}

// MountOemDagStep will add mounting COS_OEM partition under s.Rootdir + /oem .
func (s *State) MountOemDagStep(g *herd.Graph, opts ...herd.OpOption) error {
	return g.Add(cnst.OpMountOEM,
		append(opts,
			TimedCallback(cnst.OpMountOEM, func(ctx context.Context) error {
				runtime, _ := state.NewRuntimeWithLogger(internalUtils.KLog.Logger)
				if runtime.BootState == state.LiveCD {
					internalUtils.KLog.Logger.Debug().Msg("Livecd mode detected, won't mount OEM")
					return nil
				}
				oemLabel := internalUtils.GetOemLabel()
				if oemLabel == "" {
					internalUtils.KLog.Logger.Debug().Msg("OEM label from cmdline empty, won't mount OEM")
					return nil
				}
				// Resolve to a concrete device path so mount(2) and fstab
				// bypass /dev/disk/by-label. See kairos-io/kairos#4403.
				source, err := resolveMountSource(oemLabel)
				if err != nil {
					internalUtils.KLog.Logger.Err(err).Str("label", oemLabel).
						Msg("Could not resolve OEM label to a device")
					return err
				}
				operation := func(_ context.Context) error {
					fstab, err := op.MountOPWithFstabFn(
						source,
						s.path("/oem"),
						internalUtils.DiskFSType(source),
						s.oemMountOptions, time.Duration(internalUtils.GetOemTimeout())*time.Second)
					for _, f := range fstab {
						s.appendFstab(f)
					}
					return err
				}
				return operation(ctx)
			}))...)
}

// resolveMountSource maps a filesystem label to the concrete device path we
// want mount(2) and fstab to reference. On pre-fix installs the outer LUKS
// container shares the label with its inner ext4, so /dev/disk/by-label/<X>
// resolves ambiguously under udev. See kairos-io/kairos#4403. Using the
// mapper path (for encrypted setups) or the plain partition path (for
// unencrypted ones) sidesteps the race entirely. Failures are returned to
// the caller: falling back to the by-label form would silently reintroduce
// the race for the same partition that ghw just failed to enumerate.
func resolveMountSource(label string) (string, error) {
	dev, err := lookup.MountSourceForLabel(label)
	if err != nil {
		return "", fmt.Errorf("resolving mount source for label %q: %w", label, err)
	}
	if dev == "" {
		return "", fmt.Errorf("resolving mount source for label %q: empty result", label)
	}
	internalUtils.KLog.Logger.Debug().Str("label", label).Str("resolved", dev).
		Msg("Resolved label to concrete device path")
	return dev, nil
}

// labelFromByLabelPath returns the label component of a /dev/disk/by-label/<X>
// path, or the empty string if the input is any other shape. Used to unwrap
// the label form ParseMount produced in cos-layout.env parsing.
func labelFromByLabelPath(p string) string {
	const prefix = "/dev/disk/by-label/"
	if strings.HasPrefix(p, prefix) {
		return strings.TrimPrefix(p, prefix)
	}
	return ""
}

// MountBaseOverlayDagStep will add mounting /run/overlay as an overlay dir
// Requires the config-load step because some parameters can come from there.
func (s *State) MountBaseOverlayDagStep(g *herd.Graph, opts ...herd.OpOption) error {
	return g.Add(cnst.OpMountBaseOverlay,
		append(opts, herd.WithDeps(cnst.OpLoadConfig),
			TimedCallback(cnst.OpMountBaseOverlay,
				func(_ context.Context) error {
					operation, err := op.BaseOverlay(schema.Overlay{
						Base:        cnst.OverlayBaseDir,
						BackingBase: s.OverlayBase,
					})
					if err != nil {
						return err
					}
					err2 := operation.Run()
					// No error, add fstab
					if err2 == nil {
						s.appendFstab(&operation.FstabEntry)
						return nil
					}
					// Error but its already mounted error, dont add fstab but dont return error
					if err2 != nil && errors.Is(err2, cnst.ErrAlreadyMounted) {
						return nil
					}

					return err2
				},
			),
		)...)
}

// MountCustomOverlayDagStep will add mounting s.OverlayDirs under /run/overlay .
func (s *State) MountCustomOverlayDagStep(g *herd.Graph, opts ...herd.OpOption) error {
	return g.Add(cnst.OpOverlayMount,
		append(opts, herd.WithDeps(cnst.OpLoadConfig, cnst.OpMountBaseOverlay),
			TimedCallback(cnst.OpOverlayMount,
				func(_ context.Context) error {
					var multierr *multierror.Error
					internalUtils.KLog.Logger.Debug().Strs("dirs", s.OverlayDirs).Msg("Mounting overlays")
					// A block device base keeps the overlay across boots
					unmoved := op.MigrateStateDirs(s.OverlayDirs, func(name string) string {
						return filepath.Join(cnst.OverlayBaseDir, name)
					})
					for _, p := range s.OverlayDirs {
						if err := unmoved[p]; err != nil {
							internalUtils.KLog.Logger.Err(err).Str("what", p).Msg("overlay state dir rename")
							multierr = multierror.Append(multierr, err)
							continue
						}
						internalUtils.KLog.Logger.Debug().Str("what", p).Msg("Overlay mount start")
						operation := op.MountWithBaseOverlay(p, s.Rootdir, cnst.OverlayBaseDir)
						err := operation.Run()
						// A path that is missing from the OS image cannot be mounted, but it
						// must not take the whole step down with it: OpMountBind depends on
						// this one, so failing here silently skips every persistent state
						// bind (/etc/systemd, /etc/sysconfig, /home, /var/lib/rancher, ...)
						// and the node boots with a pristine image /etc. Losing one ephemeral
						// RW path is far less damaging, so warn loudly and carry on.
						if errors.Is(err, cnst.ErrMountTargetMissing) {
							internalUtils.KLog.Logger.Warn().Err(err).Str("what", p).
								Msg("Skipping ephemeral overlay: path is not in the OS image. Writes to it will fail against the read-only rootfs. Create the directory at image build time or drop it from ephemeral_mounts/RW_PATHS.")
							continue
						}
						// Append to errors only if it's not an already mounted error
						if err != nil && !errors.Is(err, cnst.ErrAlreadyMounted) {
							internalUtils.KLog.Logger.Err(err).Msg("overlay mount")
							multierr = multierror.Append(multierr, err)
							continue
						}
						s.appendFstab(&operation.FstabEntry)
						internalUtils.KLog.Logger.Debug().Str("what", p).Msg("Overlay mount done")
					}
					return multierr.ErrorOrNil()
				},
			),
		)...)
}

// MountCustomMountsDagStep will add mounting s.CustomMounts .
func (s *State) MountCustomMountsDagStep(g *herd.Graph, opts ...herd.OpOption) error {
	return g.Add(cnst.OpCustomMounts, append(opts, herd.WithDeps(cnst.OpLoadConfig),
		TimedCallback(cnst.OpCustomMounts, func(_ context.Context) error {
			var err *multierror.Error
			internalUtils.KLog.Logger.Debug().Interface("mounts", s.CustomMounts).Msg("Mounting custom mounts")

			for what, where := range s.CustomMounts {
				internalUtils.KLog.Logger.Debug().Str("what", what).Str("where", where).Msg("Custom mount start")
				// If `what` is a /dev/disk/by-label/<X> path (the common
				// case from cos-layout.env's VOLUMES entries), resolve to
				// the concrete device path first, since the by-label symlink
				// races with udev on pre-fix installs whose LUKS outer and
				// inner ext4 share the label (kairos-io/kairos#4403).
				source := what
				if label := labelFromByLabelPath(what); label != "" {
					resolved, resolveErr := resolveMountSource(label)
					if resolveErr != nil {
						internalUtils.KLog.Logger.Err(resolveErr).Str("label", label).
							Msg("Could not resolve custom-mount label to a device")
						if !strings.Contains(what, "COS_OEM") {
							err = multierror.Append(err, resolveErr)
						}
						continue
					}
					source = resolved
				}

				target, mountOptions := s.customMountPlan(what, where)
				// The 30s timeout covers the window between cryptsetup
				// creating the mapper (kernel side) and udev finishing the
				// /dev/mapper/<name> node MountOPWithFstab tries to open.
				// Even with a concrete device path, mount(2) still sees
				// ENOENT until udev has finished processing the new dm
				// event; under IO or CPU pressure that can take several
				// seconds. MountOPWithFstab retries during this window,
				// and 30s gives boot enough room to succeed before we give
				// up and log a warning. If resolveMountSource failed above,
				// we already `continue`d, so this path is only reached with
				// a resolved concrete source.
				fstab, err2 := op.MountOPWithFstabFn(
					source,
					target,
					"ext4",
					mountOptions,
					30*time.Second,
				)
				for _, f := range fstab {
					s.appendFstab(f)
				}

				// If its COS_OEM and it fails then we can safely ignore, as it's not mandatory to have COS_OEM
				if err2 != nil && !strings.Contains(what, "COS_OEM") {
					err = multierror.Append(err, err2)
				}
				internalUtils.KLog.Logger.Debug().Str("what", what).Str("where", where).Msg("Custom mount done")
			}
			// OpMountBind depends on this step and is fatal, so a failure here
			// stops the boot unless the cmdline says otherwise. Name it: the
			// step used to end in a bare warning with no message, which said
			// nothing on a clean boot and nothing useful on a broken one.
			if mountErr := err.ErrorOrNil(); mountErr != nil {
				internalUtils.KLog.Logger.Error().Err(mountErr).Int("failed", err.Len()).
					Msg("Some custom mounts did not mount. The persistent state binds are backed by them, so the boot stops here instead of carrying on without persistence.")

				return onMountFailure(cnst.OpCustomMounts, mountErr)
			}

			return nil
		}),
	)...)
}

// MountCustomBindsDagStep will add mounting s.BindMounts
// mount state is defined over a custom mount (/usr/local/.state for instance, needs to be mounted over a device).
//
// The op is registered fatal. These binds are the persistence contract of the
// node: /home, /root, /opt, /etc/ssh, /etc/systemd, /var/log and the rest of
// PERSISTENT_STATE_PATHS. Without them the system comes up on a pristine image
// /etc, with everything it writes landing in the ephemeral overlay, so SSH host
// keys regenerate on every boot and a k3s or k0s node loses its state
// directory.
//
// Nothing used to report that. OpOverlayMount and OpCustomMounts each collect a
// multierror across a loop, so one extra volume with the wrong label took the
// whole step down, herd then skipped this node (it never executes a node whose
// dependency errored), and because no op in the chain was fatal g.Run still
// returned nil and the boot carried on to a login prompt.
//
// Fatal makes g.Run return instead, carrying the error of whichever step broke.
// The boot stops at the IMMUCORE BOOT FAILED banner, which is also persisted
// under constants.LogDir, rather than handing the operator a machine that has
// quietly stopped persisting anything. A half mounted node is an inconsistency
// to fix, not one to boot through.
//
// Stopping is the default, not the only option. onMountFailure runs the
// constants.StageMountFailure cloud-init stage first, so a distribution can
// define its own recovery for this state, and constants.CmdlineIgnoreMountFailure
// on the kernel cmdline turns the halt back into the old carry-on behaviour
// for an operator who wants the node more than the diagnosis.
func (s *State) MountCustomBindsDagStep(g *herd.Graph, opts ...herd.OpOption) error {
	return g.Add(cnst.OpMountBind,
		append(opts, herd.FatalOp,
			herd.WithDeps(cnst.OpOverlayMount, cnst.OpCustomMounts, cnst.OpLoadConfig),
			TimedCallback(cnst.OpMountBind, s.mountCustomBinds),
		)...)
}

// bindMountFn runs one persistent state bind mount. Package variable so that
// a test can exercise how the step handles a refused mountpoint without the
// real mount(2), which needs root.
var bindMountFn = func(mountpoint, root, stateTarget string) (op.MountOperation, error) {
	operation := op.MountBind(mountpoint, root, stateTarget)
	return operation, operation.Run()
}

// mountCustomBinds binds every path in s.BindMounts over its directory in the
// persistent state.
func (s *State) mountCustomBinds(_ context.Context) error {
	var err *multierror.Error
	internalUtils.KLog.Logger.Debug().Strs("mounts", s.BindMounts).Msg("Mounting binds")

	binds := s.SortedBindMounts()
	unmoved := op.MigrateStateDirs(binds, func(name string) string {
		return filepath.Join(s.Rootdir, s.StateDir, name+".bind")
	})
	for _, p := range binds {
		if err2 := unmoved[p]; err2 != nil {
			internalUtils.KLog.Logger.Err(err2).Str("what", p).Msg("bind state dir rename")
			err = multierror.Append(err, err2)
			continue
		}
		internalUtils.KLog.Logger.Debug().Str("what", p).Msg("Bind mount start")
		operation, err2 := bindMountFn(p, s.Rootdir, s.StateDir)
		// A mountpoint that is a symlink is refused rather than followed, but
		// the refusal must not take the whole step down with it. Under UKI the
		// root is /, so an entry like the default /etc/ssl/certs resolves and
		// binds today on the Red Hat and SUSE families, and OpWriteFstab
		// hard-depends on this step there (pkg/dag/dag_uki_boot.go), not
		// weakly as in the other two workflows. Returning an error would mean
		// those machines stop getting /etc/fstab written at all. Losing the
		// persistence of one path is far less damaging, so warn loudly and
		// carry on with the rest of the list.
		if errors.Is(err2, cnst.ErrMountTargetIsSymlink) {
			internalUtils.KLog.Logger.Warn().Err(err2).Str("what", p).
				Msg("Skipping persistent state bind: the mountpoint is a symlink, so the bind would land on whatever it resolves to instead. To persist that path, name it directly, or drop this entry from persistent_state_paths/CUSTOM_BIND_MOUNTS.")
			continue
		}
		if err2 == nil {
			// Only append to fstabs if there was no error, otherwise we will try to mount it after switch_root
			s.appendFstab(&operation.FstabEntry)
		}
		// Append to errors only if it's not an already mounted error
		if err2 != nil && !errors.Is(err2, cnst.ErrAlreadyMounted) {
			internalUtils.KLog.Logger.Err(err2).Send()
			err = multierror.Append(err, err2)
		}
		internalUtils.KLog.Logger.Debug().Str("what", p).Msg("Bind mount end")
	}

	// Say what failed and what it costs. The step used to end in a bare
	// warning with no message, emitted on every boot including the ones where
	// every bind worked, which is a large part of why this class of failure
	// went unnoticed. multierror.Error.Len has a value receiver, so it panics
	// on the nil accumulator a clean boot leaves behind. Ask ErrorOrNil first.
	//
	// A bind skipped because its mountpoint is a symlink never reaches this
	// accumulator, so it warns above and does not stop the boot.
	if bindErr := err.ErrorOrNil(); bindErr != nil {
		internalUtils.KLog.Logger.Error().Err(bindErr).Int("failed", err.Len()).
			Msg("Some persistent state binds did not mount. Those paths would be ephemeral and their contents lost on reboot, so the boot stops here instead.")

		return onMountFailure(cnst.OpMountBind, bindErr)
	}

	return nil
}

// QuarantineStaleUnitsDagStep moves unit symlinks that an earlier OS image
// left behind in the persistent /etc/systemd bind, and that now shadow a unit
// the current image ships, into /etc/systemd/kairos-stale-units. It has to run
// after OpMountBind, so that it sees the persistent copy of /etc/systemd
// rather than the one in the image, and before switch_root, so that systemd
// never loads the stale symlink.
//
// A failure here does not fail the boot: a node that boots with one stale
// symlink left in place is the state we are already in, while taking the
// boot down over it would be a regression.
func (s *State) QuarantineStaleUnitsDagStep(g *herd.Graph, opts ...herd.OpOption) error {
	return g.Add(cnst.OpQuarantineStaleUnits, append(opts,
		TimedCallback(cnst.OpQuarantineStaleUnits, func(_ context.Context) error {
			moved, err := internalUtils.QuarantineStaleUnitSymlinks(s.Rootdir)
			if len(moved) > 0 {
				internalUtils.KLog.Logger.Info().Strs("units", moved).
					Msg("Moved stale systemd unit symlinks that shadowed a packaged unit to /etc/systemd/kairos-stale-units")
			}
			if err != nil {
				internalUtils.KLog.Logger.Warn().Err(err).
					Msg("Could not quarantine stale systemd unit symlinks")
			}
			return nil
		}),
	)...)
}

// EnableSysAndConfExtensions softlinks extensions for the running state from /var/lib/kairos/extensions/$STATE to /run/extensions.
// So when initramfs stage runs and enables systemd-sysext it can load the extensions for a given bootentry.
// Works for both sysext and confext.
func (s *State) EnableSysAndConfExtensions(g *herd.Graph, opts ...herd.OpOption) error {
	return g.Add(cnst.OpUkiCopySysExtensions, append(opts, TimedCallback(cnst.OpUkiCopySysExtensions, func(_ context.Context) error {
		// If uki and we are not booting from install media then do nothing
		if internalUtils.IsUKI() {
			if !state.EfiBootFromInstall(internalUtils.KLog.Logger) {
				internalUtils.KLog.Logger.Debug().Msg("Not copying sysextensions as we think we are booting from removable media")
				return nil
			}
		}

		// Not that while we are using the source the /sysroot by using s.path
		// the destination dir is actually /run/extensions without any sysroot path appended
		// This is because after initramfs finishes it will be moved into the final sysroot automatically
		// and the one under /sysroot/run will be shadowed
		// create the /run/extensions dir if it does not exist
		if _, err := os.Stat(cnst.DestSysExtDir); os.IsNotExist(err) {
			err = os.MkdirAll(cnst.DestSysExtDir, 0755)
			if err != nil {
				internalUtils.KLog.Logger.Err(err).Msg("Creating sysext dir")
				return err
			}
		}

		// Create the confext dir as well
		if _, err := os.Stat(cnst.DestConfExtDir); os.IsNotExist(err) {
			err = os.MkdirAll(cnst.DestConfExtDir, 0755)
			if err != nil {
				internalUtils.KLog.Logger.Err(err).Msg("Creating confext dir")
				return err
			}
		}

		err := validateAndEnableSysConfExtensions(s, cnst.SysExt)
		if err != nil {
			return err
		}
		err = validateAndEnableSysConfExtensions(s, cnst.ConfExt)
		if err != nil {
			return err
		}

		return nil
	}))...)
}

// bootStateToExtensionSubDir returns the sub-directory of the extension source
// that a boot state installs from. The second value is false for a boot state
// that installs no extensions. AutoReset runs the recovery image, so it reads
// the recovery directory.
func bootStateToExtensionSubDir(b state.Boot) (string, bool) {
	switch b {
	case state.Active:
		return "active", true
	case state.Passive:
		return "passive", true
	case state.Recovery, state.AutoReset:
		return "recovery", true
	case state.LiveCD, state.Unknown:
		return "", false
	default:
		return "", false
	}
}

// sysextImagePolicy returns the systemd-dissect image policy that matches the
// systemd-sysext drop-in this boot runs under. kairos-init writes two of them
// (kairos-init/pkg/bundled/cloudconfigs/99_sysext.yaml): the UKI one demands a
// signed verity hash, the other one demands verity. Validating against a
// policy the drop-in does not use enables images systemd-sysext then refuses,
// and a refresh that refuses one image merges none of them.
func sysextImagePolicy(isUKI bool) string {
	if isUKI {
		return cnst.SysextSignedPolicy
	}
	return cnst.SysextVerityPolicy
}

// extensionPolicyChecker returns a check that reports whether an image
// satisfies the policy this boot's systemd-sysext drop-in enforces, or nil to
// mean "enable them all without checking".
//
// Image policies and systemd-dissect --validate both arrived in systemd 254,
// and kairos ships flavors older than that, so a tool that cannot evaluate a
// policy has to be told apart from an image that fails one. On a GRUB boot the
// answer is to enable the images unvalidated, which is what that boot did
// before there was any check: reading a missing tool as a failed image would
// disable every extension on a working node. On a UKI boot it is the opposite,
// and nothing is enabled, because Trusted Boot must not load an extension it
// cannot prove is signed.
func extensionPolicyChecker(isUKI bool) func(path string) bool {
	if !canValidateExtensionPolicy() {
		return unvalidatedExtensionCheck(isUKI)
	}

	return activatableExtensionCheck(isUKI, satisfiesImagePolicy)
}

// activatableExtensionCheck reports whether an extension is one this boot can
// actually set up.
//
// Satisfying the image policy is necessary but not sufficient. The policy is
// an overlap test, so a signed verity image satisfies the verity policy a
// GRUB boot enforces. It fails only when the kernel requires signatures for
// dm-verity devices (dm_verity.require_signatures), which costs the node
// every extension because a systemd-sysext refresh is all or nothing.
// kairos-io/kairos#5004.
func activatableExtensionCheck(isUKI bool, satisfiesPolicy func(isUKI bool, path string) bool) func(path string) bool {
	return func(path string) bool {
		if !satisfiesPolicy(isUKI, path) {
			return false
		}
		if hasUnverifiableSignature(isUKI, path) {
			internalUtils.KLog.Logger.Warn().Str("src", path).
				Msg("Extension carries a verity signature and this kernel requires signatures, skipping")
			return false
		}
		return true
	}
}

// satisfiesImagePolicy asks systemd-dissect whether the image satisfies the
// policy this boot's systemd-sysext drop-in enforces.
func satisfiesImagePolicy(isUKI bool, path string) bool {
	policy := sysextImagePolicy(isUKI)
	out, err := internalUtils.CommandWithPath(fmt.Sprintf("systemd-dissect --validate %s %s", policy, path))
	if err != nil {
		internalUtils.KLog.Logger.Debug().Err(err).Str("src", path).Str("output", out).Str("policy", policy).Msg("Validating extension")
		return false
	}
	return true
}

// unvalidatedExtensionCheck is the check to fall back to when the image policy
// cannot be evaluated on this system. A nil result enables every image, a
// reject-everything result enables none.
func unvalidatedExtensionCheck(isUKI bool) func(path string) bool {
	if isUKI {
		internalUtils.KLog.Logger.Warn().Msg("Cannot validate extensions and this is a trusted boot, enabling none of them")
		return func(string) bool { return false }
	}
	internalUtils.KLog.Logger.Warn().Msg("Cannot validate extensions, enabling them unvalidated")
	return nil
}

// canValidateExtensionPolicy reports whether systemd-dissect on this image can
// evaluate an image policy at all.
func canValidateExtensionPolicy() bool {
	output, err := internalUtils.CommandWithPath("systemd-dissect --help")
	if err != nil {
		return false
	}
	return strings.Contains(output, "--validate")
}

// maxExtensionLinkDepth bounds how many links resolveInRoot follows, the same
// way the kernel stops a loop.
const maxExtensionLinkDepth = 40

// resolveInRoot follows a chain of symlinks starting at p, a path that already
// carries the root prefix, and returns the file it ends at. An absolute link
// target is taken relative to the root rather than to the root of the process,
// because that is where it points once the switch root has happened. A target
// that leaves the root through ".." is refused. A target that does not exist
// is returned as is, so the caller's check reports the missing file.
func (s *State) resolveInRoot(p string) (string, error) {
	root := filepath.Clean(s.Rootdir)
	cur := filepath.Clean(p)
	for i := 0; i < maxExtensionLinkDepth; i++ {
		info, err := os.Lstat(cur)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			return cur, nil
		}
		target, err := os.Readlink(cur)
		if err != nil {
			return "", err
		}
		if filepath.IsAbs(target) {
			cur = s.path(target)
		} else {
			cur = filepath.Join(filepath.Dir(cur), target)
		}
		if root != "/" && cur != root && !strings.HasPrefix(cur, root+string(filepath.Separator)) {
			return "", fmt.Errorf("link target %q leaves the root %q", target, root)
		}
	}
	return "", fmt.Errorf("too many levels of symbolic links at %q", p)
}

// enableExtensionsFrom links every extension image in sourceDir into destDir.
//
// sourceDir is a path inside the sysroot: it is read through s.path, but the
// symlink target is left unprefixed because /run is moved into the final
// sysroot after initramfs. A missing sourceDir is not an error.
//
// passes reports whether an image satisfies the policy this boot's
// systemd-sysext drop-in enforces. An image it rejects is skipped rather than
// linked, because systemd-sysext refreshes all or nothing and one image it
// refuses stops every other extension from merging. A nil passes means the
// images cannot be validated on this system, so they are all linked.
func enableExtensionsFrom(s *State, sourceDir, destDir, extType string, passes func(path string) bool) error {
	entries, err := os.ReadDir(s.path(sourceDir))
	if err != nil {
		// We don't care if the dir does not exist
		return nil
	}

	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".raw" {
			continue
		}

		src := filepath.Join(sourceDir, entry.Name())
		if passes != nil {
			// The entry is usually a link into the persistent state, and a
			// link written with an absolute target (older agents, other
			// tools) names a path of the final root. Followed as is from the
			// initramfs it ends up outside /sysroot and fails with ENOENT, so
			// the image is validated at the place it really is.
			image, err := s.resolveInRoot(s.path(src))
			if err != nil {
				internalUtils.KLog.Logger.Warn().Err(err).Str("src", s.path(src)).Msgf("%s link cannot be resolved inside the root, skipping", extType)
				continue
			}
			if !passes(image) {
				internalUtils.KLog.Logger.Warn().Str("src", image).Msgf("%s does not pass validation", extType)
				continue
			}
		}

		// Check if it already exists with the same name
		// This is because as we have the common dir, there could be a point in which the common dir and the
		// specific boot state dir have the same file, and we dont want to fail at this point, just warn and continue
		// Lstat, not Stat: the link written here points at the path the
		// extension has after the switch root, so while immucore is still in
		// the initramfs it does not resolve. Stat follows it, reports
		// ENOENT for a link that is plainly there, and the os.Symlink below
		// then fails with EEXIST and takes the boot down.
		dst := filepath.Join(destDir, entry.Name())
		if _, err := os.Lstat(dst); !os.IsNotExist(err) {
			internalUtils.KLog.Logger.Warn().Str("file", dst).Msgf("Skipping %s as its already enabled", extType)
			continue
		}

		if err := os.Symlink(src, dst); err != nil {
			internalUtils.KLog.Logger.Err(err).Msg("Creating symlink")
			return err
		}
		internalUtils.KLog.Logger.Debug().Str("what", entry.Name()).Msgf("Enabled %s", extType)
	}

	return nil
}

// validateAndEnableSysConfExtensions is the common logic for validating and enabling both sys and conf extensions,
// as they work in a similar way, just different source and destination dirs.
func validateAndEnableSysConfExtensions(s *State, extType string) error {
	// At this point the extensions dir should be available
	r, err := state.NewRuntimeWithLogger(internalUtils.KLog.Logger)
	if err != nil {
		return err
	}
	var sourceDir string
	var destDir string

	switch extType {
	case cnst.SysExt:
		internalUtils.KLog.Logger.Debug().Msg("Enabling system extensions")
		sourceDir = cnst.SourceSysExtDir
		destDir = cnst.DestSysExtDir
	case cnst.ConfExt:
		internalUtils.KLog.Logger.Debug().Msg("Enabling config extensions")
		sourceDir = cnst.SourceConfExtDir
		destDir = cnst.DestConfExtDir
	default:
		return errors.New("unknown extension type")
	}

	subDir, known := bootStateToExtensionSubDir(r.BootState)
	if !known {
		internalUtils.KLog.Logger.Debug().Str("state", string(r.BootState)).Msg("Not copying sysextensions as we are not in a state that we know off")
		return nil
	}

	passes := extensionPolicyChecker(internalUtils.IsUKI())

	if err := enableExtensionsFrom(s, filepath.Join(sourceDir, subDir), destDir, extType, passes); err != nil {
		return err
	}

	// Common dir is always there for all states no matter what
	return enableExtensionsFrom(s, filepath.Join(sourceDir, "common"), destDir, extType, passes)
}

// WriteFstabDagStep will add writing the final fstab file with all the mounts
// Depends on everything but weak, so it will still try to write.
func (s *State) WriteFstabDagStep(g *herd.Graph, opts ...herd.OpOption) error {
	return g.Add(cnst.OpWriteFstab, append(opts, TimedCallback(cnst.OpWriteFstab, s.WriteFstab()))...)
}

// unlockEncryptedPartitions is the unified logic for unlocking encrypted partitions.
// It works for both UKI and non-UKI modes by using kcrypt.UnlockAllEncryptedPartitions()
// which automatically detects the appropriate encryption method and unlocks all partitions.
func unlockEncryptedPartitions() error {
	return kcrypt.UnlockAllEncryptedPartitions(internalUtils.KLog)
}
