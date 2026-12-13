package web

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestWorkflowFilesHash_ContentNotTime(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, ".cloche", "a.cloche")
	assert.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
	assert.NoError(t, os.WriteFile(file, []byte("one"), 0o644))
	before := workflowFilesHash(dir)

	later := time.Now().Add(time.Hour)
	assert.NoError(t, os.Chtimes(file, later, later))
	assert.Equal(t, before, workflowFilesHash(dir), "a new mtime alone must keep the key")

	assert.NoError(t, os.WriteFile(file, []byte("two"), 0o644))
	assert.NotEqual(t, before, workflowFilesHash(dir))

	assert.NoError(t, os.WriteFile(file, []byte("one"), 0o644))
	assert.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche", "prompts"), 0o755))
	assert.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "prompts", "p.md"), []byte("x"), 0o644))
	assert.NotEqual(t, before, workflowFilesHash(dir), "a prompt file is part of the view")
}

func TestWorkflowFilesHash_ModuleFiles(t *testing.T) {
	dir := t.TempDir()
	local := t.TempDir() // a local-path module outside the project
	write := func(path, text string) {
		assert.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		assert.NoError(t, os.WriteFile(path, []byte(text), 0o644))
	}
	wf := filepath.Join(dir, ".cloche", "modules", "shared", "deploy.cloche")
	write(wf, "one")
	write(filepath.Join(dir, ".cloche", "modules", "shared", "module.toml"), "name = \"shared\"\n")
	write(filepath.Join(local, "far.cloche"), "one")
	lock := filepath.Join(dir, ".cloche", "modules.lock")
	write(lock, "[[module]]\nname = \"far\"\nsource = \"path:"+local+"\"\n")
	base := workflowFilesHash(dir)

	write(wf, "two")
	edited := workflowFilesHash(dir)
	assert.NotEqual(t, base, edited, "a vendored module workflow is part of the key")

	write(filepath.Join(dir, ".cloche", "modules", "shared", "module.toml"), "name = \"shared\"\n# x\n")
	assert.NotEqual(t, edited, workflowFilesHash(dir), "a module manifest is part of the key")

	before := workflowFilesHash(dir)
	write(lock, "[[module]]\nname = \"far\"\nsource = \"path:"+local+"\"\n# pinned\n")
	assert.NotEqual(t, before, workflowFilesHash(dir), "modules.lock is part of the key")

	before = workflowFilesHash(dir)
	write(filepath.Join(local, "far.cloche"), "two")
	assert.NotEqual(t, before, workflowFilesHash(dir), "a local-path module's files are part of the key")

	before = workflowFilesHash(dir)
	write(filepath.Join(local, "far.cloche"), "two")
	assert.Equal(t, before, workflowFilesHash(dir), "identical content keeps the key")
}
