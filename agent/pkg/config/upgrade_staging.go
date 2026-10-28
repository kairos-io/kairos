package config

import (
	"io/fs"
	"path/filepath"

	"github.com/kairos-io/kairos/v4/agent/pkg/constants"
)

// staleUpgradeStagingMiB returns the space, in MiB rounded up, that the
// staging directory of an earlier upgrade holds on the EFI partition mounted at
// mountPoint. The next upgrade removes that directory before it unpacks
// anything, so the space is free for it.
func staleUpgradeStagingMiB(mountPoint string) uint64 {
	var bytes int64
	_ = filepath.WalkDir(filepath.Join(mountPoint, constants.UkiUpgradeStagingDir), func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			bytes += info.Size()
		}
		return nil
	})
	return uint64((bytes + (1<<20 - 1)) >> 20)
}
