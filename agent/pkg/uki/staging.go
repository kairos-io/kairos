package uki

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/kairos-io/kairos/v4/agent/pkg/constants"
	fsutils "github.com/kairos-io/kairos/v4/agent/pkg/utils/fs"
	sdkFs "github.com/kairos-io/kairos/v4/sdk/types/fs"
)

// upgradeStagingDirName is the directory on the EFI partition where an upgrade
// source is unpacked while it is still unchecked. It is a directory of the
// partition itself so that promoting it is a rename and the files are counted
// by the free space check. Its name starts with a dot so that nothing reads it
// as an entry.
const upgradeStagingDirName = ".kairos-upgrade-staging"

// promoteStaged moves every file under stagingDir to the same relative path
// under efiDir, replacing a file that is already there, and then removes
// stagingDir. It is the step that makes an unpacked upgrade source visible to
// the boot manager, so it runs only after the source has been accepted.
func promoteStaged(fs sdkFs.KairosFS, stagingDir, efiDir string) error {
	err := fsutils.WalkDirFs(fs, stagingDir, func(path string, info os.DirEntry, err error) error {
		if err != nil {
			return err
		}

		rel, err := filepath.Rel(stagingDir, path)
		if err != nil {
			return err
		}
		target := filepath.Join(efiDir, rel)

		if info.IsDir() {
			return fsutils.MkdirAll(fs, target, constants.DirPerm)
		}

		if err := fs.Rename(path, target); err != nil {
			return fmt.Errorf("moving %s to %s: %w", path, target, err)
		}
		return nil
	})
	if err != nil {
		return err
	}

	return fs.RemoveAll(stagingDir)
}
