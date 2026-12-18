package host

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func TestFindHostWorkflow_BuiltinFallback(t *testing.T) {
	tmpDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(tmpDir, ".cloche"), 0755))

	wf, err := findHostWorkflow(tmpDir, "handle-notification")
	require.NoError(t, err)
	assert.True(t, wf.Builtin)
	assert.Equal(t, domain.LocationHost, wf.Location)
}

func TestFindHostWorkflow_UnknownName(t *testing.T) {
	tmpDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(tmpDir, ".cloche"), 0755))

	_, err := findHostWorkflow(tmpDir, "does-not-exist")
	require.Error(t, err)
}

func TestFindAllWorkflows_IncludesBuiltinFallback(t *testing.T) {
	tmpDir := t.TempDir()
	clocheDir := filepath.Join(tmpDir, ".cloche")
	require.NoError(t, os.MkdirAll(clocheDir, 0755))

	content := `workflow main {
  host {}
  step run {
    run     = "echo hi"
    results = [success]
  }
  run:success -> done
}
`
	require.NoError(t, os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(content), 0644))

	all, err := FindAllWorkflows(tmpDir)
	require.NoError(t, err)
	require.Contains(t, all, "handle-notification")
	assert.True(t, all["handle-notification"].Builtin)
	assert.Contains(t, all, "main")
}

func TestFindAllWorkflows_ProjectOverridesBuiltin(t *testing.T) {
	tmpDir := t.TempDir()
	clocheDir := filepath.Join(tmpDir, ".cloche")
	require.NoError(t, os.MkdirAll(clocheDir, 0755))

	// Project redefines handle-notification with a single custom step. Its version
	// must win over the built-in.
	content := `workflow handle-notification {
  host {}
  step custom-step {
    run     = "echo custom"
    results = [success]
  }
  custom-step:success -> done
}
`
	require.NoError(t, os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(content), 0644))

	all, err := FindAllWorkflows(tmpDir)
	require.NoError(t, err)
	require.Contains(t, all, "handle-notification")

	wf := all["handle-notification"]
	assert.False(t, wf.Builtin)
	assert.Contains(t, wf.Steps, "custom-step")
	assert.Len(t, wf.Steps, 1)

	// findHostWorkflow must resolve the same project override, not the built-in.
	direct, err := findHostWorkflow(tmpDir, "handle-notification")
	require.NoError(t, err)
	assert.False(t, direct.Builtin)
	assert.Contains(t, direct.Steps, "custom-step")
}

// TestRunner_RunNamed_TagsBuiltinAndUserInitiated covers domain.Run.IsBuiltin
// and .UserInitiated being set on the persisted run record: IsBuiltin follows
// the resolved workflow (project override aware, same as findHostWorkflow),
// and UserInitiated is threaded through verbatim from Runner.UserInitiated.
func TestRunner_RunNamed_TagsBuiltinAndUserInitiated(t *testing.T) {
	tmpDir := t.TempDir()
	clocheDir := filepath.Join(tmpDir, ".cloche")
	require.NoError(t, os.MkdirAll(clocheDir, 0755))
	hostCloche := `workflow main {
  host {}
  step greet {
    run     = "echo hi"
    results = [success, fail]
  }
  greet:success -> done
  greet:fail    -> abort
}`
	require.NoError(t, os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(hostCloche), 0644))

	store := &fakeStore{runs: map[string]*domain.Run{}}
	runner := &Runner{Store: store, UserInitiated: true}

	result, err := runner.RunNamed(context.Background(), tmpDir, "main")
	require.NoError(t, err)

	run, err := store.GetRun(context.Background(), result.RunID)
	require.NoError(t, err)
	assert.False(t, run.IsBuiltin, "a project-defined workflow is never built-in")
	assert.True(t, run.UserInitiated)
}

// TestRunner_RunNamed_ProjectOverrideIsNotBuiltin covers a project overriding
// the "handle-notification" name with its own workflow: the persisted run must not be
// tagged IsBuiltin, mirroring TestFindAllWorkflows_ProjectOverridesBuiltin but
// asserting what actually lands on the run row. (The no-override case — a run
// resolving to the real registered built-in — is deliberately not exercised
// here: the real handle-notification workflow is not suited to running in a unit test; TestFindHostWorkflow_
// BuiltinFallback already proves wf.Builtin is true in that case, and this
// runner code simply copies that value onto the run record unchanged.)
func TestRunner_RunNamed_ProjectOverrideIsNotBuiltin(t *testing.T) {
	tmpDir := t.TempDir()
	clocheDir := filepath.Join(tmpDir, ".cloche")
	require.NoError(t, os.MkdirAll(clocheDir, 0755))
	content := `workflow handle-notification {
  host {}
  step custom-step {
    run     = "echo custom"
    results = [success]
  }
  custom-step:success -> done
}
`
	require.NoError(t, os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(content), 0644))

	store := &fakeStore{runs: map[string]*domain.Run{}}
	runner := &Runner{Store: store, UserInitiated: true}

	result, err := runner.RunNamed(context.Background(), tmpDir, "handle-notification")
	require.NoError(t, err)

	run, err := store.GetRun(context.Background(), result.RunID)
	require.NoError(t, err)
	assert.False(t, run.IsBuiltin)
	assert.True(t, run.UserInitiated)
}

func TestFindAllWorkflows_UserDirAddsAndReplaces(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	project := filepath.Join(t.TempDir(), "proj")
	user := filepath.Join(home, ".config", "cloche", "proj")
	require.NoError(t, os.MkdirAll(filepath.Join(project, ".cloche"), 0755))
	require.NoError(t, os.MkdirAll(user, 0755))

	wf := func(name, cmd string) []byte {
		return []byte("workflow " + name + " {\n  host {}\n  step s {\n    run = \"" + cmd + "\"\n    results = [success]\n  }\n  s:success -> done\n}\n")
	}
	require.NoError(t, os.WriteFile(filepath.Join(project, ".cloche", "main.cloche"), wf("main", "echo project"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(user, "main.cloche"), wf("main", "echo user"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(user, "extra.cloche"), wf("extra", "echo extra"), 0644))

	all, err := FindAllWorkflows(project)
	require.NoError(t, err)
	assert.Equal(t, "echo user", all["main"].Steps["s"].Config["run"])
	assert.Contains(t, all, "extra")

	got, err := findHostWorkflow(project, "main")
	require.NoError(t, err)
	assert.Equal(t, "echo user", got.Steps["s"].Config["run"])
	_, err = findHostWorkflow(project, "extra")
	assert.NoError(t, err)
}
