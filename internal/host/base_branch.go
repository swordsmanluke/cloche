package host

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/swordsmanluke/cloche/internal/config"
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
	if !validBranchName(branch) {
		return "", fmt.Errorf("label %q: %q is not a valid git branch name", found[0], branch)
	}
	return branch, nil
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
	if !validBranchName(field) {
		return "", fmt.Errorf("base_branch field: %q is not a valid git branch name", field)
	}
	return field, nil
}

// validBranchName reports whether git accepts name for a branch.
func validBranchName(name string) bool {
	// check-ref-format accepts refs/heads/-x and refs/heads/HEAD, which
	// `git branch` refuses.
	return !strings.HasPrefix(name, "-") && name != "HEAD" &&
		exec.Command("git", "check-ref-format", "refs/heads/"+name).Run() == nil
}

// CheckBaseBranch verifies that branch exists, as a local branch or as
// origin/<branch>, in every repository the task selects: repos by name, all
// configured [[repositories]] when empty, or the project directory when none
// are configured. Nothing is fetched.
func CheckBaseBranch(projectDir, branch string, repos []string) error {
	cfg, err := config.Load(projectDir)
	if err != nil {
		return fmt.Errorf("checking base branch %q: loading config: %w", branch, err)
	}
	selection, err := cfg.SelectRepositories(projectDir, repos)
	if err != nil {
		return fmt.Errorf("checking base branch %q: %w", branch, err)
	}
	for _, repo := range selection.Extract {
		where := fmt.Sprintf("the project directory %s", repo.Path)
		if repo.Name != "" {
			where = fmt.Sprintf("repository %q (%s)", repo.Name, repo.Path)
		}
		// Without its own .git, git would answer from the enclosing repository.
		if repo.SubPath != "" {
			if _, err := os.Stat(filepath.Join(repo.Path, ".git")); err != nil {
				return fmt.Errorf("base branch %q cannot be checked: %s is not a git checkout", branch, where)
			}
		}
		found, err := refExists(repo.Path, "refs/heads/"+branch)
		if err == nil && !found {
			found, err = refExists(repo.Path, "refs/remotes/origin/"+branch)
		}
		if err != nil {
			return fmt.Errorf("checking base branch %q in %s: %w", branch, where, err)
		}
		if !found {
			return fmt.Errorf("base branch %q does not exist in %s: no local branch or origin/%s", branch, where, branch)
		}
	}
	return nil
}

// refExists reports whether the full ref name resolves to a commit in dir. A
// git failure other than a missing ref is returned as an error.
func refExists(dir, ref string) (bool, error) {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--verify", "--quiet", ref+"^{commit}").CombinedOutput()
	if err == nil {
		return true, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return false, fmt.Errorf("git rev-parse: %w: %s", err, strings.TrimSpace(string(out)))
}
