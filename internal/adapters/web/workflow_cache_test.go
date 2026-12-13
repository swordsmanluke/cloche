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
