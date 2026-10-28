package uki

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// upgradeLockPath is the file that serializes upgrades. /run is empty after a
// reboot, which is when a lock held by a process that no longer exists would
// otherwise matter. A variable so that tests can use a temporary directory.
var upgradeLockPath = "/run/kairos-uki-upgrade.lock"

// lockUpgrade takes an exclusive lock on path without waiting. Two upgrades
// share the staging directory and the files they replace, so the second one
// is refused rather than run alongside the first. The returned function
// releases the lock.
func lockUpgrade(path string) (release func() error, err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening the upgrade lock %s: %w", path, err)
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, fmt.Errorf("another upgrade is running (it holds %s)", path)
		}
		return nil, fmt.Errorf("locking %s: %w", path, err)
	}
	// Closing the file drops the lock.
	return f.Close, nil
}
