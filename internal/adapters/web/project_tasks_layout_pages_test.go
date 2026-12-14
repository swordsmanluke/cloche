package web

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/attention"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// layoutPagesEnv names the directory TestWriteTasksLayoutPages writes to.
const layoutPagesEnv = "CLOCHE_TASKS_LAYOUT_DIR"

// TestWriteTasksLayoutPages renders the project Tasks tab, through the real
// handler and templates, in each state and writes <state>.html to the directory
// in CLOCHE_TASKS_LAYOUT_DIR. project-tasks-layout.test.js runs it, so that
// template changes reach the browser layout test. Without the variable it skips.
func TestWriteTasksLayoutPages(t *testing.T) {
	out := os.Getenv(layoutPagesEnv)
	if out == "" {
		t.Skip(layoutPagesEnv + " is not set; run by project-tasks-layout.test.js")
	}
	dir := filepath.Join(t.TempDir(), "cloche")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "config.toml"), []byte(
		"[[repositories]]\nname = \"api\"\npath = \"api\"\n[[repositories]]\nname = \"web\"\npath = \"web\"\n"), 0o644))

	render := func(state string, opts ...HandlerOption) {
		h, store := setupHandler(t)
		for _, o := range opts {
			o(h)
		}
		runState := domain.RunStateSucceeded
		if state == "empty" {
			runState = domain.RunStatePending // known project, nothing finished
		}
		seedRunWithProject(t, store, "seed-"+state, "develop", runState, dir)
		require.NoError(t, store.SaveTask(t.Context(), &domain.Task{
			ID: "cloche-usjb", Title: "Intent A/B: bonsai executor wrapper (agent_command CLI) with a long title",
			ProjectDir: dir, CreatedAt: time.Now(),
		}))
		h.taskStore = store
		// An attention row is a live row: the "empty" state must have none, or
		// the page renders "ready" and the empty panel is never measured.
		if state != "empty" {
			h.attentionProvider = &mockAttentionProvider{items: map[string][]attention.Item{dir: {{
				Kind: attention.KindRepeatFailure, ProjectDir: dir, TaskID: "cloche-usjb", RunID: "r1",
				Reason: "3 consecutive failed attempts, task still open in tracker", Since: time.Now().Add(-22 * time.Minute),
				Actions: []string{"release", "close", "run-once"}, Key: "repeat-failure:cloche-usjb",
			}}}}
		}
		body := tasksPage(t, h, "/cloche")
		require.NoError(t, os.WriteFile(filepath.Join(out, state+".html"), []byte(body), 0o644))
	}

	running := fixedStatusRuns{StatusSnapshot{Slots: 5, Running: []StatusRunningRun{{
		RunID: "r-1", TaskID: "cloche-wssh", TaskTitle: "Playwright layout test for the project Tasks tab",
		Project: "cloche", Workflow: "develop-with-a-rather-long-workflow-name",
		CurrentStep: "implement", Attempt: 1, Tokens: 52000, InStep: 4 * time.Minute,
	}}}}
	render("ready", WithStatusRuns(running), WithLoopStatusFunc(func(string) bool { return true }))
	render("running-empty", WithStatusRuns(fixedStatusRuns{}), WithLoopStatusFunc(func(string) bool { return false }))
	render("empty", WithStatusRuns(fixedStatusRuns{}))
	render("error", WithStatusRuns(failingStatusRuns{}))
	release := make(chan struct{})
	defer close(release)
	render("loading", WithStatusRuns(slowStatusRuns{release}), WithTasksLoadBudget(20*time.Millisecond))
}
