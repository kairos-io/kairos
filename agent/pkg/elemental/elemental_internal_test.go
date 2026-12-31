package elemental

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("findPartitionOnDisk (kairos-io/kairos#5731)", Label("partition"), func() {
	var root, sysClassBlock, devDir string

	write := func(path, content string) {
		GinkgoHelper()
		Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(Succeed())
		Expect(os.WriteFile(path, []byte(content), 0o644)).To(Succeed())
	}
	// addDisk creates a disk and its device node, the way the kernel lays
	// them out: /sys/class/block/<disk> links to the disk's directory.
	addDisk := func(name string) string {
		GinkgoHelper()
		dir := filepath.Join(root, "sys/devices", name)
		Expect(os.MkdirAll(filepath.Join(dir, "holders"), 0o755)).To(Succeed())
		Expect(os.Symlink(dir, filepath.Join(sysClassBlock, name))).To(Succeed())
		write(filepath.Join(devDir, name), "")
		return filepath.Join(devDir, name)
	}
	addPartition := func(disk, name, number string) {
		GinkgoHelper()
		write(filepath.Join(root, "sys/devices", disk, name, "partition"), number+"\n")
	}
	// addMap creates a device-mapper map on top of disk.
	addMap := func(disk, name, uuid string) {
		GinkgoHelper()
		addDisk(name)
		dir := filepath.Join(root, "sys/devices", name)
		write(filepath.Join(dir, "dm/uuid"), uuid+"\n")
		Expect(os.Symlink(dir, filepath.Join(root, "sys/devices", disk, "holders", name))).To(Succeed())
	}

	BeforeEach(func() {
		root = GinkgoT().TempDir()
		sysClassBlock = filepath.Join(root, "sys/class/block")
		devDir = filepath.Join(root, "dev")
		Expect(os.MkdirAll(sysClassBlock, 0o755)).To(Succeed())
	})

	It("returns the partition of the target when another disk has the same layout", func() {
		sda, sdb := addDisk("sda"), addDisk("sdb")
		for _, n := range []string{"1", "2"} {
			addPartition("sda", "sda"+n, n)
			addPartition("sdb", "sdb"+n, n)
		}
		Expect(findPartitionOnDisk(sysClassBlock, sda, 2)).To(Equal("/dev/sda2"))
		Expect(findPartitionOnDisk(sysClassBlock, sdb, 2)).To(Equal("/dev/sdb2"))
	})

	It("matches the whole partition number", func() {
		nvme := addDisk("nvme0n1")
		addPartition("nvme0n1", "nvme0n1p10", "10")
		addPartition("nvme0n1", "nvme0n1p1", "1")
		Expect(findPartitionOnDisk(sysClassBlock, nvme, 1)).To(Equal("/dev/nvme0n1p1"))
	})

	It("accepts a target given through a symlink", func() {
		sda := addDisk("sda")
		addPartition("sda", "sda2", "2")
		byID := filepath.Join(devDir, "by-id-disk")
		Expect(os.Symlink(sda, byID)).To(Succeed())
		Expect(findPartitionOnDisk(sysClassBlock, byID, 2)).To(Equal("/dev/sda2"))
	})

	It("returns the kpartx partition of a device-mapper target", func() {
		mpatha := addDisk("dm-0")
		addDisk("dm-9")
		addMap("dm-9", "dm-1", "part1-mpath-other")
		addMap("dm-0", "dm-12", "part10-mpath-target")
		addMap("dm-0", "dm-3", "LVM-part1-")
		addMap("dm-0", "dm-4", "part1-mpath-target")
		link := filepath.Join(devDir, "mpatha")
		Expect(os.Symlink(mpatha, link)).To(Succeed())
		Expect(findPartitionOnDisk(sysClassBlock, link, 1)).To(Equal("/dev/dm-4"))
	})

	It("fails when only another disk has the partition", func() {
		sda := addDisk("sda")
		addDisk("sdb")
		addPartition("sdb", "sdb2", "2")
		_, err := findPartitionOnDisk(sysClassBlock, sda, 2)
		Expect(err).To(MatchError(ContainSubstring("partition 2 not found on the install target " + sda)))
	})

	It("fails when the target is not a block device", func() {
		img := filepath.Join(devDir, "disk.img")
		write(img, "")
		_, err := findPartitionOnDisk(sysClassBlock, img, 1)
		Expect(err).To(MatchError(ContainSubstring("reading the sysfs entry")))
	})
})
