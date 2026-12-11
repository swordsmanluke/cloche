package host

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// BaseBranchLabelPrefix starts the tracker label ("base:<branch>") that sets a
// task's base branch.
const BaseBranchLabelPrefix = "base:"

// BaseBranchFromLabels returns the branch named by the task's base: label, or
// "" when it has none. More than one distinct base: label, or a name git would
// not accept for a branch, is an error.
func BaseBranchFromLabels(labels []string) (string, error) {
	var found []string
	for _, label := range labels {
		if strings.HasPrefix(label, BaseBranchLabelPrefix) {
			found = append(found, label)
		}
	}
	if len(found) == 0 {
		return "", nil
	}
	if len(found) > 1 {
		return "", fmt.Errorf("task has more than one %s label (%s); keep only one", BaseBranchLabelPrefix, strings.Join(found, ", "))
	}
	branch := strings.TrimPrefix(found[0], BaseBranchLabelPrefix)
	if err := ValidateBaseBranchName(branch); err != nil {
		return "", fmt.Errorf("label %q: %w", found[0], err)
	}
	return branch, nil
}

// ValidateBaseBranchName rejects a name git would not accept for a branch.
func ValidateBaseBranchName(branch string) error {
	// check-ref-format accepts refs/heads/-x and refs/heads/HEAD, which
	// `git branch` refuses.
	if strings.HasPrefix(branch, "-") || branch == "HEAD" ||
		exec.Command("git", "check-ref-format", "refs/heads/"+branch).Run() != nil {
		return fmt.Errorf("%q is not a valid git branch name", branch)
	}
	return nil
}

// ResolveBaseBranch returns a task's base branch from its list-tasks
// base_branch field and its labels, or "" when neither sets one. An empty
// field defers to the label. Bad labels (see BaseBranchFromLabels) are an error
// even when the field is set, as are a field and a label that disagree.
func ResolveBaseBranch(field string, labels []string) (string, error) {
	labelled, err := BaseBranchFromLabels(labels)
	if err != nil || field == "" {
		return labelled, err
	}
	if labelled != "" && labelled != field {
		return "", fmt.Errorf("task's base_branch field %q and label %q name different branches; make them agree or drop one", field, BaseBranchLabelPrefix+labelled)
	}
	if err := ValidateBaseBranchName(field); err != nil {
		return "", fmt.Errorf("base_branch field: %w", err)
	}
	return field, nil
}

// BaseCommit is the commit a base branch names in one repository.
type BaseCommit struct {
	Repo config.ResolvedRepo
	SHA  string
}

// CheckBaseBranch reports whether ResolveBaseCommits can resolve branch.
func CheckBaseBranch(projectDir, branch string, repos []string) error {
	_, err := ResolveBaseCommits(projectDir, branch, repos)
	return err
}

// DefaultBaseCommit returns the commit of the local default branch
// (domain.DefaultBaseBranch) in the repository at dir, or "" when it has none;
// work with no base branch then uses the checked-out HEAD there.
// origin/<default> alone does not count.
func DefaultBaseCommit(dir string) (string, error) {
	sha, err := refCommit(dir, "refs/heads/"+domain.DefaultBaseBranch)
	if err != nil {
		return "", fmt.Errorf("checking for a local %s branch in %s: %w", domain.DefaultBaseBranch, dir, err)
	}
	return sha, nil
}

// ResolveBaseCommits returns the commit branch names in every repository the
// task selects and every depends_on repository copied with them
// (CLOCHE-A328): repos by name, all configured [[repositories]] when empty, or
// the project directory when none are configured. In each, the local branch
// wins over origin/<branch>; nothing is fetched. A repository with neither is
// an error.
func ResolveBaseCommits(projectDir, branch string, repos []string) ([]BaseCommit, error) {
	cfg, err := config.Load(projectDir)
	if err != nil {
		return nil, fmt.Errorf("checking base branch %q: loading config: %w", branch, err)
	}
	selection, err := cfg.SelectRepositories(projectDir, repos)
	if err != nil {
		return nil, fmt.Errorf("checking base branch %q: %w", branch, err)
	}
	commits := make([]BaseCommit, 0, len(selection.Copy))
	for _, repo := range selection.Seeded() {
		where := fmt.Sprintf("the project directory %s", repo.Path)
		if repo.Name != "" {
			where = fmt.Sprintf("repository %q (%s)", repo.Name, repo.Path)
		}
		// Without its own .git, git would answer from the enclosing repository.
		if repo.SubPath != "" {
			if _, err := os.Stat(filepath.Join(repo.Path, ".git")); err != nil {
				return nil, fmt.Errorf("base branch %q cannot be checked: %s is not a git checkout", branch, where)
			}
		}
		sha, err := refCommit(repo.Path, "refs/heads/"+branch)
		if err == nil && sha == "" {
			sha, err = refCommit(repo.Path, "refs/remotes/origin/"+branch)
		}
		if err != nil {
			return nil, fmt.Errorf("checking base branch %q in %s: %w", branch, where, err)
		}
		if sha == "" {
			return nil, fmt.Errorf("base branch %q does not exist in %s: no local branch or origin/%s", branch, where, branch)
		}
		commits = append(commits, BaseCommit{Repo: repo, SHA: sha})
	}
	return commits, nil
}

// refCommit returns the commit the full ref name resolves to in dir, or "" when
// there is no such ref. Any other git failure is returned as an error.
func refCommit(dir, ref string) (string, error) {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--verify", "--quiet", ref+"^{commit}").Output()
	if err == nil {
		return strings.TrimSpace(string(out)), nil
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return "", fmt.Errorf("git rev-parse: %w", err)
	}
	if exit.ExitCode() == 1 {
		return "", nil
	}
	return "", fmt.Errorf("git rev-parse: %w: %s", err, strings.TrimSpace(string(exit.Stderr)))
}
