package orcarpc

// DiskSpace is the room on one of a host's disks, as `diagnostics.memory` reports it.
type DiskSpace struct {
	FreeBytes  uint64 `json:"freeBytes"`
	TotalBytes uint64 `json:"totalBytes"`
}

// AlmostFull reports less than 10 GB free, or less than 5% on a small disk: a large disk with
// plenty left is never almost full.
func (d DiskSpace) AlmostFull() bool {
	return d.TotalBytes > 0 && d.FreeBytes < min(10<<30, d.TotalBytes/20)
}
