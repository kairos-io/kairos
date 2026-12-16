package uki

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/kairos-io/kairos/v4/agent/pkg/constants"
	fsutils "github.com/kairos-io/kairos/v4/agent/pkg/utils/fs"
	sdkFs "github.com/kairos-io/kairos/v4/sdk/types/fs"
)

// promoteStaged moves every file under stagingDir to the same relative path
// under efiDir, replacing a file that is already there, and then removes
// stagingDir. It is the step that makes an unpacked upgrade source visible to
// the boot manager, so it runs only after the source has been accepted.
//
// A file that is replaced is kept under constants.UkiUpgradeBackupDir until the
// last file is in place. If any move fails, the files already moved are taken
// back out and the replaced ones are restored, so the partition is left as it
// was found and the error says what failed.
func promoteStaged(fs sdkFs.KairosFS, stagingDir, efiDir string) (err error) {
	staged, err := stagedFiles(fs, stagingDir)
	if err != nil {
		return err
	}

	// Refuse before anything changes when a destination is a directory.
	for _, rel := range staged {
		if info, statErr := fs.Stat(filepath.Join(efiDir, rel)); statErr == nil && info.IsDir() {
			return fmt.Errorf("cannot replace the directory %s with a file", filepath.Join(efiDir, rel))
		}
	}

	backupDir := filepath.Join(efiDir, constants.UkiUpgradeBackupDir)
	if err = fs.RemoveAll(backupDir); err != nil {
		return fmt.Errorf("removing a backup directory left by an earlier upgrade: %w", err)
	}

	// replaced lists the files that existed before, created the ones that did not.
	var replaced, created []string
	defer func() {
		if err != nil {
			err = rollbackPromotion(fs, efiDir, backupDir, replaced, created, err)
		}
		_ = fs.RemoveAll(backupDir)
	}()

	for _, rel := range staged {
		target := filepath.Join(efiDir, rel)
		if err = fsutils.MkdirAll(fs, filepath.Dir(target), constants.DirPerm); err != nil {
			return fmt.Errorf("creating the directory for %s: %w", target, err)
		}

		if _, statErr := fs.Stat(target); statErr == nil {
			backup := filepath.Join(backupDir, rel)
			if err = fsutils.MkdirAll(fs, filepath.Dir(backup), constants.DirPerm); err != nil {
				return fmt.Errorf("creating the backup directory for %s: %w", target, err)
			}
			if err = fs.Rename(target, backup); err != nil {
				return fmt.Errorf("keeping a copy of %s: %w", target, err)
			}
			replaced = append(replaced, rel)
		} else {
			created = append(created, rel)
		}

		if err = fs.Rename(filepath.Join(stagingDir, rel), target); err != nil {
			return fmt.Errorf("moving %s to %s: %w", filepath.Join(stagingDir, rel), target, err)
		}
	}

	// Every file is in place. What is left of the staging directory is empty
	// directories, and a failure to remove them is not a reason to undo the move.
	_ = fs.RemoveAll(stagingDir)
	return nil
}

// stagedFiles lists the files under dir, relative to it.
func stagedFiles(fs sdkFs.KairosFS, dir string) ([]string, error) {
	var files []string
	err := fsutils.WalkDirFs(fs, dir, func(path string, info os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		files = append(files, rel)
		return nil
	})
	return files, err
}

// rollbackPromotion undoes a promotion that failed with cause. It returns
// cause, with the failures of the undo added to it.
func rollbackPromotion(fs sdkFs.KairosFS, efiDir, backupDir string, replaced, created []string, cause error) error {
	for _, rel := range created {
		// The file may never have been moved, so a missing one is fine.
		_ = fs.Remove(filepath.Join(efiDir, rel))
	}
	for _, rel := range replaced {
		target := filepath.Join(efiDir, rel)
		_ = fs.Remove(target)
		if err := fs.Rename(filepath.Join(backupDir, rel), target); err != nil {
			cause = fmt.Errorf("%w; restoring %s also failed: %v", cause, target, err)
		}
	}
	return cause
}
