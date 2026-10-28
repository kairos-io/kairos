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
	"fmt"
	"os"
	"path/filepath"

	"github.com/diskfs/go-diskfs/disk"
	"github.com/kairos-io/kairos/v4/sdk/types/logger"
	"github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// reReadErr is the error go-diskfs returns when a multipath map is
// partitioned and the kernel does not re-read its table.
var reReadErr = errors.New("unable to re-read the partition table. Kernel still uses old partition table (BLKRRPART: invalid argument; BLKPG: backend has no path; cannot reconcile partitions)")

var _ = ginkgo.Describe("Device-mapper disks", ginkgo.Label("disk", "devicemapper"), func() {
	ginkgo.Describe("IsDeviceMapper", func() {
		var devDir string
		var prevSysBlock string

		ginkgo.BeforeEach(func() {
			devDir = ginkgo.GinkgoT().TempDir()
			prevSysBlock = sysBlockDir
			sysBlockDir = ginkgo.GinkgoT().TempDir()
		})

		ginkgo.AfterEach(func() {
			sysBlockDir = prevSysBlock
		})

		ginkgo.It("detects a dm-N node", func() {
			dev := filepath.Join(devDir, "dm-0")
			Expect(os.WriteFile(dev, nil, 0o644)).To(Succeed())
			Expect(IsDeviceMapper(dev)).To(BeTrue())
		})

		ginkgo.It("resolves a /dev/mapper style symlink to its dm-N node", func() {
			dev := filepath.Join(devDir, "dm-3")
			Expect(os.WriteFile(dev, nil, 0o644)).To(Succeed())
			link := filepath.Join(devDir, "mpatha")
			Expect(os.Symlink(dev, link)).To(Succeed())
			Expect(IsDeviceMapper(link)).To(BeTrue())
		})

		ginkgo.It("detects a disk that sysfs lists with a dm directory", func() {
			Expect(os.MkdirAll(filepath.Join(sysBlockDir, "mpathb", "dm"), 0o755)).To(Succeed())
			Expect(IsDeviceMapper(filepath.Join(devDir, "mpathb"))).To(BeTrue())
		})

		ginkgo.It("does not flag a plain disk", func() {
			Expect(os.MkdirAll(filepath.Join(sysBlockDir, "sda"), 0o755)).To(Succeed())
			Expect(IsDeviceMapper(filepath.Join(devDir, "sda"))).To(BeFalse())
			Expect(IsDeviceMapper(filepath.Join(devDir, "nvme0n1"))).To(BeFalse())
		})
	})

	ginkgo.Describe("IsReReadFailure", func() {
		ginkgo.It("matches the go-diskfs failed re-read error", func() {
			Expect(IsReReadFailure(reReadErr)).To(BeTrue())
		})

		ginkgo.It("matches the deferred re-read error of a busy disk", func() {
			Expect(IsReReadFailure(fmt.Errorf("%w (BLKRRPART: busy)", disk.ErrReReadDeferred))).To(BeTrue())
		})

		ginkgo.It("does not match other errors", func() {
			Expect(IsReReadFailure(nil)).To(BeFalse())
			Expect(IsReReadFailure(errors.New("failed to write partition table: read-only"))).To(BeFalse())
		})
	})

	ginkgo.Describe("tolerateReReadFailure", func() {
		var log logger.KairosLogger

		ginkgo.BeforeEach(func() {
			log = logger.NewNullLogger()
		})

		ginkgo.It("drops a failed re-read on a device-mapper disk", func() {
			d := &Disk{logger: log, deviceMapper: true}
			Expect(d.tolerateReReadFailure(reReadErr)).To(Succeed())
		})

		ginkgo.It("still returns a failed re-read on another disk", func() {
			d := &Disk{logger: log}
			Expect(d.tolerateReReadFailure(reReadErr)).To(MatchError(reReadErr))
		})

		ginkgo.It("still returns a failed table write on a device-mapper disk", func() {
			d := &Disk{logger: log, deviceMapper: true}
			writeErr := errors.New("failed to write partition table: read-only")
			Expect(d.tolerateReReadFailure(writeErr)).To(MatchError(writeErr))
		})

		ginkgo.It("passes success through", func() {
			Expect((&Disk{logger: log}).tolerateReReadFailure(nil)).To(Succeed())
		})
	})

	ginkgo.Describe("NewDisk", func() {
		ginkgo.It("does not flag a disk image as device-mapper", func() {
			d, err := NewDisk(createDiskImage(10))
			Expect(err).ToNot(HaveOccurred())
			defer d.Close()
			Expect(d.DeviceMapper()).To(BeFalse())
		})

		ginkgo.It("takes the device-mapper flag from WithDeviceMapper", func() {
			d, err := NewDisk(createDiskImage(10), WithDeviceMapper(true))
			Expect(err).ToNot(HaveOccurred())
			defer d.Close()
			Expect(d.DeviceMapper()).To(BeTrue())
		})
	})
})
