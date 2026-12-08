package features_test

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initMergeIntoBaseBranchScenarios) }

// mibWorld drives the merge module scripts against a run context that names a
// base branch. It reuses gtmWorld's fake `cloche` KV and fakeFixMergeAgent.
type mibWorld struct {
	gtmWorld
	before    map[string]map[string]string // repo dir -> snapshot taken before merging
	movedSHA  string                       // commit the base branch advances to mid-merge
	originRef string                       // origin ref's commit in the origin-only scenario
	daemon    *runBaseWorld                // set by the scenarios that run a real daemon
}

// ─── Given ────────────────────────────────────────────────────────────────

func (w *mibWorld) write(dir, file, content string) error {
	return os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644)
}

// commitOn commits file=content on top of branch without touching the checkout.
func (w *mibWorld) commitOn(dir, branch, file, content string) (string, error) {
	tmp := filepath.Join(w.root, "scratch-on")
	if _, err := w.git(dir, "worktree", "add", "-q", "--detach", tmp, branch); err != nil {
		return "", err
	}
	defer w.git(dir, "worktree", "remove", "--force", tmp)
	if err := w.write(tmp, file, content); err != nil {
		return "", err
	}
	if _, err := w.git(tmp, "add", "."); err != nil {
		return "", err
	}
	if _, err := w.git(tmp, "commit", "-q", "-m", "base branch: "+file); err != nil {
		return "", err
	}
	return w.git(tmp, "rev-parse", "HEAD")
}

// addBaseBranch creates branch with one commit main does not have.
func (w *mibWorld) addBaseBranch(r *gtmRepo, branch string) error {
	if _, err := w.git(r.dir, "rev-parse", "--verify", "-q", "refs/heads/"+branch); err == nil {
		return nil
	}
	sha, err := w.commitOn(r.dir, "main", "base-only.txt", "base branch\n")
	if err != nil {
		return err
	}
	_, err = w.git(r.dir, "branch", branch, sha)
	return err
}

// addRunWork cuts r's run branch at base and commits the files on it.
func (w *mibWorld) addRunWork(r *gtmRepo, base string, files ...string) error {
	if _, err := w.git(r.dir, "branch", r.branch, base); err != nil {
		return err
	}
	for _, f := range files {
		if err := w.addRunCommit(r, f, f+"\n"); err != nil {
			return err
		}
	}
	return nil
}

func (w *mibWorld) projectCheckedOut(branch string) error {
	if err := w.reset(); err != nil {
		return err
	}
	r, err := w.newRepo("")
	if err != nil {
		return err
	}
	if branch == "main" {
		return nil
	}
	if err := w.addBaseBranch(r, branch); err != nil {
		return err
	}
	_, err = w.git(r.dir, "checkout", "-q", branch)
	return err
}

// projectWithUncommittedChanges leaves a modified, a staged and an untracked file.
func (w *mibWorld) projectWithUncommittedChanges(branch string) error {
	if err := w.projectCheckedOut(branch); err != nil {
		return err
	}
	dir := w.single().dir
	for file, content := range map[string]string{"base.txt": "edited\n", "staged.txt": "staged\n", "untracked.txt": "untracked\n"} {
		if err := w.write(dir, file, content); err != nil {
			return err
		}
	}
	_, err := w.git(dir, "add", "staged.txt")
	return err
}

func (w *mibWorld) runBasedOnLocal(base string) error {
	r := w.single()
	if err := w.addBaseBranch(r, base); err != nil {
		return err
	}
	return w.addRunWork(r, base, "one.txt", "two.txt", "three.txt")
}

func (w *mibWorld) runConflictingWith(base string) error {
	r := w.single()
	if err := w.addBaseBranch(r, base); err != nil {
		return err
	}
	if _, err := w.git(r.dir, "branch", r.branch, base); err != nil {
		return err
	}
	return w.repoRunConflicts(r.name, base)
}

func (w *mibWorld) runBasedOnOriginOnly(remoteRef, local string) error {
	r := w.single()
	sha, err := w.commitOn(r.dir, "main", "base-only.txt", "base branch\n")
	if err != nil {
		return err
	}
	w.originRef = sha
	if _, err := w.git(r.dir, "update-ref", "refs/remotes/"+remoteRef, sha); err != nil {
		return err
	}
	if _, err := w.git(r.dir, "rev-parse", "--verify", "-q", "refs/heads/"+local); err == nil {
		return fmt.Errorf("local %s should not exist", local)
	}
	return w.addRunWork(r, sha, "one.txt")
}

func (w *mibWorld) originUnreachable() error {
	_, err := w.git(w.single().dir, "remote", "add", "origin", filepath.Join(w.root, "no-such-remote"))
	return err
}

func (w *mibWorld) baseAdvancesDuringMerge(branch string) error {
	sha, err := w.commitOn(w.single().dir, branch, "moved.txt", "moved\n")
	if err != nil {
		return err
	}
	w.movedSHA = sha
	w.extraEnv = append(w.extraEnv, "MOVE_REPO="+w.single().dir, "MOVE_REF=refs/heads/"+branch, "MOVE_SHA="+sha)
	return nil
}

func (w *mibWorld) baseBranchProblem(branch, problem string) error {
	r := w.single()
	if problem == "is checked out in another worktree" {
		_, err := w.git(r.dir, "worktree", "add", "-q", filepath.Join(w.root, "other"), branch)
		return err
	}
	_, err := w.git(r.dir, "branch", "-D", branch)
	return err
}

func (w *mibWorld) twoReposWithRunWork(a, b, base string) error {
	if err := w.reset(); err != nil {
		return err
	}
	for _, name := range []string{a, b} {
		r, err := w.newRepo(name)
		if err != nil {
			return err
		}
		if err := w.addBaseBranch(r, base); err != nil {
			return err
		}
		if err := w.addRunWork(r, base, "run-"+name+".txt"); err != nil {
			return err
		}
	}
	return nil
}

func (w *mibWorld) repo(name string) (*gtmRepo, error) {
	for _, r := range w.repos {
		if r.name == name {
			return r, nil
		}
	}
	return nil, fmt.Errorf("no landing repository %q", name)
}

func (w *mibWorld) repoDetached(name string) error {
	r, err := w.repo(name)
	if err != nil {
		return err
	}
	_, err = w.git(r.dir, "checkout", "-q", "--detach")
	return err
}

func (w *mibWorld) repoRunConflicts(name, base string) error {
	r, err := w.repo(name)
	if err != nil {
		return err
	}
	if err := w.addRunCommit(r, "base.txt", "run side\n"); err != nil {
		return err
	}
	sha, err := w.commitOn(r.dir, base, "base.txt", "base side\n")
	if err != nil {
		return err
	}
	_, err = w.git(r.dir, "update-ref", "refs/heads/"+base, sha)
	return err
}

// ─── When ─────────────────────────────────────────────────────────────────

// snapshot records every ref, HEAD, the index and the working tree files.
func (w *mibWorld) snapshot(dir string) (map[string]string, error) {
	snap := map[string]string{}
	refs, err := w.git(dir, "for-each-ref", "--format=%(refname) %(objectname)")
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(refs, "\n") {
		name, sha, _ := strings.Cut(line, " ")
		snap[name] = sha
	}
	head, err := os.ReadFile(filepath.Join(dir, ".git", "HEAD"))
	if err != nil {
		return nil, err
	}
	snap["HEAD"] = string(head)
	if snap["index"], err = w.git(dir, "ls-files", "-s"); err != nil {
		return nil, err
	}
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
	return snap, err
}

func (w *mibWorld) takeSnapshots() error {
	w.before = map[string]map[string]string{}
	for _, r := range w.repos {
		snap, err := w.snapshot(r.dir)
		if err != nil {
			return err
		}
		w.before[r.dir] = snap
	}
	return nil
}

func (w *mibWorld) callMergeResult() error {
	if err := w.takeSnapshots(); err != nil {
		return err
	}
	return w.hostCallsMergeResult()
}

func (w *mibWorld) mergeResultReportsConflict() error {
	if err := w.takeSnapshots(); err != nil {
		return err
	}
	return w.moduleCreatedConflictWorktree()
}

// ─── Then ─────────────────────────────────────────────────────────────────

// assertOneSquashed checks branch is one commit past from and holds the run's files.
func (w *mibWorld) assertOneSquashed(r *gtmRepo, branch, from string) error {
	parents, err := w.git(r.dir, "log", "-1", "--format=%P", "refs/heads/"+branch)
	if err != nil {
		return err
	}
	if parents != from {
		return fmt.Errorf("%s: %s has parents %q, want one commit on %s\n%s", r.dir, branch, parents, from, w.outBuf)
	}
	for _, f := range r.runFiles {
		if _, err := w.git(r.dir, "cat-file", "-e", "refs/heads/"+branch+":"+f); err != nil {
			return fmt.Errorf("%s: %s missing from %s: %w", r.dir, f, branch, err)
		}
	}
	return nil
}

func (w *mibWorld) branchGainsOne(branch string) error {
	if err := w.requireSuccess(); err != nil {
		return err
	}
	r := w.single()
	return w.assertOneSquashed(r, branch, w.before[r.dir]["refs/heads/"+branch])
}

// changed lists the snapshot keys that differ, ignoring those skip accepts.
func (w *mibWorld) changed(r *gtmRepo, skip func(string) bool) ([]string, error) {
	now, err := w.snapshot(r.dir)
	if err != nil {
		return nil, err
	}
	was := w.before[r.dir]
	var diff []string
	for k, v := range now {
		if old, ok := was[k]; (!ok || old != v) && !skip(k) {
			diff = append(diff, k)
		}
	}
	for k := range was {
		if _, ok := now[k]; !ok && !skip(k) {
			diff = append(diff, k)
		}
	}
	sort.Strings(diff)
	return diff, nil
}

func (w *mibWorld) checkoutUntouched(branch string) error {
	r := w.single()
	diff, err := w.changed(r, func(k string) bool {
		return k != "refs/heads/"+branch && k != "HEAD" && k != "index" && !strings.HasPrefix(k, "file:")
	})
	if err != nil {
		return err
	}
	if len(diff) > 0 {
		return fmt.Errorf("changed: %v", diff)
	}
	log, err := os.ReadFile(w.gitLog)
	if err != nil {
		return err
	}
	if strings.Contains(string(log), "stash push") {
		return fmt.Errorf("the checkout was stashed")
	}
	return nil
}

func (w *mibWorld) checkoutHasRunAndUncommitted() error {
	dir := w.single().dir
	want := map[string]string{"base.txt": "edited\n", "staged.txt": "staged\n", "untracked.txt": "untracked\n"}
	for _, f := range w.single().runFiles {
		want[f] = f + "\n"
	}
	for f, content := range want {
		got, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil || string(got) != content {
			return fmt.Errorf("%s = %q (%v), want %q", f, got, err, content)
		}
	}
	return nil
}

func (w *mibWorld) branchHoldsMovedThenSquashed(branch string) error {
	if err := w.requireSuccess(); err != nil {
		return err
	}
	return w.assertOneSquashed(w.single(), branch, w.movedSHA)
}

func (w *mibWorld) conflictWorktreeAtTip(branch string) error {
	// recordConflictWorktree already failed the When step if HEAD was not the
	// target's tip; here only require that a conflict happened.
	if w.target != branch {
		return fmt.Errorf("target is %q, not %q", w.target, branch)
	}
	return w.worktreeCreatedWithConflict()
}

func (w *mibWorld) resolutionLandsOn(branch string) error {
	if err := w.branchGainsOne(branch); err != nil {
		return err
	}
	got, err := w.git(w.single().dir, "show", branch+":base.txt")
	if err != nil {
		return err
	}
	if got != "base side\nrun side" {
		return fmt.Errorf("resolution not landed, base.txt = %q", got)
	}
	return nil
}

func (w *mibWorld) localBranchOnTopOfOrigin(local, remoteRef string) error {
	if err := w.requireSuccess(); err != nil {
		return err
	}
	return w.assertOneSquashed(w.single(), local, w.originRef)
}

func (w *mibWorld) originRefUnchanged(remoteRef string) error {
	got, err := w.git(w.single().dir, "rev-parse", "refs/remotes/"+remoteRef)
	if err != nil || got != w.originRef {
		return fmt.Errorf("%s = %q (%v), want %s", remoteRef, got, err, w.originRef)
	}
	log, err := os.ReadFile(w.gitLog)
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(log), "\n") {
		args := strings.Fields(line)
		if len(args) > 2 && args[0] == "-C" {
			args = args[2:]
		}
		if len(args) > 0 && (args[0] == "fetch" || args[0] == "pull" || args[0] == "push" || args[0] == "ls-remote") {
			return fmt.Errorf("the remote was contacted: git %s", line)
		}
	}
	return nil
}

func (w *mibWorld) mergeFailsNaming(branch string) error {
	if w.runErr == nil || !strings.Contains(w.outBuf, branch) {
		return fmt.Errorf("want a failure naming %s, got %v\n%s", branch, w.runErr, w.outBuf)
	}
	return nil
}

func (w *mibWorld) noBranchGainsACommit() error {
	r := w.single()
	diff, err := w.changed(r, func(string) bool { return false })
	if err != nil {
		return err
	}
	if len(diff) > 0 {
		return fmt.Errorf("changed: %v", diff)
	}
	return nil
}

func (w *mibWorld) runBranchExists() error {
	_, err := w.git(w.single().dir, "rev-parse", "--verify", "refs/heads/"+w.single().branch)
	return err
}

func (w *mibWorld) eachRepoGainsOneOn(branch string) error {
	if err := w.requireSuccess(); err != nil {
		return err
	}
	for _, r := range w.repos {
		if err := w.assertOneSquashed(r, branch, w.before[r.dir]["refs/heads/"+branch]); err != nil {
			return err
		}
	}
	return nil
}

func (w *mibWorld) nothingElseChanges() error {
	for _, r := range w.repos {
		diff, err := w.changed(r, func(k string) bool {
			return k == "refs/heads/"+w.target || k == "refs/heads/"+r.branch
		})
		if err != nil {
			return err
		}
		if len(diff) > 0 {
			return fmt.Errorf("%s changed: %v", r.dir, diff)
		}
	}
	return nil
}

// branchNotMoved checks branch is where it was in every repo.
func (w *mibWorld) branchNotMoved(branch string) error {
	for _, r := range w.repos {
		got, err := w.git(r.dir, "rev-parse", "refs/heads/"+branch)
		if err != nil {
			return err
		}
		if got != w.before[r.dir]["refs/heads/"+branch] {
			return fmt.Errorf("%s: %s moved", r.dir, branch)
		}
	}
	return nil
}

func (w *mibWorld) afterFixEachRepoGainsOne(branch string) error {
	wt, err := os.ReadFile(filepath.Join(w.kvDir, "worktree_path"))
	if err != nil {
		return err
	}
	if err := w.recordConflictWorktree(string(wt)); err != nil {
		return err
	}
	if err := w.fakeFixMergeAgent(string(wt)); err != nil {
		return err
	}
	for _, script := range []string{"collect-fix.sh", "merge-result.sh"} {
		if err := w.runScript(script); err != nil {
			return err
		}
		if err := w.requireSuccess(); err != nil {
			return err
		}
	}
	return w.eachRepoGainsOneOn(branch)
}

func initMergeIntoBaseBranchScenarios(ctx *godog.ScenarioContext) {
	w := &mibWorld{}

	ctx.Step(`^a landing project with "([^"]*)" checked out and uncommitted changes$`, w.projectWithUncommittedChanges)
	ctx.Step(`^a landing run based on the local branch "([^"]*)" with several commits$`, w.runBasedOnLocal)
	ctx.Step(`^the landing run context names "([^"]*)" as run_base_branch$`, w.setRunBaseBranch)
	ctx.Step(`^the landing host workflow calls merge-result$`, w.callMergeResult)
	ctx.Step(`^the landing branch "([^"]*)" gains exactly one squashed commit with the run's changes$`, w.branchGainsOne)
	ctx.Step(`^the landing branch "([^"]*)", the index and the working tree are unchanged$`, w.checkoutUntouched)
	ctx.Step(`^the landing run branch no longer exists$`, w.runBranchGone)
	ctx.Step(`^the landing checkout shows the run's changes and keeps the uncommitted changes$`, w.checkoutHasRunAndUncommitted)
	ctx.Step(`^a landing project with "([^"]*)" checked out$`, w.projectCheckedOut)
	ctx.Step(`^the landing branch "([^"]*)" advances while merge-result is running$`, w.baseAdvancesDuringMerge)
	ctx.Step(`^the landing branch "([^"]*)" holds the new commit followed by one squashed commit for the run$`, w.branchHoldsMovedThenSquashed)
	ctx.Step(`^the landing branch "([^"]*)" is unchanged$`, w.branchNotMoved)
	ctx.Step(`^a landing run that conflicts with the local branch "([^"]*)"$`, w.runConflictingWith)
	ctx.Step(`^the landing run context has no run_base_branch, leaving "([^"]*)" the default$`, func(branch string) error {
		w.target = branch // where the harness looks for the base tip
		return nil
	})
	ctx.Step(`^the landing conflict worktree starts at the tip of "([^"]*)"$`, w.conflictWorktreeAtTip)
	ctx.Step(`^merge-result publishes "([^"]*)" as base_branch$`, w.publishedBaseBranch)
	ctx.Step(`^after fix-merge the resolution lands on "([^"]*)" as one squashed commit$`, w.resolutionLandsOn)
	ctx.Step(`^a landing run based on "([^"]*)" with no local "([^"]*)"$`, w.runBasedOnOriginOnly)
	ctx.Step(`^the landing origin cannot be fetched from or pushed to$`, w.originUnreachable)
	ctx.Step(`^a local branch "([^"]*)" holds one squashed commit on top of "([^"]*)"$`, w.localBranchOnTopOfOrigin)
	ctx.Step(`^the landing ref "([^"]*)" is unchanged$`, w.originRefUnchanged)
	ctx.Step(`^before the merge "([^"]*)" (is gone both locally and on origin|is checked out in another worktree)$`, w.baseBranchProblem)
	ctx.Step(`^the landing merge fails naming "([^"]*)"$`, w.mergeFailsNaming)
	ctx.Step(`^no landing branch gains a commit$`, w.noBranchGainsACommit)
	ctx.Step(`^the landing run branch still exists$`, w.runBranchExists)
	ctx.Step(`^a landing project with the repositories "([^"]*)" and "([^"]*)" each holding run work based on "([^"]*)"$`, w.twoReposWithRunWork)
	ctx.Step(`^the landing repository "([^"]*)" has a detached HEAD$`, w.repoDetached)
	ctx.Step(`^"([^"]*)" in each landing repository gains exactly one squashed commit$`, w.eachRepoGainsOneOn)
	ctx.Step(`^no other landing branch or checkout changes$`, w.nothingElseChanges)
	ctx.Step(`^the run work in landing repository "([^"]*)" conflicts with "([^"]*)"$`, w.repoRunConflicts)
	ctx.Step(`^merge-result reports the landing conflict$`, w.mergeResultReportsConflict)
	ctx.Step(`^"([^"]*)" has not moved in any landing repository$`, w.branchNotMoved)
	ctx.Step(`^after fix-merge "([^"]*)" in each landing repository gains exactly one squashed commit$`, w.afterFixEachRepoGainsOne)

	initMergeIntoBaseBranchDaemonSteps(ctx, w)
}
