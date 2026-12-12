//go:build windows

package web

// diskPercent is not supported on Windows; it reports 0.
func diskPercent(dir string) int { return 0 }
