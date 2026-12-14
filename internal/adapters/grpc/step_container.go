package grpc

// A workflow step with `repos` inside a container workflow
// (docs/plans/2026-11-30-monorepo-subset-design.md, "Seeding" and "Fixes
// outside the parent's subset"): the parent container's work is checkpointed
// as an unpublished commit that seeds the child, and the child's fixes are
// copied back into the parent, widening it by the whole unit for a fix outside
// its subset.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os/exec"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// containerParent is the container workflow a step with `repos` was dispatched
// from: its container, and the repositories it extracts.
type containerParent struct {
	containerID string
	slot        string
	session     *docker.ContainerSession
	prepared    []repoWorktree
	// checkpoint is the commit each prepared repository was captured at, in
	// the order of prepared.
	checkpoint []string
	// branches are the temporary branches holding the checkpoints.
	branches []string
}

// parentRecord is what a resumed parent needs of its widening: the units it
// grew by and the steps whose copy-back was applied. It is one record so the
// marker and the widened set are written together. Like stepRecord it lives in
// ports.StepSeedStore, not the KV store, which a container could write.
type parentRecord struct {
	Widened    map[string][]string // repository name -> units added
	CopiedBack []string            // keys of the steps whose copy-back was applied
}

func parentRecordKey(containerID string) string { return "parent:" + containerID }

var checkpointSeq atomic.Int64

// parentOf finds the container of the workflow a step with `repos` runs in.
func (d *DaemonExecutor) parentOf(ctx context.Context, parentWF *domain.Workflow) (*containerParent, error) {
	if d.pool == nil {
		return nil, fmt.Errorf("no container pool")
	}
	containerID := d.containerIDFor(ctx, parentWF)
	slot := d.workspaceSlot(containerID)
	p := &containerParent{containerID: containerID, slot: slot, prepared: d.worktreesFor(slot)}
	if len(p.prepared) > 0 {
		p.session = d.pool.GetSession(d.extractionKey(ctx, parentWF))
	}
	if p.session == nil {
		return nil, fmt.Errorf("the workflow has no container yet: a workflow step with repos in a container workflow needs an earlier step to have started it")
	}
	if err := d.loadParentRecord(ctx, p); err != nil {
		return nil, err
	}
	p.prepared = d.worktreesFor(slot)
	return p, nil
}

// checkpoint captures the parent container's work as one unpublished commit
// per repository, on a temporary branch cut at the parent's base: the copy-out,
// incidental restore and landing check of a final extraction. The parent is
// idle while the step runs, so the capture is consistent. A change outside the
// parent's landable set fails it, naming the paths. discard deletes the
// branches.
func (d *DaemonExecutor) checkpoint(ctx context.Context, p *containerParent, tag string) error {
	authorName, authorEmail := resolveGitIdentity(d.projectDir)
	for _, w := range p.prepared {
		if err := checkSeededBase(p.session, w.Repo, w.BaseSHA); err != nil {
			return err
		}
		branch := fmt.Sprintf("cloche/%s-%s-ckpt-%d", d.attemptID, p.containerID, checkpointSeq.Add(1))
		if _, err := prepareExtractWorktreeFn(ctx, docker.PrepareOptions{ProjectDir: w.Repo.Path, BaseSHA: w.BaseSHA, Branch: branch}); err != nil {
			return fmt.Errorf("preparing the checkpoint of repo %q: %w", w.Repo.Name, err)
		}
		p.branches = append(p.branches, branch)
		res, err := d.extractResults(ctx, docker.ExtractOptions{
			ContainerID:      p.session.ContainerID,
			RepoDir:          w.Repo.Path,
			ScopedDir:        scopedRepoDir(d.projectDir, "checkpoint-"+tag, w.Repo.Name),
			Branch:           branch,
			BaseSHA:          w.BaseSHA,
			RunID:            tag,
			WorkflowName:     "checkpoint",
			Result:           "checkpoint",
			ContainerSubPath: w.Repo.SubPath,
			LandablePaths:    w.LandablePaths,
			AuthorName:       authorName,
			AuthorEmail:      authorEmail,
		})
		if err != nil {
			return fmt.Errorf("checkpointing the container's work in repo %q: %w", w.Repo.Name, err)
		}
		p.checkpoint = append(p.checkpoint, res.CommitSHA)
	}
	return nil
}

// discard deletes the checkpoint branches.
func (p *containerParent) discard(ctx context.Context) {
	for i, branch := range p.branches {
		w := p.prepared[min(i, len(p.prepared)-1)]
		cmd := exec.CommandContext(ctx, "git", "-C", w.Repo.Path, "update-ref", "-d", "refs/heads/"+branch)
		if out, err := cmd.CombinedOutput(); err != nil {
			log.Printf("daemon executor: deleting checkpoint branch %s in %s: %s: %v", branch, w.Repo.Path, strings.TrimSpace(string(out)), err)
		}
	}
	p.branches = nil
}

// holdsSeed reports whether every commit of a recorded seed still exists in the
// parent's repositories (a checkpoint branch is deleted when its step ends, so
// only a crashed step leaves one to resume from).
func (p *containerParent) holdsSeed(root RepoSeed, children []ChildRepoSeed) bool {
	for _, w := range p.prepared {
		sha := root.SHA
		if w.Repo.SubPath != "" {
			sha = ""
			for _, c := range children {
				if c.Name == w.Repo.Name {
					sha = c.Seed.SHA
				}
			}
		}
		if sha != "" && gitRev(context.Background(), w.Repo.Path, sha+"^{commit}") == "" {
			return false
		}
	}
	return true
}

// seedFromCheckpoint is base with each repository the parent extracts, and the
// child selects, moved to the parent's checkpoint of it.
func seedFromCheckpoint(base stepSeed, sel *config.RepoSelection, p *containerParent) stepSeed {
	seed := stepSeed{root: base.root, children: slices.Clone(base.children)}
	selected := map[string]bool{}
	for _, r := range sel.Seeded() {
		selected[r.Name] = true
	}
	for i, w := range p.prepared {
		if i >= len(p.checkpoint) || !selected[w.Repo.Name] {
			continue
		}
		if w.Repo.SubPath == "" {
			seed.root.SHA = p.checkpoint[i]
			continue
		}
		for j := range seed.children {
			if seed.children[j].Name == w.Repo.Name {
				seed.children[j].Seed.SHA = p.checkpoint[i]
			}
		}
	}
	return seed
}

// diffPaths is what the commit result changed since base, as repo-relative
// paths: the files that exist in result, and the ones it deleted.
func diffPaths(ctx context.Context, repoDir, base, result string) (present, deleted []string, err error) {
	out, err := exec.CommandContext(ctx, "git", "-C", repoDir, "diff", "--name-status", "-z", "--no-renames", base, result).Output()
	if err != nil {
		return nil, nil, fmt.Errorf("diffing the step's result in %s: %w", repoDir, err)
	}
	fields := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		if strings.HasPrefix(fields[i], "D") {
			deleted = append(deleted, fields[i+1])
		} else {
			present = append(present, fields[i+1])
		}
	}
	return present, deleted, nil
}

// copyBack applies the child's diff, "checkpoint -> result", to the parent
// container: changed and added files come from the host-side result commit,
// never from the child's raw tree, and deleted files are removed. A path
// outside the parent's set widens the parent by its whole unit first. The
// widened set is recorded per repository as each widening succeeds; the marker for key once all apply.
func (d *DaemonExecutor) copyBack(ctx context.Context, p *containerParent, key string, child []repoWorktree) error {
	cfg, err := config.Load(d.projectDir)
	if err != nil {
		return fmt.Errorf("loading config to widen the parent: %w", err)
	}
	// First pass, free of side effects: work out every repository's diff and
	// reject a change the parent cannot carry, so a failure copies nothing.
	type plan struct {
		c                repoWorktree
		w                *repoWorktree
		result           string
		present, deleted []string
	}
	var plans []plan
	for _, c := range child {
		var w *repoWorktree
		for i := range p.prepared {
			if p.prepared[i].Repo.Name == c.Repo.Name && p.prepared[i].Repo.SubPath == c.Repo.SubPath {
				w = &p.prepared[i]
			}
		}
		result := gitRev(ctx, c.Repo.Path, "refs/heads/"+c.Worktree.Branch+"^{commit}")
		if result == "" || result == c.BaseSHA {
			continue
		}
		present, deleted, err := diffPaths(ctx, c.Repo.Path, c.BaseSHA, result)
		if err != nil {
			return err
		}
		if w == nil {
			if len(present)+len(deleted) == 0 {
				continue
			}
			// The parent does not extract this repo: copying back would
			// drop the work when the step branch is deleted.
			return fmt.Errorf("the step changed repository %q, which the parent container does not extract: its changes cannot be carried back", c.Repo.Name)
		}
		plans = append(plans, plan{c, w, result, present, deleted})
	}
	t := d.transportFor(p.session.ContainerID)
	for _, pl := range plans {
		c, w, result, present, deleted := pl.c, pl.w, pl.result, pl.present, pl.deleted
		units := cfg.WideningUnits(w.Repo.Name, w.LandablePaths, slices.Concat(present, deleted))
		inUnit := func(f string) bool { return config.InPathSet(units, f) && len(units) > 0 }
		if len(units) > 0 {
			err := docker.WidenWorkspace(ctx, t, docker.WidenOptions{
				RepoDir: w.Repo.Path, Sub: w.Repo.SubPath, BaseSHA: w.BaseSHA, Result: result,
				Units: units, Deleted: slices.DeleteFunc(slices.Clone(deleted), func(f string) bool { return !inUnit(f) }),
			})
			if err != nil {
				return fmt.Errorf("widening the parent container for %s: %w", strings.Join(units, ", "), err)
			}
			// Recorded now: the container holds the units whatever fails later.
			if err := d.recordWidening(ctx, p, w.Repo.Name, units); err != nil {
				return err
			}
		}
		rest := slices.DeleteFunc(slices.Clone(present), inUnit)
		if err := docker.CopyIn(ctx, t, c.Repo.Path, w.Repo.SubPath, result, rest); err != nil {
			return fmt.Errorf("copying the step's fixes into the parent container: %w", err)
		}
		if err := docker.RemoveFrom(ctx, t, w.Repo.SubPath, slices.DeleteFunc(slices.Clone(deleted), inUnit)); err != nil {
			return fmt.Errorf("copying the step's fixes into the parent container: %w", err)
		}
	}
	return d.saveParentRecord(ctx, p.containerID, func(rec *parentRecord) {
		if !slices.Contains(rec.CopiedBack, key) {
			rec.CopiedBack = append(rec.CopiedBack, key)
		}
	})
}

// recordWidening grows the landable set by the units one repository's
// widening added and stores them in the parent's record.
func (d *DaemonExecutor) recordWidening(ctx context.Context, p *containerParent, repo string, units []string) error {
	d.growParent(p.slot, config.PathSet{repo: units})
	return d.saveParentRecord(ctx, p.containerID, func(rec *parentRecord) {
		if rec.Widened == nil {
			rec.Widened = map[string][]string{}
		}
		for _, u := range units {
			if !slices.Contains(rec.Widened[repo], u) {
				rec.Widened[repo] = append(rec.Widened[repo], u)
			}
		}
	})
}

// growParent adds the units to the landable set of the parent's repositories
// and to the widened sets later steps are told about. The slice is replaced,
// not edited: extraction may be reading it.
func (d *DaemonExecutor) growParent(slot string, add config.PathSet) {
	if len(add) == 0 {
		return
	}
	d.mapMu.Lock()
	defer d.mapMu.Unlock()
	if d.widened == nil {
		d.widened = map[string]config.PathSet{}
	}
	if d.widened[slot] == nil {
		d.widened[slot] = config.PathSet{}
	}
	prepared := slices.Clone(d.worktrees[slot])
	for i := range prepared {
		units := add[prepared[i].Repo.Name]
		if len(units) == 0 || len(prepared[i].LandablePaths) == 0 {
			continue
		}
		prepared[i].LandablePaths = slices.Concat(prepared[i].LandablePaths, units)
	}
	for name, units := range add {
		for _, u := range units {
			if !slices.Contains(d.widened[slot][name], u) {
				d.widened[slot][name] = append(d.widened[slot][name], u)
			}
		}
	}
	d.worktrees[slot] = prepared
}

// widenedSelection is sel with the units its container workflow's parent was
// widened by, for the environment of the steps that run afterwards.
func (d *DaemonExecutor) widenedSelection(containerID string, sel *config.RepoSelection) *config.RepoSelection {
	d.mapMu.Lock()
	add := d.widened[d.workspaceSlot(containerID)]
	d.mapMu.Unlock()
	if len(add) == 0 {
		return sel
	}
	return sel.Widened(add)
}

// transportFor reaches a container to widen it.
func (d *DaemonExecutor) transportFor(containerID string) docker.SeedTransport {
	if d.parentTransport != nil {
		return d.parentTransport(containerID)
	}
	return docker.NewExecTransport(containerID)
}

func (d *DaemonExecutor) readParentRecord(ctx context.Context, containerID string) (parentRecord, error) {
	var rec parentRecord
	store, ok := d.store.(ports.StepSeedStore)
	if !ok || d.kvRunID() == "" {
		return rec, nil
	}
	data, found, err := store.GetStepSeed(ctx, d.kvRunID(), parentRecordKey(containerID))
	if err == nil && found {
		err = json.Unmarshal(data, &rec)
	}
	if err != nil {
		return rec, fmt.Errorf("reading the parent's widening record: %w", err)
	}
	return rec, nil
}

// saveParentRecord applies mutate to the parent's record and stores it.
func (d *DaemonExecutor) saveParentRecord(ctx context.Context, containerID string, mutate func(*parentRecord)) error {
	store, ok := d.store.(ports.StepSeedStore)
	if !ok || d.kvRunID() == "" {
		return nil
	}
	rec, err := d.readParentRecord(ctx, containerID)
	if err != nil {
		return err
	}
	mutate(&rec)
	data, err := json.Marshal(rec)
	if err == nil {
		err = store.SaveStepSeed(ctx, d.kvRunID(), parentRecordKey(containerID), data)
	}
	if err != nil {
		return fmt.Errorf("recording the parent's widening: %w", err)
	}
	return nil
}

// loadParentRecord gives a resumed parent the widened set its run recorded,
// once, so its extraction checks against it.
func (d *DaemonExecutor) loadParentRecord(ctx context.Context, p *containerParent) error {
	d.mapMu.Lock()
	done := d.widenedLoaded[p.slot]
	d.mapMu.Unlock()
	if done {
		return nil
	}
	rec, err := d.readParentRecord(ctx, p.containerID)
	if err != nil {
		return err
	}
	d.restoreWidened(p.slot, rec)
	d.mapMu.Lock()
	if d.widenedLoaded == nil {
		d.widenedLoaded = map[string]bool{}
	}
	d.widenedLoaded[p.slot] = true
	d.mapMu.Unlock()
	return nil
}

func (d *DaemonExecutor) restoreWidened(slot string, rec parentRecord) {
	add := config.PathSet{}
	for name, units := range rec.Widened {
		add[name] = units
	}
	d.mapMu.Lock()
	have := d.widened[slot]
	d.mapMu.Unlock()
	for name, units := range add {
		add[name] = slices.DeleteFunc(slices.Clone(units), func(u string) bool { return slices.Contains(have[name], u) })
	}
	d.growParent(slot, add)
}

// copyBackApplied reports whether the record says key's copy-back was applied.
func (d *DaemonExecutor) copyBackApplied(ctx context.Context, containerID, key string) (bool, error) {
	rec, err := d.readParentRecord(ctx, containerID)
	return slices.Contains(rec.CopiedBack, key), err
}

// clearCopyBack forgets key's marker: a fresh dispatch of the step has not
// applied its copy-back yet.
func (d *DaemonExecutor) clearCopyBack(ctx context.Context, containerID, key string) error {
	rec, err := d.readParentRecord(ctx, containerID)
	if err != nil || !slices.Contains(rec.CopiedBack, key) {
		return err
	}
	return d.saveParentRecord(ctx, containerID, func(r *parentRecord) {
		r.CopiedBack = slices.DeleteFunc(r.CopiedBack, func(k string) bool { return k == key })
	})
}

// discardStepResult deletes the child's result branches and forgets them: the
// child's work reaches the parent through copyBack, not through a branch.
func (d *DaemonExecutor) discardStepResult(ctx context.Context, slot string) {
	rollbackBranches(ctx, d.worktreesFor(slot))
	d.mapMu.Lock()
	delete(d.worktrees, slot)
	d.mapMu.Unlock()
}

// checkpointTag names one dispatch's checkpoint.
func checkpointTag(step string) string {
	return path.Base(step) + "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
}

// finishInParent ends a successful step with `repos` in a container workflow:
// its fixes are copied into the parent unless a resumed run already did, and
// the step's record is closed so a later dispatch seeds anew.
func (d *DaemonExecutor) finishInParent(ctx context.Context, scope *stepScope, slot string) error {
	p := scope.parent
	applied := false
	if scope.resumed {
		var err error
		if applied, err = d.copyBackApplied(ctx, p.containerID, scope.recordKey); err != nil {
			return err
		}
	}
	if !applied {
		if err := d.copyBack(ctx, p, scope.recordKey, d.worktreesFor(slot)); err != nil {
			return err
		}
	}
	rec := scope.record
	rec.Done = true
	return d.saveStepRecord(ctx, scope.recordKey, rec)
}

// widenedSubsetPaths is CLOCHE_SUBSET_PATHS as a step of containerID should see
// it once its parent was widened; "" when it was not.
func (d *DaemonExecutor) widenedSubsetPaths(containerID string, sel *config.RepoSelection) string {
	wide := d.widenedSelection(containerID, sel)
	if wide == sel {
		return ""
	}
	return strings.Join(wide.SubsetPaths(), ",")
}
