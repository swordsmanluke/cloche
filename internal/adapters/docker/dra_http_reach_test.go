package docker_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/adapters/docker/drawaketest"
)

// A real DRA wake container (DRA image, locked profile, egress sidecar)
// reaches the daemon's DRA API on the HTTP port through the sidecar's
// forward, under its DRA credential (wrapped_cloche-9xy). Only the tracker
// behind the API is fake. Without the sidecar's HTTP forward the update
// cannot connect and the first case fails. Skipped without Docker or the
// image, like the other Docker-backed tests here.
func TestDRAWake_ReachesHTTPAPIThroughSidecar(t *testing.T) {
	if err := drawaketest.Available(); err != nil {
		t.Skip(err.Error())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	w, err := drawaketest.Start(ctx, "games", map[string][]string{
		"games-1":   {"games"},
		"billing-1": {"billing"},
	})
	require.NoError(t, err)
	defer w.Close()

	t.Run("own domain task marked ready", func(t *testing.T) {
		out, code, err := w.UpdateTask(ctx, "games-1", "ready")
		require.NoError(t, err)
		require.Equal(t, 0, code, "cloche tasks update inside the wake: %s", out)
		assert.Equal(t, http.StatusOK, w.LastStatus("POST", "/api/dra/tasks/update"))
		assert.True(t, w.Tracker.HasLabel("games-1", "ready"), "labels: %v", w.Tracker.Labels("games-1"))
	})

	t.Run("other domain task refused with 403", func(t *testing.T) {
		out, code, err := w.UpdateTask(ctx, "billing-1", "ready")
		require.NoError(t, err)
		assert.NotEqual(t, 0, code, "update of another domain's task must fail: %s", out)
		assert.Equal(t, http.StatusForbidden, w.LastStatus("POST", "/api/dra/tasks/update"), out)
		assert.Contains(t, out, `"games"`, "the refusal names the DRA's domain")
		assert.False(t, w.Tracker.HasLabel("billing-1", "ready"))
	})

	t.Run("host outside the allowlist refused by the sidecar", func(t *testing.T) {
		line, err := w.ConnectDisallowed(ctx)
		require.NoError(t, err)
		assert.Contains(t, line, " 403", "sidecar CONNECT response: %q", line)
	})
}

// A DRA wake must not leave its cloche-dra-drawake-* egress network behind
// (wrapped_cloche-4qt): leaked networks exhaust Docker's address pool over
// repeated test runs. Each path is checked separately so a failure names the
// path that leaks. Skipped without Docker or the image.
func TestDRAWake_LeavesNoNetworkBehind(t *testing.T) {
	if err := drawaketest.Available(); err != nil {
		t.Skip(err.Error())
	}
	snapshot := func(t *testing.T) []string {
		names, err := drawaketest.NetworksLeft(drawaketest.NetworkPrefix)
		require.NoError(t, err)
		return names
	}

	t.Run("normal Close", func(t *testing.T) {
		before := snapshot(t)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		w, err := drawaketest.Start(ctx, "games", nil)
		require.NoError(t, err)
		w.Close()
		leaked := drawaketest.NewNetworks(before, snapshot(t))
		assert.Empty(t, leaked, drawaketest.LeakReport("normal Close", leaked))
	})

	t.Run("failed Start", func(t *testing.T) {
		before := snapshot(t)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		require.Error(t, drawaketest.StartFailing(ctx, "games"))
		leaked := drawaketest.NewNetworks(before, snapshot(t))
		assert.Empty(t, leaked, drawaketest.LeakReport("failed Start", leaked))
	})
}
