package partitioner

import (
	"fmt"

	"github.com/diskfs/go-diskfs"
	"github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/disk"
	"github.com/diskfs/go-diskfs/partition"
	"github.com/diskfs/go-diskfs/partition/gpt"
	"github.com/gofrs/uuid"
	cnst "github.com/kairos-io/kairos/v4/agent/pkg/constants"
	sdkConstants "github.com/kairos-io/kairos/v4/sdk/constants"
	"github.com/kairos-io/kairos/v4/sdk/types/logger"
	"github.com/kairos-io/kairos/v4/sdk/types/partitions"
	"github.com/sanity-io/litter"
)

type Disk struct {
	*disk.Disk
	logger       logger.KairosLogger
	deviceMapper bool
}

// DeviceMapper reports whether the disk is a device-mapper disk, whose
// partition devices are created by kpartx rather than by the kernel.
func (d *Disk) DeviceMapper() bool {
	return d.deviceMapper
}

func (d *Disk) NewPartitionTable(partType string, parts partitions.PartitionList) error {
	d.logger.Infof("Creating partition table for partition type %s", partType)
	var table partition.Table
	switch partType {
	case sdkConstants.GPT:
		gptParts := kairosPartsToDiskfsGPTParts(parts, d.Size, d.LogicalBlocksize)
		if err := validateGPTPartitionsFit(gptParts, d.Size, d.LogicalBlocksize); err != nil {
			return err
		}
		table = &gpt.Table{
			ProtectiveMBR:      true,
			GUID:               cnst.DiskUUID, // Set know predictable UUID
			Partitions:         gptParts,
			LogicalSectorSize:  int(d.LogicalBlocksize),
			PhysicalSectorSize: int(d.PhysicalBlocksize),
		}
	default:
		return fmt.Errorf("invalid partition type: %s", partType)
	}
	if err := d.tolerateReReadFailure(d.Partition(table)); err != nil {
		return err
	}
	d.logger.Infof("Created partition table for partition type %s", partType)
	return nil
}

// tolerateReReadFailure drops the error go-diskfs returns when the kernel did
// not re-read the table it wrote, if the disk is a device-mapper disk. Any
// other error, and any error on another disk, is returned as is.
func (d *Disk) tolerateReReadFailure(err error) error {
	if err == nil {
		return nil
	}
	if d.deviceMapper && IsReReadFailure(err) {
		d.logger.Infof("Kernel did not re-read the partition table of device-mapper disk, its partitions are created by kpartx: %s", err)
		return nil
	}
	return err
}

// gptBackupTailSectors returns the number of sectors at the tail of the disk
// occupied by the backup GPT structures: one sector for the backup header plus
// 128 partition entries * 128 bytes for the backup partition array (32 sectors
// on a 512-byte disk, 4 sectors on a 4K-native disk).
func gptBackupTailSectors(sectorSize int64) uint64 {
	partArraySectors := uint64(128*128) / uint64(sectorSize)
	return partArraySectors + 1
}

// gptLastDataSector returns the highest sector a partition may end on, that is
// the sector before the backup GPT structures at the tail of the disk. The
// second return value is false when the geometry is unknown or too small to
// hold a GPT at all.
func gptLastDataSector(diskSize, sectorSize int64) (uint64, bool) {
	if diskSize <= 0 || sectorSize <= 0 {
		return 0, false
	}
	diskSectors := uint64(diskSize / sectorSize)
	tail := gptBackupTailSectors(sectorSize)
	if diskSectors <= tail+1 {
		return 0, false
	}
	return diskSectors - tail - 1, true
}

// validateGPTPartitionsFit refuses layouts whose last partition would land on
// or past the sectors go-diskfs reserves for the backup GPT structures.
// Without this the partitioner happily writes a table where the last partition
// overflows the disk, sgdisk reports a "secondary partition table overlaps"
// warning, and udev never creates the corresponding /dev/disk/by-partlabel
// symlink (kairos-io/kairos#4257).
func validateGPTPartitionsFit(parts []*gpt.Partition, diskSize, sectorSize int64) error {
	if diskSize <= 0 || sectorSize <= 0 {
		return nil
	}
	lastDataSector, ok := gptLastDataSector(diskSize, sectorSize)
	if !ok {
		return fmt.Errorf("target disk is too small to hold a GPT partition table")
	}
	for _, p := range parts {
		if p == nil {
			continue
		}
		if p.End > lastDataSector {
			return fmt.Errorf(
				"partition %q (index %d) would end at sector %d, past the last usable sector %d on a %d-byte disk; requested partition sizes do not fit the target device",
				p.Name, p.Index, p.End, lastDataSector, diskSize,
			)
		}
	}
	return nil
}

func getSectorEndFromSize(start, size uint64, sectorSize int64) uint64 {
	return (size / uint64(sectorSize)) + start - 1
}

func kairosPartsToDiskfsGPTParts(parts partitions.PartitionList, diskSize int64, sectorSize int64) []*gpt.Partition {
	var partitions []*gpt.Partition
	for index, part := range parts {
		var start uint64
		var end uint64
		var size uint64
		if len(partitions) == 0 {
			// first partition, align to 1Mb
			start = 1024 * 1024 / uint64(sectorSize)
		} else {
			// get latest partition end, sum 1
			start = partitions[len(partitions)-1].End + 1
		}

		// Reserve the exact tail space go-diskfs uses for the backup GPT
		// header + backup partition array; anything more is wasted disk.
		tailReserveBytes := gptBackupTailSectors(sectorSize) * uint64(sectorSize)

		// part.Size 0 means take over whats left on the disk
		if part.Size == 0 {
			// Remember to add the 1Mb alignment to total size
			// This will be on bytes already no need to transform it
			var sizeUsed = uint64(1024 * 1024)
			for _, p := range partitions {
				sizeUsed = sizeUsed + p.Size
			}
			size = uint64(diskSize) - sizeUsed - tailReserveBytes
		} else {
			// Change it to bytes
			size = uint64(part.Size) * 1024 * 1024
		}

		end = getSectorEndFromSize(start, size, sectorSize)

		// The backup GPT header and partition array sit in the last
		// gptBackupTailSectors of the disk, so a partition whose end
		// lands on them has to give those sectors back. Only a
		// partition that actually reaches them, though: this used to
		// come off every last partition unconditionally, and a
		// fixed-size one that ended nowhere near the tail came out
		// short of the size it asked for.
		//
		// The <=tail bound is what distinguishes a partition kissing
		// the backup GPT from one that runs past the end of the disk
		// entirely. That second case is a layout that does not fit,
		// and we want the user to hear about it, so we leave end
		// alone and let validateGPTPartitionsFit reject it below
		// instead of silently truncating the partition here.
		if lastDataSector, ok := gptLastDataSector(diskSize, sectorSize); ok &&
			end > lastDataSector && end-lastDataSector <= gptBackupTailSectors(sectorSize) {
			end = lastDataSector
			size = (end - start + 1) * uint64(sectorSize)
		}

		// The GUID is derived rather than random so it is predictable across
		// installs. Every built-in partition carries a filesystem label, but
		// an extra partition usually does not, and uuid.NewV5 over the empty
		// string is a constant: two unlabelled extra partitions came out with
		// the same PARTUUID on the same disk, and every machine got that same
		// value. Fall back to the partition name, which the installer already
		// requires for an extra partition.
		guidSeed := part.FilesystemLabel
		if guidSeed == "" {
			guidSeed = part.Name
		}
		partGUID := uuid.NewV5(uuid.NamespaceURL, guidSeed).String()

		if IsESP(part) {
			// EFI boot partition
			partitions = append(partitions, &gpt.Partition{
				Start:      start,
				End:        end,
				Type:       gpt.EFISystemPartition,
				Size:       size, // partition size in bytes
				GUID:       partGUID,
				Name:       part.Name,
				Index:      index + 1, // GPT partition indices are 1-based
				Attributes: 0x1,       // system partition flag
			})
		} else if part.Name == sdkConstants.BiosPartName {
			// Non-EFI boot partition
			partitions = append(partitions, &gpt.Partition{
				Start:      start,
				End:        end,
				Type:       gpt.BIOSBoot,
				Size:       size, // partition size in bytes
				GUID:       partGUID,
				Name:       part.Name,
				Index:      index + 1, // GPT partition indices are 1-based
				Attributes: 0x4,       // legacy bios bootable flag
			})
		} else {
			// Other partitions
			partitions = append(partitions, &gpt.Partition{
				Start: start,
				End:   end,
				Type:  gpt.LinuxFilesystem,
				Size:  size,
				GUID:  partGUID,
				Name:  part.Name,
				Index: index + 1, // GPT partition indices are 1-based
			})
		}
	}
	return partitions
}

type DiskOptions func(d *Disk) error

func WithLogger(logger logger.KairosLogger) func(d *Disk) error {
	return func(d *Disk) error {
		d.logger = logger
		return nil
	}
}

// WithDeviceMapper overrides the device-mapper detection NewDisk does on the
// device path.
func WithDeviceMapper(deviceMapper bool) func(d *Disk) error {
	return func(d *Disk) error {
		d.deviceMapper = deviceMapper
		return nil
	}
}

// NewDisk opens device for partitioning.
//
// The backend is built with file.OpenFromPathWithExclusive rather than with
// diskfs.Open, because diskfs.Open uses file.New, which does not record the
// path it was opened from. go-diskfs needs that path for the BLKPG fallback it
// uses when BLKRRPART cannot re-read the partition table: without it the
// fallback refuses to run and a transient busy device fails the install. The
// open flags are the same O_RDWR|O_EXCL that diskfs.Open defaults to.
func NewDisk(device string, opts ...DiskOptions) (*Disk, error) {
	backend, err := file.OpenFromPathWithExclusive(device, false, true)
	if err != nil {
		return nil, err
	}
	d, err := diskfs.OpenBackend(backend)
	if err != nil {
		return nil, err
	}
	dev := &Disk{
		Disk:         d,
		logger:       logger.NewKairosLogger("partitioner", "info", false),
		deviceMapper: IsDeviceMapper(device),
	}

	for _, opt := range opts {
		if err := opt(dev); err != nil {
			return nil, err
		}
	}

	dev.logger.Debugf("Initialized new disk from device %s", litter.Sdump(dev))
	return dev, nil
}
