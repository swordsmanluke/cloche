package web

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// blindProbe is a host probe on a host that cannot measure disk usage.
type blindProbe struct{}

func (blindProbe) HostStats(string) HostStats {
	return HostStats{DiskPercent: DiskUnknown, CPUPercent: 12, MemPercent: 34}
}

func TestHostSampler_UnknownDiskIsMarkedNotRecordedAsNumber(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	ctx, now := context.Background(), time.Now()

	require.NoError(t, store.SaveSample(ctx, domain.HistorySample{At: now, Host: NewHostSamplerFromProbe(blindProbe{}, "")()}))
	got, err := store.Samples(ctx, now.Add(-time.Minute), now.Add(time.Minute))
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.True(t, got[0].Host.DiskUnknown)
	assert.GreaterOrEqual(t, got[0].Host.DiskPercent, 0.0)
	assert.Equal(t, 12.0, got[0].Host.CPUPercent)
}
