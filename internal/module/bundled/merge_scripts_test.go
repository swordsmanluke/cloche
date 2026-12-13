package bundled

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// These tests run the merge module's shell scripts against throwaway git
// repositories, with a fake `cloche get|set` over a directory of files.

type mrRepo struct {
	name   string // "" for a single-repo run
	dir    string
	branch string
	files  []string // files the run branch adds
}

type mrWorld struct {
	t       *testing.T
	root    string
	kv      string
	bin     string
	gitLog  string
	realGit string
	repos   []*mrRepo
	extra   []string
	scratch int
	// agentFails makes the fake fix-merge agent give up instead of resolving.
	agentFails bool
}

const mrFakeCloche = `#!/usr/bin/env bash
f="$KV_DIR/$(printf %s "$2" | tr ':/' '__')"
case "$1" in
  get)
    if [ "$2" = "${KV_BROKEN:-}" ]; then echo "error: daemon unavailable" >&2; exit 1; fi
    [ -f "$f" ] && cat "$f" || { echo "key not found: $2" >&2; exit 1; } ;;
  set) printf %s "$3" > "$f" ;;
  *) exit 2 ;;
esac
`

// The git wrapper logs every call. With MOVE_REPO set it moves the base branch
// right after the second merge-tree (the one that precedes landing): to
// MOVE_SHA via MOVE_REF when given, else by a new commit in MOVE_REPO's checkout.
const mrFakeGit = `#!/usr/bin/env bash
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

func newMRWorld(t *testing.T) *mrWorld {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	w := &mrWorld{t: t, root: root, kv: filepath.Join(root, "kv"), bin: filepath.Join(root, "bin"),
		gitLog: filepath.Join(root, "git.log"), realGit: real}
	for _, d := range []string{w.kv, w.bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{"cloche": mrFakeCloche, "git": mrFakeGit} {
		if err := os.WriteFile(filepath.Join(w.bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

func (w *mrWorld) env(extra ...string) []string {
	env := append(os.Environ(),
		"PATH="+w.bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"REAL_GIT="+w.realGit,
		"GIT_LOG="+w.gitLog,
		"KV_DIR="+w.kv,
		"MOVE_COUNT="+filepath.Join(w.root, "move-count"),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t",
	)
	return append(env, extra...)
}

func (w *mrWorld) git(dir string, args ...string) string {
	w.t.Helper()
	out, err := w.gitErr(dir, args...)
	if err != nil {
		w.t.Fatal(err)
	}
	return out
}

func (w *mrWorld) gitErr(dir string, args ...string) (string, error) {
	cmd := exec.Command(w.realGit, append([]string{"-C", dir}, args...)...)
	cmd.Env = w.env()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

func (w *mrWorld) write(dir, file, content string) {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

func (w *mrWorld) newRepo(name string) *mrRepo {
	w.t.Helper()
	dir := filepath.Join(w.root, "project")
	branch := "cloche/att1-develop"
	if name != "" {
		dir = filepath.Join(w.root, "repo-"+name)
		branch += "-" + name
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		w.t.Fatal(err)
	}
	w.git(dir, "init", "-q", "-b", "main")
	w.write(dir, "base.txt", "base\n")
	w.git(dir, "add", ".")
	w.git(dir, "commit", "-q", "-m", "base")
	r := &mrRepo{name: name, dir: dir, branch: branch}
	w.repos = append(w.repos, r)
	return r
}

// commitDetached commits file=content on top of from without touching the
// checkout and returns the new commit.
func (w *mrWorld) commitDetached(dir, from, file, content, subject string) string {
	w.t.Helper()
	w.scratch++
	tmp := filepath.Join(w.root, fmt.Sprintf("scratch-%d", w.scratch))
	w.git(dir, "worktree", "add", "-q", "--detach", tmp, from)
	defer w.git(dir, "worktree", "remove", "--force", tmp)
	w.write(tmp, file, content)
	w.git(tmp, "add", ".")
	w.git(tmp, "commit", "-q", "-m", subject, "-m", "body of "+file)
	return w.git(tmp, "rev-parse", "HEAD")
}

// addBranch creates branch with one commit main does not have.
func (w *mrWorld) addBranch(r *mrRepo, branch string) string {
	sha := w.commitDetached(r.dir, "main", "base-only.txt", "base branch\n", "base branch")
	w.git(r.dir, "branch", branch, sha)
	return sha
}

// runWork cuts the run branch at base and commits one file per commit on it.
func (w *mrWorld) runWork(r *mrRepo, base string, files ...string) {
	w.t.Helper()
	w.git(r.dir, "branch", r.branch, base)
	for _, f := range files {
		sha := w.commitDetached(r.dir, r.branch, f, f+"\n", "run: "+f)
		w.git(r.dir, "update-ref", "refs/heads/"+r.branch, sha)
		r.files = append(r.files, f)
	}
}

// advance adds a commit to branch: in the checkout when it is on branch,
// otherwise by moving the ref alone.
func (w *mrWorld) advance(r *mrRepo, branch, file, content string) string {
	w.t.Helper()
	if w.git(r.dir, "symbolic-ref", "--short", "HEAD") == branch {
		w.write(r.dir, file, content)
		w.git(r.dir, "add", ".")
		w.git(r.dir, "commit", "-q", "-m", "base side")
		return w.git(r.dir, "rev-parse", "HEAD")
	}
	sha := w.commitDetached(r.dir, branch, file, content, "base side")
	w.git(r.dir, "update-ref", "refs/heads/"+branch, sha)
	return sha
}

// conflictRun gives r a run branch cut at base that conflicts with base.
func (w *mrWorld) conflictRun(r *mrRepo, base string) {
	w.t.Helper()
	w.git(r.dir, "branch", r.branch, base)
	w.git(r.dir, "update-ref", "refs/heads/"+r.branch, w.commitDetached(r.dir, r.branch, "base.txt", "run side\n", "run: base.txt"))
	r.files = append(r.files, "base.txt")
	w.advance(r, base, "base.txt", "base side\n")
}

func (w *mrWorld) setKV(k, v string) {
	w.t.Helper()
	name := strings.NewReplacer(":", "_", "/", "_").Replace(k)
	if err := os.WriteFile(filepath.Join(w.kv, name), []byte(v), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

func (w *mrWorld) getKV(k string) string {
	b, _ := os.ReadFile(filepath.Join(w.kv, strings.NewReplacer(":", "_", "/", "_").Replace(k)))
	return string(b)
}

func (w *mrWorld) publishKV() {
	if len(w.repos) == 1 && w.repos[0].name == "" {
		w.setKV("child_branch", w.repos[0].branch)
		return
	}
	var names []string
	for _, r := range w.repos {
		names = append(names, r.name)
		w.setKV("child_branch:"+r.name, r.branch)
		w.setKV("child_repo_path:"+r.name, r.dir)
	}
	w.setKV("child_repos", strings.Join(names, ","))
}

// run runs one module script and returns its combined output.
func (w *mrWorld) run(script string) (string, error) {
	w.t.Helper()
	w.publishKV()
	module, err := filepath.Abs("merge")
	if err != nil {
		w.t.Fatal(err)
	}
	extra := []string{"CLOCHE_MODULE_DIR=" + module}
	if len(w.repos) > 0 && w.repos[0].name == "" {
		extra = append(extra, "CLOCHE_PROJECT_DIR="+w.repos[0].dir)
	}
	cmd := exec.Command("bash", filepath.Join(module, "scripts", script))
	cmd.Dir = w.root
	cmd.Env = w.env(append(extra, w.extra...)...)
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err = cmd.Run()
	return buf.String(), err
}

func (w *mrWorld) mustRun(script string) string {
	w.t.Helper()
	out, err := w.run(script)
	if err != nil {
		w.t.Fatalf("%s failed: %v\n%s", script, err, out)
	}
	return out
}

// fixAgent stands in for the fix-merge model: it keeps both sides of every
// conflict marker (base first), stages the files and makes the one commit.
func (w *mrWorld) fixAgent(wt string) {
	w.t.Helper()
	for _, f := range strings.Fields(w.git(wt, "diff", "--name-only", "--diff-filter=U")) {
		data, err := os.ReadFile(filepath.Join(wt, f))
		if err != nil {
			w.t.Fatal(err)
		}
		var out []string
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "<<<<<<< ") || line == "=======" || strings.HasPrefix(line, ">>>>>>> ") {
				continue
			}
			out = append(out, line)
		}
		w.write(wt, f, strings.Join(out, "\n"))
		w.git(wt, "add", f)
	}
	w.git(wt, "commit", "-q", "-m", "Resolve conflicts")
}

// conflictStop checks merge-result stopped at a conflict, with the worktree
// at the tip of base and the conflict left in files, and returns the worktree.
func (w *mrWorld) conflictStop(out, base, baseTip string) string {
	w.t.Helper()
	if !strings.Contains(out, "CLOCHE_RESULT:conflict") {
		w.t.Fatalf("no conflict result:\n%s", out)
	}
	wt := strings.TrimSpace(w.getKV("worktree_path"))
	if got := w.git(wt, "rev-parse", "HEAD"); got != baseTip {
		w.t.Fatalf("worktree HEAD %s, want the tip of %s (%s)", got, base, baseTip)
	}
	unmerged := strings.Fields(w.git(wt, "diff", "--name-only", "--diff-filter=U"))
	if len(unmerged) == 0 {
		w.t.Fatal("worktree has no conflicted files")
	}
	if data, _ := os.ReadFile(filepath.Join(wt, unmerged[0])); !strings.Contains(string(data), "<<<<<<<") {
		w.t.Fatalf("no conflict markers in %s", unmerged[0])
	}
	if got := w.getKV("base_branch"); got != base {
		w.t.Fatalf("base_branch = %q, want %q", got, base)
	}
	return wt
}

// mergeResult drives the merge-result workflow the way the daemon does: land;
// on a conflict run the fix-merge agent, then collect-fix (abandon-fix if the
// agent fails), and land again.
func (w *mrWorld) mergeResult(baseTip string) (string, error) {
	w.t.Helper()
	out, err := w.run("merge-result.sh")
	for round := 0; round < 5 && err == nil && strings.Contains(out, "CLOCHE_RESULT:conflict"); round++ {
		base := w.getKV("base_branch")
		wt := w.conflictStop(out, base, baseTip)
		step := "collect-fix.sh"
		if w.agentFails {
			step = "abandon-fix.sh"
		} else {
			w.fixAgent(wt)
		}
		if stepOut, stepErr := w.run(step); stepErr != nil {
			return out + stepOut, stepErr
		}
		if w.agentFails {
			return out, fmt.Errorf("the fix-merge agent failed")
		}
		out, err = w.run("merge-result.sh")
	}
	return out, err
}

func (w *mrWorld) revCount(dir, rng string) string { return w.git(dir, "rev-list", "--count", rng) }

func (w *mrWorld) refExists(dir, ref string) bool {
	_, err := w.gitErr(dir, "rev-parse", "--verify", "-q", ref)
	return err == nil
}

// onlyMainWorktree fails if the repo has a worktree besides its own checkout.
func (w *mrWorld) onlyMainWorktree(r *mrRepo) {
	w.t.Helper()
	if list := w.git(r.dir, "worktree", "list", "--porcelain"); strings.Count(list, "worktree ") != 1 {
		w.t.Fatalf("%s: worktrees remain:\n%s", r.dir, list)
	}
}

// assertOneSquashed checks branch is one commit on top of from and holds the run's files.
func (w *mrWorld) assertOneSquashed(r *mrRepo, branch, from string) {
	w.t.Helper()
	if parents := w.git(r.dir, "log", "-1", "--format=%P", "refs/heads/"+branch); parents != from {
		w.t.Fatalf("%s: %s has parents %q, want the single commit %s", r.dir, branch, parents, from)
	}
	for _, f := range r.files {
		w.git(r.dir, "cat-file", "-e", "refs/heads/"+branch+":"+f)
	}
}

// snapshot records every ref, HEAD, the index and the working tree files.
func (w *mrWorld) snapshot(dir string) map[string]string {
	w.t.Helper()
	snap := map[string]string{}
	for _, line := range strings.Split(w.git(dir, "for-each-ref", "--format=%(refname) %(objectname)"), "\n") {
		name, sha, _ := strings.Cut(line, " ")
		snap[name] = sha
	}
	head, err := os.ReadFile(filepath.Join(dir, ".git", "HEAD"))
	if err != nil {
		w.t.Fatal(err)
	}
	snap["HEAD"] = string(head)
	snap["index"] = w.git(dir, "ls-files", "-s")
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == ".gitworktrees" {
				return filepath.SkipDir
			}
			return nil
		}
		data, err := os.ReadFile(path)
		rel, _ := filepath.Rel(dir, path)
		snap["file:"+rel] = string(data)
		return err
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return snap
}

// changed lists the snapshot keys that differ between before and now, except
// those skip accepts.
func changedKeys(before, now map[string]string, skip func(string) bool) []string {
	var diff []string
	for k, v := range now {
		if old, ok := before[k]; (!ok || old != v) && !skip(k) {
			diff = append(diff, k)
		}
	}
	for k := range before {
		if _, ok := now[k]; !ok && !skip(k) {
			diff = append(diff, k)
		}
	}
	return diff
}

func (w *mrWorld) gitLogHas(sub string) bool {
	data, _ := os.ReadFile(w.gitLog)
	return strings.Contains(string(data), sub)
}

// ─── clean landing ────────────────────────────────────────────────────────

func TestMergeResult_CleanRunLandsAsOneSquashedCommit(t *testing.T) {
	w := newMRWorld(t)
	r := w.newRepo("")
	w.runWork(r, "main", "a.txt", "b.txt", "c.txt")
	before := w.git(r.dir, "rev-parse", "HEAD")

	w.mustRun("merge-result.sh")

	if n := w.revCount(r.dir, before+"..HEAD"); n != "1" {
		t.Fatalf("base gained %s commits, want 1", n)
	}
	for _, f := range r.files {
		w.git(r.dir, "cat-file", "-e", "HEAD:"+f)
		if _, err := os.Stat(filepath.Join(r.dir, f)); err != nil {
			t.Errorf("%s not checked out: %v", f, err)
		}
	}
	if got, head := w.getKV("merged_sha"), w.git(r.dir, "rev-parse", "HEAD"); got != head {
		t.Errorf("merged_sha = %q, want landed HEAD %q", got, head)
	}
	msg := w.git(r.dir, "log", "-1", "--format=%B")
	for _, f := range r.files {
		if !strings.Contains(msg, "* run: "+f) || !strings.Contains(msg, "  body of "+f) {
			t.Errorf("landed message lost commit %s or its body:\n%s", f, msg)
		}
	}
	if w.refExists(r.dir, "refs/heads/"+r.branch) {
		t.Error("run branch still exists")
	}
	if w.gitLogHas("worktree add") {
		t.Error("a clean landing created a worktree")
	}
	if _, err := os.Stat(filepath.Join(r.dir, ".gitworktrees")); err == nil {
		t.Error(".gitworktrees exists after a clean landing")
	}
}

func TestMergeResult_BaseMovesDuringMergeKeepsBothChanges(t *testing.T) {
	t.Run("commit in the checkout", func(t *testing.T) {
		w := newMRWorld(t)
		r := w.newRepo("")
		w.runWork(r, "main", "run.txt")
		before := w.git(r.dir, "rev-parse", "HEAD")
		w.extra = append(w.extra, "MOVE_REPO="+r.dir)

		w.mustRun("merge-result.sh")

		w.git(r.dir, "cat-file", "-e", "HEAD:moved.txt")
		w.git(r.dir, "cat-file", "-e", "HEAD:run.txt")
		if n := w.revCount(r.dir, before+"..HEAD"); n != "2" {
			t.Fatalf("got %s commits, want the moved base commit plus one squashed commit", n)
		}
		if subj := w.git(r.dir, "log", "-1", "--format=%s"); !strings.HasPrefix(subj, "Merge ") {
			t.Errorf("tip is not the squashed run commit: %q", subj)
		}
	})
	t.Run("ref moved while main is checked out", func(t *testing.T) {
		w := newMRWorld(t)
		r := w.newRepo("")
		w.addBranch(r, "feature/a")
		w.runWork(r, "feature/a", "one.txt", "two.txt")
		mainTip := w.git(r.dir, "rev-parse", "main")
		moved := w.commitDetached(r.dir, "feature/a", "moved.txt", "moved\n", "moved")
		w.setKV("run_base_branch", "feature/a")
		w.extra = append(w.extra, "MOVE_REPO="+r.dir, "MOVE_REF=refs/heads/feature/a", "MOVE_SHA="+moved)

		w.mustRun("merge-result.sh")

		w.assertOneSquashed(r, "feature/a", moved)
		if got := w.git(r.dir, "rev-parse", "main"); got != mainTip {
			t.Error("main moved")
		}
	})
}

func TestMergeResult_DaemonWorktreePresentOrAbsent(t *testing.T) {
	for _, state := range []string{"present", "absent"} {
		t.Run(state, func(t *testing.T) {
			w := newMRWorld(t)
			r := w.newRepo("")
			w.runWork(r, "main", "run.txt")
			before := w.git(r.dir, "rev-parse", "HEAD")
			wt := filepath.Join(r.dir, ".gitworktrees", "cloche", strings.TrimPrefix(r.branch, "cloche/"))
			if state == "present" {
				w.git(r.dir, "worktree", "add", "-q", wt, r.branch)
			}

			w.mustRun("merge-result.sh")

			if n := w.revCount(r.dir, before+"..HEAD"); n != "1" {
				t.Errorf("base gained %s commits, want 1", n)
			}
			if _, err := os.Lstat(wt); err == nil {
				t.Error("daemon worktree directory still exists")
			}
			w.onlyMainWorktree(r)
			if w.refExists(r.dir, "refs/heads/"+r.branch) {
				t.Error("run branch still exists")
			}
		})
	}
}

func TestMergeResult_RefusesSymlinkToHostFile(t *testing.T) {
	w := newMRWorld(t)
	r := w.newRepo("")
	w.runWork(r, "main", "run.txt")
	secret := filepath.Join(w.root, "host-secret.txt")
	w.write(w.root, "host-secret.txt", "TOP-SECRET\n")
	w.scratch++
	tmp := filepath.Join(w.root, fmt.Sprintf("scratch-%d", w.scratch))
	w.git(r.dir, "worktree", "add", "-q", tmp, r.branch)
	if err := os.Symlink(secret, filepath.Join(tmp, "link.txt")); err != nil {
		t.Fatal(err)
	}
	w.git(tmp, "add", ".")
	w.git(tmp, "commit", "-q", "-m", "run: symlink")
	w.git(r.dir, "worktree", "remove", "--force", tmp)
	before := w.git(r.dir, "rev-parse", "HEAD")

	out, err := w.run("merge-result.sh")

	if err == nil {
		t.Fatalf("merge-result succeeded:\n%s", out)
	}
	if _, e := w.gitErr(r.dir, "cat-file", "-e", "HEAD:link.txt"); e == nil {
		t.Error("symlink landed on the base branch")
	}
	if _, e := os.Lstat(filepath.Join(r.dir, "link.txt")); e == nil {
		t.Error("symlink created in the project")
	}
	if strings.Contains(out, "TOP-SECRET") {
		t.Error("host file contents were read")
	}
	if got := w.git(r.dir, "rev-parse", "HEAD"); got != before {
		t.Error("base branch moved")
	}
}

func TestMergeResult_UntrustedRunBaseBranchLandsNothing(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(w *mrWorld, r *mrRepo)
	}{
		{"cannot be read from the run context", func(w *mrWorld, r *mrRepo) {
			w.extra = append(w.extra, "KV_BROKEN=run_base_branch")
		}},
		{"names the run branch itself", func(w *mrWorld, r *mrRepo) { w.setKV("run_base_branch", r.branch) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newMRWorld(t)
			r := w.newRepo("")
			w.runWork(r, "main", "run.txt")
			tc.setup(w, r)

			if out, err := w.run("merge-result.sh"); err == nil {
				t.Fatalf("merge-result succeeded:\n%s", out)
			}
			if n := w.revCount(r.dir, "main"); n != "1" {
				t.Errorf("main has %s commits, want 1", n)
			}
			if n := w.revCount(r.dir, "main.."+r.branch); n != "1" {
				t.Errorf("run branch has %s commits over main, want 1 (kept)", n)
			}
		})
	}
}

// ─── conflicts and discard ────────────────────────────────────────────────

func TestMergeResult_ConflictIsResolvedAndLandedAsOneSquashedCommit(t *testing.T) {
	for _, base := range []string{"main", "feature/a"} {
		t.Run(base, func(t *testing.T) {
			w := newMRWorld(t)
			r := w.newRepo("")
			if base != "main" {
				w.addBranch(r, base)
				w.setKV("run_base_branch", base)
			}
			w.conflictRun(r, base)
			tip := w.git(r.dir, "rev-parse", base)
			mainTip := w.git(r.dir, "rev-parse", "main")

			out, err := w.mergeResult(tip)
			if err != nil {
				t.Fatalf("merge-result failed: %v\n%s", err, out)
			}

			w.assertOneSquashed(r, base, tip)
			if got := w.git(r.dir, "show", base+":base.txt"); got != "base side\nrun side" {
				t.Errorf("resolution not landed, base.txt = %q", got)
			}
			w.onlyMainWorktree(r)
			if base != "main" {
				if got := w.git(r.dir, "rev-parse", "main"); got != mainTip {
					t.Error("main moved")
				}
			}
		})
	}
}

func TestMergeResult_FailedConflictFixLeavesBaseUntouched(t *testing.T) {
	w := newMRWorld(t)
	r := w.newRepo("")
	w.conflictRun(r, "main")
	tip := w.git(r.dir, "rev-parse", "HEAD")
	w.agentFails = true

	if out, err := w.mergeResult(tip); err == nil {
		t.Fatalf("merge-result succeeded:\n%s", out)
	}

	if got := w.git(r.dir, "rev-parse", "HEAD"); got != tip {
		t.Error("base branch moved")
	}
	w.onlyMainWorktree(r)
	if !w.refExists(r.dir, "refs/heads/"+r.branch) {
		t.Error("run branch was not kept")
	}
}

func TestDiscardResult_RemovesRunBranchAndConflictWorktree(t *testing.T) {
	w := newMRWorld(t)
	r := w.newRepo("")
	w.conflictRun(r, "main")
	tip := w.git(r.dir, "rev-parse", "HEAD")
	w.conflictStop(w.mustRun("merge-result.sh"), "main", tip)

	w.mustRun("discard-result.sh")

	if w.refExists(r.dir, "refs/heads/"+r.branch) {
		t.Error("run branch still exists")
	}
	w.onlyMainWorktree(r)
	if got := w.git(r.dir, "rev-parse", "HEAD"); got != tip {
		t.Error("base branch moved")
	}
}

// ─── landing on a named base branch ───────────────────────────────────────

func TestMergeResult_LandsOnRunBaseBranch(t *testing.T) {
	uncommitted := map[string]string{"base.txt": "edited\n", "staged.txt": "staged\n", "untracked.txt": "untracked\n"}
	for _, checkedOut := range []string{"main", "feature/a"} {
		t.Run(checkedOut+" checked out", func(t *testing.T) {
			w := newMRWorld(t)
			r := w.newRepo("")
			w.addBranch(r, "feature/a")
			w.git(r.dir, "checkout", "-q", checkedOut)
			for f, c := range uncommitted {
				w.write(r.dir, f, c)
			}
			w.git(r.dir, "add", "staged.txt")
			w.runWork(r, "feature/a", "one.txt", "two.txt", "three.txt")
			w.setKV("run_base_branch", "feature/a")
			baseTip := w.git(r.dir, "rev-parse", "feature/a")
			before := w.snapshot(r.dir)

			w.mustRun("merge-result.sh")

			w.assertOneSquashed(r, "feature/a", baseTip)
			if w.refExists(r.dir, "refs/heads/"+r.branch) {
				t.Error("run branch still exists")
			}
			if w.gitLogHas("stash push") && checkedOut == "main" {
				t.Error("the checkout was stashed")
			}
			if checkedOut == "main" {
				// The checkout is not touched: only feature/a and the run branch refs move.
				diff := changedKeys(before, w.snapshot(r.dir), func(k string) bool {
					return k == "refs/heads/feature/a" || k == "refs/heads/"+r.branch
				})
				if len(diff) > 0 {
					t.Errorf("changed: %v", diff)
				}
				return
			}
			want := map[string]string{}
			for f, c := range uncommitted {
				want[f] = c
			}
			for _, f := range r.files {
				want[f] = f + "\n"
			}
			for f, c := range want {
				if got, err := os.ReadFile(filepath.Join(r.dir, f)); err != nil || string(got) != c {
					t.Errorf("%s = %q (%v), want %q", f, got, err, c)
				}
			}
		})
	}
}

func TestMergeResult_OriginOnlyBaseBranchBecomesLocal(t *testing.T) {
	w := newMRWorld(t)
	r := w.newRepo("")
	sha := w.commitDetached(r.dir, "main", "base-only.txt", "base branch\n", "base branch")
	w.git(r.dir, "update-ref", "refs/remotes/origin/feature/b", sha)
	w.git(r.dir, "remote", "add", "origin", filepath.Join(w.root, "no-such-remote"))
	w.runWork(r, sha, "one.txt")
	w.setKV("run_base_branch", "feature/b")

	w.mustRun("merge-result.sh")

	w.assertOneSquashed(r, "feature/b", sha)
	if got := w.git(r.dir, "rev-parse", "refs/remotes/origin/feature/b"); got != sha {
		t.Errorf("origin/feature/b = %s, want unchanged %s", got, sha)
	}
	for _, verb := range []string{"fetch", "pull", "push", "ls-remote"} {
		if w.gitLogHas(" " + verb) {
			t.Errorf("the remote was contacted: git %s", verb)
		}
	}
}

func TestMergeResult_UnusableRunBaseBranchFailsAndKeepsWork(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(w *mrWorld, r *mrRepo)
	}{
		{"gone both locally and on origin", func(w *mrWorld, r *mrRepo) { w.git(r.dir, "branch", "-D", "feature/a") }},
		{"checked out in another worktree", func(w *mrWorld, r *mrRepo) {
			w.git(r.dir, "worktree", "add", "-q", filepath.Join(w.root, "other"), "feature/a")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newMRWorld(t)
			r := w.newRepo("")
			w.addBranch(r, "feature/a")
			w.runWork(r, "feature/a", "one.txt")
			w.setKV("run_base_branch", "feature/a")
			tc.setup(w, r)
			before := w.snapshot(r.dir)

			out, err := w.run("merge-result.sh")

			if err == nil || !strings.Contains(out, "feature/a") {
				t.Fatalf("want a failure naming feature/a, got %v\n%s", err, out)
			}
			if diff := changedKeys(before, w.snapshot(r.dir), func(string) bool { return false }); len(diff) > 0 {
				t.Errorf("changed: %v", diff)
			}
			if !w.refExists(r.dir, "refs/heads/"+r.branch) {
				t.Error("run branch was not kept")
			}
		})
	}
}

func TestMergeResult_MultiRepoRunLandsInEveryRepoOnItsBase(t *testing.T) {
	w := newMRWorld(t)
	for _, name := range []string{"api", "web"} {
		r := w.newRepo(name)
		w.addBranch(r, "feature/a")
		w.runWork(r, "feature/a", "run-"+name+".txt")
	}
	w.git(w.repos[1].dir, "checkout", "-q", "--detach")
	w.setKV("run_base_branch", "feature/a")
	var tips []string
	var before []map[string]string
	for _, r := range w.repos {
		tips = append(tips, w.git(r.dir, "rev-parse", "feature/a"))
		before = append(before, w.snapshot(r.dir))
	}

	w.mustRun("merge-result.sh")

	for i, r := range w.repos {
		w.assertOneSquashed(r, "feature/a", tips[i])
		diff := changedKeys(before[i], w.snapshot(r.dir), func(k string) bool {
			return k == "refs/heads/feature/a" || k == "refs/heads/"+r.branch
		})
		if len(diff) > 0 {
			t.Errorf("%s changed: %v", r.dir, diff)
		}
	}
}

func TestMergeResult_ConflictInOneRepoHoldsBackEveryRepo(t *testing.T) {
	w := newMRWorld(t)
	api, web := w.newRepo("api"), w.newRepo("web")
	w.addBranch(api, "feature/a")
	w.addBranch(web, "feature/a")
	w.runWork(api, "feature/a", "run-api.txt")
	w.conflictRun(web, "feature/a")
	w.setKV("run_base_branch", "feature/a")
	tips := map[string]string{}
	for _, r := range w.repos {
		tips[r.name] = w.git(r.dir, "rev-parse", "feature/a")
	}

	out := w.mustRun("merge-result.sh")

	for _, r := range w.repos {
		if got := w.git(r.dir, "rev-parse", "feature/a"); got != tips[r.name] {
			t.Errorf("%s: feature/a moved before the conflict was resolved", r.name)
		}
	}
	w.fixAgent(w.conflictStop(out, "feature/a", tips["web"]))
	w.mustRun("collect-fix.sh")
	w.mustRun("merge-result.sh")

	for _, r := range w.repos {
		w.assertOneSquashed(r, "feature/a", tips[r.name])
	}
}
