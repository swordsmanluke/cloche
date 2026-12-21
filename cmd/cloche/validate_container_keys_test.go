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

func lockedWorkflow(t *testing.T, body string) string {
	dir := setupValidProject(t)
	writeCloche(t, dir, "watcher.cloche", "workflow watcher {\n  container {\n"+body+"  }\n"+
		"  step run {\n    run = \"true\"\n    results = [success]\n  }\n  run:success -> done\n}\n")
	return dir
}

func TestValidateProject_LockedMustBeBool(t *testing.T) {
	dir := lockedWorkflow(t, "    locked = \"yes\"\n")
	onlyError(t, validateProject(dir, ""), "watcher.cloche:", "container.locked", `"yes"`)

	for _, v := range []string{"true", "false"} {
		assert.Empty(t, validateProject(lockedWorkflow(t, "    locked = "+v+"\n"), ""))
	}
}

func TestValidateProjectWarnings_NetworkAllowWildcard(t *testing.T) {
	dir := lockedWorkflow(t, "    locked = true\n    network_allow = [\"*\", \"github.com\"]\n")
	assert.Empty(t, validateProject(dir, ""))
	warns := validateProjectWarnings(dir, "")
	if assert.Len(t, warns, 1) {
		assert.Contains(t, warns[0], "network_allow")
		assert.Contains(t, warns[0], `"*"`)
	}

	dir = lockedWorkflow(t, "    locked = true\n    network_allow = [\"github.com\"]\n")
	assert.Empty(t, validateProjectWarnings(dir, ""))
}

func TestValidateProject_NetworkAllowHostSyntax(t *testing.T) {
	for _, list := range []string{`"bad host!"`, `"a..b"`, `"a.com", "", "b.com"`, `"host:99999"`} {
		dir := lockedWorkflow(t, "    network_allow = ["+list+"]\n")
		onlyError(t, validateProject(dir, ""), "watcher.cloche:", "network_allow")
	}
	for _, list := range []string{`"github.com", "*.example.com", "host:443"`, `"*"`} {
		assert.Empty(t, validateProject(lockedWorkflow(t, "    network_allow = ["+list+"]\n"), ""), list)
	}
}

func promptWorkflow(t *testing.T, containerBody string) string {
	dir := setupValidProject(t)
	writeCloche(t, dir, "watcher.cloche", "workflow watcher {\n  container {\n"+containerBody+"  }\n"+
		"  step think {\n    prompt = \"do it\"\n    results = [success]\n  }\n  think:success -> done\n}\n")
	return dir
}

func TestValidateProjectWarnings_NetworkAllowWithoutModelAPI(t *testing.T) {
	warns := validateProjectWarnings(promptWorkflow(t, "    network_allow = [\"github.com\"]\n"), "")
	if assert.Len(t, warns, 1) {
		assert.Contains(t, warns[0], "api.anthropic.com")
	}
	for _, body := range []string{
		"    network_allow = [\"github.com\", \"api.anthropic.com\"]\n",
		"    network_allow = [\"*.anthropic.com\"]\n",
		"    network_allow = [\"*\"]\n",
		"",
	} {
		assert.Empty(t, validateProjectWarnings(promptWorkflow(t, body), ""), body)
	}
	// A workflow with only script steps needs no model API.
	assert.Empty(t, validateProjectWarnings(lockedWorkflow(t, "    network_allow = [\"github.com\"]\n"), ""))
}
