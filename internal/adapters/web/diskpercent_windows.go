//go:build windows

package web

// diskPercent is not supported on Windows; it reports DiskUnknown so the
// Status page says so instead of showing "Disk 0%".
func diskPercent(dir string) int { return DiskUnknown }

// DiskPercent is how full the disk holding dir is; unknown on Windows.
func DiskPercent(dir string) int { return DiskUnknown }
