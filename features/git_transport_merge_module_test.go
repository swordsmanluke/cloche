package features_test

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initGitTransportMergeScenarios) }

// gtmRepo is one git repository a scenario lands a run branch into.
type gtmRepo struct {
	name       string // "" for a single-repo run
	dir        string
	branch     string
	baseBefore string // base HEAD recorded just before merge-result ran
	runFiles   []string
}

// gtmWorld is per-scenario state for the git transport merge module scenarios.
type gtmWorld struct {
	root    string
	repos   []*gtmRepo
	kvDir   string
	binDir  string
	gitLog  string
	realGit string

	moveBase    bool
	target      string // branch the run lands on; "" means the checked-out one
	extraEnv    []string
	outBuf      string
	runErr      error
	initDir     string
	initOutput  string
	symlinkPath string
	secretPath  string

	agentFails   bool // fakeFixMergeAgent gives up instead of resolving
	conflictSeen []string
	agentRuns    int
	doctorOutput string
}

func gtmRepoRoot() string {
	_, thisFile, _, _ := runtime.Caller(0)
	return filepath.Dir(filepath.Dir(thisFile))
}

func (w *gtmWorld) reset() error {
	if w.root != "" {
		os.RemoveAll(w.root)
	}
	*w = gtmWorld{}
	root, err := os.MkdirTemp("", "gtm-*")
	if err != nil {
		return err
	}
	w.root = root
	w.kvDir = filepath.Join(root, "kv")
	w.binDir = filepath.Join(root, "bin")
	w.gitLog = filepath.Join(root, "git.log")
	for _, d := range []string{w.kvDir, w.binDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	if w.realGit, err = exec.LookPath("git"); err != nil {
		return err
	}
	// Fake `cloche get|set` over a directory of files.
	fakeCloche := `#!/usr/bin/env bash
f="$KV_DIR/$(printf %s "$2" | tr ':/' '__')"
case "$1" in
  get)
    if [ "$2" = "${KV_BROKEN:-}" ]; then echo "error: daemon unavailable" >&2; exit 1; fi
    [ -f "$f" ] && cat "$f" || { echo "key not found: $2" >&2; exit 1; } ;;
  set) printf %s "$3" > "$f" ;;
  *) exit 2 ;;
esac
`
	// git wrapper: logs every call; with MOVE_REPO set it advances the base
	// branch right after the second merge-tree (the one that precedes landing).
	// With MOVE_REF set it points that ref of MOVE_REPO at MOVE_SHA instead,
	// leaving the checkout alone.
	fakeGit := `#!/usr/bin/env bash
echo "$*" >> "$GIT_LOG"
"$REAL_GIT" "$@"
rc=$?
if [ -n "${MOVE_REPO:-}" ]; then
  for a in "$@"; do
    if [ "$a" = --write-tree ]; then
      n=$(cat "$MOVE_COUNT" 2>/dev/null || echo 0); n=$((n+1)); echo $n > "$MOVE_COUNT"
      if [ "$n" = 2 ] && [ -n "${MOVE_REF:-}" ]; then
        "$REAL_GIT" -C "$MOVE_REPO" update-ref "$MOVE_REF" "$MOVE_SHA"
      elif [ "$n" = 2 ]; then
        echo moved > "$MOVE_REPO/moved.txt"
        "$REAL_GIT" -C "$MOVE_REPO" add moved.txt >/dev/null 2>&1
        "$REAL_GIT" -C "$MOVE_REPO" commit -q -m "base moved" >/dev/null 2>&1
      fi
    fi
  done
fi
exit $rc
`
	if err := os.WriteFile(filepath.Join(w.binDir, "cloche"), []byte(fakeCloche), 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(w.binDir, "git"), []byte(fakeGit), 0o755)
}

func (w *gtmWorld) env(extra ...string) []string {
	env := append(os.Environ(),
		"PATH="+w.binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"REAL_GIT="+w.realGit,
		"GIT_LOG="+w.gitLog,
		"KV_DIR="+w.kvDir,
		"MOVE_COUNT="+filepath.Join(w.root, "move-count"),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t",
	)
	return append(env, extra...)
}

func (w *gtmWorld) git(dir string, args ...string) (string, error) {
	cmd := exec.Command(w.realGit, append([]string{"-C", dir}, args...)...)
	cmd.Env = w.env()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

func (w *gtmWorld) newRepo(name string) (*gtmRepo, error) {
	dir := filepath.Join(w.root, "project")
	if name != "" {
		dir = filepath.Join(w.root, "repo-"+name)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}} {
		if _, err := w.git(dir, args...); err != nil {
			return nil, err
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "base.txt"), []byte("base\n"), 0o644); err != nil {
		return nil, err
	}
	if _, err := w.git(dir, "add", "."); err != nil {
		return nil, err
	}
	if _, err := w.git(dir, "commit", "-q", "-m", "base"); err != nil {
		return nil, err
	}
	r := &gtmRepo{name: name, dir: dir, branch: "cloche/att1-develop"}
	if name != "" {
		r.branch = "cloche/att1-develop-" + name
	}
	w.repos = append(w.repos, r)
	return r, nil
}

// addRunCommit adds one commit on the run branch, creating it at the base on
// first use, via a throwaway worktree that is removed straight away.
func (w *gtmWorld) addRunCommit(r *gtmRepo, file, content string) error {
	tmp := filepath.Join(w.root, "scratch-"+filepath.Base(r.dir))
	if _, err := w.git(r.dir, "rev-parse", "--verify", "-q", "refs/heads/"+r.branch); err != nil {
		if _, err := w.git(r.dir, "worktree", "add", "-q", "-b", r.branch, tmp, "main"); err != nil {
			return err
		}
	} else if _, err := w.git(r.dir, "worktree", "add", "-q", tmp, r.branch); err != nil {
		return err
	}
	defer w.git(r.dir, "worktree", "remove", "--force", tmp)
	if err := os.WriteFile(filepath.Join(tmp, file), []byte(content), 0o644); err != nil {
		return err
	}
	if _, err := w.git(tmp, "add", "."); err != nil {
		return err
	}
	if _, err := w.git(tmp, "commit", "-q", "-m", "run: "+file, "-m", "body of "+file); err != nil {
		return err
	}
	r.runFiles = append(r.runFiles, file)
	return nil
}

func (w *gtmWorld) single() *gtmRepo {
	if len(w.repos) == 0 {
		return nil
	}
	return w.repos[0]
}

// ─── Given ────────────────────────────────────────────────────────────────

func (w *gtmWorld) aProjectWithOneCommit() error {
	if err := w.reset(); err != nil {
		return err
	}
	_, err := w.newRepo("")
	return err
}

func (w *gtmWorld) aRunBranchWithThreeCommits() error {
	for _, f := range []string{"a.txt", "b.txt", "c.txt"} {
		if err := w.addRunCommit(w.single(), f, f+"\n"); err != nil {
			return err
		}
	}
	return nil
}

func (w *gtmWorld) aRunBranchWithACommit() error {
	return w.addRunCommit(w.single(), "run.txt", "run\n")
}

func (w *gtmWorld) baseAdvances() error {
	w.moveBase = true
	return nil
}

func (w *gtmWorld) daemonWorktree(state string) error {
	if state != "present" {
		return nil
	}
	r := w.single()
	wt := filepath.Join(r.dir, ".gitworktrees", "cloche", strings.TrimPrefix(r.branch, "cloche/"))
	_, err := w.git(r.dir, "worktree", "add", "-q", wt, r.branch)
	return err
}

func (w *gtmWorld) containerWroteSymlink() error {
	w.secretPath = filepath.Join(w.root, "host-secret.txt")
	if err := os.WriteFile(w.secretPath, []byte("TOP-SECRET\n"), 0o644); err != nil {
		return err
	}
	r := w.single()
	tmp := filepath.Join(w.root, "scratch-link")
	if _, err := w.git(r.dir, "worktree", "add", "-q", tmp, r.branch); err != nil {
		return err
	}
	defer w.git(r.dir, "worktree", "remove", "--force", tmp)
	if err := os.Symlink(w.secretPath, filepath.Join(tmp, "link.txt")); err != nil {
		return err
	}
	w.symlinkPath = "link.txt"
	if _, err := w.git(tmp, "add", "."); err != nil {
		return err
	}
	_, err := w.git(tmp, "commit", "-q", "-m", "run: symlink")
	return err
}

// ─── When ─────────────────────────────────────────────────────────────────

func (w *gtmWorld) publishKV() error {
	set := func(k, v string) error {
		return os.WriteFile(filepath.Join(w.kvDir, strings.NewReplacer(":", "_", "/", "_").Replace(k)), []byte(v), 0o644)
	}
	if len(w.repos) == 1 && w.repos[0].name == "" {
		return set("child_branch", w.repos[0].branch)
	}
	var names []string
	for _, r := range w.repos {
		names = append(names, r.name)
		if err := set("child_branch:"+r.name, r.branch); err != nil {
			return err
		}
		if err := set("child_repo_path:"+r.name, r.dir); err != nil {
			return err
		}
	}
	return set("child_repos", strings.Join(names, ","))
}

func (w *gtmWorld) runScript(script string) error {
	if err := w.publishKV(); err != nil {
		return err
	}
	for _, r := range w.repos {
		head, err := w.git(r.dir, "rev-parse", "HEAD")
		if err != nil {
			return err
		}
		if w.target != "" {
			for _, ref := range []string{"refs/remotes/origin/", "refs/heads/"} {
				if sha, err := w.git(r.dir, "rev-parse", "--verify", "-q", ref+w.target); err == nil {
					head = sha
				}
			}
		}
		r.baseBefore = head
	}
	module := filepath.Join(gtmRepoRoot(), ".cloche", "modules", "merge")
	extra := []string{"CLOCHE_MODULE_DIR=" + module}
	if w.single() != nil {
		extra = append(extra, "CLOCHE_PROJECT_DIR="+w.single().dir)
	}
	if w.moveBase {
		extra = append(extra, "MOVE_REPO="+w.single().dir)
	}
	cmd := exec.Command("bash", filepath.Join(module, "scripts", script))
	cmd.Dir = w.root
	cmd.Env = w.env(append(extra, w.extraEnv...)...)
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	w.runErr = cmd.Run()
	w.outBuf = buf.String()
	return nil
}

// hostCallsMergeResult drives the merge-result workflow the way the daemon
// does: land; on the "conflict" result run the fix-merge agent then
// collect-fix (or abandon-fix when the agent fails) and land again.
func (w *gtmWorld) hostCallsMergeResult() error {
	if err := w.runScript("merge-result.sh"); err != nil {
		return err
	}
	for round := 0; round < 5 && w.runErr == nil && strings.Contains(w.outBuf, "CLOCHE_RESULT:conflict"); round++ {
		first := w.outBuf
		wt, err := os.ReadFile(filepath.Join(w.kvDir, "worktree_path"))
		if err != nil {
			return fmt.Errorf("conflict without worktree_path: %w\n%s", err, first)
		}
		if err := w.recordConflictWorktree(strings.TrimSpace(string(wt))); err != nil {
			return err
		}
		agentErr := w.fakeFixMergeAgent(strings.TrimSpace(string(wt)))
		step := "collect-fix.sh"
		if agentErr != nil {
			step = "abandon-fix.sh"
		}
		if err := w.runScript(step); err != nil {
			return err
		}
		if agentErr != nil && w.runErr == nil {
			w.runErr = agentErr // abandon-fix.sh succeeded, but the workflow aborts
		}
		if w.runErr != nil {
			w.outBuf = first + w.outBuf
			return nil
		}
		if err := w.runScript("merge-result.sh"); err != nil {
			return err
		}
	}
	return nil
}

// recordConflictWorktree notes whether the published worktree is at the base
// tip with the conflict left in files.
func (w *gtmWorld) recordConflictWorktree(wt string) error {
	if _, err := os.Stat(wt); err != nil {
		return fmt.Errorf("published worktree_path %s does not exist: %w", wt, err)
	}
	head, err := w.git(wt, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	var repo *gtmRepo
	for _, r := range w.repos {
		if strings.HasPrefix(wt, r.dir+string(os.PathSeparator)) {
			repo = r
		}
	}
	if repo == nil {
		return fmt.Errorf("worktree %s is not under any repo", wt)
	}
	if head != repo.baseBefore {
		return fmt.Errorf("worktree HEAD %s is not the base tip %s", head, repo.baseBefore)
	}
	unmerged, err := w.git(wt, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return err
	}
	if unmerged == "" {
		return fmt.Errorf("worktree has no conflicted files")
	}
	data, err := os.ReadFile(filepath.Join(wt, strings.Fields(unmerged)[0]))
	if err != nil || !strings.Contains(string(data), "<<<<<<<") {
		return fmt.Errorf("conflict markers not left in %s: %v", unmerged, err)
	}
	want := w.target
	if want == "" {
		want = "main"
	}
	if err := w.publishedBaseBranch(want); err != nil {
		return err
	}
	w.conflictSeen = append(w.conflictSeen, wt)
	return nil
}

// fakeFixMergeAgent stands in for the fix-merge model: it resolves conflict
// markers deterministically by keeping both sides (base first), stages the
// files and makes the one commit the prompt asks for. With agentFails it does
// nothing and reports failure.
func (w *gtmWorld) fakeFixMergeAgent(wt string) error {
	w.agentRuns++
	if w.agentFails {
		return fmt.Errorf("fakeFixMergeAgent: could not resolve the conflict")
	}
	files, err := w.git(wt, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return err
	}
	for _, f := range strings.Fields(files) {
		data, err := os.ReadFile(filepath.Join(wt, f))
		if err != nil {
			return err
		}
		var out []string
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "<<<<<<< ") || line == "=======" || strings.HasPrefix(line, ">>>>>>> ") {
				continue
			}
			out = append(out, line)
		}
		if err := os.WriteFile(filepath.Join(wt, f), []byte(strings.Join(out, "\n")), 0o644); err != nil {
			return err
		}
		if _, err := w.git(wt, "add", f); err != nil {
			return err
		}
	}
	_, err = w.git(wt, "commit", "-q", "-m", "Resolve conflicts")
	return err
}

// ─── Then ─────────────────────────────────────────────────────────────────

func (w *gtmWorld) requireSuccess() error {
	if w.runErr != nil {
		return fmt.Errorf("merge-result failed: %v\n%s", w.runErr, w.outBuf)
	}
	return nil
}

// assertSquashed checks r gained exactly one commit whose parent is the old
// base tip and which carries every run file.
func (w *gtmWorld) assertSquashed(r *gtmRepo) error {
	n, err := w.git(r.dir, "rev-list", "--count", r.baseBefore+"..HEAD")
	if err != nil {
		return err
	}
	if n != "1" {
		return fmt.Errorf("%s: base gained %s commits, want 1", r.dir, n)
	}
	for _, f := range r.runFiles {
		if _, err := w.git(r.dir, "cat-file", "-e", "HEAD:"+f); err != nil {
			return fmt.Errorf("%s: %s missing from landed commit: %w", r.dir, f, err)
		}
		if _, err := os.Stat(filepath.Join(r.dir, f)); err != nil {
			return fmt.Errorf("%s: %s not checked out in the project: %w", r.dir, f, err)
		}
	}
	return nil
}

func (w *gtmWorld) landedMessageKeepsBodies() error {
	r := w.single()
	msg, err := w.git(r.dir, "log", "-1", "--format=%B")
	if err != nil {
		return err
	}
	for _, f := range r.runFiles {
		if !strings.Contains(msg, "* run: "+f) || !strings.Contains(msg, "  body of "+f) {
			return fmt.Errorf("landed message lost commit %s or its body:\n%s", f, msg)
		}
	}
	return nil
}

func (w *gtmWorld) baseGainsOneCommit() error {
	if err := w.requireSuccess(); err != nil {
		return err
	}
	return w.assertSquashed(w.single())
}

func (w *gtmWorld) outputsMergedSHA() error {
	got, err := os.ReadFile(filepath.Join(w.kvDir, "merged_sha"))
	if err != nil {
		return fmt.Errorf("merged_sha not set: %w", err)
	}
	head, err := w.git(w.single().dir, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if string(got) != head {
		return fmt.Errorf("merged_sha = %q, want landed HEAD %q", got, head)
	}
	return nil
}

func (w *gtmWorld) runBranchGone() error {
	for _, r := range w.repos {
		if _, err := w.git(r.dir, "rev-parse", "--verify", "-q", "refs/heads/"+r.branch); err == nil {
			return fmt.Errorf("%s: run branch %s still exists", r.dir, r.branch)
		}
	}
	return nil
}

func (w *gtmWorld) noWorktreeCreated() error {
	logData, _ := os.ReadFile(w.gitLog)
	for _, line := range strings.Split(string(logData), "\n") {
		if strings.Contains(line, "worktree add") {
			return fmt.Errorf("merge-result created a worktree: git %s", line)
		}
	}
	for _, r := range w.repos {
		if _, err := os.Stat(filepath.Join(r.dir, ".gitworktrees")); err == nil {
			return fmt.Errorf("%s/.gitworktrees exists", r.dir)
		}
	}
	return nil
}

func (w *gtmWorld) bothBaseAndSquashed() error {
	if err := w.requireSuccess(); err != nil {
		return err
	}
	r := w.single()
	if _, err := w.git(r.dir, "cat-file", "-e", "HEAD:moved.txt"); err != nil {
		return fmt.Errorf("the new base commit's file is missing: %w", err)
	}
	n, err := w.git(r.dir, "rev-list", "--count", r.baseBefore+"..HEAD")
	if err != nil {
		return err
	}
	if n != "2" { // the moved-base commit plus one squashed commit
		return fmt.Errorf("expected the moved base commit plus one squashed commit, got %s commits", n)
	}
	msg, _ := w.git(r.dir, "log", "-1", "--format=%s")
	if !strings.HasPrefix(msg, "Merge ") {
		return fmt.Errorf("tip is not the squashed run commit: %q", msg)
	}
	return nil
}

func (w *gtmWorld) noRunChangesLost() error {
	return w.assertSquashedFiles(w.single())
}

func (w *gtmWorld) assertSquashedFiles(r *gtmRepo) error {
	for _, f := range r.runFiles {
		if _, err := w.git(r.dir, "cat-file", "-e", "HEAD:"+f); err != nil {
			return fmt.Errorf("%s lost: %w", f, err)
		}
	}
	return nil
}

func (w *gtmWorld) noRunWorktreeRemains() error {
	r := w.single()
	if _, err := os.Lstat(filepath.Join(r.dir, ".gitworktrees", "cloche", strings.TrimPrefix(r.branch, "cloche/"))); err == nil {
		return fmt.Errorf("daemon worktree directory still exists")
	}
	list, err := w.git(r.dir, "worktree", "list", "--porcelain")
	if err != nil {
		return err
	}
	if strings.Count(list, "worktree ") != 1 {
		return fmt.Errorf("worktrees remain:\n%s", list)
	}
	return nil
}

func (w *gtmWorld) mergeResultFails() error {
	if w.runErr == nil {
		return fmt.Errorf("merge-result succeeded, expected failure:\n%s", w.outBuf)
	}
	return nil
}

func (w *gtmWorld) hostFileNotPublished() error {
	r := w.single()
	if _, err := w.git(r.dir, "cat-file", "-e", "HEAD:"+w.symlinkPath); err == nil {
		return fmt.Errorf("symlink %s was landed on the base branch", w.symlinkPath)
	}
	if _, err := os.Lstat(filepath.Join(r.dir, w.symlinkPath)); err == nil {
		return fmt.Errorf("symlink %s was created in the project", w.symlinkPath)
	}
	if strings.Contains(w.outBuf, "TOP-SECRET") {
		return fmt.Errorf("host file contents were read")
	}
	return nil
}

func (w *gtmWorld) baseUnchanged() error {
	for _, r := range w.repos {
		head, err := w.git(r.dir, "rev-parse", "HEAD")
		if err != nil {
			return err
		}
		if head != r.baseBefore {
			return fmt.Errorf("%s: base moved from %s to %s", r.dir, r.baseBefore, head)
		}
	}
	return nil
}

func (w *gtmWorld) publishedBaseBranch(branch string) error {
	got, err := os.ReadFile(filepath.Join(w.kvDir, "base_branch"))
	if err != nil || string(got) != branch {
		return fmt.Errorf("base_branch = %q (%v), want %q", got, err, branch)
	}
	return nil
}

// ─── run_base_branch refusals ─────────────────────────────────────────────

// setRunBaseBranch gives the module its run_base_branch input. These tests run
// the scripts without a daemon; merge_into_base_branch_daemon_test.go covers
// the daemon publishing it.
func (w *gtmWorld) setRunBaseBranch(branch string) error {
	w.target = branch
	return os.WriteFile(filepath.Join(w.kvDir, "run_base_branch"), []byte(branch), 0o644)
}

func (w *gtmWorld) runBaseBranchUnreadable() error {
	w.extraEnv = append(w.extraEnv, "KV_BROKEN=run_base_branch")
	return nil
}

func (w *gtmWorld) runBaseBranchIsRunBranch() error {
	return w.setRunBaseBranch(w.single().branch)
}

func (w *gtmWorld) checkoutUnchangedAndRunBranchKept() error {
	r := w.single()
	n, err := w.git(r.dir, "rev-list", "--count", "main")
	if err != nil {
		return err
	}
	if n != "1" {
		return fmt.Errorf("main has %s commits, want 1", n)
	}
	n, err = w.git(r.dir, "rev-list", "--count", "main.."+r.branch)
	if err != nil {
		return fmt.Errorf("run branch lost: %w", err)
	}
	if n != "1" {
		return fmt.Errorf("run branch has %s commits over main, want 1", n)
	}
	return nil
}

// ─── cloche init ──────────────────────────────────────────────────────────

// ─── L2: conflicts, discard, doctor ───────────────────────────────────────

// addConflict makes r's run branch change base.txt one way and its base branch
// change it another, so merging them conflicts.
func (w *gtmWorld) addConflict(r *gtmRepo) error {
	if err := w.addRunCommit(r, "base.txt", "run side\n"); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(r.dir, "base.txt"), []byte("base side\n"), 0o644); err != nil {
		return err
	}
	if _, err := w.git(r.dir, "commit", "-qam", "base side"); err != nil {
		return err
	}
	return nil
}

func (w *gtmWorld) aConflictingRunBranch() error { return w.addConflict(w.single()) }

func (w *gtmWorld) fixMergeFails() error {
	w.agentFails = true
	return nil
}

func (w *gtmWorld) worktreeCreatedWithConflict() error {
	if len(w.conflictSeen) == 0 {
		return fmt.Errorf("no conflict worktree was published:\n%s", w.outBuf)
	}
	return nil
}

func (w *gtmWorld) fixMergeResolves() error {
	if w.agentRuns == 0 {
		return fmt.Errorf("the fix-merge agent never ran:\n%s", w.outBuf)
	}
	return w.requireSuccess()
}

func (w *gtmWorld) baseGainsOneResolved() error {
	r := w.single()
	if err := w.assertSquashed(r); err != nil {
		return err
	}
	got, err := w.git(r.dir, "show", "HEAD:base.txt")
	if err != nil {
		return err
	}
	if got != "base side\nrun side" {
		return fmt.Errorf("resolution not landed, base.txt = %q", got)
	}
	return nil
}

func (w *gtmWorld) worktreeRemoved() error {
	for _, r := range w.repos {
		if _, err := os.Lstat(filepath.Join(r.dir, ".gitworktrees", "merge")); err == nil {
			ents, _ := os.ReadDir(filepath.Join(r.dir, ".gitworktrees", "merge"))
			if len(ents) > 0 {
				return fmt.Errorf("%s: conflict worktree directory still exists", r.dir)
			}
		}
		list, err := w.git(r.dir, "worktree", "list", "--porcelain")
		if err != nil {
			return err
		}
		if strings.Count(list, "worktree ") != 1 {
			return fmt.Errorf("%s: worktrees remain:\n%s", r.dir, list)
		}
	}
	return nil
}

// moduleCreatedConflictWorktree runs only the land step, which stops at the
// conflict with the worktree in place, as when a run is discarded mid-fix.
func (w *gtmWorld) moduleCreatedConflictWorktree() error {
	if err := w.runScript("merge-result.sh"); err != nil {
		return err
	}
	if w.runErr != nil || !strings.Contains(w.outBuf, "CLOCHE_RESULT:conflict") {
		return fmt.Errorf("expected a conflict stop: %v\n%s", w.runErr, w.outBuf)
	}
	wt, err := os.ReadFile(filepath.Join(w.kvDir, "worktree_path"))
	if err != nil {
		return err
	}
	if _, err := os.Stat(string(wt)); err != nil {
		return fmt.Errorf("conflict worktree missing: %w", err)
	}
	return nil
}

func (w *gtmWorld) hostCallsDiscardResult() error { return w.runScript("discard-result.sh") }

func initGitTransportMergeScenarios(ctx *godog.ScenarioContext) {
	w := &gtmWorld{}

	// L1: clean squash landing, host wiring, init scaffold.
	ctx.Step(`^a project whose base branch has one commit$`, w.aProjectWithOneCommit)
	ctx.Step(`^a run branch with three commits touching different files$`, w.aRunBranchWithThreeCommits)
	ctx.Step(`^a run branch with a commit$`, w.aRunBranchWithACommit)
	ctx.Step(`^the host workflow calls merge-result$`, w.hostCallsMergeResult)
	ctx.Step(`^the base branch gains exactly one new commit containing all the run's changes$`, w.baseGainsOneCommit)
	ctx.Step(`^merge-result outputs the landed commit SHA as merged_sha$`, w.outputsMergedSHA)
	ctx.Step(`^the run branch no longer exists$`, w.runBranchGone)
	ctx.Step(`^the landed commit message keeps every run commit's subject and body$`, w.landedMessageKeepsBodies)
	ctx.Step(`^no worktree was created$`, w.noWorktreeCreated)
	ctx.Step(`^the base branch advances while merge-result is running$`, w.baseAdvances)
	ctx.Step(`^the base branch contains both the new base commit and one squashed commit for the run$`, w.bothBaseAndSquashed)
	ctx.Step(`^no run changes are lost$`, w.noRunChangesLost)
	ctx.Step(`^the base branch gains exactly one squashed commit$`, w.baseGainsOneCommit)
	ctx.Step(`^a daemon-created run worktree is (present|absent)$`, w.daemonWorktree)
	ctx.Step(`^no run worktree remains$`, w.noRunWorktreeRemains)
	ctx.Step(`^the container wrote a symlink to a host file where merge-result expects a file$`, w.containerWroteSymlink)
	ctx.Step(`^merge-result fails$`, w.mergeResultFails)
	ctx.Step(`^the host file is not published or copied$`, w.hostFileNotPublished)
	ctx.Step(`^the base branch is unchanged$`, w.baseUnchanged)

	ctx.Step(`^run_base_branch cannot be read from the run context$`, w.runBaseBranchUnreadable)
	ctx.Step(`^run_base_branch names the run branch itself$`, w.runBaseBranchIsRunBranch)
	ctx.Step(`^nothing lands and the run branch is kept$`, w.checkoutUnchangedAndRunBranchKept)

	// L2: conflict worktree, fix-merge, discard-result, doctor.
	ctx.Step(`^a run branch that conflicts with the base branch$`, w.aConflictingRunBranch)
	ctx.Step(`^a worktree is created at the base tip with the conflict left in files$`, w.worktreeCreatedWithConflict)
	ctx.Step(`^the fix-merge step resolves the conflict$`, w.fixMergeResolves)
	ctx.Step(`^the base branch gains exactly one squashed commit containing the resolution$`, w.baseGainsOneResolved)
	ctx.Step(`^the worktree is removed$`, w.worktreeRemoved)
	ctx.Step(`^the fix-merge step fails to resolve the conflict$`, w.fixMergeFails)
	ctx.Step(`^the module has created a conflict worktree for it$`, w.moduleCreatedConflictWorktree)
	ctx.Step(`^the host workflow calls discard-result$`, w.hostCallsDiscardResult)
}
