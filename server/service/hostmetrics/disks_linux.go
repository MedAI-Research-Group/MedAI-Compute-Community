package hostmetrics

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

var mountEscapes = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, "\\")

func mountTable() ([]Disk, error) {
	var mounts []Disk
	err := scan("/proc/self/mountinfo", func(line string) {
		mount, filesystem, found := strings.Cut(line, " - ")
		left, right := strings.Fields(mount), strings.Fields(filesystem)
		if found && len(left) >= 5 && len(right) >= 2 {
			mounts = append(mounts, Disk{
				Mount:  mountEscapes.Replace(left[4]),
				FSType: right[0],
				Device: mountEscapes.Replace(right[1]),
			})
		}
	})
	return mounts, err
}

func filesystemAt(mounts []Disk, name string) Disk {
	var nearest Disk
	for _, mount := range mounts {
		if mount.Mount != "/" && name != mount.Mount && !strings.HasPrefix(name, mount.Mount+"/") {
			continue
		}
		if len(mount.Mount) >= len(nearest.Mount) {
			nearest = mount
		}
	}
	return nearest
}

func diskUsage(disk Disk) Disk {
	var stat unix.Statfs_t
	if err := unix.Statfs(disk.Mount, &stat); err != nil {
		disk.Unavailable = "无法读取挂载点容量或权限受限"
		return disk
	}
	block := uint64(stat.Bsize)
	disk.TotalBytes = stat.Blocks * block
	disk.UsedBytes = difference(stat.Blocks, stat.Bfree) * block
	disk.AvailBytes = stat.Bavail * block
	disk.UsedPercent = percent(disk.UsedBytes, disk.UsedBytes+disk.AvailBytes)
	disk.InodesTotal = stat.Files
	disk.InodesFree = stat.Ffree
	disk.InodesUsed = difference(stat.Files, stat.Ffree)
	disk.InodesUsedPercent = percent(disk.InodesUsed, disk.InodesTotal)
	return disk
}

// DiskAllocation supplements the host's statfs counters. The volume's free
// blocks are reserved on the host and can only be used inside the volume.
type DiskAllocation struct {
	ActualUsedBytes   uint64  `json:"actualUsedBytes"`
	ActualUsedPercent float64 `json:"actualUsedPercent"`
	VolumeBytes       uint64  `json:"volumeBytes"`
	VolumeUsedBytes   uint64  `json:"volumeUsedBytes"`
	VolumeAvailBytes  uint64  `json:"volumeAvailBytes"`
}

func allocation(host, volume Disk) *DiskAllocation {
	if host.Unavailable != "" || volume.Unavailable != "" || host.TotalBytes == 0 ||
		host.UsedBytes > host.TotalBytes || volume.TotalBytes == 0 || volume.TotalBytes > host.UsedBytes ||
		volume.UsedBytes > volume.TotalBytes || volume.AvailBytes > volume.TotalBytes-volume.UsedBytes {
		return nil
	}
	used := host.UsedBytes - volume.AvailBytes
	return &DiskAllocation{
		ActualUsedBytes: used, ActualUsedPercent: percent(used, host.TotalBytes),
		VolumeBytes: volume.TotalBytes, VolumeUsedBytes: volume.UsedBytes, VolumeAvailBytes: volume.AvailBytes,
	}
}

// Only the deployment's preallocated volumes opt in via read-only statfs
// mounts. Never sum arbitrary loop devices or the multiple binds of /data.
func measuredDisk(spec Disk, mounts []Disk) Disk {
	host := diskUsage(spec)
	var probe, backing string
	switch host.Mount {
	case "/":
		probe, backing = "/run/medai-statfs/engine", "/var/lib/medai-volumes/engine.xfs"
	case "/data":
		probe, backing = "/run/medai-statfs/store", "/data/.medai-volumes/store.xfs"
	default:
		return host
	}
	volume := filesystemAt(mounts, probe)
	if volume.Mount != probe || volume.FSType != "xfs" || !strings.HasPrefix(volume.Device, "/dev/loop") {
		return host
	}
	path, err := os.ReadFile(filepath.Join("/sys/block", filepath.Base(volume.Device), "loop/backing_file"))
	if err == nil && strings.TrimSpace(string(path)) == backing {
		totals := diskUsage(volume)
		if host.Mount == "/" {
			ssd := filesystemAt(mounts, "/srv/medaissd")
			if ssd.Mount == "/srv/medaissd" && ssd.FSType == "xfs" && strings.HasPrefix(ssd.Device, "/dev/loop") {
				file, e := os.ReadFile(filepath.Join("/sys/block", filepath.Base(ssd.Device), "loop/backing_file"))
				if e == nil && strings.TrimSpace(string(file)) == "/var/lib/medai-volumes/datasets.xfs" {
					d := diskUsage(ssd)
					totals.TotalBytes += d.TotalBytes
					totals.UsedBytes += d.UsedBytes
					totals.AvailBytes += d.AvailBytes
				}
			}
		}
		host.Allocation = allocation(host, totals)
	}
	return host
}

func MountedDisks() ([]Disk, error) {
	mounts, err := mountTable()
	if err != nil {
		return nil, err
	}
	for i := range mounts {
		mounts[i] = measuredDisk(mounts[i], mounts)
	}
	return mounts, nil
}

type BlockDevice struct {
	Name              string `json:"name"`
	Model             string `json:"model"`
	Vendor            string `json:"vendor"`
	TotalBytes        uint64 `json:"totalBytes"`
	LogicalBlockBytes uint64 `json:"logicalBlockBytes"`
	Rotational        bool   `json:"rotational"`
	Removable         bool   `json:"removable"`
}

func physicalDevices() ([]string, error) {
	dir := "/sys/block"
	devices, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(devices))
	for _, device := range devices {
		target, err := filepath.EvalSymlinks(filepath.Join(dir, device.Name()))
		if err == nil && !strings.Contains(target, "/virtual/") {
			names = append(names, device.Name())
		}
	}
	return names, nil
}

func BlockDevices() ([]BlockDevice, error) {
	names, err := physicalDevices()
	if err != nil {
		return nil, err
	}
	devices := make([]BlockDevice, 0, len(names))
	for _, name := range names {
		dir := filepath.Join("/sys/block", name)
		read := func(key string) string {
			data, _ := os.ReadFile(filepath.Join(dir, key))
			return strings.TrimSpace(string(data))
		}
		devices = append(devices, BlockDevice{
			Name: name, Model: read("device/model"), Vendor: read("device/vendor"),
			TotalBytes: number(read("size")) * 512, LogicalBlockBytes: number(read("queue/logical_block_size")),
			Rotational: read("queue/rotational") == "1", Removable: read("removable") == "1",
		})
	}
	return devices, nil
}
