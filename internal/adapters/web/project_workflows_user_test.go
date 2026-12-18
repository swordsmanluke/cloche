package web

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const userWF = "workflow %s {\n  step s {\n    run = \"%s\"\n    results = [success]\n  }\n  s:success -> done\n}\n"

func userWebProject(t *testing.T) (project, user string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	project = filepath.Join(t.TempDir(), "proj")
	user = filepath.Join(home, ".config", "cloche", "proj")
	require.NoError(t, os.MkdirAll(filepath.Join(project, ".cloche"), 0o755))
	require.NoError(t, os.MkdirAll(user, 0o755))
	return project, user
}

func writeF(t *testing.T, path, body string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
}

func TestScanProjectWorkflows_UserAddsAndReplaces(t *testing.T) {
	project, user := userWebProject(t)
	writeF(t, filepath.Join(project, ".cloche", "main.cloche"), sprintfWF("main", "echo project"))
	writeF(t, filepath.Join(user, "main.cloche"), sprintfWF("main", "echo user"))
	writeF(t, filepath.Join(user, "extra.cloche"), sprintfWF("extra", "echo extra"))

	found, notices := scanProjectWorkflows(project)
	assert.Empty(t, notices)
	byName := map[string]foundWorkflow{}
	for _, f := range found {
		byName[f.name] = f
	}
	require.Len(t, byName, 2)
	assert.Equal(t, "echo user", byName["main"].wf.Steps["s"].Config["run"])
	assert.Contains(t, byName["main"].source, "echo user")
	assert.Contains(t, byName, "extra")
}

func TestWorkflowFilesHash_ChangesWithUserFiles(t *testing.T) {
	project, user := userWebProject(t)
	writeF(t, filepath.Join(project, ".cloche", "a.cloche"), sprintfWF("a", "echo a"))
	h0 := workflowFilesHash(project)
	writeF(t, filepath.Join(user, "b.cloche"), sprintfWF("b", "echo b"))
	h1 := workflowFilesHash(project)
	assert.NotEqual(t, h0, h1)
	writeF(t, filepath.Join(user, "scripts", "x.sh"), "echo x")
	h2 := workflowFilesHash(project)
	assert.NotEqual(t, h1, h2)
	writeF(t, filepath.Join(user, "b.cloche"), sprintfWF("b", "echo changed"))
	assert.NotEqual(t, h2, workflowFilesHash(project))
}

func sprintfWF(name, run string) string { return fmt.Sprintf(userWF, name, run) }
