package main

import (
	"fmt"
	"slices"

	"github.com/swordsmanluke/cloche/internal/config"
)

// validateStepRepos checks every workflow step that carries a `repos` list: it
// each name must be a repository or component
// in config.toml. A config that does not load is reported by validateConfig.
func validateStepRepos(projectDir string, workflows map[string]*workflowFileInfo) []string {
	cfg, cfgErr := config.Load(projectDir)
	var errs []string
	for _, wfi := range workflows {
		wf := wfi.workflow
		for name, step := range wf.Steps {
			if step.Repos == nil {
				continue
			}
			where := fmt.Sprintf("%s: workflow %q: step %q", wfi.file, wf.Name, name)
			if cfgErr != nil {
				continue
			}
			if _, err := cfg.SelectRepositories(projectDir, step.Repos); err != nil {
				errs = append(errs, fmt.Sprintf("%s: repos: %v", where, err))
			}
		}
	}
	slices.Sort(errs)
	return errs
}
