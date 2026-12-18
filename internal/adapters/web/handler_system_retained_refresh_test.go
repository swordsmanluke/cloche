package web_test

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/adapters/web/systemtest"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

func keptRunsOf(t *testing.T, d *systemtest.Daemon, ids ...string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, id := range ids {
		r, err := d.Store.GetRun(context.Background(), id)
		require.NoError(t, err)
		out[id] = r.ContainerKept
	}
	return out
}

func seedMissing(t *testing.T, d *systemtest.Daemon, runID, container string) {
	t.Helper()
	require.NoError(t, systemtest.SeedRun(context.Background(), d.Store, systemtest.Run{
		ID: runID, ProjectDir: "/work/cloche", Container: container,
		State: domain.RunStateFailed, Kept: true, Ended: time.Now(),
	}))
}

func TestRetainedScan_ForgetsContainersDockerDoesNotHave(t *testing.T) {
	d, docker := systemDaemon(t), systemtest.NewDocker()
	seedKept(t, d, docker, systemtest.Run{ID: "r-live", Container: "live"})
	seedMissing(t, d, "r-gone1", "gone")
	seedMissing(t, d, "r-gone2", "gone")
	h := retainedHandler(t, d, docker)
	t.Cleanup(h.Close)

	require.NoError(t, h.WaitForRetainedScan(context.Background()))
	h.RescanRetained(context.Background()) // settle any scan racing the first
	inspected, liveInspected := docker.Inspected("gone"), docker.Inspected("live")
	assert.GreaterOrEqual(t, inspected, 1)
	assert.Equal(t, map[string]bool{"r-live": true, "r-gone1": false, "r-gone2": false},
		keptRunsOf(t, d, "r-live", "r-gone1", "r-gone2"))
	body := serve(h, "GET", "/system/retained").Body.String()
	assert.Contains(t, body, "live")
	assert.NotContains(t, body, "gone")

	h.RescanRetained(context.Background())
	assert.Equal(t, inspected, docker.Inspected("gone"), "a later scan must not inspect it")
	assert.Equal(t, liveInspected+1, docker.Inspected("live"))
}

func TestRetainedScan_OtherInspectErrorsKeepTheFlagAndTheListing(t *testing.T) {
	for name, inspectErr := range map[string]error{
		"docker down": errors.New("cannot connect to the Docker daemon"),
		"timeout":     context.DeadlineExceeded,
	} {
		t.Run(name, func(t *testing.T) {
			d, docker := systemDaemon(t), systemtest.NewDocker()
			seedKept(t, d, docker, systemtest.Run{ID: "r-1", Container: "flaky"})
			docker.InspectErr["flaky"] = inspectErr
			h := retainedHandler(t, d, docker)
			t.Cleanup(h.Close)

			assert.True(t, keptRunsOf(t, d, "r-1")["r-1"])
			assert.Contains(t, serve(h, "GET", "/system/retained").Body.String(), "flaky")
		})
	}
}

// clearFails is a run store whose ClearContainerKept fails.
type clearFails struct{ ports.RunStore }

func (clearFails) ClearContainerKept(context.Context, string, string) error {
	return errors.New("database is locked")
}

func TestRetainedScan_FailureToClearTheFlagIsLoggedAndDoesNotFailTheScan(t *testing.T) {
	d, docker := systemDaemon(t), systemtest.NewDocker()
	seedKept(t, d, docker, systemtest.Run{ID: "r-live", Container: "live"})
	seedMissing(t, d, "r-gone", "gone")
	var logs bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(prev) })

	h, err := web.NewHandler(clearFails{d.Store}, d.Store, web.WithContainerManager(docker))
	require.NoError(t, err)
	t.Cleanup(h.Close)
	h.RescanRetained(context.Background())

	body := serve(h, "GET", "/system/retained").Body.String()
	assert.Contains(t, body, "live")
	assert.NotContains(t, body, "Could not refresh")
	assert.Contains(t, logs.String(), "database is locked")
	assert.True(t, keptRunsOf(t, d, "r-gone")["r-gone"])
}

func TestSystemRetainedRefresh_ScansAndReturnsTheSection(t *testing.T) {
	d, docker := systemDaemon(t), systemtest.NewDocker()
	seedKept(t, d, docker, systemtest.Run{ID: "r-old", Container: "old-one"})
	h := retainedHandler(t, d, docker)
	t.Cleanup(h.Close)
	seedKept(t, d, docker, systemtest.Run{ID: "r-new", Container: "new-one"})

	assert.NotContains(t, serve(h, "GET", "/system/retained").Body.String(), "new-one")

	w := serve(h, "POST", "/system/retained/refresh")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `id="retained"`)
	assert.Contains(t, w.Body.String(), "new-one")
	assert.Contains(t, w.Body.String(), "old-one")
	assert.Contains(t, w.Body.String(), `id="retained-refresh"`)
}

func TestSystemPage_RetainedSectionHasARefreshButton(t *testing.T) {
	d := systemDaemon(t)
	body := getSystem(t, d, "/system")
	section := panel(t, body, "retained")
	assert.Regexp(t, `<button type="button"[^>]*id="retained-refresh"[^>]*data-url="/system/retained/refresh"[^>]*>\s*Refresh\s*</button>`, section)
}
