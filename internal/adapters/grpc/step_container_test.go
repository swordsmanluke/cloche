package grpc_test

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	server "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// A `repos` list on a workflow step of a container workflow: the parent's work
// is checkpointed to seed the child, and the child's fixes are copied back into
// the parent, which a fix outside its subset widens by the whole unit.

// stepReposParent is a container workflow of three steps whose middle one calls
// "check" with repos.
func stepReposParent(repos, failWiring string) string {
	return `workflow billing-task {
  container {
    id = "billing"
  }
  step implement {
    run     = "true"
    results = [success, fail]
  }
  step check {
    workflow_name = "check"
    repos         = [` + repos + `]
    results       = [success, fail]
  }
  step finish {
    run     = "true"
    results = [success, fail]
  }
  implement:success -> check
  implement:fail -> abort
  check:success -> finish
  check:fail -> ` + failWiring + `
  finish:success -> done
  finish:fail -> abort
}
`
}

func writeFiles(ws string, files map[string]string) {
	for f, content := range files {
		p := filepath.Join(ws, f)
		if content == "" {
			os.Remove(p)
			continue
		}
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(content), 0o644)
	}
}

// containerParentFixture is a billing-only attempt whose container workflow
// "implement" changes the files in implemented and whose child changes the files in fixes.
func containerParentFixture(t *testing.T, repos, failWiring string, implemented, fixes map[string]string, childResult string) *stepReposFixture {
	f := newStepReposFixture(t, []string{"billing"}, nil, stepReposParent(repos, failWiring))
	f.rt.stepActs = map[string]func(string) string{
		"implement": func(ws string) string { writeFiles(ws, implemented); return "" },
		"work":      func(ws string) string { writeFiles(ws, fixes); return childResult },
	}
	return f
}

func (f *stepReposFixture) refs(prefix string) []string {
	out := seedGit(f.t, f.repo, "for-each-ref", "--format=%(refname)", prefix)
	if out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

func (f *stepReposFixture) published() string {
	branch, ok, err := f.store.GetContextKey(context.Background(), "task1", "att1", "host1", "child_branch")
	require.NoError(f.t, err)
	require.True(f.t, ok, "child_branch is set")
	return "refs/heads/" + branch
}

func (f *stepReposFixture) show(ref, path string) string {
	cmd := exec.Command("git", "-C", f.repo, "show", ref+":"+path)
	out, err := cmd.Output()
	if err != nil {
		return "<absent>"
	}
	return string(out)
}

// repoError is why the dispatching step failed, from the repo_error key.
func (f *stepReposFixture) repoError() string {
	reason, _, err := f.store.GetContextKey(context.Background(), "task1", "att1", "host1", domain.RepoErrorKey)
	require.NoError(f.t, err)
	return reason
}

var (
	billingEdit = map[string]string{"services/billing/billing.go": "billing edit\n"}
	ledgerFix   = map[string]string{
		"services/ledger/ledger.go": "ledger fix\n", "services/ledger/new.go": "new file\n", "services/ledger/old.go": "",
	}
)

// The whole path: checkpoint seeds the child, the fix outside the parent's
// subset widens it by the ledger component, and everything lands through the
// parent's own extraction.
func TestContainerStepRepos_FixOutsideTheSubsetWidensTheParentAndLands(t *testing.T) {
	f := containerParentFixture(t, `"ledger"`, "abort", billingEdit, ledgerFix, "")
	base := seedGit(t, f.repo, "rev-parse", "HEAD")

	res, err := f.dispatchWorkflow("develop", "billing-task", nil)
	require.NoError(t, err)
	require.Equal(t, "success", res.Result)
	require.Len(t, f.started, 2, "the parent, then the step's own container")
	parent, child := f.rt.workspaces["keep-work-1"], f.rt.workspaces["keep-work-2"]

	// Seed: the checkpoint, a commit holding the parent's edit on top of its
	// base: not the base, and not the published branch.
	checkpoint := f.started[1].head
	assert.NotEqual(t, base, checkpoint)
	assert.Equal(t, "billing edit\n", f.show(checkpoint, "services/billing/billing.go"))
	assert.Equal(t, base, seedGit(t, f.repo, "rev-parse", checkpoint+"^"), "cut at the parent's base")
	assert.Equal(t, tracked("services/ledger", "go.mod"), f.started[1].files, "the child holds only its own selection")

	// Copy back: the whole ledger component with the fix, nothing the child
	// deleted, and the parent's own edit untouched by the child's extraction.
	assert.Equal(t, "ledger fix\n", mustReadFile(t, filepath.Join(parent, "services/ledger/ledger.go")))
	assert.Equal(t, "new file\n", mustReadFile(t, filepath.Join(parent, "services/ledger/new.go")))
	assert.NoFileExists(t, filepath.Join(parent, "services/ledger/old.go"))
	assert.Equal(t, "billing edit\n", mustReadFile(t, filepath.Join(parent, "services/billing/billing.go")))
	assert.NoFileExists(t, filepath.Join(child, "services/billing/billing.go"), "the child never held billing")

	// Landing: one branch, with the parent's edit and the fix, no second one.
	tip := f.published()
	assert.Equal(t, "billing edit\n", f.show(tip, "services/billing/billing.go"))
	assert.Equal(t, "ledger fix\n", f.show(tip, "services/ledger/ledger.go"))
	assert.Equal(t, "new file\n", f.show(tip, "services/ledger/new.go"))
	assert.Equal(t, "<absent>", f.show(tip, "services/ledger/old.go"))
	assert.Equal(t, "base docs/outside.md\n", f.show(tip, "docs/outside.md"))

	// The checkpoint and the child's branch are gone when the step ends.
	assert.Empty(t, f.refs("refs/heads/cloche/att1-billing-ckpt-*"))
	assert.Empty(t, f.refs("refs/heads/cloche/att1-shared-repos-*"))

	// Later steps get the widened list; earlier ones did not.
	env := map[string]string{}
	for _, es := range f.rt.stepsSeen {
		env[es.StepName] = es.Config["env."+domain.SubsetPathsEnvVar]
	}
	assert.Empty(t, env["implement"])
	assert.Contains(t, strings.Split(env["finish"], ","), "services/ledger")
	assert.Contains(t, strings.Split(env["finish"], ","), "services/billing")
}

// A fix inside the parent's own set is applied as it is: no widening.
func TestContainerStepRepos_FixInsideTheSetIsAppliedAsItIs(t *testing.T) {
	f := containerParentFixture(t, `"billing"`, "abort", nil,
		map[string]string{"libs/money/money.go": "money fix\n", "services/billing/extra.go": "x\n"}, "")

	res, err := f.dispatchWorkflow("develop", "billing-task", nil)
	require.NoError(t, err)
	require.Equal(t, "success", res.Result)

	parent := f.rt.workspaces["keep-work-1"]
	assert.Equal(t, "money fix\n", mustReadFile(t, filepath.Join(parent, "libs/money/money.go")))
	assert.NoFileExists(t, filepath.Join(parent, "services/ledger/ledger.go"))
	tip := f.published()
	assert.Equal(t, "money fix\n", f.show(tip, "libs/money/money.go"))
	for _, es := range f.rt.stepsSeen {
		assert.NotContains(t, es.Config, "env."+domain.SubsetPathsEnvVar, es.StepName)
	}
}

// Only what the result commit holds is copied: a file the child's container
// has that extraction did not take (an override) never reaches the parent.
func TestContainerStepRepos_CopiesTheResultCommitNotTheChildsTree(t *testing.T) {
	// .gitignore'd files are not in the result commit; the child writes one.
	fixes := map[string]string{"services/ledger/ledger.go": "ledger fix\n", "services/ledger/.cache.tmp": "raw\n"}
	f := containerParentFixture(t, `"ledger"`, "abort", nil, fixes, "")
	require.NoError(t, os.WriteFile(filepath.Join(f.repo, ".git", "info", "exclude"), []byte(".cloche/\n*.tmp\n"), 0o644))
	// The ignore rule lives in the child's own workspace.
	f.rt.stepActs["work"] = func(ws string) string {
		require.NoError(t, os.WriteFile(filepath.Join(ws, ".git", "info", "exclude"), []byte("*.tmp\n"), 0o644))
		writeFiles(ws, fixes)
		return ""
	}

	res, err := f.dispatchWorkflow("develop", "billing-task", nil)
	require.NoError(t, err)
	require.Equal(t, "success", res.Result)

	parent := f.rt.workspaces["keep-work-1"]
	assert.Equal(t, "ledger fix\n", mustReadFile(t, filepath.Join(parent, "services/ledger/ledger.go")))
	assert.NoFileExists(t, filepath.Join(parent, "services/ledger/.cache.tmp"))
}

// A failed step copies nothing back and leaves nothing behind.
func TestContainerStepRepos_FailedStepCopiesNothingBack(t *testing.T) {
	f := containerParentFixture(t, `"ledger"`, "finish", billingEdit, ledgerFix, "fail")

	res, err := f.dispatchWorkflow("develop", "billing-task", nil)
	require.NoError(t, err)
	require.Equal(t, "success", res.Result, "the fail wiring carried on to finish")

	parent := f.rt.workspaces["keep-work-1"]
	assert.NoFileExists(t, filepath.Join(parent, "services/ledger/ledger.go"))
	tip := f.published()
	assert.Equal(t, "billing edit\n", f.show(tip, "services/billing/billing.go"))
	assert.Equal(t, "base services/ledger/ledger.go\n", f.show(tip, "services/ledger/ledger.go"))
	assert.Empty(t, f.refs("refs/heads/cloche/att1-billing-ckpt-*"))
	assert.Empty(t, f.refs("refs/heads/cloche/att1-shared-repos-*"))
	for _, es := range f.rt.stepsSeen {
		assert.NotContains(t, es.Config, "env."+domain.SubsetPathsEnvVar, es.StepName)
	}
}

// A parent change outside what it may land fails the step before anything
// starts, naming the path; the parent is kept.
func TestContainerStepRepos_CheckpointRefusesAChangeOutsideTheParentsSet(t *testing.T) {
	f := containerParentFixture(t, `"ledger"`, "abort", map[string]string{"docs/outside.md": "stray\n"}, ledgerFix, "")

	res, err := f.dispatchWorkflow("develop", "billing-task", nil)
	require.NoError(t, err)
	assert.Equal(t, "fail", res.Result)

	assert.Contains(t, f.repoError(), "docs/outside.md")
	assert.Len(t, f.started, 1, "no container for the step")
	assert.Empty(t, f.refs("refs/heads/cloche/att1-billing-ckpt-*"))
	assert.Equal(t, "stray\n", mustReadFile(t, filepath.Join(f.rt.workspaces["keep-work-1"], "docs/outside.md")), "the parent keeps its work")
}

// An unknown name fails the step through its fail wiring, as in a host workflow.
func TestContainerStepRepos_UnknownNameTakesTheFailWiring(t *testing.T) {
	f := containerParentFixture(t, `"billng"`, "abort", nil, nil, "")

	res, err := f.dispatchWorkflow("develop", "billing-task", nil)
	require.NoError(t, err)
	assert.Equal(t, "fail", res.Result)
	assert.Contains(t, f.repoError(), "billng")
	assert.NotContains(t, f.repoError(), "host workflow")
}

// A step with repos in a container workflow never shares a container with a
// step that holds a different tree.
func TestContainerStepRepos_DifferentSelectionsNeverShareAContainer(t *testing.T) {
	two := strings.Replace(stepReposParent(`"billing"`, "abort"), "step finish {", `step check2 {
    workflow_name = "check"
    repos         = ["mono"]
    results       = [success, fail]
  }
  step finish {`, 1)
	two = strings.Replace(two, "check:success -> finish", "check:success -> check2\n  check2:success -> finish\n  check2:fail -> abort", 1)
	f := newStepReposFixture(t, nil, nil, two)

	res, err := f.dispatchWorkflow("develop", "billing-task", nil)
	require.NoError(t, err)
	require.Equal(t, "success", res.Result)

	require.Len(t, f.started, 3, "the parent and one container per selection")
	assert.Equal(t, tracked("services/billing", "libs/money", "go.mod"), f.started[1].files)
	assert.Equal(t, stepReposTracked, f.started[2].files)
}

// recordingTransport records the commands issued to the parent container and
// fails the one containing failOn.
type recordingTransport struct {
	docker.SeedTransport
	mu     sync.Mutex
	calls  []string
	failOn string
}

func (r *recordingTransport) ExecStdin(ctx context.Context, user string, stdin io.Reader, argv ...string) ([]byte, error) {
	line := user + ": " + strings.Join(argv, " ")
	r.mu.Lock()
	r.calls = append(r.calls, line)
	r.mu.Unlock()
	if r.failOn != "" && strings.Contains(line, r.failOn) {
		if stdin != nil {
			io.Copy(io.Discard, stdin)
		}
		return []byte("boom"), assert.AnError
	}
	return r.SeedTransport.ExecStdin(ctx, user, stdin, argv...)
}

func (r *recordingTransport) Exec(ctx context.Context, user string, argv ...string) ([]byte, error) {
	return r.ExecStdin(ctx, user, nil, argv...)
}

// Widening runs as the agent user, in order: the unit's base, the copy, the
// sparse checkout, the reapply, then the deletions.
func TestContainerStepRepos_WideningCommandsRunInOrderAsTheAgent(t *testing.T) {
	f := containerParentFixture(t, `"ledger"`, "abort", nil, ledgerFix, "")
	rec := &recordingTransport{}
	f.parentTransport = func(t docker.SeedTransport) docker.SeedTransport { rec.SeedTransport = t; return rec }

	res, err := f.dispatchWorkflow("develop", "billing-task", nil)
	require.NoError(t, err)
	require.Equal(t, "success", res.Result)

	var order []string
	for _, c := range rec.calls {
		assert.True(t, strings.HasPrefix(c, "agent: "), c)
		for _, marker := range []string{"index-pack", "tar -x", "cat > ", "sparse-checkout reapply", "rm -f"} {
			if strings.Contains(c, marker) {
				order = append(order, marker)
			}
		}
	}
	assert.Equal(t, []string{"index-pack", "tar -x", "cat > ", "sparse-checkout reapply", "rm -f"}, order)
}

// A failing command fails the step with the error; the parent is kept as it
// was and nothing is recorded as copied.
func TestContainerStepRepos_FailedWideningFailsTheStepAndKeepsTheParent(t *testing.T) {
	f := containerParentFixture(t, `"ledger"`, "abort", billingEdit, ledgerFix, "")
	f.parentTransport = func(t docker.SeedTransport) docker.SeedTransport {
		return &recordingTransport{SeedTransport: t, failOn: "sparse-checkout reapply"}
	}

	res, err := f.dispatchWorkflow("develop", "billing-task", nil)
	require.NoError(t, err)
	assert.Equal(t, "fail", res.Result)

	parent := f.rt.workspaces["keep-work-1"]
	assert.Equal(t, "billing edit\n", mustReadFile(t, filepath.Join(parent, "services/billing/billing.go")), "the parent keeps its work")
	assert.Empty(t, f.refs("refs/heads/cloche/att1-shared-repos-*"))
}

func mustReadFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	require.NoError(t, err)
	return string(b)
}

// storedRecord reads the record of the step "check" dispatched under "develop".
func (f *stepReposFixture) storedRecord(runID, key string) map[string]any {
	data, found, err := f.store.GetStepSeed(context.Background(), runID, key)
	require.NoError(f.t, err)
	require.True(f.t, found, "no record %q for %s", key, runID)
	var rec map[string]any
	require.NoError(f.t, json.Unmarshal(data, &rec))
	return rec
}

func (f *stepReposFixture) saveRecord(runID, key string, rec map[string]any) {
	data, err := json.Marshal(rec)
	require.NoError(f.t, err)
	require.NoError(f.t, f.store.SaveStepSeed(context.Background(), runID, key, data))
}

// A resumed parent rebuilds the step's seed and the widened set from the run's
// records, and applies the step's copy-back only if the record does not say it
// already was.
func TestContainerStepRepos_ResumeAppliesTheCopyBackOnce(t *testing.T) {
	for _, tc := range []struct {
		name       string
		markerKept bool
	}{
		{name: "copy-back already applied", markerKept: true},
		{name: "copy-back not yet applied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := containerParentFixture(t, `"ledger"`, "abort", billingEdit, ledgerFix, "")
			res, err := f.dispatchWorkflow("develop", "billing-task", nil)
			require.NoError(t, err)
			require.Equal(t, "success", res.Result)
			original := f.started[1]

			// The run recorded the child's seed and, for the parent, the
			// copy-back and the widened set, in one record.
			parentKey := "parent:billing"
			parentRec := f.storedRecord("host1", parentKey)
			assert.Equal(t, map[string]any{"mono": []any{"services/ledger"}}, parentRec["Widened"])
			require.Equal(t, []any{"develop/check/check"}, parentRec["CopiedBack"])
			stepRec := f.storedRecord("host1", "develop/check/check")
			assert.Equal(t, true, stepRec["Done"])

			// The run stopped before the step finished.
			stepRec["Done"] = false
			f.saveRecord("host1", "develop/check/check", stepRec)
			if !tc.markerKept {
				parentRec["CopiedBack"] = []any{}
				f.saveRecord("host1", parentKey, parentRec)
			}
			for _, ref := range f.refs("refs/heads/cloche/att1-*") {
				seedGit(t, f.repo, "update-ref", "-d", ref)
			}

			require.NoError(t, f.store.CopyStepSeeds(context.Background(), "host1", "host2"))
			// A resumed run starts new containers.
			f.rt.pool = docker.NewContainerPool(f.rt)
			f.newExecutor("host2", "develop")
			f.rt.stepsSeen = nil
			res, err = f.dispatchWorkflow("develop", "billing-task", nil)
			require.NoError(t, err)
			require.Equal(t, "success", res.Result)

			rebuilt := f.started[len(f.started)-1]
			assert.Equal(t, original.head, rebuilt.head, "the same seed commit")
			parent, ok := f.rt.workspaces["keep-work-3"]
			require.True(t, ok, "the resumed parent is a new container")
			if tc.markerKept {
				assert.NoFileExists(t, filepath.Join(parent, "services/ledger/ledger.go"), "not applied twice")
			} else {
				assert.Equal(t, "ledger fix\n", mustReadFile(t, filepath.Join(parent, "services/ledger/ledger.go")))
			}
			// Either way the parent's extraction checks against the widened set
			// and later steps are told about it.
			for _, es := range f.rt.stepsSeen {
				if es.StepName == "finish" {
					assert.Contains(t, es.Config["env."+domain.SubsetPathsEnvVar], "services/ledger")
				}
			}
		})
	}
}

// After widening, the parent's own extraction accepts a change in the added
// unit and still refuses one outside everything it holds.
func TestContainerStepRepos_ParentExtractionUsesTheWidenedSet(t *testing.T) {
	for _, tc := range []struct {
		name   string
		edit   map[string]string
		result string
	}{
		{name: "change inside the added unit", edit: map[string]string{"services/ledger/ledger.go": "edited again\n"}, result: "success"},
		{name: "change outside the widened set", edit: map[string]string{"docs/outside.md": "stray\n"}, result: "fail"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := containerParentFixture(t, `"ledger"`, "abort", nil, ledgerFix, "")
			f.rt.stepActs["finish"] = func(ws string) string { writeFiles(ws, tc.edit); return "" }

			res, err := f.dispatchWorkflow("develop", "billing-task", nil)
			require.NoError(t, err)
			assert.Equal(t, tc.result, res.Result)
			if tc.result == "success" {
				assert.Equal(t, "edited again\n", f.show(f.published(), "services/ledger/ledger.go"))
			}
		})
	}
}

// twoRepoParentFixture is a host-less attempt on the "mono" repository only,
// next to a nested repository "app" that the parent container does not
// extract. The container workflow's child step selects "app" and changes the
// files in appFix.
func twoRepoParentFixture(t *testing.T, appFix map[string]string) *stepReposFixture {
	return twoRepoParentFixtureRepos(t, appFix, `"app"`)
}

// twoRepoParentFixtureRepos is twoRepoParentFixture with the child step
// selecting the given repos (a DSL list body, e.g. `"mono", "app"`).
func twoRepoParentFixtureRepos(t *testing.T, appFix map[string]string, repos string) *stepReposFixture {
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "project")
	seedGit(t, tmp, "init", "-q", "-b", "main", repo)
	seedGit(t, repo, "config", "commit.gpgsign", "false")
	for rel, content := range map[string]string{
		".gitignore":          "/app/\n.cloche/\n",
		"README.md":           "mono\n",
		".cloche/config.toml": "[[repositories]]\nname = \"mono\"\npath = \".\"\n\n[[repositories]]\nname = \"app\"\npath = \"app\"\n\n[[components]]\nname = \"core\"\nrepo = \"mono\"\npaths = [\"README.md\"]\n",
		"app/main.go":         "package main\n",
	} {
		p := filepath.Join(repo, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	}
	app := filepath.Join(repo, "app")
	seedGit(t, tmp, "init", "-q", "-b", "main", app)
	seedGit(t, app, "config", "commit.gpgsign", "false")
	seedGit(t, app, "add", "-A")
	seedGit(t, app, "commit", "-q", "-m", "app")
	seedGit(t, repo, "add", "-A")
	seedGit(t, repo, "commit", "-q", "-m", "base")

	f := finishStepReposFixture(t, tmp, repo, []string{"core"}, stepReposParent(repos, "abort"))
	f.seedChildren = []server.ChildRepoSeed{
		{Name: "app", Path: "app", Seed: server.RepoSeed{SHA: seedGit(t, app, "rev-parse", "HEAD"), Branch: "main"}},
	}
	f.newExecutor("host1", "")
	f.rt.stepActs = map[string]func(string) string{
		"implement": func(ws string) string { writeFiles(ws, map[string]string{"README.md": "mono edit\n"}); return "" },
		"work":      func(ws string) string { writeFiles(ws, appFix); return "" },
	}
	return f
}

// stepLogs is everything written to the run's step logs.
func (f *stepReposFixture) stepLogs() string {
	var sb strings.Builder
	filepath.WalkDir(filepath.Join(f.repo, ".cloche", "logs"), func(p string, e os.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			b, _ := os.ReadFile(p)
			sb.Write(b)
		}
		return nil
	})
	return sb.String()
}

// A child that changed a repository the parent does not extract would lose
// the work when the step branch is deleted: the step fails, naming the repo,
// and the parent keeps its state.
func TestContainerStepRepos_ChangeInARepoTheParentDoesNotHoldFailsTheStep(t *testing.T) {
	f := twoRepoParentFixture(t, map[string]string{"app/main.go": "package main // fixed\n"})

	res, err := f.dispatchWorkflow("develop", "billing-task", nil)
	require.NoError(t, err)
	assert.Equal(t, "fail", res.Result, "the fail wiring is followed")
	assert.Contains(t, f.stepLogs(), `repository "app"`)

	parent := f.rt.workspaces["keep-work-1"]
	assert.Equal(t, "mono edit\n", mustReadFile(t, filepath.Join(parent, "README.md")), "the parent keeps its work")
	data, found, err := f.store.GetStepSeed(context.Background(), "host1", "parent:billing")
	require.NoError(t, err)
	if found {
		var rec map[string]any
		require.NoError(t, json.Unmarshal(data, &rec))
		assert.Empty(t, rec["CopiedBack"], "no copy-back was recorded")
	}
}

// A repository the parent does not extract that the child left alone is not
// an error.
func TestContainerStepRepos_UnchangedRepoTheParentDoesNotHoldIsSkipped(t *testing.T) {
	f := twoRepoParentFixture(t, nil)

	res, err := f.dispatchWorkflow("develop", "billing-task", nil)
	require.NoError(t, err)
	assert.Equal(t, "success", res.Result, f.stepLogs())
}

// A child that changed a repository the parent holds and one it does not must
// not leave the held repository's changes in the parent: validation of every
// repository runs before anything is copied.
func TestContainerStepRepos_ChangeInHeldAndUnheldRepoCopiesNothing(t *testing.T) {
	f := twoRepoParentFixtureRepos(t, map[string]string{"app/main.go": "package main // fixed\n", "README.md": "child edit\n"}, `"mono", "app"`)

	res, err := f.dispatchWorkflow("develop", "billing-task", nil)
	require.NoError(t, err)
	assert.Equal(t, "fail", res.Result, "the fail wiring is followed")
	assert.Contains(t, f.stepLogs(), `repository "app"`)

	parent := f.rt.workspaces["keep-work-1"]
	assert.Equal(t, "mono edit\n", mustReadFile(t, filepath.Join(parent, "README.md")), "nothing was copied back")
	data, found, err := f.store.GetStepSeed(context.Background(), "host1", "parent:billing")
	require.NoError(t, err)
	if found {
		var rec map[string]any
		require.NoError(t, json.Unmarshal(data, &rec))
		assert.Empty(t, rec["CopiedBack"], "no copy-back was recorded")
	}
}
