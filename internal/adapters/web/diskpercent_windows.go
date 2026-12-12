//go:build windows

package web

// diskPercent is not supported on Windows; it reports DiskUnknown so the
// Status page says so instead of showing "Disk 0%".
func diskPercent(dir string) int { return DiskUnknown }
