//go:build !windows

package web

import "testing"

func TestDiskPercent_ReportsUsageForExistingDir(t *testing.T) {
	got := diskPercent(t.TempDir())
	if got < 1 || got > 100 {
		t.Errorf("diskPercent = %d, want 1..100 on a real filesystem", got)
	}
}

func TestDiskPercent_MissingDirIsZero(t *testing.T) {
	if got := diskPercent("/nonexistent/definitely/not/here"); got != 0 {
		t.Errorf("diskPercent = %d, want 0", got)
	}
}
