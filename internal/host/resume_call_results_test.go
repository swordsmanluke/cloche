package host

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// A resumed run that replays a call sees the call's out: keys and the files in
// the old temp_file_dir, with no link a container planted there followed.
func TestCarryCallResults(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, content string) {
		path := filepath.Join(dir, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
	write(".cloche/main.cloche", `workflow main {
  host { }
  step consult {
    workflow_name = "ask"
    results       = [success, fail]
    with {
      mine from out.question_ids
    }
  }
  step use {
    run     = "false" // fails, so the run's context is kept for the checks
    results = [success, fail]
  }
  consult:success -> use
  consult:fail    -> abort
  use:success     -> done
  use:fail        -> abort
}

workflow ask {
  host { }
  contract {
    out: question_ids
    out: answers_path
  }
  step wait {
    run     = "true"
    results = [success, fail]
  }
  wait:success -> done
  wait:fail    -> abort
}
`)
	write(".cloche/runs/old-main/answers-1.json", "{}")
	write("secret", "host file")
	require.NoError(t, os.Symlink(filepath.Join(dir, "secret"), filepath.Join(dir, ".cloche/runs/old-main/link")))

	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()
	for k, v := range map[string]string{
		"question_ids": "Q1",
		"answers_path": ".cloche/runs/old-main/answers-1.json",
		"mine":         "Q1",
		"unrelated":    "x",
	} {
		require.NoError(t, store.SetContextKey(ctx, "task", "old", "old-main", k, v))
	}

	r := &Runner{Store: store, TaskID: "task", AttemptID: "new"}
	oldRun := &domain.Run{ID: "old-main", WorkflowName: "main", TaskID: "task", AttemptID: "old", ProjectDir: dir,
		StepExecutions: []*domain.StepExecution{{StepName: "consult", Result: "success"}, {StepName: "use", Result: "fail"}}}
	_, err = r.ResumeRunAsNewAttempt(ctx, oldRun, "use", "new-main")
	require.NoError(t, err)

	got := func(key string) string {
		v, _, err := store.GetContextKey(ctx, "task", "new", "new-main", key)
		require.NoError(t, err)
		return v
	}
	assert.Equal(t, "Q1", got("question_ids"))
	assert.Equal(t, "Q1", got("mine"))
	assert.Equal(t, ".cloche/runs/new-main/answers-1.json", got("answers_path"))
	assert.Empty(t, got("unrelated"))
	assert.FileExists(t, filepath.Join(dir, ".cloche/runs/new-main/answers-1.json"))
	_, err = os.Lstat(filepath.Join(dir, ".cloche/runs/new-main/link"))
	assert.True(t, os.IsNotExist(err), "a symlink must not be copied")
}
