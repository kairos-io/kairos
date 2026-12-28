package utils

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/go-tpm/tpm2"
	"github.com/google/go-tpm/tpm2/transport"
	"github.com/google/go-tpm/tpm2/transport/linuxtpm"
	"github.com/joho/godotenv"
	"github.com/kairos-io/kairos/v4/immucore/internal/constants"
	"github.com/kairos-io/kairos/v4/sdk/blockdev"
	sdkConstants "github.com/kairos-io/kairos/v4/sdk/constants"
	"github.com/kairos-io/kairos/v4/sdk/retry"
	"github.com/kairos-io/kairos/v4/sdk/state"
	"golang.org/x/term"
)

// bootStateToSysrootLabel maps a boot state to the filesystem label of the
// image that becomes sysroot. It returns an empty string for a state we cannot
// mount from (LiveCD, Unknown), which callers treat as "no target".
// AutoReset runs the recovery image and then resets, so it resolves like
// Recovery.
func bootStateToSysrootLabel(b state.Boot) string {
	switch b {
	case state.Active:
		return "COS_ACTIVE"
	case state.Passive:
		return "COS_PASSIVE"
	case state.Recovery, state.AutoReset:
		return "COS_SYSTEM"
	case state.LiveCD, state.Unknown:
		return ""
	default:
		return ""
	}
}

// bootStateToImagesLabel maps a boot state to the label of the partition that
// holds the boot images. AutoReset boots the recovery image, so its images live
// on the recovery partition.
func bootStateToImagesLabel(b state.Boot) string {
	switch b {
	case state.Active, state.Passive:
		return "COS_STATE"
	case state.Recovery, state.AutoReset:
		return "COS_RECOVERY"
	case state.LiveCD, state.Unknown:
		return ""
	default:
		return ""
	}
}

// BootStateToLabelDevice lets us know the device we need to mount sysroot on based on labels.
func BootStateToLabelDevice() string {
	runtime, err := state.NewRuntimeWithLogger(KLog.Logger)
	if err != nil {
		return ""
	}
	label := bootStateToSysrootLabel(runtime.BootState)
	if label == "" {
		return ""
	}
	return filepath.Join("/dev/disk/by-label", label)
}

// GetRootDir returns the proper dir to mount all the stuff
// Useful if we want to move to a no-pivot boot.
func GetRootDir() string {
	cmdline, _ := os.ReadFile(GetHostProcCmdline())
	switch {
	case state.DetectUKIboot(string(cmdline)), state.DetectMicroVM(string(cmdline)):
		// Under UKI and on a microvm boot immucore moves into the real root
		// before the stages run.
		return "/"
	default:
		// Default is sysroot for normal no-pivot boot
		return "/sysroot"
	}
}

// UniqueSlice removes duplicated entries from a slice.So dumb. Like really? Why not have a set which enforces uniqueness????
func UniqueSlice(slice []string) []string {
	keys := make(map[string]bool)
	var list []string
	for _, entry := range slice {
		if _, value := keys[entry]; !value {
			keys[entry] = true
			list = append(list, entry)
		}
	}
	return list
}

// ReadEnv will read an env file (key=value) and return a nice map.
func ReadEnv(file string) (map[string]string, error) {
	var envMap map[string]string
	var err error

	f, err := os.Open(file)
	if err != nil {
		return envMap, err
	}
	defer func(f *os.File) {
		_ = f.Close()
	}(f)

	envMap, err = godotenv.Parse(f)
	if err != nil {
		return envMap, err
	}

	return envMap, err
}

// CreateIfNotExists will check if a path exists and create it if needed.
func CreateIfNotExists(path string) error {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return os.MkdirAll(path, os.ModePerm)
	}

	return nil
}

// CreateDirIfNotExists is CreateIfNotExists for a caller that knows which mode
// the directory has to have. A path that is already there is left alone, mode
// included: whoever created it had a reason and it is not this function's to
// override. Parents that have to be created along the way get mode too, minus
// the umask, because that is what os.MkdirAll does with its mode argument;
// only the last element is then set to exactly mode. A path whose parents may
// be absent has to be checked against that before it goes in bindMountModes,
// or a restrictive leaf mode silently applies to the parent as well.
func CreateDirIfNotExists(path string, mode os.FileMode) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}

	if err := os.MkdirAll(path, mode); err != nil {
		return err
	}
	// MkdirAll applies the umask to the mode it is given, so it has to be set
	// again to get the group and the other bits through.
	return os.Chmod(path, mode)
}

// CleanupSlice will clean a slice of strings of empty items
// Typos can be made on writing the cos-layout.env file and that could introduce empty items
// In the lists that we need to go over, which causes bad stuff.
func CleanupSlice(slice []string) []string {
	var cleanSlice []string
	for _, item := range slice {
		if strings.Trim(item, " ") == "" {
			continue
		}
		cleanSlice = append(cleanSlice, item)
	}
	return cleanSlice
}

// GetTarget gets the target image and device to mount in /sysroot.
func GetTarget(dryRun bool) (string, string, error) {
	if IsUKI() || IsMicroVM() {
		return "", "", nil
	}

	label := BootStateToLabelDevice()

	// If dry run, or we are disabled return whatever values, we won't go much further
	if dryRun || DisableImmucore() {
		return "fake", label, nil
	}

	imgs := CleanupSlice(ReadCMDLineArg("cos-img/filename="))

	// If no image just panic here, we cannot longer continue
	if len(imgs) == 0 {
		msg := "could not get the image name from cmdline (i.e. cos-img/filename=/cOS/active.img)"
		KLog.Logger.Error().Msg(msg)
		return "", "", errors.New(msg)
	}

	KLog.Logger.Debug().Str("what", imgs[0]).Msg("Target device")
	KLog.Logger.Debug().Str("what", label).Msg("Target label")
	return imgs[0], label, nil
}

// RebootOrWait halts the machine (or reboots it, if
// rd.immucore.rebootonfailure is on the cmdline) after logging msg + err.
// Used from UKI paths (SecureBoot missing, kcrypt unlock failed) where the
// operator does not need to fix anything at the cmdline — the machine is
// broken enough that rebooting is the sensible default. For missing-config
// halts that need to display an actionable message on the console, use
// HaltWithBanner instead.
//
// We deliberately do issue a real syscall.Reboot to the kernel. Just
// returning an error from immucore.service lets systemd move on to
// initrd-switch-root.target regardless (Conflicts= only stops immucore
// during the switch, it does not block the switch itself), so boot would
// continue into a userland where our mounts never happened. `select {}` used
// to be the "halt" path, but that only blocks the goroutine — same silent
// boot-continue outcome after systemd's DefaultTimeoutStartSec kicks in.
func RebootOrWait(msg string, err error) {
	if err != nil {
		KLog.Logger.Error().Err(err).Msg(msg)
	}
	syscall.Sync()
	if len(ReadCMDLineArg("rd.immucore.rebootonfailure")) > 0 {
		KLog.Logger.Warn().Msg(fmt.Sprintf("%s - Rebooting in 10 seconds", msg))
		announceOnConsoles(ConsoleDevices(), failureLine(msg, err, "Rebooting in 10 seconds"))
		time.Sleep(10 * time.Second)
		if rerr := syscall.Reboot(syscall.LINUX_REBOOT_CMD_RESTART); rerr != nil {
			KLog.Logger.Err(rerr).Msg("reboot syscall failed; blocking to avoid boot continuation")
			select {}
		}
	}
	KLog.Logger.Warn().Msg(fmt.Sprintf("%s - Halting boot", msg))
	announceOnConsoles(ConsoleDevices(), failureLine(msg, err, "Halting boot"))
	if herr := syscall.Reboot(syscall.LINUX_REBOOT_CMD_HALT); herr != nil {
		KLog.Logger.Err(herr).Msg("halt syscall failed; blocking to avoid boot continuation")
		select {}
	}
}

// RebootWithMessage writes msg to every console and restarts the machine. It
// is for a planned reboot, not a failure: the caller has already told the boot
// loader what to start next. It blocks if the reboot syscall fails, so the
// boot never continues past it.
func RebootWithMessage(msg string) {
	KLog.Logger.Info().Msg(msg)
	announceOnConsoles(ConsoleDevices(), msg+" - Rebooting")
	syscall.Sync()
	if err := syscall.Reboot(syscall.LINUX_REBOOT_CMD_RESTART); err != nil {
		KLog.Logger.Err(err).Msg("reboot syscall failed; blocking to avoid boot continuation")
		select {}
	}
}

// failureLine is the operator-facing one-liner for a RebootOrWait failure.
// err is included because on a headless boot it is the only diagnostic there
// is: the structured log goes to the journal, which nobody can read from a
// machine that is about to halt.
func failureLine(msg string, err error, action string) string {
	if err != nil {
		return fmt.Sprintf("%s: %s - %s", msg, err, action)
	}
	return fmt.Sprintf("%s - %s", msg, action)
}

// announceOnConsoles writes text to every console in paths, then closes them.
//
// This exists because the logger alone does not reach serial. immucore logs to
// stderr, systemd routes that to /dev/console, and /dev/console aliases only
// the *last* console= stanza on the cmdline. On the usual
// `console=ttyS0 console=tty1` that is tty1, so everything RebootOrWait says
// lands on the framebuffer and a headless or remote machine gets a silent
// halt with no reason given (kairos-io/kairos#4618).
//
// Unlike HaltWithBanner these fds are closed on return: RebootOrWait paints
// once and then hands control to the reboot syscall, so there is no repaint
// loop to keep them open for.
func announceOnConsoles(paths []string, text string) {
	consoles := openConsolesForWriting(paths...)
	defer func() {
		for _, f := range consoles {
			_ = f.Close()
		}
	}()
	paintBanner(consoles, text+"\n")
}

// SystemdBooted reports whether systemd is PID 1, using the same check as
// sd_booted(3): /run/systemd/system/ exists only when systemd created it
// during early boot. Alpine (openrc) and other non-systemd inits lack it.
func SystemdBooted() bool {
	st, err := os.Stat("/run/systemd/system")
	return err == nil && st.IsDir()
}

// haltBannerSettle is how long HaltWithBanner waits before it paints, and
// haltBannerGrace is how long the painted banner then waits for a key press
// before it reboots the machine. Together they are how long immucore has to
// keep running after it has decided the boot failed.
//
// They are constants rather than literals because the dracut unit has to
// outlive them. When the halt is triggered by a SIGTERM, systemd has already
// armed TimeoutStopSec= on immucore.service, and a SIGKILL that lands first
// turns the promised reboot into a switch-root into a half-mounted system
// (kairos-io/kairos#5143). ImmucoreServiceDracut is tested against both.
const (
	haltBannerSettle = 1 * time.Second
	haltBannerGrace  = 90 * time.Second
)

// HaltWithBanner is the operator-facing halt used by boot-blocking
// configuration errors (render the screen with RenderFailureScreen). Unlike
// RebootOrWait, which just prints a one-line log message, HaltWithBanner
// takes over the console so the message actually stays put.
//
// On systemd systems it never returns:
//
//  1. Silences kernel + systemd console logging so the banner is not
//     clobbered ("A start job is running for ..." et al).
//  2. Paints banner once on every console derived from the cmdline's
//     console= stanzas, plus a footer explaining the reboot behavior.
//  3. Spawns raw-mode key listeners on the same consoles. Any single byte
//     triggers an immediate reboot.
//  4. If nobody presses anything within 90 seconds, starts systemd's own
//     systemd-reboot.service — a clean reboot through the normal machinery
//     so boot-assessment counters (boot attempts / systemd-bless-boot) see
//     the failed boot and can act on it.
//  5. rd.immucore.rebootonfailure short-circuits everything above and just
//     reboots after 10 seconds — useful for hands-off PXE fleet setups.
//
// On non-systemd systems (Alpine/openrc) there is no job engine holding
// boot for us and no reboot service to trigger: paint the banner, log, and
// RETURN so the caller can propagate a normal error — same behavior the DAG
// had before this feature existed.
//
// banner is the full pre-rendered screen (ANSI codes included). logMsg is a
// short one-liner for the structured log. err may be nil.
func HaltWithBanner(banner, logMsg string, err error) {
	if err != nil {
		KLog.Logger.Error().Err(err).Msg(logMsg)
	}
	syscall.Sync()

	consoleDevs := ConsoleDevices()
	consoles := openConsolesForWriting(consoleDevs...)

	if !SystemdBooted() {
		// Alpine & friends: no systemd to fight over the console and no
		// reboot service for boot assessment. Show the screen, return, let
		// the caller fail the step normally.
		paintBanner(consoles, banner)
		KLog.Logger.Warn().Msg(fmt.Sprintf("%s - non-systemd host, returning error to the boot flow", logMsg))
		return
	}

	if len(ReadCMDLineArg("rd.immucore.rebootonfailure")) > 0 {
		KLog.Logger.Warn().Msg(fmt.Sprintf("%s - Rebooting in 10 seconds", logMsg))
		time.Sleep(10 * time.Second)
		if rerr := syscall.Reboot(syscall.LINUX_REBOOT_CMD_RESTART); rerr != nil {
			KLog.Logger.Err(rerr).Msg("reboot syscall failed; blocking to avoid boot continuation")
			select {}
		}
	}

	silenceConsole(
		func(argv ...string) { _ = exec.Command(argv[0], argv[1:]...).Run() }, //nolint:gosec // fixed argv, see silenceConsole
		func(level string) { _ = os.WriteFile("/proc/sys/kernel/printk", []byte(level), 0o644) },
		signalShowStatusOff,
	)

	// Paint once after a short settle delay: the silencing calls above race
	// any status line systemd already has in flight, so give those a moment
	// to land before we draw over them. No periodic refresh — with the
	// ticker disabled nothing else writes to the console, and repainting
	// just flickers.
	grace := haltBannerGrace
	footer := fmt.Sprintf("\n>>> Press any key to reboot now."+
		"\n>>> Without input the system reboots automatically in %d seconds.\n", int(grace.Seconds()))
	time.Sleep(haltBannerSettle)
	paintBanner(consoles, banner+footer)

	keyPressed := make(chan struct{}, 1)
	for _, dev := range consoleDevs {
		go waitForKeyOn(dev, keyPressed)
	}

	select {
	case <-keyPressed:
		KLog.Logger.Warn().Msg("key pressed on console; rebooting")
	case <-time.After(grace):
		KLog.Logger.Warn().Msg("no key press within grace period; rebooting")
	}

	// Reboot through systemd's own service so the failed boot is visible to
	// boot-assessment (boot counting / bless-boot): a raw reboot(2) would
	// skip the shutdown machinery entirely.
	syscall.Sync()
	if cerr := exec.Command("systemctl", "start", "systemd-reboot.service").Run(); cerr != nil {
		KLog.Logger.Err(cerr).Msg("starting systemd-reboot.service failed; falling back to reboot(2)")
		if rerr := syscall.Reboot(syscall.LINUX_REBOOT_CMD_RESTART); rerr != nil {
			KLog.Logger.Err(rerr).Msg("reboot syscall failed; blocking to avoid boot continuation")
		}
	}
	// Block while the reboot request is in flight so we never return into
	// the DAG and let boot proceed.
	select {}
}

// signalShowStatusOff sends SIGRTMIN+21 to PID 1, which makes systemd set
// show_status_overridden=no. The OVERRIDE part is what matters: the cylon
// ticker ("A start job is running for X (Ys / no limit)") re-enables plain
// show_status on every tick via manager_flip_auto_status(m, true, "delay"),
// so anything that only flips the non-override state (like the
// systemd.show_status kernel param at runtime) gets immediately undone. Only
// the override — set by SIGRTMIN+20/21 or the SetShowStatus D-Bus method —
// survives. D-Bus is not reachable from the initrd (no dbus-daemon; busctl
// does not speak the /run/systemd/private socket), so the signal is the only
// initrd-safe channel.
//
// The signal NUMBER is libc-dependent, because systemd computes SIGRTMIN+21
// with the libc it was built against:
//   - glibc reserves 32-33 for NPTL      → SIGRTMIN=34 → +21 = 55
//   - musl  reserves 32-34 internally    → SIGRTMIN=35 → +21 = 56
//
// Sending the wrong one is actively harmful: 55 on a musl-built systemd is
// SIGRTMIN+20, which ENABLES status messages. Detect the libc by looking for
// musl's dynamic loader.
func signalShowStatusOff() {
	sigrtmin := 34 // glibc
	if matches, _ := filepath.Glob("/lib/ld-musl-*"); len(matches) > 0 {
		sigrtmin = 35 // musl
	}
	if err := syscall.Kill(1, syscall.Signal(sigrtmin+21)); err != nil {
		KLog.Logger.Err(err).Int("signal", sigrtmin+21).Msg("could not send show-status-off signal to PID 1")
	}
}

// ConsoleDevices returns the console device paths the operator can actually
// see, derived from the console= entries on the kernel cmdline (e.g.
// console=ttyS0,115200 → /dev/ttyS0). The kernel accepts multiple console=
// stanzas and mirrors output to all of them, so we honor every one. When the
// cmdline names no console at all, fall back to the conventional trio:
// video console, first serial, and /dev/console (whatever the kernel picked
// as primary).
func ConsoleDevices() []string {
	var out []string
	for _, v := range CleanupSlice(ReadCMDLineArg("console=")) {
		// Strip options after the device name (console=ttyS0,115200n8).
		dev := strings.SplitN(v, ",", 2)[0]
		if dev == "" {
			continue
		}
		out = append(out, "/dev/"+dev)
	}
	if len(out) == 0 {
		return []string{"/dev/tty1", "/dev/ttyS0", "/dev/console"}
	}
	// Always include /dev/console too — it aliases the last console= entry
	// from the kernel's point of view, and catches setups where the device
	// node for a named console is not populated in the initrd yet.
	return UniqueSlice(append(out, "/dev/console"))
}

// openConsolesForWriting opens each path for writing. Missing / unopenable
// devices are silently skipped — headless setups without a serial line are a
// valid state, and the banner just goes to whichever consoles do exist.
// Caller is responsible for keeping the files alive; we deliberately do not
// close them because the paint loop reuses the same fds for the lifetime of
// the halt.
func openConsolesForWriting(paths ...string) []*os.File {
	out := make([]*os.File, 0, len(paths))
	for _, p := range paths {
		f, err := os.OpenFile(p, os.O_WRONLY, 0)
		if err == nil {
			out = append(out, f)
		}
	}
	return out
}

// paintBanner writes banner to every open console, ignoring per-fd errors so
// a briefly-hung serial does not stop us from repainting on video.
//
// Newlines are expanded to \r\n before writing: the key-listener goroutines
// put these same ttys into raw mode (term.MakeRaw clears OPOST/ONLCR), which
// stops the kernel from translating \n into carriage-return + line-feed on
// output. Without the expansion every line starts where the previous one
// ended, staircasing the whole banner across the screen.
func paintBanner(consoles []*os.File, banner string) {
	out := strings.ReplaceAll(banner, "\n", "\r\n")
	for _, f := range consoles {
		_, _ = f.WriteString(out)
	}
}

// waitForKeyOn opens dev, puts it in raw mode so we accept any single byte
// (not just Enter), and pushes to done on the first successful read. Errors
// on any of open / raw-mode / read are silent — a headless server without a
// serial line or a machine without a video console is a valid state; the halt
// syscall is the other path and does not depend on this succeeding.
func waitForKeyOn(dev string, done chan<- struct{}) {
	f, err := os.OpenFile(dev, os.O_RDONLY, 0)
	if err != nil {
		return
	}
	defer f.Close()
	fd := int(f.Fd())
	oldState, err := term.MakeRaw(fd)
	if err != nil {
		// Fall back to cooked-mode read — user has to press Enter but the
		// reboot still works.
		var b [1]byte
		if _, rerr := f.Read(b[:]); rerr == nil {
			select {
			case done <- struct{}{}:
			default:
			}
		}
		return
	}
	defer func() { _ = term.Restore(fd, oldState) }()
	var b [1]byte
	if _, rerr := f.Read(b[:]); rerr == nil {
		select {
		case done <- struct{}{}:
		default:
		}
	}
}

// DisableImmucore identifies if we need to be disabled
// We disable if we boot from CD, netboot, squashfs recovery or have the rd.cos.disable stanza in cmdline.
//
// Matches whole cmdline tokens, not substrings: a value that only contains
// one of the words, such as systemd.hostname=netbootsrv or a hostname in
// dracut's ip= stanza, must not turn immucore off on an installed system.
func DisableImmucore() bool {
	cmdline, _ := os.ReadFile(GetHostProcCmdline())

	for _, tok := range strings.Fields(string(cmdline)) {
		if strings.HasPrefix(tok, "root=live:LABEL") || strings.HasPrefix(tok, "root=live:CDLABEL") {
			return true
		}
		key, _, _ := strings.Cut(tok, "=")
		switch key {
		case "netboot", "rd.cos.disable", "rd.immucore.disable":
			return true
		}
	}
	return false
}

// RootRW tells us if the mode to mount root.
func RootRW() string {
	if len(ReadCMDLineArg("rd.cos.debugrw")) > 0 || len(ReadCMDLineArg("rd.immucore.debugrw")) > 0 {
		KLog.Logger.Warn().Msg("Mounting root as RW")
		return "rw"
	}
	return "ro"
}

// writeProtectedMode is what the cmdline asks for. The feature is opt-in: a
// unit that was never told about write-protected media boots exactly as it
// always did, frozen disk or not.
type writeProtectedMode int

const (
	// writeProtectedOff: the stanza is absent or =0. Nothing is probed.
	writeProtectedOff writeProtectedMode = iota
	// writeProtectedDetect: the stanza is present. The device is asked, and
	// the layout applies only if it says it is write-protected. This is the
	// form to bake into an install: the writable first boot stays ordinary
	// and the layout switches on by itself once the disk is frozen, which
	// matters because /oem/grubenv cannot be edited after that.
	writeProtectedDetect
	// writeProtectedForce: =force. The layout applies without asking, for
	// testing it on a writable disk.
	writeProtectedForce
)

// parseWriteProtected reads rd.immucore.write_protected from the kernel
// cmdline:
//   - absent, =0, =false, =no      -> off
//   - bare token, =1, =true, =auto -> detect
//   - =force                       -> force
//
// The last one on the cmdline wins. Any other value counts as detect, with a
// warning, since its presence is the intent and detect cannot make a writable
// disk ephemeral.
//
// Uses exact-token matching, not ReadCMDLineArg's HasPrefix, for the reason
// ParseAutoCreateDisk gives: a prefix match would read a typo such as
// rd.immucore.write_protectedx as the flag. The same rule keeps
// rd.immucore.write_protected.cow=, the sub-key for the store size, from being
// read as the flag.
//
// A cmdline that cannot be read is reported as off, because the gate cannot be
// seen, and says so.
func parseWriteProtected() writeProtectedMode {
	cmdline, err := os.ReadFile(GetHostProcCmdline())
	if err != nil {
		KLog.Logger.Warn().Err(err).Msg("Could not read the kernel cmdline; the write-protected media layout stays off")
		return writeProtectedOff
	}

	mode := writeProtectedOff
	key := constants.CmdlineWriteProtected
	for _, tok := range strings.Fields(string(cmdline)) {
		if tok == key {
			mode = writeProtectedDetect
			continue
		}
		if !strings.HasPrefix(tok, key+"=") {
			continue
		}
		switch v := strings.TrimPrefix(tok, key+"="); v {
		case "0", "false", "no":
			mode = writeProtectedOff
		case "", "1", "true", "auto":
			mode = writeProtectedDetect
		case "force":
			mode = writeProtectedForce
		default:
			KLog.Logger.Warn().Str("value", v).Msg("Unknown value for " + key + ", reading it as enabled")
			mode = writeProtectedDetect
		}
	}
	return mode
}

// deviceReadOnly is a seam for the tests. Nothing else reassigns it.
var deviceReadOnly = blockdev.ReadOnly

// writeProtectedRetryDelay and writeProtectedRetryAttempts bound how long detection
// waits for a label to appear, the same ten seconds GetState allows for the
// same symlinks. Vars so the tests do not have to wait it out.
var (
	writeProtectedRetryDelay    = time.Second
	writeProtectedRetryAttempts = uint(10)
)

// writeProtectedCandidates are the devices the probe tries, in order, stopping at
// the first one that answers.
//
// The persistent partition first, because it is the one whose writability the
// layout turns on, and because custom partitioning can put it on a different
// disk than the rest. Its LUKS sibling next, for an encrypted install where the
// plaintext label only appears on the mapper after the unlock step, which runs
// later than this. The state and recovery partitions last: write protection is a
// whole-disk property, so on the ordinary single-disk install they give the same
// answer as persistent would, and one of them is always present.
//
// These are built as plain by-label paths rather than asked of GetState(), which
// panics after ten seconds of retries when it cannot resolve a label. That is
// fine where GetState() is called today, inside the normal-boot mount steps, but
// this function runs on every boot including live media and rd.immucore.disable,
// where there is no state label to find. A path that does not exist simply fails
// to open and we move on to the next candidate.
func writeProtectedCandidates() []string {
	labels := []string{
		sdkConstants.PersistentLabel,
		sdkConstants.PersistentLUKSLabel,
		sdkConstants.StateLabel,
		sdkConstants.RecoveryLabel,
	}
	candidates := make([]string, 0, len(labels))
	for _, l := range labels {
		candidates = append(candidates, filepath.Join("/dev/disk/by-label", l))
	}
	return candidates
}

// WriteProtected reports whether this deployment is on write-protected media, in
// which case the persistent partition is mounted through a copy-on-write
// snapshot whose store is in RAM instead of being mounted directly.
//
// The answer cannot change while immucore runs, and Fsck asks it once per mount
// attempt inside a retry loop, so it is memoized the same way blkidIsBusyBox is:
// a var rather than a bare sync.OnceValue call, so that a test can answer for
// it, wrapping a named body so that resetting it re-arms this same function
// rather than a copy.
var WriteProtected = sync.OnceValue(detectWriteProtected)

// detectWriteProtected works out whether the write-protected media layout
// applies to this boot: only when the cmdline enables it, and then only when
// the device says it is write-protected, unless the cmdline forces it.
func detectWriteProtected() bool {
	// The layout is only registered by the normal-boot and in-RAM DAGs, so the
	// question is not asked anywhere else, and every step that consults the
	// answer sees a consistent one. UKI could not answer it anyway: udevd is
	// started by the UKI DAG's own step, so no label exists before the DAG
	// runs. Live media must not carry it at all, or booting an installer ISO
	// on a unit with a frozen disk attached would write the sentinel and skip
	// the cdrom datasource stage. In-RAM boots carry live:LABEL on the cmdline
	// too, which is why DisableImmucore alone is not the test. A microvm guest
	// has no Kairos disk at all: probing would wait for labels that cannot
	// appear, and a forced answer would skip its datasource stages.
	if IsUKI() || IsMicroVM() || (!BootInRAM() && DisableImmucore()) {
		KLog.Logger.Debug().Msg("Read-only media layout is not applicable to this boot; not probing")
		return false
	}

	switch parseWriteProtected() {
	case writeProtectedOff:
		KLog.Logger.Debug().Msg("Write-protected media layout not enabled on the cmdline; not probing")
		return false
	case writeProtectedForce:
		KLog.Logger.Warn().Msg("Write-protected media layout forced on the cmdline")
		return true
	}

	// The candidates are udev symlinks. immucore.service is ordered after
	// systemd-udev-settle, which is usually enough, but settle does not wait
	// for a slow USB or SD enumeration and the ordering is a soft Wants=. So
	// the first answer is waited for, briefly, rather than concluded from one
	// look: the price of guessing "writable" on frozen media is a boot that
	// fails late, and the price of waiting is a few seconds on a boot with no
	// Kairos disk at all.
	candidates := writeProtectedCandidates()
	var answer bool
	err := retry.Do(
		func() error {
			for _, device := range candidates {
				ro, err := deviceReadOnly(device)
				if err != nil {
					KLog.Logger.Debug().Str("device", device).Err(err).
						Msg("Could not ask this device whether it is read-only, trying the next one")
					continue
				}
				answer = ro
				return nil
			}
			return errors.New("no candidate device answered")
		},
		retry.Config{
			Attempts: writeProtectedRetryAttempts,
			Delay:    retry.Fixed(writeProtectedRetryDelay),
			OnRetry: func(n uint, _ error) {
				KLog.Logger.Debug().Uint("try", n).Msg("No block device has answered whether it is read-only yet, waiting for udev")
			},
		},
	)
	if err != nil {
		// Nothing answered. Report writable, which is what every install before
		// this existed did, but say so: on genuinely write-protected media this
		// is the line that explains why the boot then behaved as if the disk
		// were writable.
		KLog.Logger.Warn().Strs("tried", candidates).
			Msg("No block device could say whether it is read-only, assuming writable media")
		return false
	}
	if answer {
		KLog.Logger.Warn().
			Msg("Device is write-protected: mounting the persistent partition through a copy-on-write snapshot held in RAM")
	}
	return answer
}

// GetState returns the disk-by-label of the state partition to mount
// This is only valid for either active/passive or normal recovery.
func GetState() string {
	var label string

	err := retry.Do(
		func() error {
			r, err := state.NewRuntimeWithLogger(KLog.Logger)
			if err != nil {
				return err
			}
			label = bootStateToImagesLabel(r.BootState)
			if label == "" {
				return errors.New("could not get label")
			}
			return nil
		},
		retry.Config{
			Attempts: 10,
			Delay:    retry.Fixed(1 * time.Second),
			OnRetry: func(n uint, _ error) {
				KLog.Logger.Debug().Uint("try", n).Msg("Cannot get state label, retrying")
			},
		},
	)
	if err != nil {
		KLog.Logger.Panic().Err(err).Msg("Could not get state label")
	}

	KLog.Logger.Debug().Str("what", label).Msg("Get state label")
	return filepath.Join("/dev/disk/by-label/", label)
}

// IsMicroVM reports whether this boot selected the microvm mode on the kernel
// command line.
func IsMicroVM() bool {
	cmdline, err := os.ReadFile(GetHostProcCmdline())
	if err != nil {
		return false
	}
	return state.DetectMicroVM(string(cmdline))
}

// RootIsFinal reports whether immucore runs inside the root the system will
// boot, and not in an initramfs next to a /sysroot. That is the case under UKI
// and on a microvm boot.
func RootIsFinal() bool {
	return IsUKI() || IsMicroVM()
}

func IsUKI() bool {
	cmdline, err := os.ReadFile(GetHostProcCmdline())
	if err != nil {
		KLog.Logger.Warn().Err(err).Msg("Error reading /proc/cmdline file " + err.Error())
		return false
	}

	return state.DetectUKIboot(string(cmdline))
}

// UkiSentinel returns the UKI sentinel name for the current boot. Booting
// from an installed system always means boot mode. Removable-media boots are
// install media by default — except under the in-RAM workflow, where the UKI
// is PXE/ISO-served on purpose and the system must behave like an installed
// Active one (installer cloud-init stages key off uki_install_mode and must
// NOT fire).
func UkiSentinel(bootedFromInstall, inRAM bool) string {
	if UkiInstallMedium(bootedFromInstall, inRAM) {
		return "uki_install_mode"
	}
	return "uki_boot_mode"
}

// UkiInstallMedium reports whether a UKI boot is install media, which is the
// condition UkiSentinel names as uki_install_mode. It is also the whole of a
// Trusted Boot medium's install intent, so the sentinel step reads it directly
// rather than comparing UkiSentinel's return against a literal.
func UkiInstallMedium(bootedFromInstall, inRAM bool) bool {
	return !bootedFromInstall && !inRAM
}

// SkipUKIUnlock decides whether the UKI unlock step should skip unlocking
// partitions. Removable-media boots normally have nothing to unlock — but the
// in-RAM workflow boots from removable/network media by design and still owns
// encrypted OEM/persistent partitions on disk.
func SkipUKIUnlock(bootedFromInstall, inRAM bool) bool {
	return !bootedFromInstall && !inRAM
}

// BootInRAM returns true when the kernel cmdline enables the in-RAM workflow
// (kairos.ram token). Wraps kairos-sdk's DetectInRAM and honors the
// HOST_PROC_CMDLINE seam so tests can drive it. Used only for dispatch in
// main.go; every step in the DAG should read State.InRAM instead.
func BootInRAM() bool {
	cmdline, err := os.ReadFile(GetHostProcCmdline())
	if err != nil {
		KLog.Logger.Warn().Err(err).Msg("Error reading /proc/cmdline file " + err.Error())
		return false
	}
	return state.DetectInRAM(string(cmdline))
}

// CommandWithPath runs a command adding the usual PATH to environment
// Useful under UKI as there is nothing setting the PATH.
func CommandWithPath(c string) (string, error) {
	cmd := exec.Command("/bin/sh", "-c", c)
	cmd.Env = os.Environ()
	pathAppend := "/usr/bin:/usr/sbin:/bin:/sbin"
	// try to extract any existing path from the environment
	for _, env := range cmd.Env {
		splitted := strings.Split(env, "=")
		if splitted[0] == "PATH" {
			pathAppend = fmt.Sprintf("%s:%s", pathAppend, splitted[1])
		}
	}
	cmd.Env = append(cmd.Env, fmt.Sprintf("PATH=%s", pathAppend))
	o, err := cmd.CombinedOutput()
	return string(o), err
}

// PrepareCommandWithPath prepares a cmd with the proper env
// For running under yip.
func PrepareCommandWithPath(c string) *exec.Cmd {
	cmd := exec.Command("/bin/sh", "-c", c)
	cmd.Env = os.Environ()
	pathAppend := constants.PathAppend
	// try to extract any existing path from the environment
	for _, env := range cmd.Env {
		splitted := strings.Split(env, "=")
		if splitted[0] == constants.PATH {
			pathAppend = fmt.Sprintf("%s:%s", pathAppend, splitted[1])
		}
	}
	cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", constants.PATH, pathAppend))
	return cmd
}

// GetHostProcCmdline returns the path to /proc/cmdline
// Mainly used to override the cmdline during testing.
func GetHostProcCmdline() string {
	proc := os.Getenv("HOST_PROC_CMDLINE")
	if proc == "" {
		return "/proc/cmdline"
	}
	return proc
}

// RenderFailureSummary builds a human-readable boot failure summary.
// It is intentionally separate from the shell-exec logic so it can be unit
// tested without exec-ing anything. reason is the caller-provided context
// describing which operation failed (may be empty). logDir is the directory the
// summary points operators at for logs; pass the same dir given to
// WriteFailureSummary so the displayed path matches where the summary lands.
func RenderFailureSummary(reason, logDir string) string {
	var b strings.Builder

	reason = normalizeFailureReason(reason)

	// Read the kernel cmdline best-effort; do not fail the summary if it errors.
	cmdline, err := os.ReadFile(GetHostProcCmdline())
	cmdlineStr := strings.TrimSpace(string(cmdline))
	if err != nil || cmdlineStr == "" {
		cmdlineStr = "(unavailable)"
	}

	b.WriteString("========================================\n")
	b.WriteString("        IMMUCORE BOOT FAILED\n")
	b.WriteString("========================================\n")
	fmt.Fprintf(&b, "Reason:  %s\n", reason)
	fmt.Fprintf(&b, "Cmdline: %s\n", cmdlineStr)
	fmt.Fprintf(&b, "Logs:    %s\n", logDir)
	b.WriteString("----------------------------------------\n")
	b.WriteString("Inspect logs above, then exit this shell to retry or reboot.\n")
	b.WriteString("========================================\n")

	return b.String()
}

// normalizeFailureReason returns a human-readable reason, substituting a
// placeholder when the caller did not provide one. Shared so the structured
// log and the rendered/persisted summary stay consistent.
func normalizeFailureReason(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return "unknown failure (no reason provided)"
	}
	return reason
}

// WriteFailureSummary writes the rendered summary to a file under dir,
// creating dir if needed. Returns the path written.
func WriteFailureSummary(dir, summary string) (string, error) {
	if err := os.MkdirAll(dir, 0755); err != nil { // #nosec G301 -- log dir, world readable is fine
		return "", err
	}
	// 0600: the summary embeds the kernel cmdline, which can carry secrets
	// (tokens, KMS passwords, keys). Keep it root-only so non-root readers on the
	// booted system cannot harvest them from the persisted file.
	path := filepath.Join(dir, "boot_failure.log")
	if err := os.WriteFile(path, []byte(summary), 0600); err != nil {
		return "", err
	}
	return path, nil
}

// DropToEmergencyShellWithError prints a structured failure summary to stderr,
// persists it under the log dir, and then drops to the emergency shell.
// reason describes the operation that failed.
func DropToEmergencyShellWithError(reason string) {
	reason = normalizeFailureReason(reason)
	summary := RenderFailureSummary(reason, constants.LogDir)

	// Always print to stderr so it is visible even if logging is misconfigured.
	// RenderFailureSummary already ends in a newline; use Fprint to avoid a
	// trailing blank line.
	_, _ = fmt.Fprint(os.Stderr, summary)

	// Mirror into the structured log.
	KLog.Logger.Error().Str("reason", reason).Msg("immucore boot failed, dropping to emergency shell")

	// Best-effort persist to the log dir.
	if path, err := WriteFailureSummary(constants.LogDir, summary); err != nil {
		KLog.Logger.Warn().Err(err).Msg("could not write boot failure summary to log dir")
	} else {
		KLog.Logger.Info().Str("path", path).Msg("wrote boot failure summary")
	}

	DropToEmergencyShell()
}

// shellEnvWithPath returns the environment for a shell we hand the console to,
// with the usual PATH appended: under UKI there is nothing else setting one.
func shellEnvWithPath() []string {
	env := os.Environ()
	// try to extract any existing path from the environment
	pathAppend := constants.PathAppend
	for _, e := range env {
		splitted := strings.Split(e, "=")
		if splitted[0] == constants.PATH {
			pathAppend = fmt.Sprintf("%s:%s", pathAppend, splitted[1])
		}
	}
	return append(env, fmt.Sprintf("%s=%s", constants.PATH, pathAppend))
}

func DropToEmergencyShell() {
	env := shellEnvWithPath()
	if err := syscall.Exec("/bin/bash", []string{"/bin/bash"}, env); err != nil {
		if err := syscall.Exec("/bin/sh", []string{"/bin/sh"}, env); err != nil {
			if err := syscall.Exec("/sysroot/bin/bash", []string{"/sysroot/bin/bash"}, env); err != nil {
				if err := syscall.Exec("/sysroot/bin/sh", []string{"/sysroot/bin/sh"}, env); err != nil {
					KLog.Logger.Fatal().Msg("Could not drop to emergency shell")
				}
			}
		}
	}
}

// PCRExtend extends the given pcr with the give data.
func PCRExtend(pcr int, data []byte) error {
	// Mirror the legacy transport.OpenTPM() default path search:
	// resource-managed device first, then the raw TPM device.
	t, err := linuxtpm.Open("/dev/tpmrm0")
	if err != nil {
		t, err = linuxtpm.Open("/dev/tpm0")
		if err != nil {
			return err
		}
	}
	defer func(t transport.TPMCloser) {
		_ = t.Close()
	}(t)
	digest := sha256.Sum256(data)
	pcrHandle := tpm2.PCRExtend{
		PCRHandle: tpm2.AuthHandle{
			Handle: tpm2.TPMHandle(pcr),
			Auth:   tpm2.PasswordAuth(nil),
		},
		Digests: tpm2.TPMLDigestValues{
			Digests: []tpm2.TPMTHA{
				{
					HashAlg: tpm2.TPMAlgSHA256,
					Digest:  digest[:],
				},
			},
		},
	}

	if _, err = pcrHandle.Execute(t); err != nil {
		return err
	}

	return nil
}

// Copy copies src to dst like the cp command.
func Copy(src, dst string) error {
	if dst == src {
		return os.ErrInvalid
	}

	srcF, err := os.Open(src)
	if err != nil {
		return err
	}
	defer srcF.Close()

	info, err := srcF.Stat()
	if err != nil {
		return err
	}

	dstF, err := os.OpenFile(dst, os.O_RDWR|os.O_CREATE|os.O_TRUNC, info.Mode())
	if err != nil {
		return err
	}
	defer dstF.Close()

	if _, err := io.Copy(dstF, srcF); err != nil {
		return err
	}
	return nil
}

// silenceConsole is the best-effort stack that gets the console to itself
// before HaltWithBanner paints the failure screen. Failure of any single step
// is fine, this is UX polish and not a correctness step, which is why nothing
// here returns an error.
//
// The steps, in the order they have to happen:
//
//  1. The boot splash animates on /dev/tty1 until something stops it, and it
//     repaints every frame, so it would scroll the banner straight off the
//     screen. Its unit conflicts with emergency.target, but this screen does
//     not go through emergency.target, so stop it by name.
//
//     First, and the order is load-bearing: the splash quiets the kernel
//     loglevel itself while it draws and restores the old value on the way
//     out, so stopping it after step 2 would undo step 2.
//
//  2. Kernel console loglevel → EMERG-only. Kills `dmesg`-style noise.
//
//  3. systemd's own logging → target null. Kills its journal-to-console
//     bridge.
//
//  4. systemd's PID 1 ShowStatus → off via SIGRTMIN+21 (the show-status
//     OVERRIDE; the cylon job ticker re-enables the plain state on every tick
//     so only the override sticks; D-Bus is not reachable from the initrd).
//     See signalShowStatusOff for the musl/glibc signal-number dance.
//
//  5. plymouth (if installed) re-enables status output on its own. Quit it
//     defensively.
//
// run, writePrintk and showStatusOff are injected so a test can assert the
// order without signalling PID 1 or writing to /proc.
func silenceConsole(run func(argv ...string), writePrintk func(level string), showStatusOff func()) {
	run("systemctl", "stop", splashUnitName)
	writePrintk("1 4 1 7\n")
	run("systemctl", "log-target", "null")
	showStatusOff()
	run("plymouth", "quit", "--retain-splash")
}

// splashUnitName is the boot splash unit, named identically in the initramfs
// (kairos-init's 50kairos-splash dracut module) and in the booted system.
const splashUnitName = "kairos-splash.service"
