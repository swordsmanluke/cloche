package web

import (
	"os/exec"
	"path/filepath"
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
	show := func(p string) (string, error) {
		cmd := exec.Command("git", "show", "HEAD:"+p)
		cmd.Dir = strings.TrimSpace(string(root))
		out, err := cmd.Output()
		return string(out), err
	}
	wf, err := show(path)
	if err != nil {
		t.Skip(path + " is not committed yet")
	}
	require.Contains(t, wf, "npm run test:e2e", path+" must run the browser layout tests")
	require.Contains(t, wf, "command -v npm", path+" must skip, not fail, where npm is missing")

	install := strings.Index(wf, "playwright install chromium")
	run := strings.Index(wf, "npm run test:e2e")
	require.GreaterOrEqual(t, install, 0, path+" must install Chromium")
	require.Less(t, install, run, "Chromium must be installed before the tests run")
	require.Contains(t, wf, "require-e2e-pass.sh", path+" must fail on zero passing tests")
	require.Contains(t, wf, "rc=$?", path+" must keep the tests' own exit code")

	usage, err := show("docs/USAGE.md")
	if err == nil {
		require.Contains(t, usage, "playwright install chromium")
		require.Contains(t, usage, "zero passing tests")
		require.NotContains(t, usage, "where Chromium isn't installed. The dev")
	}
}

func TestE2EPassGuard(t *testing.T) {
	cases := []struct {
		name, tap string
		ok        bool
	}{
		{"all pass", "# tests 58\n# pass 58\n# fail 0\n# skipped 0\n", true},
		{"all skipped", "# tests 58\n# pass 0\n# fail 0\n# skipped 58\n", false},
		{"no summary", "", false},
		{"some failed", "# pass 3\n# fail 1\n", false},
	}
	script, err := filepath.Abs("require-e2e-pass.sh")
	require.NoError(t, err)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cmd := exec.Command("sh", script)
			cmd.Stdin = strings.NewReader(c.tap)
			err := cmd.Run()
			if c.ok {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}
