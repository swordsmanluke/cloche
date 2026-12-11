package docker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"
)

// PrepareOptions controls PrepareExtractBranch.
type PrepareOptions struct {
	ProjectDir string
	BaseSHA    string
	Branch     string
}

// ExtractWorktree is the result of a successful PrepareExtractBranch call: the
// ref-only result branch extraction will move. The daemon creates no worktree.
type ExtractWorktree struct {
	Branch string
}

// ExtractOptions controls ExtractResults.
//
// In git mode (NoGit = false), RepoDir is the live host repository and Branch a
// branch in it created by PrepareExtractBranch; the container's result is
// fetched, validated, re-authored and published onto that branch. In NoGit
// mode, the extraction is a plain docker cp into TargetDir and no git
// operations happen.
type ExtractOptions struct {
	ContainerID  string
	Branch       string
	BaseSHA      string
	RunID        string
	WorkflowName string
	Result       string

	// ContainerSubPath, when non-empty, restricts extraction to a subdirectory
	// of the container's /workspace. Used by multi-repo projects to extract
	// each repository onto its own branch. Empty = extract the whole
	// /workspace (single-repo or legacy behavior).
	ContainerSubPath string

	// LandablePaths, when non-empty, limits what the result may change to these
	// repo-relative files and directories: a subset run's selected component
	// paths, their depends_on components' paths and the repository's shared
	// paths. Any other added, modified or deleted path fails extraction with an
	// *OutsideLandableError and nothing is published. Empty = no limit. Git
	// mode only.
	LandablePaths []string

	// AuthorName / AuthorEmail configure the identity used for the extraction
	// commit. Empty strings fall back to the built-in "cloche <cloche@local>".
	AuthorName  string
	AuthorEmail string

	TargetDir string
	NoGit     bool

	// RepoDir is the live host repository the result branch belongs to (git mode).
	RepoDir string
	// ScopedDir is the per-run bare repository the container's result is fetched
	// into. Defaulted to a directory under the OS temp dir.
	ScopedDir string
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
	// Timings lists the extraction's phases in order, for the daemon log.
	Timings []PhaseTiming
	// Refused lists container-written paths extraction dropped instead of
	// publishing: symlinks pointing outside the tree and submodule entries
	// (that were not already in the base commit) (req-a308).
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

// ExtractResults copies the container workspace into a pre-existing worktree
// and commits it (git mode), or copies it into a plain target directory
// (NoGit mode).
func ExtractResults(ctx context.Context, opts ExtractOptions) (ExtractResult, error) {
	if opts.NoGit {
		return extractNoGit(ctx, opts)
	}
	if opts.RepoDir == "" {
		return ExtractResult{}, fmt.Errorf("RepoDir is required in git mode")
	}
	if opts.BaseSHA == "" {
		return ExtractResult{}, fmt.Errorf("no base SHA recorded for run %s", opts.RunID)
	}
	return extractFetch(ctx, opts)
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
	return buildCommitMessageFor(ctx, worktreeDir, gitEnv, []string{"diff", "--cached"}, runID, workflowName, result, containerCommits)
}

// buildCommitMessageFor is buildCommitMessage with the diff the summary
// describes given as the leading git arguments: `diff --cached` for a staged
// worktree, `diff <base> <tree>` for the fetch path, which has no index.
func buildCommitMessageFor(ctx context.Context, worktreeDir string, gitEnv []string, diffArgs []string, runID, workflowName, result string, containerCommits string) string {
	bookkeeping := fmt.Sprintf("cloche run %s: %s (%s)", runID, workflowName, result)
	title := firstAgentCommitSubject(containerCommits)
	if title == "" {
		title = bookkeeping
	}

	statCmd := exec.CommandContext(ctx, "git", append(append([]string{}, diffArgs...), "--stat", "--stat-width=72")...)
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
		nsCmd := exec.CommandContext(ctx, "git", append(append([]string{}, diffArgs...), "--name-status")...)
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
