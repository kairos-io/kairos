package uki

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/kairos-io/kairos/auroraboot/pkg/utils"
)

// A UKI ISO built with Options.StandardISO also carries the standard (GRUB)
// installer of the same OS, so one ISO installs on every machine:
//
//   - Legacy BIOS boots the standard installer through the El Torito BIOS
//     image of the standard ISO.
//   - UEFI boots systemd-boot. Its default entry is the UKI. A second entry,
//     standardEntryID, chainloads the GRUB EFI binary of the standard ISO.
//   - The UKI carries rd.immucore.uki.fallback-entry=standardEntryID. When
//     immucore finds Secure Boot off while booting from this media, it makes
//     systemd-boot start that entry once and reboots, so the standard
//     installer starts on its own.
//
// The ISO carries no GPT EFI partition on purpose: systemd-boot records a
// partition UUID for one, and immucore then takes the media for an installed
// disk.

const (
	// standardEntryID is the systemd-boot entry identifier of the standard
	// installer, and the file name of its entry in loader/entries.
	standardEntryID = "kairos-standard.conf"
	// standardEntrySortKey sorts the standard entry after every UKI entry,
	// whose sort keys start with the EFI file name, so the UKI stays the
	// default.
	standardEntrySortKey = "zz-standard"
	// ukiFallbackEntryArg is the immucore flag naming the entry to boot when
	// this machine cannot run Trusted Boot.
	ukiFallbackEntryArg = "rd.immucore.uki.fallback-entry"
	// ukiISOVolumeID is the volume label of every UKI ISO. immucore finds the
	// install media by it, so the standard half has to look for it too.
	ukiISOVolumeID = "UKI_ISO_INSTALL"
	// standardBIOSBootImage and standardBIOSHybridMBR are the BIOS boot
	// files a standard x86 ISO carries. Other architectures have none.
	standardBIOSBootImage = "boot/eltorito.img"
	standardBIOSHybridMBR = "boot/boot_hybrid.img"
	// standardEFIImage is the FAT image of the standard ISO that holds its
	// GRUB EFI binaries and their grub.cfg files.
	standardEFIImage = "boot/uefi.img"
	// standardGRUBConfig is the main GRUB config of the standard ISO.
	standardGRUBConfig = "boot/grub2/grub.cfg"
)

// standardFallbackCmdline is the cmdline addition that makes immucore boot
// the standard installer on a machine without Trusted Boot.
func standardFallbackCmdline() string {
	return fmt.Sprintf("%s=%s", ukiFallbackEntryArg, standardEntryID)
}

// standardEntryConf is the systemd-boot entry that chainloads GRUB.
func standardEntryConf(bootBranding, grubEFIName string) string {
	return fmt.Sprintf("title %s (standard install, no Trusted Boot)\nsort-key %s\nefi /EFI/BOOT/%s\n", bootBranding, standardEntrySortKey, grubEFIName)
}

// grubEFINames lists the names a standard ISO gives its GRUB EFI binary, in
// order of preference. The grub one comes first: on a distribution with shim
// the boot one is shim, which only loads a GRUB that sits next to it.
func grubEFINames(arch string) ([]string, error) {
	fallback, err := utils.EfiFallbackName(arch)
	if err != nil {
		return nil, err
	}
	suffix := strings.TrimPrefix(strings.ToLower(fallback), "boot")
	return []string{"grub" + suffix, strings.ToLower(fallback)}, nil
}

// standardISO is a standard installer ISO extracted into the UKI ISO tree.
type standardISO struct {
	// grubEFI is the GRUB EFI binary to chainload, outside the ISO tree.
	grubEFI string
	// grubEFIName is the name it gets in the ESP, next to systemd-boot.
	grubEFIName string
	// bios is true when the standard ISO can boot on legacy BIOS.
	bios bool
}

// stageStandardISO extracts the standard ISO into isoDir and prepares it to
// live inside the UKI ISO. workDir receives the files that go into the ESP.
func stageStandardISO(isoPath, isoDir, workDir, arch string) (standardISO, error) {
	var s standardISO
	volumeID, err := isoVolumeID(isoPath)
	if err != nil {
		return s, err
	}
	if out, err := exec.Command("xorriso", "-osirrox", "on", "-indev", "stdio:"+isoPath, "-extract", "/", isoDir).CombinedOutput(); err != nil {
		return s, fmt.Errorf("extracting the standard ISO %s: %w\n%s", isoPath, err, out)
	}
	// xorriso keeps the read-only modes of the ISO, and later steps write into
	// this tree.
	if err := makeTreeWritable(isoDir); err != nil {
		return s, err
	}
	// The config.yaml of the UKI build is the one the ISO boots with, on both
	// halves, so a config.yaml from the standard ISO must not linger.
	if err := os.Remove(filepath.Join(isoDir, "config.yaml")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return s, err
	}
	if err := relabelGRUBConfig(filepath.Join(isoDir, standardGRUBConfig), volumeID, ukiISOVolumeID); err != nil {
		return s, err
	}

	// The FAT image holds the GRUB EFI binaries and their grub.cfg files.
	efiTree := filepath.Join(workDir, "standard-efi")
	if err := os.MkdirAll(efiTree, 0o755); err != nil {
		return s, err
	}
	if out, err := exec.Command("mcopy", "-s", "-n", "-i", filepath.Join(isoDir, standardEFIImage), "::/", efiTree).CombinedOutput(); err != nil {
		return s, fmt.Errorf("extracting %s of the standard ISO: %w\n%s", standardEFIImage, err, out)
	}
	names, err := grubEFINames(arch)
	if err != nil {
		return s, err
	}
	if s.grubEFI, s.grubEFIName, err = findGRUBEFI(filepath.Join(efiTree, "EFI", "BOOT"), names); err != nil {
		return s, err
	}
	// GRUB chainloaded from the UKI ESP resolves its prefix against the ISO
	// file system, not against the ESP it was loaded from. Its grub.cfg files
	// live in the standard EFI image, so mirror them into the ISO tree.
	if err := mirrorGRUBConfigs(efiTree, isoDir); err != nil {
		return s, err
	}

	_, errBoot := os.Stat(filepath.Join(isoDir, standardBIOSBootImage))
	_, errMBR := os.Stat(filepath.Join(isoDir, standardBIOSHybridMBR))
	s.bios = errBoot == nil && errMBR == nil
	return s, nil
}

// isoVolumeID reads the volume label of an ISO.
func isoVolumeID(isoPath string) (string, error) {
	out, err := exec.Command("xorriso", "-indev", "stdio:"+isoPath, "-pvd_info").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("reading the volume label of %s: %w\n%s", isoPath, err, out)
	}
	for _, line := range strings.Split(string(out), "\n") {
		key, value, ok := strings.Cut(line, ":")
		if ok && strings.TrimSpace(key) == "Volume Id" {
			return strings.TrimSpace(value), nil
		}
	}
	return "", fmt.Errorf("%s has no volume label", isoPath)
}

// relabelGRUBConfig points the live root of the standard GRUB entries at the
// volume label of the combined ISO.
func relabelGRUBConfig(path, from, to string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading the standard GRUB config: %w", err)
	}
	old := "CDLABEL=" + from
	if !strings.Contains(string(data), old) {
		return fmt.Errorf("the standard GRUB config %s does not boot from %s", path, old)
	}
	return os.WriteFile(path, []byte(strings.ReplaceAll(string(data), old, "CDLABEL="+to)), 0o644)
}

// findGRUBEFI returns the first of names found in dir, matched without
// regard to case as FAT does, and the name it gets in the ESP.
func findGRUBEFI(dir string, names []string) (string, string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", "", fmt.Errorf("the standard ISO has no EFI/BOOT in %s: %w", standardEFIImage, err)
	}
	for _, name := range names {
		for _, e := range entries {
			if !e.IsDir() && strings.EqualFold(e.Name(), name) {
				return filepath.Join(dir, e.Name()), name, nil
			}
		}
	}
	return "", "", fmt.Errorf("the standard ISO has no GRUB EFI binary: none of %v in %s", names, standardEFIImage)
}

// mirrorGRUBConfigs copies every grub.cfg under efiTree to the same path in
// isoDir, keeping a file that is already there.
func mirrorGRUBConfigs(efiTree, isoDir string) error {
	return filepath.WalkDir(efiTree, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.EqualFold(d.Name(), "grub.cfg") {
			return nil
		}
		rel, err := filepath.Rel(efiTree, path)
		if err != nil {
			return err
		}
		target := filepath.Join(isoDir, rel)
		if _, err := os.Stat(target); err == nil {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}

func makeTreeWritable(dir string) error {
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return os.Chmod(path, info.Mode().Perm()|0o200)
	})
}

// isoXorrisoArgs returns the xorriso arguments that write isoDir to output.
// efiImage is the ESP image, relative to isoDir. With bios, the ISO also
// boots on legacy BIOS through the GRUB El Torito image of the standard ISO.
func isoXorrisoArgs(isoDir, efiImage, output string, bios bool) []string {
	args := []string{"-as", "mkisofs", "-V", ukiISOVolumeID}
	if !bios {
		return append(args, "-isohybrid-gpt-basdat", "-e", efiImage, "-no-emul-boot", "-o", output, isoDir)
	}
	return append(args,
		"-J", "-joliet-long",
		"--grub2-mbr", filepath.Join(isoDir, standardBIOSHybridMBR),
		"-partition_offset", "16",
		"--mbr-force-bootable",
		"-b", standardBIOSBootImage, "-no-emul-boot", "-boot-load-size", "4", "-boot-info-table", "--grub2-boot-info",
		"-eltorito-alt-boot",
		"-e", efiImage, "-no-emul-boot",
		"--boot-catalog-hide",
		"-o", output, isoDir,
	)
}
