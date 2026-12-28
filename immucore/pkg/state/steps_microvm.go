package state

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	cnst "github.com/kairos-io/kairos/v4/immucore/internal/constants"
	internalUtils "github.com/kairos-io/kairos/v4/immucore/internal/utils"
	sdkMicroVM "github.com/kairos-io/kairos/v4/sdk/microvm"
	sdkState "github.com/kairos-io/kairos/v4/sdk/state"
	"github.com/moby/sys/mountinfo"
	"github.com/spectrocloud-labs/herd"
	"golang.org/x/sys/unix"
)

// The microvm boot mode.
//
// A virtual machine monitor that loads the kernel itself (Firecracker, Cloud
// Hypervisor with direct kernel boot) has no firmware and no bootloader, so
// there is no GRUB entry and no UKI to describe the boot. The system image is
// a read-only filesystem on a drive, usually shared by many guests, and every
// write a guest makes is kept in RAM and gone when it stops.
//
// immucore is the init of a small initramfs here, as it is under UKI, and the
// boot has two halves:
//
//  1. EnterMicroVMRoot, in the initramfs: mount the image, put an overlay on
//     tmpfs over it, move into it, and start the immucore of the image.
//  2. The graph of dag.RegisterMicroVM, in the real root: write the sentinel,
//     run the rootfs and initramfs stages, start the init of the image.
//
// The second half is a new process on purpose. yip reads /etc/os-release once,
// when the process starts, and compares only_os against that. An initramfs
// that holds nothing but this binary has no such file, so every only_os step
// would be skipped. Starting again from the real root also gives the stages
// the shell and the tools of the image, which the initramfs does not carry.

// microVMDeviceWait is how long EnterMicroVMRoot waits for the root drive to
// show up in /dev. With the driver built into the kernel it is there before
// init starts; the wait is for a driver that probes late.
const microVMDeviceWait = 10 * time.Second

// MicroVMRootDevice returns the block device named by the last root= word of
// the kernel command line. It has to be a /dev path: there is no udev in the
// initramfs of this mode, so a label or a UUID cannot be resolved.
func MicroVMRootDevice(cmdline string) (string, error) {
	root := ""
	for _, word := range strings.Fields(cmdline) {
		if v, ok := strings.CutPrefix(word, "root="); ok {
			root = v
		}
	}
	switch {
	case root == "":
		return "", errors.New("no root= on the kernel command line")
	case !strings.HasPrefix(root, "/dev/"):
		return "", fmt.Errorf("root=%s: the microvm boot mode needs a device path such as root=/dev/vda", root)
	}
	return root, nil
}

// MicroVMRootFSType returns the filesystem type of the system image: the last
// rootfstype= word of the kernel command line, or squashfs.
func MicroVMRootFSType(cmdline string) string {
	fstype := "squashfs"
	for _, word := range strings.Fields(cmdline) {
		if v, ok := strings.CutPrefix(word, "rootfstype="); ok && v != "" {
			fstype = v
		}
	}
	return fstype
}

// waitForDevice returns once dev exists, or an error when it has not shown up
// within timeout.
func waitForDevice(dev string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if _, err := os.Stat(dev); err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s did not appear within %s", dev, timeout)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// Filesystem magic numbers of the two things an initramfs can be unpacked
// into, as statfs(2) reports them.
const (
	ramfsMagic = 0x858458f6
	tmpfsMagic = 0x01021994
)

// checkMicroVMInit refuses to assemble the root anywhere but where it is
// meant to happen: in pid 1, on the RAM filesystem of an initramfs.
// EnterMicroVMRoot moves /dev, /proc, /sys and /run away and deletes
// everything on the filesystem of /. Under another init, or on a running
// system, that takes the machine down, so the word on the command line is not
// enough to go ahead.
func checkMicroVMInit(pid int, rootMagic uint32) error {
	if pid != 1 {
		return fmt.Errorf("%s is on the kernel command line but immucore is not the init of the initramfs (pid %d, not 1): "+
			"the microvm boot mode needs an initramfs whose /init is immucore; use --dry-run to look at the graph on a running system",
			sdkState.MicroVMCmdline, pid)
	}
	if rootMagic != ramfsMagic && rootMagic != tmpfsMagic {
		return fmt.Errorf("%s is on the kernel command line but / is not an initramfs (filesystem type %#x): "+
			"the microvm boot mode assembles the root from an initramfs only", sdkState.MicroVMCmdline, rootMagic)
	}
	return nil
}

// microVMImageMountData returns the mount data for the read-only mount of the
// system image. MS_RDONLY alone does not stop a journaled filesystem from
// replaying its journal: on a read-only drive that mount fails, and on a
// writable drive shared by many guests the first of them would write to it.
func microVMImageMountData(fstype string) string {
	var data []string
	for _, o := range internalUtils.ReadOnlyMountOptions(fstype) {
		if o != "ro" {
			data = append(data, o)
		}
	}
	return strings.Join(data, ",")
}

// finitModule loads the kernel module in the open file. It is a variable so
// that a spec can stand in for the kernel.
var finitModule = func(f *os.File) error {
	return unix.FinitModule(int(f.Fd()), "", 0)
}

// loadMicroVMModules loads every kernel module in dir, in the order of the
// file names, and returns the names of the files it loaded. The initramfs
// builder (sdk/microvm) writes them uncompressed and numbers them so that a
// module comes after what it depends on. A missing directory is the initramfs
// of a kernel with the drivers built in, and a module that is already there
// is not an error.
func loadMicroVMModules(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("listing the kernel modules of the initramfs: %w", err)
	}
	var loaded []string
	for _, e := range entries { // os.ReadDir sorts by file name
		if !e.Type().IsRegular() {
			continue
		}
		f, err := os.Open(filepath.Join(dir, e.Name()))
		if err != nil {
			return loaded, fmt.Errorf("opening kernel module %s: %w", e.Name(), err)
		}
		err = finitModule(f)
		_ = f.Close()
		if err != nil && !errors.Is(err, unix.EEXIST) {
			return loaded, fmt.Errorf("loading kernel module %s: %w", e.Name(), err)
		}
		loaded = append(loaded, e.Name())
	}
	return loaded, nil
}

// mountAt creates target and mounts on it.
func mountAt(source, target, fstype string, flags uintptr, data string) error {
	if err := os.MkdirAll(target, 0o755); err != nil {
		return err
	}
	if err := internalUtils.Mount(source, target, fstype, flags, data); err != nil {
		return fmt.Errorf("mounting %s on %s (%s): %w", source, target, fstype, err)
	}
	return nil
}

// isMountPoint reports whether a filesystem is mounted on path. It asks the
// kernel with system calls only: internalUtils.IsMounted runs findmnt, which
// the initramfs of this mode does not have, so there it always said no.
// An error, such as a path that does not exist yet, counts as not mounted.
func isMountPoint(path string) bool {
	mounted, err := mountinfo.Mounted(path)
	return err == nil && mounted
}

// EnterMicroVMRoot is the first half of a microvm boot. It runs in the
// initramfs, as pid 1, and does not return when it succeeds: it ends by
// replacing itself with the immucore of the image.
//
// /proc and /run are already mounted by MountBasic. An error here is returned
// to the caller, which exits; pid 1 exiting panics the kernel, and that is the
// outcome a guest nobody can type into should have. The initramfs has no
// shell to drop to.
func EnterMicroVMRoot() error {
	start := time.Now()
	log := internalUtils.KLog.Logger

	var rootFS syscall.Statfs_t
	if err := syscall.Statfs("/", &rootFS); err != nil {
		return fmt.Errorf("looking at /: %w", err)
	}
	if err := checkMicroVMInit(os.Getpid(), uint32(rootFS.Type)); err != nil { //nolint:gosec // a filesystem magic number, 32 bits wide
		return err
	}

	cmdlineBytes, err := os.ReadFile(internalUtils.GetHostProcCmdline())
	if err != nil {
		return fmt.Errorf("reading the kernel command line: %w", err)
	}
	cmdline := string(cmdlineBytes)
	dev, err := MicroVMRootDevice(cmdline)
	if err != nil {
		return err
	}

	// The kernel does not mount devtmpfs for an initramfs.
	if !isMountPoint("/dev") {
		if err := mountAt("devtmpfs", "/dev", "devtmpfs", syscall.MS_NOSUID, "mode=755"); err != nil {
			return err
		}
	}
	if !isMountPoint("/sys") {
		if err := mountAt("sysfs", "/sys", "sysfs", syscall.MS_NOSUID|syscall.MS_NODEV|syscall.MS_NOEXEC|syscall.MS_RELATIME, ""); err != nil {
			return err
		}
	}

	// The drivers of the root drive, of the image and of the overlay, when
	// the kernel has them as modules. They come first: without the block
	// driver the device below never appears.
	loaded, err := loadMicroVMModules(sdkMicroVM.ModulesDir)
	if err != nil {
		return err
	}
	if len(loaded) > 0 {
		log.Info().Strs("modules", loaded).Dur("took", time.Since(start)).Msg("microvm: kernel modules loaded")
	}

	if err := waitForDevice(dev, microVMDeviceWait); err != nil {
		return err
	}
	fstype := MicroVMRootFSType(cmdline)
	if err := mountAt(dev, cnst.MicroVMImageDir, fstype, syscall.MS_RDONLY, microVMImageMountData(fstype)); err != nil {
		return err
	}

	// A tmpfs of its own for the writes, and not a directory of /run: /run is
	// mounted noexec, and it is small.
	if err := mountAt("tmpfs", cnst.MicroVMOverlayDir, "tmpfs", syscall.MS_NOSUID|syscall.MS_NODEV, "mode=755"); err != nil {
		return err
	}
	upper := filepath.Join(cnst.MicroVMOverlayDir, "upper")
	work := filepath.Join(cnst.MicroVMOverlayDir, "work")
	for _, d := range []string{upper, work} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	overlayData := fmt.Sprintf("lowerdir=%s,upperdir=%s,workdir=%s", cnst.MicroVMImageDir, upper, work)
	if err := mountAt("overlay", cnst.MicroVMSysroot, "overlay", 0, overlayData); err != nil {
		return err
	}
	log.Info().Str("device", dev).Dur("took", time.Since(start)).Msg("microvm: root assembled")

	// /run goes along: it holds the image mount, the upper directory of the
	// overlay, and the immucore log.
	for _, m := range []string{"/dev", "/proc", "/sys", "/run"} {
		if err := mountAt(m, filepath.Join(cnst.MicroVMSysroot, m), "", syscall.MS_MOVE, ""); err != nil {
			return err
		}
	}

	// Give the memory of the initramfs back. It stays on the device of /, so
	// the root that was just assembled is not touched.
	if err := removeOnDevice("/"); err != nil {
		log.Warn().Err(err).Msg("microvm: freeing the initramfs")
	}

	if err := syscall.Chdir(cnst.MicroVMSysroot); err != nil {
		return fmt.Errorf("chdir to %s: %w", cnst.MicroVMSysroot, err)
	}
	if err := syscall.Mount(".", "/", "", syscall.MS_MOVE, ""); err != nil {
		return fmt.Errorf("moving %s to /: %w", cnst.MicroVMSysroot, err)
	}
	if err := syscall.Chroot("."); err != nil {
		return fmt.Errorf("chroot: %w", err)
	}
	if err := syscall.Chdir("/"); err != nil {
		return fmt.Errorf("chdir to the new root: %w", err)
	}

	self, err := microVMImmucorePath()
	if err != nil {
		return err
	}
	log.Info().Str("exec", self).Dur("took", time.Since(start)).Msg("microvm: moved into the root")
	internalUtils.KLog.Close()
	env := append(os.Environ(), cnst.MicroVMPivotedEnv+"=1")
	if os.Getenv("PATH") == "" {
		env = append(env, "PATH=/usr/sbin:/usr/bin:/sbin:/bin")
	}
	err = syscall.Exec(self, []string{"immucore"}, env)
	internalUtils.SetLogger()
	return fmt.Errorf("exec %s: %w", self, err)
}

// microVMImmucorePath returns the immucore of the image.
func microVMImmucorePath() (string, error) {
	candidates := []string{"/usr/bin/immucore", "/usr/sbin/immucore", "/bin/immucore", "/sbin/immucore"}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", fmt.Errorf("the image has no immucore at any of %s", strings.Join(candidates, ", "))
}

// MicroVMPivoted reports whether this process is the second half of a microvm
// boot, started from the real root by EnterMicroVMRoot.
func MicroVMPivoted() bool {
	return os.Getenv(cnst.MicroVMPivotedEnv) != ""
}

// MicroVMInitDagStep hands the boot over to the init of the image. Unlike the
// UKI handover it does not remount / read-only: the root is an overlay whose
// upper directory is RAM, and being writable is the point of it.
func (s *State) MicroVMInitDagStep(g *herd.Graph) error {
	return g.Add(cnst.OpMicroVMInit,
		herd.WeakDeps,
		herd.WithWeakDeps(cnst.OpRootfsHook, cnst.OpInitramfsHook),
		TimedCallback(cnst.OpMicroVMInit, func(_ context.Context) error {
			// The process never returns to the caller that would print these.
			internalUtils.KLog.Logger.Info().Msg(s.WriteDAG(g))
			internalUtils.KLog.Logger.Info().Msg(RenderTimeline())
			LogTimeline(cnst.LogDir)
			internalUtils.KLog.Close()

			env := os.Environ()
			for i, kv := range env {
				if strings.HasPrefix(kv, cnst.MicroVMPivotedEnv+"=") {
					env = append(env[:i], env[i+1:]...)
					break
				}
			}
			// Exec only returns when it failed. Both reasons are kept: the
			// second path usually does not exist, and its "no such file"
			// would hide why the first one could not be started.
			var errs []error
			for _, init := range []string{"/sbin/init", "/bin/init"} {
				errs = append(errs, fmt.Errorf("%s: %w", init, syscall.Exec(init, []string{init}, env)))
			}
			err := errors.Join(errs...)
			internalUtils.SetLogger()
			internalUtils.DropToEmergencyShellWithError(fmt.Sprintf("failed to exec the init of the image: %s", strings.ReplaceAll(err.Error(), "\n", "; ")))
			return err
		}))
}
