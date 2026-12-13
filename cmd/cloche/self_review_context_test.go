package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
}

// The script before self-review writes a context file naming the repo, the
// layer branch, the base branch, the diff stat and the test command; when it
// cannot build that, it still exits 0 and leaves no usable file.
func TestSelfReviewContextScript(t *testing.T) {
	script, err := filepath.Abs("../../.cloche/scripts/self-review-context.sh")
	require.NoError(t, err)
	const layer = "vertical/t/layer-1"

	cases := []struct {
		name    string
		commits bool   // the layer branch has a commit on top of main
		base    string // base branch handed to the script
		usable  bool
	}{
		{"layer on top of its base", true, "main", true},
		{"base branch does not exist", true, "no-such-branch", false},
		{"layer identical to its base", false, "main", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo := t.TempDir()
			ctxFile := filepath.Join(t.TempDir(), "self-review-context.md")
			gitRun(t, repo, "init", "-q", "-b", "main")
			gitRun(t, repo, "commit", "-q", "--allow-empty", "-m", "base")
			gitRun(t, repo, "checkout", "-q", "-b", layer)
			if c.commits {
				require.NoError(t, os.WriteFile(filepath.Join(repo, "feature.go"), []byte("package x\n"), 0o644))
				gitRun(t, repo, "add", ".")
				gitRun(t, repo, "commit", "-q", "-m", "layer")
			}

			cmd := exec.Command("bash", script)
			cmd.Dir = repo
			cmd.Env = append(os.Environ(),
				"SELF_REVIEW_REPO_DIR="+repo,
				"SELF_REVIEW_BASE_BRANCH="+c.base,
				"SELF_REVIEW_CONTEXT_FILE="+ctxFile,
				"SELF_REVIEW_TEST_CMD=go test ./...")
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "script must not abort the workflow: %s", out)

			data, readErr := os.ReadFile(ctxFile)
			if !c.usable {
				if readErr == nil {
					assert.Contains(t, strings.ToLower(string(data)), "unusable")
				} else {
					assert.True(t, os.IsNotExist(readErr), "%v", readErr)
				}
				return
			}
			require.NoError(t, readErr)
			for _, want := range []string{repo, layer, c.base, "feature.go", "go test ./..."} {
				assert.Contains(t, string(data), want)
			}
		})
	}
}
