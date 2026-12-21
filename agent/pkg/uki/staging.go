package uki

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/kairos-io/kairos/v4/agent/pkg/constants"
	fsutils "github.com/kairos-io/kairos/v4/agent/pkg/utils/fs"
	sdkFs "github.com/kairos-io/kairos/v4/sdk/types/fs"
)

// promoteStaged moves every file under stagingDir to the same relative path
// under efiDir, replacing a file that is already there, and then removes
// stagingDir. It is the step that makes an unpacked upgrade source visible to
// the boot manager, so it runs only after the source has been accepted.
//
// A file that is replaced is first copied to constants.UkiUpgradeBackupDir, and
// the staged file is then renamed over it, so a path that had a file never
// stands empty. If any move fails, the files already moved are taken back out
// and the replaced ones are restored, so the partition is left as it was found
// and the error says what failed. When a restore fails too, the backup
// directory stays and the error names it. The next promotion removes it, since
// every path that had a file still has one.
// A leftover file of the unassigned artifact set is replaced without a backup.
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

	// replaced lists the files that were backed up, created the ones that were
	// not, which rollback removes.
	var replaced, created []string
	defer func() {
		if err == nil {
			_ = fs.RemoveAll(backupDir)
			return
		}
		var restored bool
		err, restored = rollbackPromotion(fs, efiDir, backupDir, replaced, created, err)
		if restored {
			_ = fs.RemoveAll(backupDir)
		}
	}()

	for _, rel := range staged {
		target := filepath.Join(efiDir, rel)
		if err = fsutils.MkdirAll(fs, filepath.Dir(target), constants.DirPerm); err != nil {
			return fmt.Errorf("creating the directory for %s: %w", target, err)
		}

		_, statErr := fs.Stat(target)
		switch {
		case statErr == nil && isUnassignedArtifact(rel):
			// The rotation that follows deletes and rewrites this set, so a
			// leftover one is not worth a second full-size copy on a partition
			// that is sized for three.
			created = append(created, rel)
		case statErr == nil:
			backup := filepath.Join(backupDir, rel)
			if err = fsutils.MkdirAll(fs, filepath.Dir(backup), constants.DirPerm); err != nil {
				return fmt.Errorf("creating the backup directory for %s: %w", target, err)
			}
			if err = copyWithinFs(fs, target, backup); err != nil {
				return fmt.Errorf("keeping a copy of %s: %w", target, err)
			}
			replaced = append(replaced, rel)
		case os.IsNotExist(statErr):
			created = append(created, rel)
		default:
			err = statErr
			return fmt.Errorf("checking %s: %w", target, err)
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
// cause, with the failures of the undo added to it, and whether every replaced
// file is back in place. When it is not, the backup directory still holds the
// rest and the returned error names it.
func rollbackPromotion(fs sdkFs.KairosFS, efiDir, backupDir string, replaced, created []string, cause error) (error, bool) {
	for _, rel := range created {
		// The file may never have been moved, so a missing one is fine.
		_ = fs.Remove(filepath.Join(efiDir, rel))
	}
	restored := true
	for _, rel := range replaced {
		target := filepath.Join(efiDir, rel)
		// The rename replaces whatever is at the target, so the path is never
		// empty.
		if err := fs.Rename(filepath.Join(backupDir, rel), target); err != nil {
			restored = false
			cause = fmt.Errorf("%w; restoring %s also failed: %v", cause, target, err)
		}
	}
	if !restored {
		cause = fmt.Errorf("%w; the original files are kept in %s", cause, backupDir)
	}
	return cause, restored
}

// isUnassignedArtifact reports whether rel names a file of the artifact set
// that has no role yet, the one the rotation consumes.
func isUnassignedArtifact(rel string) bool {
	return strings.HasPrefix(filepath.Base(rel), UnassignedArtifactRole)
}

// copyWithinFs copies the file src to dst on fs and flushes it to the device.
func copyWithinFs(fs sdkFs.KairosFS, src, dst string) (err error) {
	in, err := fs.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := fs.Create(dst)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()

	if _, err = io.Copy(out, in); err != nil {
		return err
	}
	return out.Sync()
}
