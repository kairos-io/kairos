package state

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"slices"

	internalUtils "github.com/kairos-io/kairos/v4/immucore/internal/utils"
	"github.com/kairos-io/kairos/v4/sdk/state"

	"github.com/foxboron/go-uefi/efi/attributes"
	"github.com/foxboron/go-uefi/efi/util"
	"github.com/foxboron/go-uefi/efivar"
	"github.com/foxboron/go-uefi/efivarfs"
)

// ukiFallbackEntryArg names a systemd-boot entry, by its entry identifier
// (for example "kairos-standard.conf"), that boots the install media without
// Trusted Boot. AuroraBoot sets it on the UKI of an ISO that also carries a
// standard (GRUB) installer. With it set, booting that ISO on a machine that
// cannot run Trusted Boot starts the standard installer instead of halting.
const ukiFallbackEntryArg = "rd.immucore.uki.fallback-entry="

// ukiFallbackEntry returns the entry named by rd.immucore.uki.fallback-entry,
// or "" when the flag is not set.
func ukiFallbackEntry() string {
	values := internalUtils.ReadCMDLineArg(ukiFallbackEntryArg)
	if len(values) == 0 {
		return ""
	}
	return values[len(values)-1]
}

// loaderEntries is the value of systemd-boot's LoaderEntries variable: the
// identifiers of every entry in the boot menu, each a NUL-terminated UTF-16
// string.
type loaderEntries []string

func (l *loaderEntries) Unmarshal(b *bytes.Buffer) error {
	for b.Len() > 0 {
		raw := util.ReadNullString(b)
		if len(raw) == 0 {
			continue
		}
		entry, err := util.ParseUtf16Var(bytes.NewBuffer(raw))
		if err != nil {
			return err
		}
		*l = append(*l, entry)
	}
	return nil
}

// efiString marshals a NUL-terminated UTF-16 string, the format of
// LoaderEntryOneShot.
type efiString string

func (s efiString) Marshal(b *bytes.Buffer) {
	b.Write(s.Bytes())
}

func (s efiString) Bytes() []byte {
	return util.MarshalUtf16Var(string(s))
}

// loaderEntryOneShot is systemd-boot's LoaderEntryOneShot with the attributes
// bootctl set-oneshot writes. go-uefi declares it volatile, and firmware
// refuses to create a volatile variable once the OS runs (EINVAL).
var loaderEntryOneShot = efivar.Efivar{
	Name: efivar.LoaderEntryOneShot.Name,
	GUID: efivar.LoaderEntryOneShot.GUID,
	Attributes: attributes.EFI_VARIABLE_NON_VOLATILE |
		attributes.EFI_VARIABLE_BOOTSERVICE_ACCESS |
		attributes.EFI_VARIABLE_RUNTIME_ACCESS,
}

// errFallbackEntryNotInMenu means the boot loader did not list the fallback
// entry. Setting LoaderEntryOneShot to it would boot the UKI again and loop.
var errFallbackEntryNotInMenu = errors.New("the boot loader does not list this entry")

// scheduleUKIFallback makes systemd-boot start entry on the next boot only.
// It refuses an entry that the boot loader did not list in LoaderEntries.
func scheduleUKIFallback(vars efivarfs.EFIVars, entry string) error {
	var entries loaderEntries
	if err := vars.GetVar(efivar.LoaderEntries, &entries); err != nil {
		return fmt.Errorf("reading LoaderEntries: %w", err)
	}
	if !slices.Contains(entries, entry) {
		return fmt.Errorf("%q: %w (listed: %v)", entry, errFallbackEntryNotInMenu, []string(entries))
	}
	if err := vars.WriteVar(loaderEntryOneShot, efiString(entry)); err != nil {
		return fmt.Errorf("writing LoaderEntryOneShot: %w", err)
	}
	return nil
}

// ukiFallbackApplies reports whether this boot may hand over to the fallback
// entry: the flag names one, and the system booted from install media.
// An installed system never falls back: it has no standard installer, and
// on an installed system a missing Secure Boot is a fault to stop at.
func ukiFallbackApplies() (string, bool) {
	entry := ukiFallbackEntry()
	if entry == "" {
		return "", false
	}
	if state.EfiBootFromInstall(internalUtils.KLog.Logger) {
		internalUtils.KLog.Logger.Info().Str("entry", entry).Msg("booted from an installed system, not falling back to the installer without Trusted Boot")
		return "", false
	}
	return entry, true
}

// tryUKIStandardFallback reboots into the fallback entry when this boot may
// use one. It returns when there is no fallback, so the caller keeps its
// normal failure path.
func tryUKIStandardFallback(reason string) {
	entry, ok := ukiFallbackApplies()
	if !ok {
		internalUtils.KLog.Logger.Info().Str("reason", reason).Msg("no installer without Trusted Boot to fall back to")
		return
	}
	if err := scheduleUKIFallback(efivarfs.NewFS().UnsetImmutable(), entry); err != nil {
		internalUtils.KLog.Logger.Warn().Err(err).Str("entry", entry).Msg("cannot boot the installer without Trusted Boot")
		return
	}
	internalUtils.RebootWithMessage(fmt.Sprintf("%s: Trusted Boot is not available. Rebooting into the installer without Trusted Boot (%s)", reason, entry))
}

// leaveInitrdPCRFailure is the emergency-shell reason for a failed PCR
// extension when leaving the initramfs. On install media that carries a
// standard installer, a missing TPM gets an explanation of how to reach it:
// Secure Boot is on at this point, and the standard installer only boots with
// Secure Boot off, so rebooting into it here would fail and loop back.
func leaveInitrdPCRFailure(err error) string {
	reason := fmt.Sprintf("failed to extend PCR (leave-initrd): %v", err)
	if !errors.Is(err, os.ErrNotExist) {
		return reason
	}
	if _, ok := ukiFallbackApplies(); !ok {
		return reason
	}
	return reason + ". No TPM 2.0 device was found, and Trusted Boot needs one. To install without Trusted Boot, turn Secure Boot off in the firmware settings and boot this media again"
}
