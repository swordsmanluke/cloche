package features_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// BDD plan for git-transport 2 (fetch-based extraction). L1 steps run the real
// daemon branch creation and the real fetch-based extraction against a git
// clone standing in for the container's /workspace, reached through a fake
// `docker` on PATH (no Docker daemon): docker.LocalDockerScript, which runs
// `docker exec` on the host, records every call in $FAKE_DOCKER_LOG and refuses
// `docker cp`, so a copy-out cannot go unnoticed.
func init() { registerScenarios(initGitTransportFetchExtractionScenarios) }

const (
	gtTask    = "task-gt"
	gtAttempt = "att1"
)

type gtWorld struct {
	root, ws, binDir, dockerLog string
	base                        string
	branch                      string
	store                       *sqlite.Store
	wf                          *domain.Workflow
	result                      docker.ExtractResult
	logs                        bytes.Buffer
	restore                     []func()
	files                       map[string]string // path -> content the container ends with ("" + deleted flag below)
	deleted                     []string
	large                       bool
	baseSub                     bool // the base commit tracks a submodule entry "basesub"
	ignoredAndOverride          bool // base tracks secrets/ (.clocheignore'd) and CLAUDE.md (an override)
	wsBefore                    []string
	branchKV                    map[string]string
	repos                       map[string]*gtRepo // multi-repo: name -> repo
	repoNames                   []string
	parallel                    []*gtExtraction
}

// gtRepo is one child repository of a multi-repo run.
type gtRepo struct {
	path, sub, base, branch string
}

// gtExtraction is one of several extractions run against the same branch.
type gtExtraction struct {
	cid, ws string
	result  docker.ExtractResult
	err     error
}

func (w *gtWorld) git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=agent", "GIT_AUTHOR_EMAIL=agent@other",
		"GIT_COMMITTER_NAME=agent", "GIT_COMMITTER_EMAIL=agent@other", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %v: %s: %w", args, bytes.TrimSpace(out), err)
	}
	return strings.TrimSpace(string(out)), nil
}

func (w *gtWorld) mustGit(dir string, args ...string) string {
	out, err := w.git(dir, args...)
	if err != nil {
		panic(err)
	}
	return out
}

func (w *gtWorld) reset() {
	for i := len(w.restore) - 1; i >= 0; i-- {
		w.restore[i]()
	}
	*w = gtWorld{}
}

func (w *gtWorld) setenv(k, v string) {
	old, had := os.LookupEnv(k)
	os.Setenv(k, v)
	w.restore = append(w.restore, func() {
		if had {
			os.Setenv(k, old)
		} else {
			os.Unsetenv(k)
		}
	})
}

// project makes a git project with a base commit and a task in a fresh store.
func (w *gtWorld) project() error {
	root, err := os.MkdirTemp("", "gt-project-")
	if err != nil {
		return err
	}
	w.restore = append(w.restore, func() { os.RemoveAll(root) })
	w.root = root
	w.wf = &domain.Workflow{Name: "develop", Location: domain.LocationContainer}
	files := map[string]string{"edit.txt": "old\n", "gone.txt": "gone\n", "keep.txt": "keep\n"}
	if w.large {
		for i := 0; i < 300; i++ {
			files[fmt.Sprintf("big/f%03d.txt", i)] = strings.Repeat(fmt.Sprintf("line %d of a large repository\n", i), 800)
		}
	}
	if w.ignoredAndOverride {
		files["secrets/keep.txt"] = "tracked, not shipped\n"
		files[".clocheignore"] = "secrets/\n"
		files["CLAUDE.md"] = "host rules\n"
	}
	for name, content := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Join(root, ".cloche"), 0o755); err != nil {
		return err
	}
	steps := [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}}
	if w.baseSub {
		steps = append(steps, []string{"update-index", "--add", "--cacheinfo", "160000,1111111111111111111111111111111111111111,basesub"})
	}
	steps = append(steps, []string{"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "base"})
	for _, a := range steps {
		if _, err := w.git(root, a...); err != nil {
			return err
		}
	}
	w.base, _ = w.git(root, "rev-parse", "HEAD")
	store, err := sqlite.NewStore(filepath.Join(root, ".cloche", "gt.db"))
	if err != nil {
		return err
	}
	w.store = store
	return store.SaveTask(context.Background(), &domain.Task{ID: gtTask, Title: "gt", ProjectDir: root, CreatedAt: time.Now()})
}

func (w *gtWorld) startRun() error {
	if err := grpc.PrepareRunBranchesForTest(context.Background(), w.store, w.root, gtTask, gtAttempt, w.wf); err != nil {
		return err
	}
	w.branch = "cloche/" + gtAttempt + "-" + w.wf.ContainerID()
	return nil
}

// container clones the project into the fake container workspace and installs
// the fake docker.
func (w *gtWorld) container() error {
	if err := w.startRun(); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "gt-container-")
	if err != nil {
		return err
	}
	w.restore = append(w.restore, func() { os.RemoveAll(tmp) })
	w.ws = filepath.Join(tmp, "ws")
	if _, err := w.git(tmp, "clone", "-q", w.root, w.ws); err != nil {
		return err
	}
	w.binDir = filepath.Join(tmp, "bin")
	if err := os.MkdirAll(w.binDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(w.binDir, "docker"), []byte(docker.LocalDockerScript), 0o755); err != nil {
		return err
	}
	w.dockerLog = filepath.Join(tmp, "docker.log")
	w.setenv("PATH", w.binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	w.setenv("FAKE_WS", w.ws)
	w.setenv("FAKE_DOCKER_LOG", w.dockerLog)
	return nil
}

func (w *gtWorld) write(name, content string) error {
	p := filepath.Join(w.ws, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(content), 0o644)
}

func (w *gtWorld) extract() error {
	log.SetOutput(&w.logs)
	defer log.SetOutput(os.Stderr)
	for _, name := range w.repoNames {
		r := w.repos[name]
		if _, err := docker.ExtractResults(context.Background(), docker.ExtractOptions{
			ContainerID: "gt-container", RepoDir: r.path, Branch: r.branch, BaseSHA: r.base, ContainerSubPath: r.sub,
			RunID: "gt-run-" + name, WorkflowName: "develop", Result: "succeeded", ProjectDir: w.root,
			ScopedDir: filepath.Join(w.root, ".cloche", "runs", "gt-run", "git", name+".git"),
		}); err != nil {
			return fmt.Errorf("extracting %s: %w", name, err)
		}
	}
	if w.repos != nil {
		return nil
	}
	var err error
	w.result, err = docker.ExtractResults(context.Background(), docker.ExtractOptions{
		ContainerID: "gt-container", RepoDir: w.root, Branch: w.branch, BaseSHA: w.base,
		RunID: "gt-run", WorkflowName: "develop", Result: "succeeded", ProjectDir: w.root,
		ScopedDir: filepath.Join(w.root, ".cloche", "runs", "gt-run", "git", "repo.git"),
	})
	return err
}

func (w *gtWorld) noWorktreeDir() error {
	if _, err := os.Lstat(filepath.Join(w.root, ".gitworktrees", "cloche")); !os.IsNotExist(err) {
		return fmt.Errorf(".gitworktrees/cloche exists in the project (stat err: %v)", err)
	}
	return nil
}

func (w *gtWorld) onBranch(path string) (string, bool) {
	out, err := w.git(w.root, "show", w.branch+":"+path)
	return out, err == nil
}

func (w *gtWorld) expectContent(path, want string) error {
	got, ok := w.onBranch(path)
	if !ok || got != want {
		return fmt.Errorf("%s on %s = %q (present=%v), want %q", path, w.branch, got, ok, want)
	}
	return nil
}

func (w *gtWorld) expectAbsent(path string) error {
	if got, ok := w.onBranch(path); ok {
		return fmt.Errorf("%s is still on %s with content %q", path, w.branch, got)
	}
	return nil
}

func (w *gtWorld) editAddDelete() error {
	if err := w.project(); err != nil {
		return err
	}
	if err := w.container(); err != nil {
		return err
	}
	if err := w.write("edit.txt", "new\n"); err != nil {
		return err
	}
	if err := w.write("added/new.txt", "added\n"); err != nil {
		return err
	}
	return os.Remove(filepath.Join(w.ws, "gone.txt")) // plain rm: never staged by the agent
}

func (w *gtWorld) manyAgentCommits() error {
	if err := w.project(); err != nil {
		return err
	}
	if err := w.container(); err != nil {
		return err
	}
	for i, name := range []string{"a.txt", "b.txt", "c.txt"} {
		if err := w.write(name, fmt.Sprint(i)); err != nil {
			return err
		}
		if _, err := w.git(w.ws, "add", "-A"); err != nil {
			return err
		}
		if _, err := w.git(w.ws, "-c", "user.name=Someone Else", "-c", "user.email=else@example.com", "commit", "-q", "-m", "Agent step "+name); err != nil {
			return err
		}
	}
	return nil
}

func (w *gtWorld) largeRepo() error {
	w.large = true
	if err := w.project(); err != nil {
		return err
	}
	if err := w.container(); err != nil {
		return err
	}
	return w.write("keep.txt", "small change\n")
}

func initGitTransportFetchExtractionScenarios(ctx *godog.ScenarioContext) {
	w := &gtWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.reset()
		return c, nil
	})
	ctx.Step(`^a transport project repository with a base commit$`, w.project)
	ctx.Step(`^a transport run starts for the project$`, w.startRun)
	ctx.Step(`^the branch "cloche/<attempt>\-<id>" points at the base commit$`, func() error {
		got, err := w.git(w.root, "rev-parse", "refs/heads/"+w.branch)
		if err != nil {
			return err
		}
		if got != w.base {
			return fmt.Errorf("%s at %s, want base %s", w.branch, got, w.base)
		}
		return nil
	})
	ctx.Step(`^no "\.gitworktrees/cloche" directory exists in the project$`, w.noWorktreeDir)
	ctx.Step(`^the run's child_branch key names that branch$`, func() error {
		v, ok, err := w.store.GetContextKey(context.Background(), gtTask, gtAttempt, "", "child_branch")
		if err != nil {
			return err
		}
		if !ok || v != w.branch {
			return fmt.Errorf("child_branch = %q (set=%v), want %q", v, ok, w.branch)
		}
		return nil
	})
	ctx.Step(`^a transport run whose container edits one file, adds one file and deletes one file$`, w.editAddDelete)
	ctx.Step(`^the transport results are extracted$`, w.extract)
	ctx.Step(`^the result branch tip has the edited, added and removed content$`, func() error {
		if err := w.expectContent("edit.txt", "new"); err != nil {
			return err
		}
		if err := w.expectContent("added/new.txt", "added"); err != nil {
			return err
		}
		if err := w.expectAbsent("gone.txt"); err != nil {
			return err
		}
		return w.expectContent("keep.txt", "keep")
	})
	ctx.Step(`^the tip commit is authored by the cloche identity$`, func() error {
		got, err := w.git(w.root, "log", "-1", "--format=%an <%ae>|%cn <%ce>", w.branch)
		if err != nil {
			return err
		}
		if got != "cloche <cloche@local>|cloche <cloche@local>" {
			return fmt.Errorf("tip identity = %q", got)
		}
		return nil
	})
	ctx.Step(`^a transport run whose container deletes a tracked file with rm and not git rm$`, func() error {
		if err := w.project(); err != nil {
			return err
		}
		if err := w.container(); err != nil {
			return err
		}
		return os.Remove(filepath.Join(w.ws, "gone.txt"))
	})
	ctx.Step(`^the tracked file is absent from the result branch tip$`, func() error { return w.expectAbsent("gone.txt") })
	ctx.Step(`^a transport run on a large repository where the container changes one small file$`, w.largeRepo)
	ctx.Step(`^the daemon log reports per\-phase extraction timings$`, func() error {
		out := w.logs.String()
		for _, phase := range []string{"phase timings:", "container-commit=", "fetch=", "publish="} {
			if !strings.Contains(out, phase) {
				return fmt.Errorf("daemon log lacks %q:\n%s", phase, out)
			}
		}
		return nil
	})
	ctx.Step(`^the workspace was neither copied out in full nor wiped$`, func() error {
		calls, err := os.ReadFile(w.dockerLog)
		if err != nil {
			return err
		}
		for _, line := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
			if !strings.HasPrefix(line, "exec ") {
				return fmt.Errorf("extraction called docker %q; only exec is expected", line)
			}
		}
		if _, err := os.Stat(filepath.Join(w.ws, "big", "f299.txt")); err != nil {
			return fmt.Errorf("workspace was wiped: %w", err)
		}
		// Only the change crossed: the scoped repo holds a handful of objects of
		// its own, not the 300 files of the repository.
		scoped := filepath.Join(w.root, ".cloche", "runs", "gt-run", "git", "repo.git")
		out, err := w.git(scoped, "count-objects", "-v")
		if err != nil {
			return err
		}
		n := 0
		for _, line := range strings.Split(out, "\n") {
			var k string
			var v int
			if _, e := fmt.Sscanf(line, "%s %d", &k, &v); e == nil && (k == "count:" || k == "in-pack:") {
				n += v
			}
		}
		if n == 0 || n > 20 {
			return fmt.Errorf("scoped repo holds %d objects, want a handful for a one-file change", n)
		}
		return nil
	})
	ctx.Step(`^a transport run whose container makes several commits under another author$`, w.manyAgentCommits)
	ctx.Step(`^the result branch gains exactly one commit on top of the base$`, func() error {
		got, err := w.git(w.root, "rev-list", "--count", w.base+".."+w.branch)
		if err != nil {
			return err
		}
		if got != "1" {
			return fmt.Errorf("%s has %s new commits, want 1", w.branch, got)
		}
		parent, _ := w.git(w.root, "rev-parse", w.branch+"^")
		if parent != w.base {
			return fmt.Errorf("tip's parent = %s, want base %s", parent, w.base)
		}
		return nil
	})
	ctx.Step(`^that commit uses the cloche identity and the run's existing commit message$`, func() error {
		got, err := w.git(w.root, "log", "-1", "--format=%an <%ae>", w.branch)
		if err != nil {
			return err
		}
		if got != "cloche <cloche@local>" {
			return fmt.Errorf("author = %q", got)
		}
		msg, _ := w.git(w.root, "log", "-1", "--format=%B", w.branch)
		for _, want := range []string{"Agent step c.txt", "cloche run gt-run: develop (succeeded)", "Squashed commits:"} {
			if !strings.Contains(msg, want) {
				return fmt.Errorf("commit message lacks %q:\n%s", want, msg)
			}
		}
		return nil
	})
	ctx.Step(`^a transport run whose container creates a symlink pointing outside the tree$`, func() error {
		if err := w.project(); err != nil {
			return err
		}
		if err := w.container(); err != nil {
			return err
		}
		if err := os.Symlink("/etc/passwd", filepath.Join(w.ws, "escape-link")); err != nil {
			return err
		}
		return w.write("edit.txt", "new\n")
	})
	ctx.Step(`^the symlink is absent from the result branch$`, func() error {
		if out, err := w.git(w.root, "ls-tree", "-r", "--name-only", w.branch); err != nil || strings.Contains(out, "escape-link") {
			return fmt.Errorf("escape-link on %s (err=%v):\n%s", w.branch, err, out)
		}
		return nil
	})
	ctx.Step(`^the extraction reports the symlink as Refused$`, func() error {
		if strings.Join(w.result.Refused, ",") != "escape-link" {
			return fmt.Errorf("Refused = %v, want [escape-link]", w.result.Refused)
		}
		return nil
	})
	ctx.Step(`^the other changes from the container are still published$`, func() error {
		return w.expectContent("edit.txt", "new")
	})
	ctx.Step(`^a transport run whose container adds a submodule entry and leaves an existing base submodule alone$`, func() error {
		w.baseSub = true
		if err := w.project(); err != nil {
			return err
		}
		if err := w.container(); err != nil {
			return err
		}
		nested := filepath.Join(w.ws, "newsub")
		if err := os.MkdirAll(nested, 0o755); err != nil {
			return err
		}
		for _, a := range [][]string{{"init", "-q"}, {"-c", "user.name=a", "-c", "user.email=a@a", "commit", "-q", "--allow-empty", "-m", "n"}} {
			if _, err := w.git(nested, a...); err != nil {
				return err
			}
		}
		return nil
	})
	ctx.Step(`^the new submodule entry is absent from the result branch and reported as Refused$`, func() error {
		if out, err := w.git(w.root, "ls-tree", w.branch, "newsub"); err != nil || out != "" {
			return fmt.Errorf("newsub on %s: %q (err=%v)", w.branch, out, err)
		}
		if strings.Join(w.result.Refused, ",") != "newsub" {
			return fmt.Errorf("Refused = %v, want [newsub]", w.result.Refused)
		}
		return nil
	})
	ctx.Step(`^the base submodule entry is unchanged on the result branch$`, func() error {
		out, err := w.git(w.root, "ls-tree", w.branch, "basesub")
		if err != nil || !strings.HasPrefix(out, "160000 commit 1111111111111111111111111111111111111111") {
			return fmt.Errorf("basesub on %s = %q (err=%v)", w.branch, out, err)
		}
		return nil
	})
	ctx.Step(`^a transport project with a tracked path matched by \.clocheignore and an override file the agent did not touch$`, func() error {
		w.ignoredAndOverride = true
		if err := w.project(); err != nil {
			return err
		}
		if err := w.container(); err != nil {
			return err
		}
		// The container's copy lacks the ignored path; the override rewrote
		// CLAUDE.md and the manifest outside /workspace records what it wrote.
		if err := os.RemoveAll(filepath.Join(w.ws, "secrets")); err != nil {
			return err
		}
		if err := w.write("CLAUDE.md", "container rules\n"); err != nil {
			return err
		}
		etc := filepath.Join(filepath.Dir(w.ws), "etc")
		sum := sha256.Sum256([]byte("container rules\n"))
		manifest := fmt.Sprintf(`{"version":1,"files":{"CLAUDE.md":"sha256:%x"}}`, sum)
		if err := os.MkdirAll(etc, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(etc, "overrides.json"), []byte(manifest), 0o644); err != nil {
			return err
		}
		w.setenv("FAKE_ETC", etc)
		return w.write("edit.txt", "new\n")
	})
	ctx.Step(`^the ignored path has its base content on the result branch$`, func() error {
		return w.expectContent("secrets/keep.txt", "tracked, not shipped")
	})
	ctx.Step(`^the untouched override file has its base content on the result branch$`, func() error {
		if err := w.expectContent("CLAUDE.md", "host rules"); err != nil {
			return err
		}
		return w.expectContent("edit.txt", "new")
	})
	ctx.Step(`^a transport run whose container \.git directory is damaged or missing$`, func() error {
		if err := w.project(); err != nil {
			return err
		}
		if err := w.container(); err != nil {
			return err
		}
		if err := w.write("edit.txt", "new\n"); err != nil {
			return err
		}
		if err := w.write("added/new.txt", "added\n"); err != nil {
			return err
		}
		if err := os.Remove(filepath.Join(w.ws, "gone.txt")); err != nil {
			return err
		}
		if err := os.RemoveAll(filepath.Join(w.ws, ".git")); err != nil {
			return err
		}
		w.wsBefore = w.listWorkspace()
		return nil
	})
	ctx.Step(`^the result branch contains the container's workspace changes$`, func() error {
		for _, f := range w.workspaceFiles() {
			want, err := os.ReadFile(filepath.Join(w.ws, f))
			if err != nil {
				return err
			}
			if err := w.expectContent(f, strings.TrimRight(string(want), "\n")); err != nil {
				return err
			}
		}
		return w.expectAbsent("gone.txt")
	})
	ctx.Step(`^no files are written to the container's /workspace by the fallback$`, func() error {
		after := w.listWorkspace()
		if strings.Join(after, "\n") != strings.Join(w.wsBefore, "\n") {
			return fmt.Errorf("/workspace changed during extraction:\nbefore %v\nafter  %v", w.wsBefore, after)
		}
		return nil
	})
	ctx.Step(`^a transport run over two child repositories with changes in each$`, w.multiRepo)
	ctx.Step(`^each repository's own branch contains only that repository's changes$`, func() error {
		for _, name := range w.repoNames {
			r := w.repos[name]
			diff, err := w.git(r.path, "diff", "--name-only", r.base, r.branch)
			if err != nil {
				return err
			}
			if diff != "changed-"+name+".txt" {
				return fmt.Errorf("repo %s: branch %s differs from base in %q, want only changed-%s.txt", name, r.branch, diff, name)
			}
		}
		return nil
	})
	ctx.Step(`^the child_branch, child_repo_path and child_repos keys are unchanged$`, func() error {
		if got := w.branchKV["child_repos"]; got != strings.Join(w.repoNames, ",") {
			return fmt.Errorf("child_repos = %q", got)
		}
		for _, name := range w.repoNames {
			r := w.repos[name]
			if w.branchKV["child_branch:"+name] != r.branch || w.branchKV["child_repo_path:"+name] != r.path {
				return fmt.Errorf("keys for %s: branch %q path %q, want %q %q", name, w.branchKV["child_branch:"+name], w.branchKV["child_repo_path:"+name], r.branch, r.path)
			}
		}
		if v, ok := w.branchKV["child_branch"]; ok {
			return fmt.Errorf("bare child_branch = %q must not be set for two repositories", v)
		}
		return nil
	})
	ctx.Step(`^two transport extractions targeting the same result branch concurrently$`, w.twoOnOneBranch)
	ctx.Step(`^both extractions finish$`, w.runParallel)
	ctx.Step(`^the branch contains both extractions' commits$`, func() error {
		if n, err := w.git(w.root, "rev-list", "--count", w.base+".."+w.branch); err != nil || n != "2" {
			return fmt.Errorf("%s has %s commits on the base (err=%v), want 2", w.branch, n, err)
		}
		return nil
	})
	ctx.Step(`^neither extraction overwrote the other$`, func() error {
		for _, e := range w.parallel {
			if _, err := w.git(w.root, "merge-base", "--is-ancestor", e.result.CommitSHA, w.branch); err != nil {
				return fmt.Errorf("extraction %s's commit %s is not on %s: %w", e.cid, e.result.CommitSHA, w.branch, err)
			}
		}
		return nil
	})
}

// workspaceFiles lists the files of the fake container workspace, not .git.
func (w *gtWorld) workspaceFiles() []string {
	var out []string
	_ = filepath.WalkDir(w.ws, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if d.Type().IsRegular() {
			rel, _ := filepath.Rel(w.ws, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	return out
}

// listWorkspace snapshots every path under the workspace with size and mtime.
func (w *gtWorld) listWorkspace() []string {
	var out []string
	_ = filepath.WalkDir(w.ws, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, _ := d.Info()
		out = append(out, fmt.Sprintf("%s:%d:%s", p, info.Size(), info.ModTime()))
		return nil
	})
	return out
}

// multiRepo sets up a project with two child repositories (config.toml
// [[repositories]]), starts the run, and gives each a change in the container.
func (w *gtWorld) multiRepo() error {
	root, err := os.MkdirTemp("", "gt-multi-")
	if err != nil {
		return err
	}
	w.restore = append(w.restore, func() { os.RemoveAll(root) })
	w.root = root
	w.wf = &domain.Workflow{Name: "develop", Location: domain.LocationContainer}
	w.repos = map[string]*gtRepo{}
	var toml strings.Builder
	for _, name := range []string{"alpha", "beta"} {
		dir := filepath.Join(root, "repos", name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "README"), []byte(name+"\n"), 0o644); err != nil {
			return err
		}
		for _, a := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "base"}} {
			if _, err := w.git(dir, a...); err != nil {
				return err
			}
		}
		base, _ := w.git(dir, "rev-parse", "HEAD")
		w.repos[name] = &gtRepo{path: dir, sub: "repos/" + name, base: base}
		w.repoNames = append(w.repoNames, name)
		fmt.Fprintf(&toml, "[[repositories]]\nname = %q\npath = %q\n\n", name, "./repos/"+name)
	}
	if err := os.MkdirAll(filepath.Join(root, ".cloche"), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root, ".cloche", "config.toml"), []byte(toml.String()), 0o644); err != nil {
		return err
	}
	store, err := sqlite.NewStore(filepath.Join(root, ".cloche", "gt.db"))
	if err != nil {
		return err
	}
	w.store = store
	if err := store.SaveTask(context.Background(), &domain.Task{ID: gtTask, Title: "gt", ProjectDir: root, CreatedAt: time.Now()}); err != nil {
		return err
	}
	if err := w.startRun(); err != nil {
		return err
	}
	w.branchKV = map[string]string{}
	for _, k := range []string{"child_repos", "child_branch", "child_branch:alpha", "child_branch:beta", "child_repo_path:alpha", "child_repo_path:beta"} {
		if v, ok, err := store.GetContextKey(context.Background(), gtTask, gtAttempt, "", k); err != nil {
			return err
		} else if ok {
			w.branchKV[k] = v
		}
	}
	// The container's /workspace holds both repositories under repos/; the
	// workspace root itself is not a repository.
	tmp, err := os.MkdirTemp("", "gt-container-")
	if err != nil {
		return err
	}
	w.restore = append(w.restore, func() { os.RemoveAll(tmp) })
	w.ws = filepath.Join(tmp, "ws")
	for _, name := range w.repoNames {
		r := w.repos[name]
		r.branch = w.branchKV["child_branch:"+name]
		if _, err := w.git(tmp, "clone", "-q", r.path, filepath.Join(w.ws, r.sub)); err != nil {
			return err
		}
		if err := w.write(r.sub+"/changed-"+name+".txt", name+" change\n"); err != nil {
			return err
		}
	}
	return w.installDocker(tmp)
}

// twoOnOneBranch starts two containers cloned from one base, each with its own
// change, both to be extracted onto the one result branch.
func (w *gtWorld) twoOnOneBranch() error {
	if err := w.project(); err != nil {
		return err
	}
	if err := w.startRun(); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "gt-containers-")
	if err != nil {
		return err
	}
	w.restore = append(w.restore, func() { os.RemoveAll(tmp) })
	for _, cid := range []string{"gt-one", "gt-two"} {
		ws := filepath.Join(tmp, cid)
		if _, err := w.git(tmp, "clone", "-q", w.root, ws); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(ws, cid+".txt"), []byte(cid+"\n"), 0o644); err != nil {
			return err
		}
		w.setenv("FAKE_WS_"+strings.ReplaceAll(cid, "-", "_"), ws)
		w.parallel = append(w.parallel, &gtExtraction{cid: cid, ws: ws})
	}
	return w.installDocker(tmp)
}

func (w *gtWorld) runParallel() error {
	log.SetOutput(&w.logs)
	defer log.SetOutput(os.Stderr)
	var wg sync.WaitGroup
	for _, e := range w.parallel {
		wg.Add(1)
		go func(e *gtExtraction) {
			defer wg.Done()
			e.result, e.err = docker.ExtractResults(context.Background(), docker.ExtractOptions{
				ContainerID: e.cid, RepoDir: w.root, Branch: w.branch, BaseSHA: w.base,
				RunID: e.cid, WorkflowName: "develop", Result: "succeeded", ProjectDir: w.root,
				ScopedDir: filepath.Join(w.root, ".cloche", "runs", e.cid, "git", "repo.git"),
			})
		}(e)
	}
	wg.Wait()
	for _, e := range w.parallel {
		if e.err != nil {
			return fmt.Errorf("extraction %s: %w", e.cid, e.err)
		}
	}
	return nil
}

// installDocker puts the fake docker on PATH for a container workspace at w.ws.
func (w *gtWorld) installDocker(tmp string) error {
	w.binDir = filepath.Join(tmp, "bin")
	if err := os.MkdirAll(w.binDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(w.binDir, "docker"), []byte(docker.LocalDockerScript), 0o755); err != nil {
		return err
	}
	w.dockerLog = filepath.Join(tmp, "docker.log")
	w.setenv("PATH", w.binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	w.setenv("FAKE_WS", w.ws)
	w.setenv("FAKE_DOCKER_LOG", w.dockerLog)
	return nil
}
