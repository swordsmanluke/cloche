package grpc

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func ghWorkflow(history string) string {
	line := ""
	if history != "" {
		line = "git_history = \"" + history + "\""
	}
	return "workflow w {\n  step build {\n    run = \"make\"\n    " + line + "\n    results = [success, fail]\n  }\n  build:success -> done\n  build:fail -> abort\n}\n"
}

// ghDirs returns a project dir and its (created) user override dir.
func ghDirs(t *testing.T) (project, user string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	project = t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(project, ".cloche"), 0o755))
	user = filepath.Join(os.Getenv("HOME"), ".config", "cloche", config.UserDirName(project))
	require.NoError(t, os.MkdirAll(user, 0o755))
	return project, user
}

func ghWrite(t *testing.T, path, history string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(ghWorkflow(history)), 0o644))
}

func TestWorkflowGitHistory_UserOnlyWorkflowIsHonoured(t *testing.T) {
	project, user := ghDirs(t)
	ghWrite(t, filepath.Join(user, "w.cloche"), "full")
	assert.Equal(t, domain.GitHistoryFull, workflowGitHistory(project, "w"))
}

func TestWorkflowGitHistory_UserReplacesProject(t *testing.T) {
	project, user := ghDirs(t)
	ghWrite(t, filepath.Join(project, ".cloche", "w.cloche"), "shallow")
	ghWrite(t, filepath.Join(user, "w.cloche"), "full")
	assert.Equal(t, domain.GitHistoryFull, workflowGitHistory(project, "w"))

	ghWrite(t, filepath.Join(project, ".cloche", "w.cloche"), "full")
	ghWrite(t, filepath.Join(user, "w.cloche"), "shallow")
	assert.Equal(t, domain.GitHistoryShallow, workflowGitHistory(project, "w"))
}

func TestWorkflowGitHistory_ProjectOnlyAndMissing(t *testing.T) {
	project, _ := ghDirs(t)
	assert.Equal(t, domain.GitHistoryShallow, workflowGitHistory(project, "w"))
	ghWrite(t, filepath.Join(project, ".cloche", "w.cloche"), "full")
	assert.Equal(t, domain.GitHistoryFull, workflowGitHistory(project, "w"))
}
