package grpc

// A workflow step with `repos` in a host workflow starts its containers from
// the result published so far (child_branch) and moves that result forward only
// when it succeeds (docs/plans/2026-11-30-monorepo-subset-design.md,
// "Seeding").

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"slices"
	"strings"

	"github.com/swordsmanluke/cloche/internal/module"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// stepRecord is what a resume needs to rebuild a dispatch's container. It is
// kept in ports.StepSeedStore, not the KV store: a container can write KV, and
// could widen its own landable paths there.
type stepRecord struct {
	Repos    []string
	PathSet  map[string][]string
	Root     RepoSeed
	Children []ChildRepoSeed
	// Done is set once the result was published: a later dispatch seeds anew.
	Done bool
}

// seedStepScope gives scope the seed for one dispatch of the container workflow
// target: the one recorded by the run being resumed, else the published result.
func (d *DaemonExecutor) seedStepScope(ctx context.Context, scope *stepScope, target string) (*stepScope, error) {
	stack := module.StackFromContext(ctx)
	path := make([]string, 0, len(stack)+1)
	for _, f := range stack {
		path = append(path, f.Step)
	}
	key := strings.Join(append(path, target), "/")

	out := *scope
	out.recordKey = key
	rec, resumed, err := d.resumedRecord(ctx, stack, key)
	if err != nil {
		return nil, err
	}
	if resumed && scope.parent != nil && !scope.parent.holdsSeed(rec.Root, rec.Children) {
		resumed = false // the checkpoint it recorded is gone: seed from a new one
	}
	if resumed {
		out.resumed = true
		sel, err := d.stepSelection(rec.Repos)
		if err != nil {
			return nil, err
		}
		out.sel, out.repos = sel.WithPathSet(rec.PathSet), rec.Repos
		out.seed = stepSeed{root: rec.Root, children: rec.Children}
	} else if scope.parent != nil {
		base, err := d.stepBaseSeed(ctx, scope)
		if err != nil {
			return nil, err
		}
		out.seed = seedFromCheckpoint(base, scope.sel, scope.parent)
		// A fresh dispatch has not applied its copy-back yet.
		if err := d.clearCopyBack(ctx, scope.parent.containerID, key); err != nil {
			return nil, err
		}
	} else if out.seed, err = d.publishedSeed(ctx, scope); err != nil {
		return nil, err
	}
	if err := checkPathSetAtBase(out.sel, out.seed.root, out.seed.children); err != nil {
		return nil, err
	}
	out.containerSuffix = "-repos-" + selectionDigest(out.sel) + "-" + seedDigest(out.sel, out.seed)
	out.record = stepRecord{Repos: out.repos, PathSet: out.sel.PathSet, Root: out.seed.root, Children: out.seed.children}
	return &out, d.saveStepRecord(ctx, key, out.record)
}

// publishedSeed is, per repository, the tip of the result published so far,
// else the run's base commit.
func (d *DaemonExecutor) publishedSeed(ctx context.Context, scope *stepScope) (stepSeed, error) {
	base, err := d.stepBaseSeed(ctx, scope)
	if err != nil || base.root.SHA == "" {
		return base, err
	}
	seed := stepSeed{root: base.root, children: slices.Clone(base.children)}
	for _, r := range scope.sel.Seeded() {
		branch, tip, err := d.publishedResult(ctx, r)
		if err != nil {
			return stepSeed{}, err
		}
		if branch == "" {
			continue
		}
		// Falling back to the base would silently leave out the earlier work.
		if tip == "" {
			return stepSeed{}, fmt.Errorf("the published result branch %q of repository %q no longer exists", branch, r.Name)
		}
		if r.SubPath == "" {
			seed.root.SHA = tip
			continue
		}
		for i := range seed.children {
			if seed.children[i].Name == r.Name {
				seed.children[i].Seed.SHA = tip
			}
		}
	}
	return seed, nil
}

// publishedResult is r's published result branch ("" when none) and its tip
// ("" when the branch is gone).
func (d *DaemonExecutor) publishedResult(ctx context.Context, r resolvedRepo) (branch, tip string, err error) {
	if r.Name != "" {
		if branch, err = d.readPublished(ctx, "child_branch:"+r.Name); err != nil {
			return "", "", err
		}
	}
	if branch == "" && r.SubPath == "" {
		names, err := d.readPublished(ctx, "child_repos")
		if err != nil {
			return "", "", err
		}
		if names == "" {
			if branch, err = d.readPublished(ctx, "child_branch"); err != nil {
				return "", "", err
			}
		}
	}
	if branch == "" {
		return "", "", nil
	}
	return branch, gitRev(ctx, r.Path, "refs/heads/"+branch+"^{commit}"), nil
}

// readPublished is kvGet for the result keys: a failed read must not pass for
// "nothing published", which would drop the earlier work.
func (d *DaemonExecutor) readPublished(ctx context.Context, key string) (string, error) {
	if d.store == nil || d.taskID == "" {
		return "", nil
	}
	v, _, err := d.store.GetContextKey(ctx, d.taskID, d.attemptID, d.kvRunID(), key)
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", key, err)
	}
	return v, nil
}

// gitRev resolves rev in dir, or returns "".
func gitRev(ctx context.Context, dir, rev string) string {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--verify", "-q", rev).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func gitIsAncestor(ctx context.Context, dir, ancestor, of string) bool {
	return exec.CommandContext(ctx, "git", "-C", dir, "merge-base", "--is-ancestor", ancestor, of).Run() == nil
}

// publishStepResult points child_branch and child_branch:<repo> at a successful
// dispatch's branches. Repositories it did not select keep their keys and stay
// listed in child_repos. The published result only moves forward: a branch that
// lacks commits published since the seed (another step ran alongside, or the
// branch moved before a resume) is refused, as merge would drop them.
func (d *DaemonExecutor) publishStepResult(ctx context.Context, scope *stepScope, prepared []repoWorktree) error {
	if d.store == nil || d.taskID == "" || len(prepared) == 0 {
		return nil
	}
	d.publishMu.Lock()
	defer d.publishMu.Unlock()
	for _, p := range prepared {
		branch, tip, err := d.publishedResult(ctx, p.Repo)
		if err != nil {
			return err
		}
		if tip != "" && !gitIsAncestor(ctx, p.Repo.Path, tip, "refs/heads/"+p.Worktree.Branch) {
			return fmt.Errorf("not publishing %s for repo %q: %s holds commits it does not; resume from an earlier step or start a new run", p.Worktree.Branch, p.Repo.Name, branch)
		}
	}
	listed, err := d.readPublished(ctx, "child_repos")
	if err != nil {
		return err
	}
	var names []string
	if listed != "" {
		names = strings.Split(listed, ",")
	}
	var kv [][2]string
	for _, p := range prepared {
		if p.Repo.Name == "" {
			continue
		}
		if !slices.Contains(names, p.Repo.Name) {
			names = append(names, p.Repo.Name)
		}
		kv = append(kv, [2]string{"child_branch:" + p.Repo.Name, p.Worktree.Branch}, [2]string{"child_repo_path:" + p.Repo.Name, p.Repo.Path})
	}
	if len(names) > 0 {
		kv = append(kv, [2]string{"child_repos", strings.Join(names, ",")})
	}
	if len(prepared) == 1 && len(names) <= 1 {
		kv = append(kv, [2]string{"child_branch", prepared[0].Worktree.Branch})
	}
	for _, e := range kv {
		if err := d.store.SetContextKey(ctx, d.taskID, d.attemptID, d.kvRunID(), e[0], e[1]); err != nil {
			return fmt.Errorf("publishing %s: %w", e[0], err)
		}
	}
	rec := scope.record
	rec.Done = true
	return d.saveStepRecord(ctx, scope.recordKey, rec)
}

// strandedWork reports why the work a container without `repos` has just
// extracted would not reach merge: it is reusing a container from before a step
// with `repos` moved the published result to its own branch. treeBefore is the
// branch's tree before the extraction; an unchanged one has nothing to lose.
func (d *DaemonExecutor) strandedWork(ctx context.Context, p repoWorktree, treeBefore string) error {
	branch, tip, err := d.publishedResult(ctx, p.Repo)
	if err != nil {
		return err
	}
	own := "refs/heads/" + p.Worktree.Branch
	if tip == "" || branch == p.Worktree.Branch || !strings.Contains(branch, "-repos-") ||
		gitIsAncestor(ctx, p.Repo.Path, tip, own) || gitRev(ctx, p.Repo.Path, own+"^{tree}") == treeBefore {
		return nil
	}
	return fmt.Errorf("the changes on %s are not part of the published result %s, which a step with repos moved past this container; use a different container.id for work after that step", p.Worktree.Branch, branch)
}

// publishedKeys is the host run's result keys, for restoreKeys.
func (d *DaemonExecutor) publishedKeys(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	if d.store == nil || d.taskID == "" {
		return out, nil
	}
	keys, err := d.store.ListContextKeys(ctx, d.taskID, d.attemptID, d.kvRunID())
	if err != nil {
		return nil, fmt.Errorf("listing the published result: %w", err)
	}
	for _, k := range keys {
		if k == "child_branch" || k == "child_repos" || strings.HasPrefix(k, "child_branch:") {
			if out[k], err = d.readPublished(ctx, k); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// restoreKeys puts the published result back to before, after a step with
// `repos` whose host sub-workflow published part of its work and then failed.
// A key that did not exist is emptied, which merge reads as unset.
func (d *DaemonExecutor) restoreKeys(ctx context.Context, before map[string]string) error {
	now, err := d.publishedKeys(ctx)
	if err != nil {
		return err
	}
	for k, v := range now {
		if v != before[k] {
			if err := d.store.SetContextKey(ctx, d.taskID, d.attemptID, d.kvRunID(), k, before[k]); err != nil {
				return fmt.Errorf("restoring %s: %w", k, err)
			}
		}
	}
	return nil
}

func (d *DaemonExecutor) saveStepRecord(ctx context.Context, key string, rec stepRecord) error {
	store, ok := d.store.(ports.StepSeedStore)
	if !ok || d.kvRunID() == "" {
		return nil
	}
	data, err := json.Marshal(rec)
	if err == nil {
		err = store.SaveStepSeed(ctx, d.kvRunID(), key, data)
	}
	if err != nil {
		return fmt.Errorf("recording the step's seed: %w", err)
	}
	return nil
}

// resumedRecord returns the record to rebuild from: only for the first dispatch
// under the step being resumed, and only if it had not published.
func (d *DaemonExecutor) resumedRecord(ctx context.Context, stack module.CallStack, key string) (stepRecord, bool, error) {
	var rec stepRecord
	store, ok := d.store.(ports.StepSeedStore)
	if !ok || d.hostExec == nil || d.hostExec.HostRunID == "" || len(stack) == 0 || stack[0].Step != d.hostExec.ResumeStep {
		return rec, false, nil
	}
	d.stepSeedMu.Lock()
	seen := d.resumedSteps[key]
	if d.resumedSteps == nil {
		d.resumedSteps = map[string]bool{}
	}
	d.resumedSteps[key] = true
	d.stepSeedMu.Unlock()
	if seen {
		return rec, false, nil
	}
	data, found, err := store.GetStepSeed(ctx, d.hostExec.HostRunID, key)
	if err == nil && found {
		err = json.Unmarshal(data, &rec)
	}
	if err != nil {
		return rec, false, fmt.Errorf("reading the seed to resume from: %w", err)
	}
	return rec, found && !rec.Done, nil
}

// stepBaseSeed is the commits a repository with no published result starts
// from: the commit the attempt pinned for a repository it selected, else the
// same base rule applied to the repository at the selection's first dispatch.
func (d *DaemonExecutor) stepBaseSeed(ctx context.Context, scope *stepScope) (stepSeed, error) {
	if err := d.pinBaseSeed(ctx); err != nil {
		return stepSeed{}, err
	}
	pinned := stepSeed{root: d.containerSeed, children: d.containerSeedChildren}
	if d.containerSeed.SHA == "" {
		return pinned, nil
	}

	d.stepSeedMu.Lock()
	defer d.stepSeedMu.Unlock()
	digest := selectionDigest(scope.sel)
	if seed, ok := d.stepBases[digest]; ok {
		return seed, nil
	}
	root, children, err := applyRunBase(d.projectDir, d.baseBranch, scope.repos, d.capturedSeed, d.capturedSeedChildren)
	if err != nil {
		return stepSeed{}, err
	}
	attempt, err := d.attemptRepoSelection(ctx)
	if err != nil {
		return stepSeed{}, err
	}
	for _, r := range attempt.Seeded() {
		if r.SubPath == "" {
			root = pinned.root
			continue
		}
		for i := range children {
			for _, p := range pinned.children {
				if p.Name == r.Name && children[i].Name == r.Name {
					children[i].Seed = p.Seed
				}
			}
		}
	}
	if d.stepBases == nil {
		d.stepBases = map[string]stepSeed{}
	}
	d.stepBases[digest] = stepSeed{root: root, children: children}
	return d.stepBases[digest], nil
}
