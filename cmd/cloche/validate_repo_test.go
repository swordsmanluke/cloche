package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
)

// This repository's own .cloche configuration validates. The modules' required
// binaries only need to be found on PATH, so stubs stand in for bd and saga.
func TestValidateProject_ThisRepository(t *testing.T) {
	bin := t.TempDir()
	for _, name := range []string{"bd", "saga"} {
		assert.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nexit 0\n"), 0o755))
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	assert.Empty(t, validateProject(filepath.Join("..", ".."), ""))
}
