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

// verticalFixture is a work clone of an origin whose main has one commit, with
// stubs for the cloche/clo key-value commands (files under kv) on PATH, so the
// vertical scripts run for real.
type verticalFixture struct {
	origin, work, kv string
	env              []string
}

func newVerticalFixture(t *testing.T) *verticalFixture {
	t.Helper()
	root := t.TempDir()
	f := &verticalFixture{origin: filepath.Join(root, "origin.git"), work: filepath.Join(root, "work"), kv: filepath.Join(root, "kv")}
	require.NoError(t, os.MkdirAll(f.kv, 0o755))
	gitRun(t, root, "init", "-q", "--bare", "-b", "main", f.origin)
	gitRun(t, root, "clone", "-q", f.origin, f.work)
	gitRun(t, f.work, "checkout", "-q", "-b", "main")
	f.commit(t, "main.txt")
	gitRun(t, f.work, "push", "-q", "origin", "main")

	bin := filepath.Join(root, "bin")
	require.NoError(t, os.MkdirAll(bin, 0o755))
	kvStub := "#!/bin/sh\ncase \"$1\" in\n  get) cat \"$KV_DIR/$2\" 2>/dev/null || exit 1;;\n  set) printf '%s' \"$3\" > \"$KV_DIR/$2\";;\nesac\n"
	for name, body := range map[string]string{"cloche": kvStub, "clo": kvStub} {
		require.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755))
	}
	f.env = append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"KV_DIR="+f.kv, "CLOCHE_TASK_ID=my-feat", "CLOCHE_PROJECT_DIR="+f.work)
	return f
}

// commit adds a file in a new commit on the work clone's current branch.
func (f *verticalFixture) commit(t *testing.T, file string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(f.work, file), []byte(file+"\n"), 0o644))
	gitRun(t, f.work, "add", ".")
	gitRun(t, f.work, "commit", "-q", "-m", "add "+file)
}

// pushBranch creates branch from main with one commit and pushes it.
func (f *verticalFixture) pushBranch(t *testing.T, branch string) {
	t.Helper()
	gitRun(t, f.work, "checkout", "-q", "-b", branch, "main")
	f.commit(t, strings.ReplaceAll(branch, "/", "-")+".txt")
	gitRun(t, f.work, "push", "-q", "origin", branch)
	gitRun(t, f.work, "checkout", "-q", "main")
}

func (f *verticalFixture) setKV(t *testing.T, key, value string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(f.kv, key), []byte(value), 0o644))
}

func (f *verticalFixture) getKV(key string) string {
	b, _ := os.ReadFile(filepath.Join(f.kv, key))
	return string(b)
}

func (f *verticalFixture) git(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", f.work}, args...)...).Output()
	require.NoError(t, err)
	return strings.TrimSpace(string(out))
}

func (f *verticalFixture) run(t *testing.T, script string) string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("..", "..", ".cloche", "scripts", script))
	require.NoError(t, err)
	cmd := exec.Command("bash", path)
	cmd.Dir = f.work
	// daemon-addr:ok f.env is built from os.Environ() in the fixture setup.
	cmd.Env = append(f.env, "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s: %s", script, out)
	return string(out)
}

// The test-plan branch is based on design_branch when Phase 0.5 set it, else on
// vertical_base_branch, else on main.
func TestVerticalPrepareTestPlanBranch_Base(t *testing.T) {
	for _, tc := range []struct {
		name string
		kv   map[string]string
		base string
	}{
		{"design branch set", map[string]string{"design_branch": "vertical/my-feat/design"}, "vertical/my-feat/design"},
		{"vertical base branch set", map[string]string{"vertical_base_branch": "release"}, "release"},
		{"nothing set", nil, "main"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newVerticalFixture(t)
			f.pushBranch(t, "vertical/my-feat/design")
			f.pushBranch(t, "release")
			for k, v := range tc.kv {
				f.setKV(t, k, v)
			}

			f.run(t, "vertical-prepare-test-plan-branch.sh")

			assert.Equal(t, "vertical/my-feat/test-plan", f.git(t, "rev-parse", "--abbrev-ref", "HEAD"))
			assert.Equal(t, f.git(t, "rev-parse", "origin/"+tc.base), f.git(t, "rev-parse", "HEAD"))
			assert.Equal(t, tc.base, f.getKV("current_base_branch"))
		})
	}
}
