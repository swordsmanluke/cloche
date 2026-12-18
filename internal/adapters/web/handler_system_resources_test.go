package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
)

func TestFormatSize(t *testing.T) {
	for want, n := range map[string]int64{
		"0 B":    0,
		"512 B":  512,
		"1.5 KB": 1536,
		"9.2 GB": 9878424781,
		"2.0 GB": 2 << 30,
		"61 GB":  61 << 30,
		"2.0 TB": 2 << 40,
	} {
		assert.Equal(t, want, formatSize(n))
	}
}

func TestContainerAge(t *testing.T) {
	now := time.Now()
	assert.Equal(t, "3h", containerAge(now.Add(-3*time.Hour), now))
	assert.Equal(t, "18 days", containerAge(now.Add(-18*24*time.Hour), now))
	assert.Equal(t, "", containerAge(time.Time{}, now))
}

func TestHostViewDiskAlert(t *testing.T) {
	assert.False(t, newHostView(HostResources{DiskPercent: 90}, 0).DiskWarn, "at the default threshold is not above it")
	v := newHostView(HostResources{DiskPercent: 91}, 0)
	assert.True(t, v.DiskWarn)
	assert.Equal(t, 90, v.DiskAlert)
}

func TestSystemPage_UnknownDiskIsNotShownAsNumber(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	h, err := NewHandler(store, store, WithHostResourcesSource(NewFakeHostResources(HostResources{DiskPercent: DiskUnknown, CPUPercent: 12}, nil)))
	require.NoError(t, err)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/system", nil))
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, `<div class="host-line"><span class="mono">unknown</span>`)
	assert.NotContains(t, body, `aria-label="Disk -`)
	assert.NotRegexp(t, `-\d+(\.\d+)?%`, body)
}

func TestSystemPage_UnreadableMemoryRendersUnknown(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	h, err := NewHandler(store, store, WithHostResourcesSource(NewFakeHostResources(HostResources{DiskPercent: 50, MemoryUnknown: true}, nil)))
	require.NoError(t, err)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/system", nil))
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, "unknown")
	assert.NotContains(t, body, "0.0 of 0 GB")
}
