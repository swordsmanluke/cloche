package docker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// PrepareOptions controls PrepareExtractWorktree.
type PrepareOptions struct {
	ProjectDir string
	BaseSHA    string
	TargetDir  string
	Branch     string
}

// ExtractWorktree is the result of a successful PrepareExtractWorktree call.
// Callers pass it (by its fields) into ExtractResults to run the extraction
// into the prepared worktree, and are responsible for its eventual teardown.
type ExtractWorktree struct {
	Dir    string
	Branch string
}

// ExtractOptions controls ExtractResults.
//
// In git mode (NoGit = false), WorktreeDir must point at a worktree that was
// previously prepared by PrepareExtractWorktree (or any equivalent worktree
// checked out at BaseSHA on the Branch). Branch is used only for attribution
// in the commit message — the checkout state of the worktree is what controls
// which branch the commit lands on.
//
// In NoGit mode, the extraction is a plain docker cp into TargetDir and no
// git operations happen.
type ExtractOptions struct {
	ContainerID  string
	WorktreeDir  string
	Branch       string
	BaseSHA      string
	RunID        string
	WorkflowName string
	Result       string

	// ContainerSubPath, when non-empty, restricts extraction to a subdirectory
	// of the container's /workspace. Used by multi-repo projects to extract
	// each repository into its own worktree. Empty = extract the whole
	// /workspace (single-repo or legacy behavior).
	ContainerSubPath string

	// AuthorName / AuthorEmail configure the identity used for the extraction
	// commit. Empty strings fall back to the built-in "cloche <cloche@local>".
	AuthorName  string
	AuthorEmail string

	// ProjectDir is the host project root whose .clocheignore governed the
	// container copy. When set, tracked files that .clocheignore excluded from
	// the container are restored from BaseSHA rather than committed as
	// deletions (the agent never saw them, so their absence is not a decision).
	// Empty disables that restoration.
	ProjectDir string

	TargetDir string
	NoGit     bool
}

// containerWorkspacePath returns the absolute container path for a sub. Empty
// sub or "." resolves to /workspace.
func containerWorkspacePath(sub string) string {
	sub = strings.Trim(sub, "/")
	if sub == "" || sub == "." {
		return "/workspace"
	}
	return "/workspace/" + sub
}

const (
	defaultExtractAuthorName  = "cloche"
	defaultExtractAuthorEmail = "cloche@local"
)

// ExtractResult contains the outcome of a successful ExtractResults call.
type ExtractResult struct {
	TargetDir string
	Branch    string
	CommitSHA string
	// Refused lists container-written paths extraction dropped instead of
	// publishing: symlinks pointing outside the worktree (that were not
	// already in the base commit) and non-regular files (req-a308).
	Refused []string
}

// dockerCp is a package-private hook so tests can override docker cp with
// a local fixture copy without requiring a real Docker daemon.
var dockerCp = func(ctx context.Context, src, dst string) error {
	return exec.CommandContext(ctx, "docker", "cp", src, dst).Run()
}

// dockerExec is a package-private hook so tests can override docker exec
// invocations (used to read container git history without a host-side copy).
var dockerExec = func(ctx context.Context, containerID string, cmd ...string) ([]byte, error) {
	args := append([]string{"exec", containerID}, cmd...)
	return exec.CommandContext(ctx, "docker", args...).Output()
}

// checkTargetEmpty returns an error if dir exists and is non-empty.
func checkTargetEmpty(dir string) error {
	info, err := os.Stat(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat %q: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("target %q exists and is not a directory", dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("readdir %q: %w", dir, err)
	}
	if len(entries) > 0 {
		return fmt.Errorf("target %q is not empty", dir)
	}
	return nil
}

// checkBranchNotExists returns an error if branch already exists in the repo.
func checkBranchNotExists(ctx context.Context, projectDir, branch string) error {
	cmd := exec.CommandContext(ctx, "git", "show-ref", "--verify", "refs/heads/"+branch)
	cmd.Dir = projectDir
	if err := cmd.Run(); err == nil {
		return fmt.Errorf("branch %q already exists", branch)
	}
	return nil
}

// PrepareExtractWorktree creates a git worktree at opts.TargetDir checked out
// on a new branch opts.Branch, branched from opts.BaseSHA. The caller owns the
// lifecycle — teardown (git worktree remove + branch -D) is not performed here.
func PrepareExtractWorktree(ctx context.Context, opts PrepareOptions) (ExtractWorktree, error) {
	if opts.ProjectDir == "" {
		return ExtractWorktree{}, fmt.Errorf("ProjectDir is required")
	}
	if opts.BaseSHA == "" {
		return ExtractWorktree{}, fmt.Errorf("BaseSHA is required")
	}
	if opts.TargetDir == "" {
		return ExtractWorktree{}, fmt.Errorf("TargetDir is required")
	}
	if opts.Branch == "" {
		return ExtractWorktree{}, fmt.Errorf("Branch is required")
	}

	if err := checkTargetEmpty(opts.TargetDir); err != nil {
		return ExtractWorktree{}, err
	}
	if err := checkBranchNotExists(ctx, opts.ProjectDir, opts.Branch); err != nil {
		return ExtractWorktree{}, err
	}

	if err := os.MkdirAll(filepath.Dir(opts.TargetDir), 0755); err != nil {
		return ExtractWorktree{}, fmt.Errorf("creating worktree parent: %w", err)
	}

	addCmd := exec.CommandContext(ctx, "git", "worktree", "add", "-b", opts.Branch, opts.TargetDir, opts.BaseSHA)
	addCmd.Dir = opts.ProjectDir
	if out, err := addCmd.CombinedOutput(); err != nil {
		return ExtractWorktree{}, fmt.Errorf("git worktree add: %s: %w", out, err)
	}

	return ExtractWorktree{Dir: opts.TargetDir, Branch: opts.Branch}, nil
}

// ExtractResults copies the container workspace into a pre-existing worktree
// and commits it (git mode), or copies it into a plain target directory
// (NoGit mode).
func ExtractResults(ctx context.Context, opts ExtractOptions) (ExtractResult, error) {
	if opts.NoGit {
		return extractNoGit(ctx, opts)
	}
	return extractGit(ctx, opts)
}

func extractNoGit(ctx context.Context, opts ExtractOptions) (ExtractResult, error) {
	if opts.TargetDir == "" {
		return ExtractResult{}, fmt.Errorf("TargetDir is required when NoGit is true")
	}
	if err := checkTargetEmpty(opts.TargetDir); err != nil {
		return ExtractResult{}, err
	}
	if err := os.MkdirAll(opts.TargetDir, 0755); err != nil {
		return ExtractResult{}, fmt.Errorf("creating target dir: %w", err)
	}
	src := opts.ContainerID + ":" + containerWorkspacePath(opts.ContainerSubPath) + "/."
	if err := dockerCp(ctx, src, opts.TargetDir+"/"); err != nil {
		return ExtractResult{}, fmt.Errorf("docker cp from container: %w", err)
	}
	return ExtractResult{TargetDir: opts.TargetDir}, nil
}

func extractGit(ctx context.Context, opts ExtractOptions) (ExtractResult, error) {
	if opts.WorktreeDir == "" {
		return ExtractResult{}, fmt.Errorf("WorktreeDir is required in git mode")
	}
	if opts.BaseSHA == "" {
		return ExtractResult{}, fmt.Errorf("no base SHA recorded for run %s", opts.RunID)
	}

	gitPointerPath := filepath.Join(opts.WorktreeDir, ".git")
	gitPointer, err := os.ReadFile(gitPointerPath)
	if err != nil {
		return ExtractResult{}, fmt.Errorf("reading worktree .git pointer: %w", err)
	}

	containerCommits := containerCommitsFromDocker(ctx, opts.ContainerID, opts.BaseSHA, opts.ContainerSubPath)

	entries, err := os.ReadDir(opts.WorktreeDir)
	if err != nil {
		return ExtractResult{}, fmt.Errorf("reading worktree dir: %w", err)
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(opts.WorktreeDir, e.Name())); err != nil {
			return ExtractResult{}, fmt.Errorf("wiping worktree entry %q: %w", e.Name(), err)
		}
	}

	cpSrc := opts.ContainerID + ":" + containerWorkspacePath(opts.ContainerSubPath) + "/."
	if err := dockerCp(ctx, cpSrc, opts.WorktreeDir+"/"); err != nil {
		return ExtractResult{}, fmt.Errorf("docker cp from container: %w", err)
	}

	// docker cp may have landed a .git (file or dir) from the container on top
	// of the worktree. Remove it and restore the worktree pointer.
	if err := os.RemoveAll(gitPointerPath); err != nil {
		return ExtractResult{}, fmt.Errorf("removing copied .git: %w", err)
	}
	if err := os.WriteFile(gitPointerPath, gitPointer, 0644); err != nil {
		return ExtractResult{}, fmt.Errorf("restoring worktree .git pointer: %w", err)
	}

	name := opts.AuthorName
	if name == "" {
		name = defaultExtractAuthorName
	}
	email := opts.AuthorEmail
	if email == "" {
		email = defaultExtractAuthorEmail
	}
	gitEnv := append(os.Environ(),
		"GIT_AUTHOR_NAME="+name, "GIT_AUTHOR_EMAIL="+email,
		"GIT_COMMITTER_NAME="+name, "GIT_COMMITTER_EMAIL="+email,
	)

	refused, err := refuseUnsafeEntries(ctx, opts.WorktreeDir, opts.BaseSHA)
	if err != nil {
		return ExtractResult{}, err
	}

	addFilesCmd := exec.CommandContext(ctx, "git", "add", "-A")
	addFilesCmd.Dir = opts.WorktreeDir
	addFilesCmd.Env = gitEnv
	if out, err := addFilesCmd.CombinedOutput(); err != nil {
		return ExtractResult{}, fmt.Errorf("git add: %s: %w", out, err)
	}

	if err := restoreUntouchedOverrides(ctx, opts, gitEnv); err != nil {
		return ExtractResult{}, err
	}

	if err := guardStagedDeletions(ctx, opts, gitEnv); err != nil {
		return ExtractResult{}, err
	}

	commitMsg := buildCommitMessage(ctx, opts.WorktreeDir, gitEnv, opts.RunID, opts.WorkflowName, opts.Result, containerCommits)
	commitCmd := exec.CommandContext(ctx, "git", "commit", "-F", "-", "--allow-empty")
	commitCmd.Dir = opts.WorktreeDir
	commitCmd.Env = gitEnv
	commitCmd.Stdin = strings.NewReader(commitMsg)
	if out, err := commitCmd.CombinedOutput(); err != nil {
		return ExtractResult{}, fmt.Errorf("git commit: %s: %w", out, err)
	}

	revCmd := exec.CommandContext(ctx, "git", "rev-parse", "HEAD")
	revCmd.Dir = opts.WorktreeDir
	revOut, err := revCmd.Output()
	if err != nil {
		return ExtractResult{}, fmt.Errorf("git rev-parse HEAD: %w", err)
	}
	commitSHA := strings.TrimSpace(string(revOut))

	return ExtractResult{
		TargetDir: opts.WorktreeDir,
		Branch:    opts.Branch,
		CommitSHA: commitSHA,
		Refused:   refused,
	}, nil
}

// refuseUnsafeEntries removes, from the freshly copied worktree, entries a
// container wrote that must not be published: named pipes, sockets and devices,
// and symlinks whose target is absolute or escapes the worktree (a link to a
// host file would publish a pointer at it). A symlink identical to one tracked
// at baseSHA is the project's own and stays. Returns the refused paths,
// slash-separated and relative to the worktree.
func refuseUnsafeEntries(ctx context.Context, worktree, baseSHA string) ([]string, error) {
	var refused []string
	err := filepath.WalkDir(worktree, func(p string, d os.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		rel, err := filepath.Rel(worktree, p)
		if err != nil || rel == "." {
			return err
		}
		if rel == ".git" { // a file in a linked worktree, a dir otherwise
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		mode := d.Type()
		switch {
		case mode.IsDir(), mode.IsRegular():
			return nil
		case mode&os.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			if symlinkStaysInside(rel, target) || symlinkTrackedAtBase(ctx, worktree, baseSHA, filepath.ToSlash(rel), target) {
				return nil
			}
		}
		if err := os.Remove(p); err != nil {
			return fmt.Errorf("removing refused entry %q: %w", rel, err)
		}
		log.Printf("extract: refused container-written %s %q (not a regular file or a contained symlink)", modeKind(mode), rel)
		refused = append(refused, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("scanning extracted worktree: %w", err)
	}
	return refused, nil
}

func modeKind(m os.FileMode) string {
	if m&os.ModeSymlink != 0 {
		return "symlink"
	}
	return "special file"
}

// symlinkStaysInside reports whether a relative link at rel resolves within
// the worktree.
func symlinkStaysInside(rel, target string) bool {
	if filepath.IsAbs(target) {
		return false
	}
	resolved := filepath.Join(filepath.Dir(rel), target)
	return resolved != ".." && !strings.HasPrefix(resolved, ".."+string(filepath.Separator))
}

// symlinkTrackedAtBase reports whether baseSHA already holds a symlink at rel
// with exactly this target.
func symlinkTrackedAtBase(ctx context.Context, worktree, baseSHA, rel, target string) bool {
	out, err := exec.CommandContext(ctx, "git", "-C", worktree, "ls-tree", "-z", baseSHA, "--", rel).Output()
	if err != nil {
		return false
	}
	fields := strings.Fields(string(out)) // mode type sha<TAB>path
	if len(fields) < 3 || fields[0] != "120000" {
		return false
	}
	blob, err := exec.CommandContext(ctx, "git", "-C", worktree, "cat-file", "blob", fields[2]).Output()
	return err == nil && string(blob) == target
}

// extractMaxDeletions is the threshold above which the extraction sanity gate
// kicks in for *unattributed* deletions. Combined with the deletions >
// additions*2 ratio check, this catches "container was incomplete" cases
// without flagging legitimate large refactors. Tuned for cloche projects where
// a typical run touches at most a few dozen files.
const extractMaxDeletions = 50

// guardStagedDeletions sorts the deletions `git add -A` staged in the worktree
// by how they came about, and lets through only the ones the agent actually
// decided on. Extraction stages "everything tracked at BaseSHA that is absent
// from the container tree" as a deletion, which conflates three cases:
//
//   - Deliberate: the agent deleted the file and git in the container knows
//     it (the deletion is committed or staged relative to BaseSHA). Landed
//     unconditionally — a refactor that removes a subsystem is still a
//     refactor at 500 files.
//   - Incidental: the file is tracked but .clocheignore kept it out of the
//     container. The agent never saw it, so its absence carries no intent.
//     Restored from BaseSHA so the extracted commit leaves it alone.
//   - Unattributed: absent from the container tree but never staged or
//     committed as deleted there. Either an agent `rm` without `git rm`, or a
//     container whose /workspace copy was incomplete (see bug cloche-9d59).
//     Committing the latter overwrites the branch with a wholesale "delete
//     most of the project" commit, poisoning subsequent runs that read from
//     it, so only this bucket is subject to the mass-delete heuristic.
//
// CLOCHE_EXTRACT_ALLOW_MASS_DELETE=1 bypasses the heuristic; ignored-file
// restoration still happens. A failure to read git state (host or container)
// degrades to the permissive side rather than blocking on a transient error.
func guardStagedDeletions(ctx context.Context, opts ExtractOptions, gitEnv []string) error {
	staged, err := stagedPaths(ctx, opts.WorktreeDir, gitEnv, "D")
	if err != nil || len(staged) == 0 {
		return nil
	}

	if opts.ProjectDir != "" {
		patterns, perr := parseClocheignore(opts.ProjectDir)
		if perr != nil {
			log.Printf("extract: parsing .clocheignore for deletion guard: %v", perr)
		}
		var ignored []string
		var kept []string
		for _, p := range staged {
			if excludedFromCopy(patterns, path.Join(strings.Trim(opts.ContainerSubPath, "/"), p)) {
				ignored = append(ignored, p)
			} else {
				kept = append(kept, p)
			}
		}
		if len(ignored) > 0 {
			if err := restoreFromBase(ctx, opts.WorktreeDir, gitEnv, opts.BaseSHA, ignored); err != nil {
				return fmt.Errorf("restoring %d .clocheignore'd tracked files: %w", len(ignored), err)
			}
			log.Printf("extract: run %s: restored %d tracked file(s) excluded from the container by .clocheignore (%s)",
				opts.RunID, len(ignored), samplePaths(ignored, 3))
			staged = kept
		}
	}

	if os.Getenv("CLOCHE_EXTRACT_ALLOW_MASS_DELETE") == "1" {
		// Operator opt-out for mass deletions the container's git can't vouch for.
		return nil
	}

	deliberate := containerRecordedDeletions(ctx, opts.ContainerID, opts.BaseSHA, opts.ContainerSubPath)
	var unattributed []string
	for _, p := range staged {
		if !deliberate[p] {
			unattributed = append(unattributed, p)
		}
	}
	if len(unattributed) <= extractMaxDeletions {
		return nil
	}
	adds, err := stagedPaths(ctx, opts.WorktreeDir, gitEnv, "A")
	if err != nil || len(unattributed) <= len(adds)*2 {
		return nil
	}
	return fmt.Errorf(
		"extraction would delete %d files the container's git never recorded as deleted (e.g. %s), with only %d additions; refusing to commit. "+
			"%d further deletion(s) are recorded in the container and would be kept. "+
			"This usually means the container's /workspace was incomplete — check the project copy. "+
			"If the agent removed these files without `git rm`, have it stage the deletion, or override with CLOCHE_EXTRACT_ALLOW_MASS_DELETE=1.",
		len(unattributed), samplePaths(unattributed, 3), len(adds), len(staged)-len(unattributed))
}

// stagedPaths lists the paths staged in the worktree with the given
// --diff-filter status. Renames are not collapsed, so a file the container
// moved shows up as D plus A here exactly as it does in the container's own
// diff against BaseSHA — the two views must agree for the intersection in
// guardStagedDeletions to be meaningful.
func stagedPaths(ctx context.Context, worktreeDir string, gitEnv []string, filter string) ([]string, error) {
	cmd := exec.CommandContext(ctx, "git", "diff", "--cached", "--no-renames", "--diff-filter="+filter, "--name-only", "-z")
	cmd.Dir = worktreeDir
	cmd.Env = gitEnv
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	return splitNUL(out), nil
}

// containerRecordedDeletions returns the set of paths (relative to the
// container repo root) whose deletion the container's git index records
// relative to baseSHA — i.e. committed by the agent, or staged and not yet
// committed. Working-tree-only absences are deliberately not included: an
// un-staged missing file looks identical whether the agent `rm`'d it or the
// project copy never delivered it. Returns an empty set on any error.
func containerRecordedDeletions(ctx context.Context, containerID, baseSHA, containerSubPath string) map[string]bool {
	out, err := dockerExec(ctx, containerID,
		"git", "-c", "safe.directory=*", "-C", containerWorkspacePath(containerSubPath),
		"diff", "--cached", "--no-renames", "--diff-filter=D", "--name-only", "-z", baseSHA)
	if err != nil {
		detail := ""
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			detail = ": " + strings.TrimSpace(string(exitErr.Stderr))
		}
		log.Printf("extract: reading recorded deletions from container %s (%s): %v%s",
			containerID, containerWorkspacePath(containerSubPath), err, detail)
		return nil
	}
	set := make(map[string]bool)
	for _, p := range splitNUL(out) {
		set[p] = true
	}
	return set
}

// restoreUntouchedOverrides undoes, in the staged worktree, every file that
// .cloche/overrides/ wrote into the container and the agent left as written.
// Overrides shape the container's environment; they are not part of the
// run's result. A file that existed at BaseSHA is restored from it; one the
// override created is removed. Files the agent edited afterwards are kept.
// A container without a manifest (started by an older cloche) is extracted
// as before, overrides included.
func restoreUntouchedOverrides(ctx context.Context, opts ExtractOptions, gitEnv []string) error {
	m, found, err := readOverridesManifest(ctx, opts.ContainerID)
	if err != nil {
		return err
	}
	if !found {
		log.Printf("extract: run %s: container has no overrides manifest; override files are extracted as-is", opts.RunID)
		return nil
	}
	paths, err := untouchedOverrides(m, opts.WorktreeDir, opts.ContainerSubPath)
	if err != nil {
		return fmt.Errorf("checking override files: %w", err)
	}
	if len(paths) == 0 {
		return nil
	}
	sort.Strings(paths)

	literalEnv := append(append([]string{}, gitEnv...), "GIT_LITERAL_PATHSPECS=1")
	atBase, err := pathsAtCommit(ctx, opts.WorktreeDir, literalEnv, opts.BaseSHA, paths)
	if err != nil {
		return fmt.Errorf("listing override files at base: %w", err)
	}
	var restore, remove []string
	for _, p := range paths {
		if atBase[p] {
			restore = append(restore, p)
		} else {
			remove = append(remove, p)
		}
	}
	if len(restore) > 0 {
		if err := restoreFromBase(ctx, opts.WorktreeDir, literalEnv, opts.BaseSHA, restore); err != nil {
			return fmt.Errorf("restoring %d override file(s): %w", len(restore), err)
		}
	}
	if len(remove) > 0 {
		cmd := exec.CommandContext(ctx, "git", "rm", "--cached", "-q", "-f", "--ignore-unmatch",
			"--pathspec-from-file=-", "--pathspec-file-nul")
		cmd.Dir = opts.WorktreeDir
		cmd.Env = literalEnv
		cmd.Stdin = strings.NewReader(strings.Join(remove, "\x00"))
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("unstaging override files: %s: %w", out, err)
		}
		for _, p := range remove {
			if err := os.Remove(filepath.Join(opts.WorktreeDir, filepath.FromSlash(p))); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("removing override file %s: %w", p, err)
			}
		}
	}
	log.Printf("extract: run %s: left %d override file(s) out of the result (%d restored, %d removed: %s)",
		opts.RunID, len(paths), len(restore), len(remove), samplePaths(paths, 3))
	return nil
}

// pathsAtCommit reports which of paths are files in commit sha.
func pathsAtCommit(ctx context.Context, worktreeDir string, gitEnv []string, sha string, paths []string) (map[string]bool, error) {
	args := append([]string{"ls-tree", "-r", "-z", "--name-only", sha, "--"}, paths...)
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = worktreeDir
	cmd.Env = gitEnv
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	set := make(map[string]bool)
	for _, p := range splitNUL(out) {
		set[p] = true
	}
	return set, nil
}

// restoreFromBase checks the given paths out of baseSHA into the worktree,
// which also re-stages them so the pending commit no longer deletes them.
func restoreFromBase(ctx context.Context, worktreeDir string, gitEnv []string, baseSHA string, paths []string) error {
	cmd := exec.CommandContext(ctx, "git", "checkout", baseSHA, "--pathspec-from-file=-", "--pathspec-file-nul")
	cmd.Dir = worktreeDir
	cmd.Env = gitEnv
	cmd.Stdin = strings.NewReader(strings.Join(paths, "\x00"))
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git checkout: %s: %w", out, err)
	}
	return nil
}

// splitNUL splits -z style git output into its non-empty entries.
func splitNUL(out []byte) []string {
	var paths []string
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths
}

// samplePaths renders up to n paths for an error or log line, with an
// ellipsis count for the rest.
func samplePaths(paths []string, n int) string {
	if len(paths) <= n {
		return strings.Join(paths, ", ")
	}
	return strings.Join(paths[:n], ", ") + fmt.Sprintf(", … %d more", len(paths)-n)
}

// buildCommitMessage generates a squash-style commit message. The title
// prefers the agent's most recent commit subject — that line was written by
// the in-container agent and typically describes what the run actually
// produced ("Add BDD test plan for…", "Wire repository store into project
// loader") rather than the bookkeeping prefix. Falls back to a generic
// "cloche run X: Y" framing when no agent commits are present.
//
// The body always carries the file-change summary plus the full list of
// agent commit messages (like `git merge --squash` would), so reviewers can
// still see every step's wording.
func buildCommitMessage(ctx context.Context, worktreeDir string, gitEnv []string, runID, workflowName, result string, containerCommits string) string {
	bookkeeping := fmt.Sprintf("cloche run %s: %s (%s)", runID, workflowName, result)
	title := firstAgentCommitSubject(containerCommits)
	if title == "" {
		title = bookkeeping
	}

	statCmd := exec.CommandContext(ctx, "git", "diff", "--cached", "--stat", "--stat-width=72")
	statCmd.Dir = worktreeDir
	statCmd.Env = gitEnv
	statOut, _ := statCmd.Output()
	statSummary := extractStatSummary(string(statOut))

	var body strings.Builder
	// Always include the bookkeeping line so the extracted commit still
	// identifies which run produced it, even when the title is taken from
	// the agent's commit.
	if title != bookkeeping {
		body.WriteString(bookkeeping)
		body.WriteString("\n\n")
	}
	if statSummary != "" {
		body.WriteString(statSummary)
		body.WriteString("\n\n")
	}

	if containerCommits != "" {
		body.WriteString("Squashed commits:\n\n")
		body.WriteString(containerCommits)
	} else {
		nsCmd := exec.CommandContext(ctx, "git", "diff", "--cached", "--name-status")
		nsCmd.Dir = worktreeDir
		nsCmd.Env = gitEnv
		nsOut, err := nsCmd.Output()
		if err == nil && len(bytes.TrimSpace(nsOut)) > 0 {
			added, modified, deleted, renamed := classifyChanges(string(nsOut))
			writeChangeSection(&body, "Added", added)
			writeChangeSection(&body, "Modified", modified)
			writeChangeSection(&body, "Deleted", deleted)
			writeChangeSection(&body, "Renamed", renamed)
		}
	}

	if body.Len() == 0 {
		return title
	}

	return title + "\n\n" + strings.TrimRight(body.String(), "\n")
}

// firstAgentCommitSubject returns the subject line of the most recent
// non-bookkeeping commit in `containerCommits` (the squashed-list string
// `containerCommitsFromDocker` produces). Bookkeeping subjects — `cloche run
// …` and `Version X.Y.Z` lines that ride along from prior workflow auto-
// commits — are skipped so the chosen subject describes the actual work the
// agent did. Returns "" if no qualifying subject exists.
func firstAgentCommitSubject(containerCommits string) string {
	if containerCommits == "" {
		return ""
	}
	var lastAgentSubject string
	for _, raw := range strings.Split(containerCommits, "\n") {
		line := strings.TrimRight(raw, " ")
		// Only consider subject lines (those that start with "  * ").
		const prefix = "  * "
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		subj := strings.TrimSpace(line[len(prefix):])
		if subj == "" {
			continue
		}
		if strings.HasPrefix(subj, "cloche run ") || strings.HasPrefix(subj, "Version ") {
			continue
		}
		lastAgentSubject = subj
	}
	return lastAgentSubject
}

// containerCommitsFromDocker reads commit messages from the container's git
// history since baseSHA, using `docker exec git log`. Returns a formatted
// string with each commit's message, suitable for inclusion in a squash
// commit. Returns "" if no commits were made or on error.
//
// containerSubPath, when non-empty, scopes the log to a subdirectory of
// /workspace (used for multi-repo projects where each repo has its own git
// history under /workspace/<sub>).
func containerCommitsFromDocker(ctx context.Context, containerID, baseSHA, containerSubPath string) string {
	// docker exec runs as the container's configured user — root, since the
	// entry wrapper starts as root and only gosu's to "agent" for the
	// workflow — while the wrapper has chown'd /workspace to agent. git
	// (>= 2.35.2) refuses to read a repo owned by another user ("detected
	// dubious ownership"), which silently discarded every agent commit
	// message and left the extracted commit titled with the bookkeeping
	// "cloche run …" line. safe.directory=* lifts that check for this one
	// read-only command.
	out, err := dockerExec(ctx, containerID,
		"git", "-c", "safe.directory=*", "-C", containerWorkspacePath(containerSubPath),
		"log", "--reverse", "--format=%B%x00", baseSHA+"..HEAD")
	if err != nil {
		detail := ""
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			detail = ": " + strings.TrimSpace(string(exitErr.Stderr))
		}
		log.Printf("extract: reading agent commits from container %s (%s): %v%s",
			containerID, containerWorkspacePath(containerSubPath), err, detail)
		return ""
	}
	if len(bytes.TrimSpace(out)) == 0 {
		return ""
	}

	raw := strings.TrimSpace(string(out))
	commits := strings.Split(raw, "\x00")

	var result strings.Builder
	for _, msg := range commits {
		msg = strings.TrimSpace(msg)
		if msg == "" {
			continue
		}
		lines := strings.Split(msg, "\n")
		for i, line := range lines {
			if i == 0 {
				result.WriteString("  * ")
			} else {
				result.WriteString("    ")
			}
			result.WriteString(line)
			result.WriteString("\n")
		}
		result.WriteString("\n")
	}

	return strings.TrimRight(result.String(), "\n")
}

// classifyChanges parses git diff --name-status output into categorized file lists.
func classifyChanges(nameStatus string) (added, modified, deleted, renamed []string) {
	for _, line := range strings.Split(strings.TrimSpace(nameStatus), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		status := fields[0]
		switch {
		case status == "A":
			added = append(added, fields[1])
		case status == "M":
			modified = append(modified, fields[1])
		case status == "D":
			deleted = append(deleted, fields[1])
		case strings.HasPrefix(status, "R"):
			if len(fields) >= 3 {
				renamed = append(renamed, fields[1]+" -> "+fields[2])
			}
		}
	}
	return
}

// extractStatSummary returns the last line of git diff --stat output, which
// contains the summary (e.g. "3 files changed, 10 insertions(+), 2 deletions(-)").
func extractStatSummary(stat string) string {
	lines := strings.Split(strings.TrimSpace(stat), "\n")
	if len(lines) == 0 {
		return ""
	}
	last := strings.TrimSpace(lines[len(lines)-1])
	if strings.Contains(last, "changed") {
		return last
	}
	return ""
}

// writeChangeSection writes a labeled list of files to the builder if the list is non-empty.
func writeChangeSection(b *strings.Builder, label string, files []string) {
	if len(files) == 0 {
		return
	}
	b.WriteString(label)
	b.WriteString(":\n")
	for _, f := range files {
		b.WriteString("  ")
		b.WriteString(f)
		b.WriteString("\n")
	}
}
