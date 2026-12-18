package docker

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// stageUserFiles copies the user override directory (which mirrors
// <project>/.cloche) into stageDir/.cloche so the container's workspace has
// the user's workflows, prompts and scripts. A user workflow (*.cloche)
// replaces a project one; any other file is only staged when the project has
// none at that path and .cloche/overrides did not stage one. config.toml is
// the daemon's, not the container's, and is not staged. userDir "" or absent
// stages nothing. Staged files are recorded in the overrides manifest, so
// extraction keeps them out of the result branch.
func stageUserFiles(projectDir, userDir, stageDir string) error {
	if userDir == "" {
		return nil
	}
	if info, err := os.Stat(userDir); err != nil || !info.IsDir() {
		return nil
	}
	return filepath.WalkDir(userDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(userDir, p)
		if err != nil || rel == "." {
			return err
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil // directories are created with their files
		}
		slash := filepath.ToSlash(rel)
		if slash == "config.toml" {
			return nil
		}
		dst := filepath.Join(stageDir, ".cloche", rel)
		isWorkflow := !strings.Contains(slash, "/") && strings.HasSuffix(slash, ".cloche")
		if _, err := os.Lstat(dst); err == nil {
			return nil // an override staged it, and overrides win
		}
		if !isWorkflow {
			if _, err := os.Lstat(filepath.Join(projectDir, ".cloche", rel)); err == nil {
				return nil // project wins for non-workflow files
			}
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			return err
		}
		return copyRegularFile(p, dst)
	})
}
