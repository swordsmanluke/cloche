package web

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestE2ERunsInCheckMainSuite guards the wiring: the Chromium layout tests
// (npm run test:e2e) must be invoked by a tracked workflow, or nothing runs
// them. The file is read from git, not the working tree. Where Chromium or
// npm is missing the JS tests skip themselves, so the runner never fails there.
func TestE2ERunsInCheckMainSuite(t *testing.T) {
	const path = ".cloche/check-main-suite.cloche"
	root, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Skip("not in a git checkout")
	}
	cmd := exec.Command("git", "show", "HEAD:"+path)
	cmd.Dir = strings.TrimSpace(string(root))
	out, err := cmd.Output()
	if err != nil {
		t.Skip(path + " is not committed yet")
	}
	require.Contains(t, string(out), "npm run test:e2e", path+" must run the browser layout tests")
	require.Contains(t, string(out), "command -v npm", path+" must skip, not fail, where npm is missing")
}
