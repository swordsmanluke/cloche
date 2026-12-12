package web

import (
	"testing"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
)

func TestComputeHostSkipsUnknownDisk(t *testing.T) {
	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	at := now.Add(-time.Hour)
	th := defaultHostThresholds(90, 4)

	t.Run("all unknown", func(t *testing.T) {
		h := computeHost([]domain.HistorySample{
			{At: at, Host: domain.HostSample{DiskUnknown: true, CPUPercent: 30}},
			{At: at.Add(time.Minute), Host: domain.HostSample{DiskPercent: -1, CPUPercent: 30}}, // legacy stored sentinel
		}, th, now, 7)
		if !h.DiskUnknown || h.DiskNow < 0 {
			t.Fatalf("DiskUnknown=%v DiskNow=%d", h.DiskUnknown, h.DiskNow)
		}
		for _, p := range h.Disk {
			if !p.NoData {
				t.Fatalf("disk series has a point: %+v", p)
			}
		}
		if h.CPUAverage != 30 {
			t.Fatalf("CPUAverage = %d, want 30", h.CPUAverage)
		}
	})

	t.Run("mixed", func(t *testing.T) {
		h := computeHost([]domain.HistorySample{
			{At: at, Host: domain.HostSample{DiskPercent: 40}},
			{At: at.Add(time.Minute), Host: domain.HostSample{DiskPercent: 60}},
			{At: at.Add(2 * time.Minute), Host: domain.HostSample{DiskUnknown: true}},
		}, th, now, 7)
		if h.DiskUnknown || h.DiskNow != 60 {
			t.Fatalf("DiskUnknown=%v DiskNow=%d, want known and 60", h.DiskUnknown, h.DiskNow)
		}
		if last := h.Disk[len(h.Disk)-1]; last.NoData || last.Value != 50 {
			t.Fatalf("today's disk = %+v, want 50", last)
		}
	})
}

func TestHostViewUnknownDisk(t *testing.T) {
	v := newHostView(HostResources{DiskPercent: DiskUnknown}, 90)
	if v.Disk != "unknown" || v.DiskPct != 0 || v.DiskWarn || v.DiskLabel != "Disk usage unknown" {
		t.Fatalf("%+v", v)
	}
}
