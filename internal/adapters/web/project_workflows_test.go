package web

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
}

func TestReadWithin(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	writeFiles(t, base, map[string]string{"secret": "s", "project/in/a.md": "a", "project/bin": "\x00"})
	require.NoError(t, os.Symlink(filepath.Join(root, "in", "a.md"), filepath.Join(root, "inside-link")))
	require.NoError(t, os.Symlink("../secret", filepath.Join(root, "outside-link")))
	require.NoError(t, os.Symlink(base, filepath.Join(root, "dir-link")))
	require.NoError(t, mkfifo(filepath.Join(root, "fifo")))

	data, _, rel, err := readWithin(root, "inside-link")
	require.NoError(t, err)
	assert.Equal(t, "a", string(data))
	assert.Equal(t, filepath.Join("in", "a.md"), rel)

	// "dir-link/../secret" follows the link first, as the kernel does.
	for _, name := range []string{"../secret", "outside-link", "dir-link/secret", "dir-link/project/../secret", filepath.Join(base, "secret")} {
		_, _, _, err := readWithin(root, name)
		assert.ErrorIs(t, err, errOutsideRoot, name)
	}
	for _, name := range []string{"fifo", "bin", "in"} {
		_, _, _, err := readWithin(root, name)
		assert.ErrorIs(t, err, errNotText, name)
	}
}

// Workflow and module files that link out of the project are named, and none
// of their contents reach the page.
func TestProjectWorkflows_LinkedFilesAndModules(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "project")
	writeFiles(t, base, map[string]string{
		"outside/leak.cloche":  "workflow leak {\n  step s {\n    run = \"echo SECRET\"\n    results = [success]\n  }\n  s:success -> done\n}\n",
		"outside/module.toml":  "name = \"away\"\nexports = [\"leak\"]\n",
		"local/module.toml":    "name = \"near\"\nexports = [\"hello\", \"gone\"]\n",
		"local/w.cloche":       "workflow hello {\n  step s {\n    run = \"sh \\\"${CLOCHE_MODULE_DIR}/scripts/hi.sh\\\"\"\n    results = [success]\n  }\n  s:success -> done\n}\n",
		"local/scripts/hi.sh":  "echo hi\n",
		"project/.cloche/a.md": "",
	})
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche", "modules"), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(base, "outside", "leak.cloche"), filepath.Join(dir, ".cloche", "linked.cloche")))
	require.NoError(t, os.Symlink(filepath.Join(base, "outside"), filepath.Join(dir, ".cloche", "modules", "away")))
	writeFiles(t, dir, map[string]string{".cloche/modules.lock": "[[module]]\nname = \"near\"\nsource = \"path:../local\"\n"})

	data := (&Handler{}).projectWorkflows(context.Background(), dir, "project")
	byName := map[string]projectWorkflow{}
	for _, w := range data.Workflows {
		byName[w.Name] = w
		assert.NotContains(t, w.Source, "SECRET", w.Name)
		for _, s := range w.Steps {
			assert.NotContains(t, s.Source, "SECRET", w.Name)
		}
	}
	assert.Contains(t, byName["linked"].Problem, "leads outside")
	assert.Contains(t, byName["leak"].Problem, "leads outside", "a vendored module is part of the project")
	require.Len(t, byName["hello"].Steps, 1, "%+v %v", data.Workflows, data.NoModules)
	assert.Equal(t, "echo hi\n", byName["hello"].Steps[0].Source, "a local-path module is read from its own directory")
	assert.Contains(t, byName["gone"].Problem, "defines no such workflow")
	assert.Zero(t, projectWorkflowCount(dir))
}

func TestProjectWorkflows_RevisionsDuplicatesTimeoutsAndJoins(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		".cloche/a.cloche": `workflow child {
  step s {
    run     = "true"
    timeout = "10m"
    results = [success]
  }
  s:success -> done
}
workflow parent {
  step one {
    workflow_name = "child"
    results = [success]
  }
  step two {
    run     = "true"
    results = [success]
  }
  step both {
    poll     = "true"
    interval = "1m"
    results  = [success]
  }
  one:success -> two
  collect all(one:success, two:success) -> both
  both:success -> done
}
`,
		".cloche/b.cloche": "workflow child {\n  step s {\n    run = \"true\"\n    results = [success]\n  }\n  s:success -> done\n}\n",
	})
	for _, args := range [][]string{{"init", "-q"}, {"add", ".cloche/a.cloche"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-qm", "a"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	f, err := os.OpenFile(filepath.Join(dir, ".cloche", "a.cloche"), os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = f.WriteString("// edited\n")
	require.NoError(t, err)
	require.NoError(t, f.Close())

	data := (&Handler{}).projectWorkflows(context.Background(), dir, "p")
	require.Len(t, data.Workflows, 2)
	assert.Equal(t, 2, projectWorkflowCount(dir), "the System page's count is the tab's")
	require.Len(t, data.Notices, 1)
	assert.Contains(t, data.Notices[0], `"child" is defined in both`)

	child, parent := data.Workflows[0], data.Workflows[1]
	assert.Equal(t, "child", child.Name, "declaration order within a file")
	assert.Regexp(t, `^[0-9a-f]{7} \+ uncommitted changes$`, parent.Revision)
	assert.Equal(t, "/trends?project=p&workflow=parent", parent.TrendsURL)
	timeouts := map[string]string{}
	for _, s := range parent.Steps {
		timeouts[s.Name] = s.Timeout
	}
	assert.Equal(t, map[string]string{"one": "15m", "two": "30m", "both": "72h"}, timeouts)
	assert.Contains(t, parent.Wires, projectWire{From: "two", Result: "success", To: "both", Join: "all"})
}

func TestProjectWorkflows_NoWorkflowsSaysSoAndWhatToDo(t *testing.T) {
	data := (&Handler{}).projectWorkflows(context.Background(), t.TempDir(), "empty")
	assert.Empty(t, data.Workflows)
	assert.Contains(t, data.Empty, "No workflows were found")
	assert.Contains(t, data.Empty, "cloche init")
}

func TestProjectWorkflows_BrokenWorkflowAndMissingPromptAreExplained(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		".cloche/document.cloche": "workflow document {{{\n",
		".cloche/develop.cloche":  "workflow develop {\n  step implement {\n    prompt  = file(\".cloche/prompts/implement.md\")\n    results = [success]\n  }\n  implement:success -> done\n}\n",
	})
	data := (&Handler{}).projectWorkflows(context.Background(), dir, "p")
	byName := map[string]projectWorkflow{}
	for _, w := range data.Workflows {
		byName[w.Name] = w
	}
	for _, want := range []string{".cloche/document.cloche could not be read", "cloche validate", "then reload"} {
		assert.Contains(t, byName["document"].Problem, want)
	}
	require.Len(t, byName["develop"].Steps, 1)
	for _, want := range []string{".cloche/prompts/implement.md is missing", "then reload"} {
		assert.Contains(t, byName["develop"].Steps[0].Problem, want)
	}
}

func TestProjectWorkflows_CarriesDescriptions(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{".cloche/develop.cloche": `workflow develop {
  description = "Builds it <b>well</b>."
  step test {
    description = "Runs tests."
    run = "make test"
    results = [success]
  }
  test:success -> done
}
`})
	data := (&Handler{}).projectWorkflows(context.Background(), dir, "p")
	require.Len(t, data.Workflows, 1)
	w := data.Workflows[0]
	assert.Equal(t, "Builds it <b>well</b>.", w.Description)
	require.Len(t, w.Steps, 1)
	assert.Equal(t, "Runs tests.", w.Steps[0].Description)
	b, err := json.Marshal(w)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"description":"Runs tests."`)
}
