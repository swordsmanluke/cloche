package web

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// taskLayoutEnv names the directory TestWriteTaskPageLayoutPage writes to.
const taskLayoutEnv = "CLOCHE_TASK_LAYOUT_DIR"

// TestWriteTaskPageLayoutPage renders a Task page with two attempts and a
// related task into task-page.html in CLOCHE_TASK_LAYOUT_DIR.
// task-page-layout.test.js runs it.
func TestWriteTaskPageLayoutPage(t *testing.T) {
	out := os.Getenv(taskLayoutEnv)
	if out == "" {
		t.Skip(taskLayoutEnv + " is not set; run by task-page-layout.test.js")
	}
	tasks := []TaskEntry{
		{ID: "ck-42", Title: "Add retry budget", Status: "in-progress", Assigned: true, Metadata: map[string]string{"parent": "ck-40"}},
		{ID: "ck-40", Title: "Make workflows resilient", Status: "open"},
	}
	runs := []*domain.Run{taskRun("run-a", domain.RunStateFailed, t0, 12), taskRun("run-b", domain.RunStateSucceeded, t0.Add(3600e9), 5)}
	code, body := taskPageSetup{runs: runs, tasks: tasks}.get(t, "/rocket/tasks/ck-42")
	require.Equal(t, 200, code)
	require.NoError(t, os.WriteFile(filepath.Join(out, "task-page.html"), []byte(body), 0o644))
}
