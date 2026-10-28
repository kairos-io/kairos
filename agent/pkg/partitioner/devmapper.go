/*
Copyright © 2026 Kairos authors

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package partitioner

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/diskfs/go-diskfs/disk"
)

// sysBlockDir is where the kernel lists block devices.
var sysBlockDir = "/sys/block"

// reReadFailurePrefix starts the error go-diskfs returns when the table was
// written but neither BLKRRPART nor the BLKPG fallback made the kernel pick
// it up.
const reReadFailurePrefix = "unable to re-read the partition table"

// IsDeviceMapper reports whether device is a device-mapper disk, such as a
// multipath map. Symlinks like /dev/mapper/mpatha are resolved to the dm-N
// node first.
func IsDeviceMapper(device string) bool {
	resolved, err := filepath.EvalSymlinks(device)
	if err != nil {
		resolved = device
	}
	name := filepath.Base(resolved)
	if strings.HasPrefix(name, "dm-") {
		return true
	}
	_, err = os.Stat(filepath.Join(sysBlockDir, name, "dm"))
	return err == nil
}

// IsReReadFailure reports whether err is go-diskfs failing to make the kernel
// re-read a partition table it already wrote to disk. The kernel does not
// scan a device-mapper disk for partitions, so on such a disk this error is
// expected and the partition devices come from kpartx instead.
func IsReReadFailure(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, disk.ErrReReadDeferred) {
		return true
	}
	return strings.HasPrefix(err.Error(), reReadFailurePrefix)
}
