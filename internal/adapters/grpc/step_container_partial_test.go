package grpc

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/host"
)

// okTransport accepts every command; failOn fails the ones naming it.
type okTransport struct {
	failOn string
}

func (o okTransport) Exec(ctx context.Context, user string, argv ...string) ([]byte, error) {
	return o.ExecStdin(ctx, user, nil, argv...)
}

func (o okTransport) ExecStdin(_ context.Context, _ string, stdin io.Reader, argv ...string) ([]byte, error) {
	if stdin != nil {
		io.Copy(io.Discard, stdin)
	}
	if o.failOn != "" && strings.Contains(strings.Join(argv, " "), o.failOn) {
		return []byte("boom"), assert.AnError
	}
	return nil, nil
}

func (okTransport) PushURL(dir string) string { return dir }

// failingGetStore fails the first GetStepSeed.
type failingGetStore struct {
	*sqlite.Store
	failed bool
}

func (s *failingGetStore) GetStepSeed(ctx context.Context, runID, key string) ([]byte, bool, error) {
	if !s.failed {
		s.failed = true
		return nil, false, assert.AnError
	}
	return s.Store.GetStepSeed(ctx, runID, key)
}

func partialGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
	return strings.TrimSpace(string(out))
}

type partialFixture struct {
	d      *DaemonExecutor
	store  *failingGetStore
	parent *containerParent
	child  []repoWorktree
}

// newPartialFixture is a parent of two repositories, "one" (sub "") and "two"
// (sub "sub2"), each held narrowly as "keep"; the child's result touches
// "svc1" and "svc2", outside both sets.
func newPartialFixture(t *testing.T, fail string) *partialFixture {
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	partialGit(t, tmp, "init", "-q", "-b", "main", repo)
	writeTestFile(t, filepath.Join(repo, "keep/k.go"), "k\n")
	partialGit(t, repo, "add", "-A")
	partialGit(t, repo, "commit", "-q", "-m", "base")
	base := partialGit(t, repo, "rev-parse", "HEAD")
	partialGit(t, repo, "checkout", "-q", "-b", "child")
	writeTestFile(t, filepath.Join(repo, "svc1/a.go"), "a\n")
	writeTestFile(t, filepath.Join(repo, "svc2/b.go"), "b\n")
	partialGit(t, repo, "add", "-A")
	partialGit(t, repo, "commit", "-q", "-m", "fix")

	store, err := sqlite.NewStore(filepath.Join(tmp, "cloche.db"))
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	fs := &failingGetStore{Store: store, failed: true}

	one := resolvedRepo{Name: "one", Path: repo}
	two := resolvedRepo{Name: "two", Path: repo, SubPath: "sub2"}
	prepared := []repoWorktree{
		{Repo: one, BaseSHA: base, LandablePaths: []string{"keep"}},
		{Repo: two, BaseSHA: base, LandablePaths: []string{"keep"}},
	}
	child := []repoWorktree{
		{Repo: one, BaseSHA: base, Worktree: docker.ExtractWorktree{Branch: "child"}},
		{Repo: two, BaseSHA: base, Worktree: docker.ExtractWorktree{Branch: "child"}},
	}
	d := &DaemonExecutor{
		store: fs, projectDir: tmp, worktrees: map[string][]repoWorktree{"slot": prepared},
		hostExec:        &host.Executor{HostRunID: "run1"},
		parentTransport: func(string) docker.SeedTransport { return okTransport{failOn: fail} },
	}
	return &partialFixture{d: d, store: fs, child: child, parent: &containerParent{
		containerID: "c1", slot: "slot", session: &docker.ContainerSession{ContainerID: "c1"}, prepared: prepared,
	}}
}

func (f *partialFixture) record(t *testing.T) parentRecord {
	t.Helper()
	data, found, err := f.store.Store.GetStepSeed(context.Background(), "run1", parentRecordKey("c1"))
	require.NoError(t, err)
	var rec parentRecord
	if found {
		require.NoError(t, json.Unmarshal(data, &rec))
	}
	return rec
}

// A widening that succeeded for one repository stays recorded and landable
// when a later repository fails.
func TestCopyBack_PartialFailureKeepsEarlierWidening(t *testing.T) {
	f := newPartialFixture(t, "/sub2")

	err := f.d.copyBack(context.Background(), f.parent, "k1", f.child)
	require.Error(t, err)

	assert.Equal(t, config.PathSet{"one": {"svc1", "svc2"}}, f.d.widened["slot"])
	assert.Equal(t, []string{"keep", "svc1", "svc2"}, f.d.worktrees["slot"][0].LandablePaths)
	assert.Equal(t, []string{"keep"}, f.d.worktrees["slot"][1].LandablePaths)

	rec := f.record(t)
	assert.Equal(t, map[string][]string{"one": {"svc1", "svc2"}}, rec.Widened)
	assert.Empty(t, rec.CopiedBack, "the key is marked only once every repository applied")
}

// A failed read of the record is retried: the flag is set only on success.
func TestLoadParentRecord_FailedReadIsRetried(t *testing.T) {
	f := newPartialFixture(t, "")
	f.store.failed = false
	data, err := json.Marshal(parentRecord{Widened: map[string][]string{"one": {"svc1"}}})
	require.NoError(t, err)
	require.NoError(t, f.store.Store.SaveStepSeed(context.Background(), "run1", parentRecordKey("c1"), data))

	require.Error(t, f.d.loadParentRecord(context.Background(), f.parent))
	assert.False(t, f.d.widenedLoaded["slot"])

	require.NoError(t, f.d.loadParentRecord(context.Background(), f.parent))
	assert.True(t, f.d.widenedLoaded["slot"])
	assert.Equal(t, config.PathSet{"one": {"svc1"}}, f.d.widened["slot"])
	assert.Equal(t, []string{"keep", "svc1"}, f.d.worktrees["slot"][0].LandablePaths)
}

func writeTestFile(t *testing.T, p, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
}
