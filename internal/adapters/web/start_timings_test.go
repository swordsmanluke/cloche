package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func TestToAPIContainerStarts(t *testing.T) {
	got := toAPIContainerStarts([]domain.StartTimings{
		{Phases: []domain.PhaseTiming{{Phase: domain.PhaseSnapshot, Duration: 420 * time.Millisecond}, {Phase: domain.PhaseCopy, Duration: 2400 * time.Millisecond}}},
		{Locked: true}, // no phases recorded: skipped
	})
	require.Len(t, got, 1)
	assert.Equal(t, "normal", got[0].Kind)
	assert.Equal(t, "2.8s", got[0].Total)
	assert.Equal(t, []apiStartPhase{{"snapshot", "420ms"}, {"copy", "2.4s"}}, got[0].Phases)
	assert.Empty(t, toAPIContainerStarts(nil))
}

func TestAPIRunDetail_ContainerStarts(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	require.NoError(t, store.CreateRun(context.Background(), domain.NewRun("r1", "develop")))
	require.NoError(t, store.CreateRun(context.Background(), domain.NewRun("r2", "develop")))

	ms := time.Millisecond
	require.NoError(t, store.SaveStartTimings(context.Background(), "r1", domain.StartTimings{Locked: true, Phases: []domain.PhaseTiming{
		{Phase: domain.PhaseFreshness, Duration: 85 * ms}, {Phase: domain.PhaseEgress, Duration: 1300 * ms}, {Phase: domain.PhaseCreate, Duration: 210 * ms},
	}}))
	h, err := NewHandler(store, store, WithStartTimingsSource(store))
	require.NoError(t, err)

	get := func(id string) (apiRunDetail, string) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/api/runs/"+id, nil))
		require.Equal(t, http.StatusOK, w.Code)
		var d apiRunDetail
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &d))
		return d, w.Body.String()
	}
	d, _ := get("r1")
	require.Len(t, d.ContainerStarts, 1)
	assert.Equal(t, "locked", d.ContainerStarts[0].Kind)
	assert.Len(t, d.ContainerStarts[0].Phases, 3)

	d, body := get("r2")
	assert.Empty(t, d.ContainerStarts)
	assert.NotContains(t, body, "container_starts")
}
