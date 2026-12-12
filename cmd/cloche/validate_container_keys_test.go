package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValidateProject_RemovedContainerKeys(t *testing.T) {
	for _, key := range []string{"profile", "notes", "dra"} {
		dir := setupValidProject(t)
		writeCloche(t, dir, "watcher.cloche", "workflow watcher {\n  container { "+key+" = \"x\" }\n"+
			"  step run {\n    run = \"true\"\n    results = [success]\n  }\n  run:success -> done\n}\n")
		onlyError(t, validateProject(dir, ""), "watcher.cloche:", "unknown container key", `"`+key+`"`)
	}
}

func TestValidateProject_LockDownKeysAreAccepted(t *testing.T) {
	dir := setupValidProject(t)
	writeCloche(t, dir, "watcher.cloche", "workflow watcher {\n  container {\n    locked = true\n    network_allow = [\"api.anthropic.com\"]\n  }\n"+
		"  step run {\n    run = \"true\"\n    results = [success]\n  }\n  run:success -> done\n}\n")
	assert.Empty(t, validateProject(dir, ""))
}
