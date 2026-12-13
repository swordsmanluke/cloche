package web

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// stripLayoutEnv names the directory TestWriteEngineStripLayoutPage writes to.
const stripLayoutEnv = "CLOCHE_STRIP_LAYOUT_DIR"

// seedTodayRuns stores n runs finished today, one minute apart, the first
// oldest; the first `failed` of them failed.
func (w *engineWorld) seedTodayRuns(dir string, n, failed int) {
	for i := 0; i < n; i++ {
		w.runSeq++
		r := domain.NewRun("t"+time.Duration(w.runSeq).String(), "develop")
		state := domain.RunStateSucceeded
		if i < failed {
			state = domain.RunStateFailed
		}
		done := w.now.Add(time.Duration(i-n) * time.Minute)
		r.ProjectDir, r.State = dir, state
		r.StartedAt, r.CompletedAt = done.Add(-time.Minute), done
		require.NoError(w.t, w.store.CreateRun(context.Background(), r))
	}
}

// TestWriteEngineStripLayoutPage renders the Status page with 236 runs finished
// today, through the real handler and templates, into engine-strip.html in the
// directory in CLOCHE_STRIP_LAYOUT_DIR. engine-strip-layout.test.js runs it.
func TestWriteEngineStripLayoutPage(t *testing.T) {
	out := os.Getenv(stripLayoutEnv)
	if out == "" {
		t.Skip(stripLayoutEnv + " is not set; run by engine-strip-layout.test.js")
	}
	w := newEngineWorld(t)
	w.project("/work/cloche", true, 30, 4, 0, 0)
	w.seedTodayRuns("/work/cloche", 236, 58)
	_, body := w.page("/")
	require.NoError(t, os.WriteFile(filepath.Join(out, "engine-strip.html"), []byte(body), 0o644))
}
