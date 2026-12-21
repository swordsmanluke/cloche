package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/adapters/egress"
	"github.com/swordsmanluke/cloche/internal/builtin"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dsl"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/images"
	"github.com/swordsmanluke/cloche/internal/module"
)

func cmdValidate(args []string) {
	var projectDir, workflowFilter string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--project":
			if i+1 < len(args) {
				i++
				projectDir = args[i]
			}
		case "--workflow":
			if i+1 < len(args) {
				i++
				workflowFilter = args[i]
			}
		}
	}

	if projectDir == "" {
		projectDir, _ = os.Getwd()
	} else {
		abs, err := filepath.Abs(projectDir)
		if err == nil {
			projectDir = abs
		}
	}

	for _, w := range validateProjectWarnings(projectDir, workflowFilter) {
		fmt.Fprintln(os.Stderr, "WARNING: "+w)
	}

	for _, n := range validateProjectNotes(projectDir) {
		fmt.Fprintln(os.Stderr, "NOTE: "+n)
	}

	errs := validateProject(projectDir, workflowFilter)
	if len(errs) > 0 {
		for _, e := range errs {
			fmt.Fprintln(os.Stderr, e)
		}
		os.Exit(1)
	}

	fmt.Println("All configuration valid.")
}

// validateProject performs all validation checks and returns a list of errors.
func validateProject(projectDir, workflowFilter string) []string {
	clocheDir := filepath.Join(projectDir, ".cloche")

	info, err := os.Stat(clocheDir)
	if err != nil || !info.IsDir() {
		return []string{fmt.Sprintf("%s: .cloche directory not found", projectDir)}
	}

	var errs []string

	// 1. Validate config.toml
	configErrs := validateConfig(projectDir)
	errs = append(errs, configErrs...)
	if cfg, err := config.Load(projectDir); err == nil {
		if err := cfg.ValidateRepositoryDeps(); err != nil {
			errs = append(errs, err.Error())
		}
		errs = append(errs, componentConfigErrors(cfg, projectDir)...)
	}

	// 1b. Overrides: every *.merge.<ext> file and its target must parse.
	for _, err := range docker.ValidateOverrides(projectDir) {
		errs = append(errs, err.Error())
	}

	// 2. Parse and validate workflow files
	userDir := config.UserDir(projectDir)
	workflows, parseErrs := parseWorkflowDirs(clocheDir, userDir)
	errs = append(errs, parseErrs...)

	// 2b. Image blocks are project-wide, so they are checked even with a filter.
	errs = append(errs, validateImages(loadProjectImages(clocheDir))...)

	// Filter to specific workflow if requested
	if workflowFilter != "" {
		filtered := make(map[string]*workflowFileInfo)
		for key, wfi := range workflows {
			if wfi.workflow.Name == workflowFilter {
				filtered[key] = wfi
			}
		}
		if len(filtered) == 0 {
			errs = append(errs, fmt.Sprintf("workflow %q not found", workflowFilter))
			return errs
		}
		workflows = filtered
	}

	// Validate each workflow
	for _, wfi := range workflows {
		wfErrs := validateWorkflow(wfi, clocheDir)
		errs = append(errs, wfErrs...)
	}
	errs = append(errs, validateStepRepos(projectDir, workflows)...)

	// 3. Cross-file consistency (only when not filtering)
	if workflowFilter == "" {
		crossErrs := validateCrossFile(projectDir, workflows)
		errs = append(errs, crossErrs...)
		containerErrs := validateCrossContainerIDs(workflows)
		errs = append(errs, containerErrs...)
		if len(parseErrs) == 0 {
			errs = append(errs, validateModules(projectDir, workflows).Errors...)
		}
	}

	return errs
}

// validateProjectWarnings performs non-fatal cross-workflow validation checks
// that are reported to the user but do not cause `cloche validate` to exit
// non-zero. Kept separate from validateProject (whose errs list gates exit
// status) so existing callers/tests of validateProject are unaffected.
func validateProjectWarnings(projectDir, workflowFilter string) []string {
	if workflowFilter != "" {
		// Timeout fit is inherently a cross-workflow check.
		return validateLeftoverIgnoreWarnings(projectDir)
	}
	includeWarns := append(validateLeftoverIgnoreWarnings(projectDir), validateIncludeWarnings(projectDir)...)

	clocheDir := filepath.Join(projectDir, ".cloche")
	if info, err := os.Stat(clocheDir); err != nil || !info.IsDir() {
		return includeWarns
	}

	workflows, parseErrs := parseWorkflowDirs(clocheDir, config.UserDir(projectDir))
	if len(parseErrs) > 0 {
		return includeWarns // parse errors are already reported as errors
	}

	warns := append(includeWarns, validateWorkflowTimeouts(workflows)...)
	warns = append(warns, validateUserWorkflowRefWarnings(workflows)...)
	for _, wfi := range workflows {
		warns = append(warns, wfi.workflow.DeprecationWarnings()...)
		for _, w := range validateContainerKeyWarnings(wfi.workflow) {
			warns = append(warns, fmt.Sprintf("%s: %s", wfi.file, w))
		}
	}
	warns = append(warns, validateModules(projectDir, workflows).Warnings...)
	warns = append(warns, validateImageWarnings(projectDir, loadProjectImages(clocheDir), workflows)...)
	warns = append(warns, validateMailboxWarnings(projectDir, registeredProjectsFunc(), projectMailboxNameOf)...)
	if known, ok := knownMailboxNamesFunc(); ok {
		name, _ := projectMailboxNameOf(projectDir)
		warns = append(warns, validateMailBlockWarnings(workflows, name, known)...)
	}
	return warns
}

// validateLeftoverIgnoreWarnings warns about a .clocheignore left at the
// project root from an older cloche. The file has no effect.
func validateLeftoverIgnoreWarnings(projectDir string) []string {
	if _, err := os.Lstat(filepath.Join(projectDir, ".clocheignore")); err != nil {
		return nil
	}
	return []string{".clocheignore is no longer read; delete it"}
}

// validateProjectNotes returns informational lines that are neither errors nor
// warnings, such as settings that are accepted but have no effect yet.
func validateProjectNotes(projectDir string) []string {
	clocheDir := filepath.Join(projectDir, ".cloche")
	if info, err := os.Stat(clocheDir); err != nil || !info.IsDir() {
		return nil
	}
	notes := imageNotes(loadProjectImages(clocheDir))
	if infos, errs := parseWorkflowDirs(clocheDir, config.UserDir(projectDir)); len(errs) == 0 {
		var wfs []*domain.Workflow
		for _, wfi := range infos {
			wfs = append(wfs, wfi.workflow)
		}
		sort.Slice(wfs, func(i, j int) bool { return wfs[i].Name < wfs[j].Name })
		ca, _ := config.LoadSidecarConfig()
		notes = append(notes, networkSidecarNotes(wfs, ca)...)
	}
	return notes
}

// validateModules runs the module, bind and contract checks.
func validateModules(projectDir string, workflows map[string]*workflowFileInfo) *module.Report {
	project := make(map[string]*domain.Workflow, len(workflows))
	for name, wfi := range workflows {
		project[name] = wfi.workflow
	}
	return module.CheckWithMailboxes(projectDir, project, builtin.Lookup, mailboxLookupFunc())
}

type workflowFileInfo struct {
	workflow *domain.Workflow
	file     string // filename relative to .cloche/
	// user marks a workflow loaded from the user override directory;
	// overrides marks one that replaced a project workflow of the same name.
	user, overrides bool
	// userDir is the user override directory, "" when there is none.
	userDir string
}

// validateUserWorkflowRefWarnings warns when a project-defined workflow's
// step dispatches to a workflow that only the user's override directory
// defines: it works for this user but not for teammates.
func validateUserWorkflowRefWarnings(workflows map[string]*workflowFileInfo) []string {
	var warns []string
	for _, wfi := range workflows {
		if wfi.user {
			continue
		}
		for _, step := range wfi.workflow.Steps {
			if step.Type != domain.StepTypeWorkflow {
				continue
			}
			target := workflows[step.Config["workflow_name"]]
			if target != nil && target.user && !target.overrides {
				warns = append(warns, fmt.Sprintf(
					"%s: workflow %q: step %q references workflow %q, which is defined only in your user config (%s) and will be missing for others",
					wfi.file, wfi.workflow.Name, step.Name, target.workflow.Name, target.file))
			}
		}
	}
	sort.Strings(warns)
	return warns
}

// parseWorkflowDirs parses the project's workflows and, when userDir is set,
// the user's override directory. A user workflow replaces a project one of
// the same name.
func parseWorkflowDirs(clocheDir, userDir string) (map[string]*workflowFileInfo, []string) {
	workflows, errs := parseAllWorkflowFiles(clocheDir)
	for _, w := range workflows {
		w.userDir = userDir
	}
	if userDir == "" {
		return workflows, errs
	}
	userWFs, userErrs := parseAllWorkflowFiles(userDir)
	errs = append(errs, userErrs...)
	for name, w := range userWFs {
		_, w.overrides = workflows[name]
		w.user = true
		w.userDir = userDir
		w.file = filepath.Join(userDir, w.file)
		workflows[name] = w
	}
	return workflows, errs
}

// parseAllWorkflowFiles parses all .cloche files and returns workflows keyed by name.
func parseAllWorkflowFiles(clocheDir string) (map[string]*workflowFileInfo, []string) {
	entries, err := filepath.Glob(filepath.Join(clocheDir, "*.cloche"))
	if err != nil {
		return nil, []string{fmt.Sprintf("%s: %v", clocheDir, err)}
	}

	workflows := make(map[string]*workflowFileInfo)
	var errs []string

	for _, path := range entries {
		// project.cloche holds only the root bind scope, no workflows.
		if filepath.Base(path) == module.ProjectFile {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", filepath.Base(path), err))
			continue
		}

		wfs, err := dsl.ParseAll(string(data), dsl.WithSourceFile(path))
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", filepath.Base(path), err))
			continue
		}

		filename := filepath.Base(path)
		for name, wf := range wfs {
			if existing, ok := workflows[name]; ok {
				errs = append(errs, fmt.Sprintf(
					"%s: workflow %q already defined in %s",
					filename, name, existing.file))
				continue
			}
			workflows[name] = &workflowFileInfo{workflow: wf, file: filename}
		}
	}

	return workflows, errs
}

// validateConfig checks that config.toml parses and is valid.
func validateConfig(projectDir string) []string {
	configPath := filepath.Join(projectDir, ".cloche", "config.toml")
	userPath := config.UserConfigPath(projectDir)
	_, projErr := os.Stat(configPath)
	hasUser := false
	if userPath != "" {
		_, uerr := os.Stat(userPath)
		hasUser = uerr == nil
	}
	if os.IsNotExist(projErr) && !hasUser {
		// config.toml is optional — defaults are used
		return nil
	}

	_, err := config.Load(projectDir)
	if err != nil {
		if hasUser && strings.Contains(err.Error(), userPath) {
			return []string{err.Error()}
		}
		return []string{fmt.Sprintf("config.toml: %v", err)}
	}

	var errs []string
	for _, key := range config.UndecodedKeys(projectDir) {
		errs = append(errs, fmt.Sprintf("config.toml: unknown key %q is ignored%s", key, configKeyHint(key)))
	}
	if hasUser {
		for _, key := range config.UndecodedKeysIn(userPath) {
			errs = append(errs, fmt.Sprintf("%s: unknown key %q is ignored%s", userPath, key, configKeyHint(key)))
		}
	}
	return errs
}

// configKeyHint suggests the table a misplaced known key belongs under, so
// e.g. a top-level `concurrency = 2` (silently ignored, leaving the
// default in force) gets pointed at its table.
func configKeyHint(key string) string {
	tables := map[string]string{
		"concurrency":     "orchestration",
		"stagger_seconds": "orchestration",
		"dedup_seconds":   "orchestration",
		"image":           "daemon",
	}
	if key == "sidecar.ca_path" || key == "sidecar" {
		return " (the sidecar's CA directory can be set only in the daemon's own config, ~/.config/cloche/config, never from a project)"
	}
	leaf := key
	if i := strings.LastIndex(key, "."); i >= 0 {
		leaf = key[i+1:]
	}
	if table, ok := tables[leaf]; ok && key != table+"."+leaf {
		return fmt.Sprintf(" (did you mean [%s] %s?)", table, leaf)
	}
	return ""
}

// validateWorkflow validates a single workflow's structure.
func validateWorkflow(wfi *workflowFileInfo, clocheDir string) []string {
	wf := wfi.workflow
	var errs []string

	// Run domain validation (entry step, wiring, orphans, output mappings)
	if err := wf.Validate(); err != nil {
		errs = append(errs, fmt.Sprintf("%s: %v", wfi.file, err))
	}

	// Location validation
	if err := wf.ValidateLocation(); err != nil {
		errs = append(errs, fmt.Sprintf("%s: %v", wfi.file, err))
	}

	// Config key warnings (treat as errors for validate command)
	for _, w := range wf.ValidateConfig() {
		errs = append(errs, fmt.Sprintf("%s: %v", wfi.file, w))
	}

	for _, e := range validateContainerKeys(wf) {
		errs = append(errs, fmt.Sprintf("%s: %s", wfi.file, e))
	}

	// Service blocks: duplicates, missing image and host workflows.
	for _, e := range wf.ValidateServices() {
		errs = append(errs, fmt.Sprintf("%s: %s", wfi.file, e))
	}

	for _, e := range wf.ValidateGitHistory() {
		errs = append(errs, fmt.Sprintf("%s: %s", wfi.file, e))
	}

	// Terminal coverage: every path must eventually reach done or abort
	termErrs := validateTerminalCoverage(wf, wfi.file)
	errs = append(errs, termErrs...)

	// Prompt and script file references
	refErrs := validateFileReferences(wf, wfi.file, clocheDir, wfi.userDir)
	errs = append(errs, refErrs...)

	return errs
}

// validateTerminalCoverage checks that every path through the workflow reaches done or abort.
func validateTerminalCoverage(wf *domain.Workflow, filename string) []string {
	if wf.EntryStep == "" {
		return nil // already reported by Validate()
	}

	// Build adjacency: step+result -> list of target steps
	type stepResult struct{ step, result string }
	adj := make(map[stepResult][]string)
	for _, wire := range wf.Wiring {
		sr := stepResult{wire.From, wire.Result}
		adj[sr] = append(adj[sr], wire.To)
	}
	for _, c := range wf.Collects {
		for _, cond := range c.Conditions {
			sr := stepResult{cond.Step, cond.Result}
			adj[sr] = append(adj[sr], c.To)
		}
	}

	// DFS from entry step. A step is "terminal-safe" if all its results lead
	// (directly or transitively) to done/abort. Track visited to handle cycles.
	var errs []string
	// Use memoization: true = reaches terminal, false = doesn't
	memo := make(map[string]*bool)

	var reaches func(stepName string, visiting map[string]bool) bool
	reaches = func(stepName string, visiting map[string]bool) bool {
		if stepName == domain.StepDone || stepName == domain.StepAbort {
			return true
		}
		if _, ok := wf.Steps[stepName]; !ok {
			return false
		}
		if visiting[stepName] {
			// Cycle — optimistically assume the cycle will exit via
			// another branch. The caller checks all results, so if
			// every branch is a dead-end it will still be caught.
			return true
		}
		if v, ok := memo[stepName]; ok {
			return *v
		}

		visiting[stepName] = true
		step := wf.Steps[stepName]
		allReach := true
		for _, result := range step.Results {
			sr := stepResult{stepName, result}
			targets := adj[sr]
			if len(targets) == 0 {
				allReach = false
				continue
			}
			// At least one target must reach terminal
			anyReach := false
			for _, t := range targets {
				if reaches(t, visiting) {
					anyReach = true
					break
				}
			}
			if !anyReach {
				allReach = false
			}
		}
		delete(visiting, stepName)

		memo[stepName] = &allReach
		return allReach
	}

	// Check each step
	for name, step := range wf.Steps {
		for _, result := range step.Results {
			sr := stepResult{name, result}
			targets := adj[sr]
			if len(targets) == 0 {
				continue // unwired results are caught by Validate()
			}
			anyTerminal := false
			for _, t := range targets {
				if reaches(t, make(map[string]bool)) {
					anyTerminal = true
					break
				}
			}
			if !anyTerminal {
				errs = append(errs, fmt.Sprintf(
					"%s: workflow %q: step %q result %q does not reach a terminal (done/abort)",
					filename, wf.Name, name, result))
			}
		}
	}

	return errs
}

// validateFileReferences checks that prompt file() and script run references exist.
func validateFileReferences(wf *domain.Workflow, filename, clocheDir, userDir string) []string {
	var errs []string

	for _, step := range wf.Steps {
		// Check prompt file references: file("prompts/foo.md")
		if promptVal, ok := step.Config["prompt"]; ok {
			if ref := extractFileRef(promptVal); ref != "" {
				if !refExists(ref, clocheDir, userDir) {
					errs = append(errs, fmt.Sprintf(
						"%s: workflow %q: step %q references missing file %q",
						filename, wf.Name, step.Name, ref))
				}
			}
		}

		// Check script run references that point to .cloche/scripts/
		if runVal, ok := step.Config["run"]; ok {
			scriptRef := extractScriptRef(runVal)
			if scriptRef != "" {
				if !refExists(scriptRef, clocheDir, userDir) {
					errs = append(errs, fmt.Sprintf(
						"%s: workflow %q: step %q references missing script %q",
						filename, wf.Name, step.Name, scriptRef))
				}
			}
		}
	}

	return errs
}

// refExists reports whether a project-root-relative reference such as
// ".cloche/scripts/a.sh" exists in the project or, mirrored, in userDir.
func refExists(ref, clocheDir, userDir string) bool {
	if _, err := os.Stat(filepath.Join(filepath.Dir(clocheDir), ref)); err == nil {
		return true
	}
	if userDir != "" {
		if rel, ok := strings.CutPrefix(filepath.ToSlash(ref), ".cloche/"); ok {
			if _, err := os.Stat(filepath.Join(userDir, filepath.FromSlash(rel))); err == nil {
				return true
			}
		}
	}
	return false
}

// extractFileRef extracts the path from file("path") syntax.
func extractFileRef(val string) string {
	if !strings.HasPrefix(val, `file("`) || !strings.HasSuffix(val, `")`) {
		return ""
	}
	return val[6 : len(val)-2]
}

// extractScriptRef extracts .cloche/scripts/ references from run commands.
// Returns the relative path if the run value references a .cloche/scripts/ file.
func extractScriptRef(val string) string {
	// Look for .cloche/scripts/ references in the run command
	// Common patterns: "bash .cloche/scripts/foo.sh" or ".cloche/scripts/foo.sh"
	parts := strings.Fields(val)
	for _, part := range parts {
		if strings.HasPrefix(part, ".cloche/scripts/") {
			return part
		}
	}
	return ""
}

// validateCrossContainerIDs checks that container workflows sharing the same container id
// and image have consistent configurations. Each (id, image) pair runs in its own
// container, so workflows with different images may differ in other keys too.
// Exactly one of the following must hold for any group:
//
//	(a) all blocks share the exact same config
//	(b) one has full config and the others only declare id (or use the implicit default)
//	(c) all only declare id (no container config beyond the id field)
func validateCrossContainerIDs(workflows map[string]*workflowFileInfo) []string {
	type wfContainerInfo struct {
		wfName    string
		file      string
		config    map[string]string // container.* keys except container.id
		hasConfig bool              // true if any container config key beyond id
	}

	// Group container workflows by their effective container id and declared
	// image. A workflow declaring only the id has no image and no config, so it
	// cannot conflict with any group.
	type groupKey struct{ id, image string }
	groups := make(map[groupKey][]*wfContainerInfo)
	for _, wfi := range workflows {
		wf := wfi.workflow
		if wf.Location != domain.LocationContainer {
			continue
		}

		containerID := wf.ContainerID()

		cfg := make(map[string]string)
		for k, v := range wf.Config {
			if k == "container.id" || k == "_location_block" {
				continue
			}
			if strings.HasPrefix(k, "container.") {
				cfg[k] = v
			}
		}

		key := groupKey{containerID, cfg["container.image"]}
		groups[key] = append(groups[key], &wfContainerInfo{
			wfName:    wf.Name,
			file:      wfi.file,
			config:    cfg,
			hasConfig: len(cfg) > 0,
		})
	}

	var errs []string
	for key, infos := range groups {
		containerID := key.id
		if len(infos) <= 1 {
			continue
		}

		// Collect workflows that have full config (beyond just declaring an id).
		var withConfig []*wfContainerInfo
		for _, info := range infos {
			if info.hasConfig {
				withConfig = append(withConfig, info)
			}
		}

		// Cases (b) and (c): at most one workflow has full config.
		if len(withConfig) <= 1 {
			continue
		}

		// Case (a): multiple have full config — all must be identical.
		first := withConfig[0]
		for _, other := range withConfig[1:] {
			if !containerConfigsEqual(first.config, other.config) {
				errs = append(errs, fmt.Sprintf(
					"%s: workflow %q: container id %q: config conflicts with workflow %q in %s",
					other.file, other.wfName, containerID, first.wfName, first.file))
			}
		}
	}

	sort.Strings(errs)
	return errs
}

func containerConfigsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// validateCrossFile checks that workflows referenced in config exist as files and vice versa.
func validateCrossFile(projectDir string, workflows map[string]*workflowFileInfo) []string {
	configPath := filepath.Join(projectDir, ".cloche", "config.toml")
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		return nil
	}

	// Check that workflow steps (workflow_name references) point to existing workflows
	var errs []string
	workflowNames := make(map[string]bool)
	for name := range workflows {
		workflowNames[name] = true
	}

	// Slots named by a bind resolve through it, and module.Check reports on
	// "m::w" references and on names only a module declares.
	reg, err := module.Load(projectDir)
	if err != nil {
		reg = nil // reported by module.Check
	}
	project := make(map[string]*domain.Workflow, len(workflows))
	for name, wfi := range workflows {
		project[name] = wfi.workflow
	}
	bound := module.BoundSlots(reg, project)

	for _, wfi := range workflows {
		for _, step := range wfi.workflow.Steps {
			if step.Type == domain.StepTypeWorkflow {
				refName := step.Config["workflow_name"]
				if refName == "" || workflowNames[refName] || bound[refName] ||
					strings.Contains(refName, domain.ModuleRefSep) ||
					(reg != nil && len(reg.Exporters(refName)) > 0) {
					continue
				}
				errs = append(errs, fmt.Sprintf(
					"%s: workflow %q: step %q references undefined workflow %q",
					wfi.file, wfi.workflow.Name, step.Name, refName))
			}
		}
	}

	// Sort errors for deterministic output
	sort.Strings(errs)

	return errs
}

// validateWorkflowTimeouts warns when a workflow_name step declares an
// explicit `timeout` that is shorter than the target workflow's own step
// timeouts summed (domain.Workflow.SumStepTimeouts) — a dispatch step
// timeout that short will kill the sub-workflow before its own steps'
// declared timeouts can ever be reached. Steps with no explicit timeout are
// not checked here: the engine derives a default from the same sum (plus
// overhead), so they cannot exhibit this problem.
func validateWorkflowTimeouts(workflows map[string]*workflowFileInfo) []string {
	var warnings []string

	for _, wfi := range workflows {
		for _, step := range wfi.workflow.Steps {
			if step.Type != domain.StepTypeWorkflow {
				continue
			}
			raw, hasExplicit := step.Config["timeout"]
			if !hasExplicit {
				continue
			}
			explicit, err := time.ParseDuration(raw)
			if err != nil {
				continue // reported separately as a config error
			}

			refName := step.Config["workflow_name"]
			target, ok := workflows[refName]
			if !ok {
				continue // reported separately by validateCrossFile
			}

			childSum := target.workflow.SumStepTimeouts(engine.DefaultStepTimeout, nil)
			if explicit < childSum {
				warnings = append(warnings, fmt.Sprintf(
					"%s: workflow %q: step %q: timeout %s is shorter than target workflow %q's step timeouts summed (%s) — the sub-workflow may be killed before its own steps can time out",
					wfi.file, wfi.workflow.Name, step.Name, explicit, refName, childSum))
			}
		}
	}

	sort.Strings(warnings)
	return warnings
}

// localImageTags returns the tags of local images that Cloche built (before
// image blocks, any `container { image }` name was built from
// .cloche/Dockerfile under that tag). validateImageWarnings uses it to spot a
// workflow that relied on that. It fails soft: with Docker unavailable it
// returns nil and the warning is skipped. A package variable so tests can
// swap in a fixed list.
var localImageTags = func(projectDir string) []string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tags, err := docker.ClocheBuiltTags(ctx)
	if err != nil {
		return nil
	}
	return tags
}

// loadProjectImages returns the image blocks of every project .cloche file
// (see images.Load for the order).
func loadProjectImages(clocheDir string) []domain.Image {
	return images.Load(filepath.Dir(clocheDir))
}

// validateImages returns the errors for image blocks: the reserved name
// `default`, a name declared twice, a missing dockerfile, a negative prewarm.
func validateImages(images []domain.Image) []string {
	var errs []string
	first := map[string]string{} // image name -> file that declared it first
	for _, img := range images {
		file := filepath.Base(img.SourceFile)
		prefix := fmt.Sprintf("%s: image %q", file, img.Name)
		if img.Name == domain.DefaultImageName {
			errs = append(errs, fmt.Sprintf("%s: %q is reserved for .cloche/Dockerfile; choose another name", prefix, domain.DefaultImageName))
		} else if prev, dup := first[img.Name]; dup {
			errs = append(errs, fmt.Sprintf("%s is already declared in %s", prefix, prev))
		} else {
			first[img.Name] = file
		}
		if img.Dockerfile == "" {
			errs = append(errs, fmt.Sprintf("%s: dockerfile is required (path relative to the project root)", prefix))
		}
		if img.Prewarm < 0 {
			errs = append(errs, fmt.Sprintf("%s: prewarm must be a non-negative integer, got %d", prefix, img.Prewarm))
		}
	}
	return errs
}

// imageNotes returns informational lines for image settings that are
// accepted but not acted on yet.
func imageNotes(images []domain.Image) []string {
	var notes []string
	for _, img := range images {
		if img.Prewarm > 0 {
			// Ruling CLOCHE-A205: prewarm is parse-only for now.
			notes = append(notes, fmt.Sprintf("%s: image %q: prewarm = %d is parsed but has no effect yet", filepath.Base(img.SourceFile), img.Name, img.Prewarm))
		}
	}
	return notes
}

// validateImageWarnings warns when a workflow's container { image } names an
// undeclared image that matches a local Cloche-built tag. Undeclared names are
// raw Docker references (pulled, never built), so a project that relied on
// Cloche building that tag from .cloche/Dockerfile must declare it.
func validateImageWarnings(projectDir string, declaredImages []domain.Image, workflows map[string]*workflowFileInfo) []string {
	tags := localImageTags(projectDir)
	if len(tags) == 0 {
		return nil
	}
	local := map[string]bool{}
	for _, t := range tags {
		local[t] = true
	}
	declared := map[string]bool{domain.DefaultImageName: true}
	for _, img := range declaredImages {
		declared[img.Name] = true
	}
	var warns []string
	for _, wfi := range workflows {
		ref := wfi.workflow.Config["container.image"]
		// A templated value ({{ $key }}) names its image only at run time,
		// from the run's KV, so there is no name to check here.
		if ref == "" || declared[ref] || images.IsTemplated(ref) {
			continue
		}
		if local[ref] || (!strings.Contains(ref, ":") && local[ref+":latest"]) {
			warns = append(warns, fmt.Sprintf(
				"%s: workflow %q: container image %q is not a declared image but matches a local Cloche-built tag; undeclared names are pulled as raw Docker references and never built, so declare it with an `image %s { dockerfile = ... }` block",
				wfi.file, wfi.workflow.Name, ref, ref))
		}
	}
	sort.Strings(warns)
	return warns
}

// validateIncludeWarnings reports .clocheinclude patterns that match nothing or
// name a tracked path. Silent when there is no .clocheinclude, or when the
// project is not a git repository (nothing to compare against).
func validateIncludeWarnings(projectDir string) []string {
	var repoPaths []string
	if cfg, err := config.Load(projectDir); err == nil {
		for _, r := range cfg.Repositories {
			repoPaths = append(repoPaths, r.Path)
		}
	}
	rep, err := docker.AnalyzeInclude(projectDir, repoPaths)
	if err != nil {
		return nil
	}
	return rep.Warnings
}

// componentConfigErrors reports [[components]], shared and [[repositories]]
// checkout problems, shared by `cloche validate` and `cloche doctor`.
func componentConfigErrors(cfg *config.Config, projectDir string) []string {
	var out []string
	for _, group := range [][]error{
		cfg.ValidateComponents(),
		cfg.ValidateComponentsOnDisk(projectDir),
		cfg.ValidateRepositoryCheckouts(projectDir),
	} {
		for _, err := range group {
			out = append(out, err.Error())
		}
	}
	return out
}

// removedContainerKeys are container { } keys cloche no longer reads.
var removedContainerKeys = []string{"profile", "notes", "dra"}

// validateContainerKeys reports the removed container keys a workflow still
// sets; they would otherwise be stored and silently ignored.
func validateContainerKeys(wf *domain.Workflow) []string {
	var errs []string
	for _, k := range removedContainerKeys {
		if _, ok := wf.Config["container."+k]; ok {
			errs = append(errs, fmt.Sprintf("workflow %q: unknown container key %q (removed)", wf.Name, k))
		}
	}
	// network_allow is enforced at run time through the egress parser; report
	// a malformed entry here, including an empty one between commas.
	if list, ok := wf.Config["container.network_allow"]; ok {
		for _, h := range strings.Split(list, ",") {
			if strings.TrimSpace(h) == "" {
				if strings.TrimSpace(list) != "" {
					errs = append(errs, fmt.Sprintf("workflow %q: container.network_allow has an empty entry", wf.Name))
				}
				continue
			}
			if strings.TrimSpace(h) == "*" {
				continue // reported as a warning
			}
			if _, err := egress.ParseRule(h); err != nil {
				errs = append(errs, fmt.Sprintf("workflow %q: container.network_allow: %v", wf.Name, err))
			}
		}
	}
	return errs
}

// validateContainerKeyWarnings warns about a "*" in network_allow, which
// is ignored when mixed with other hosts (the list is then enforced as
// written), and about a list that leaves out the model API host a prompt
// step's agent needs.
func validateContainerKeyWarnings(wf *domain.Workflow) []string {
	var warns []string
	var rules []egress.Rule
	for _, h := range strings.Split(wf.Config["container.network_allow"], ",") {
		h = strings.TrimSpace(h)
		if h == "*" {
			if len(warns) == 0 && strings.TrimSpace(wf.Config["container.network_allow"]) != "*" {
				warns = append(warns, fmt.Sprintf("workflow %q: container.network_allow contains \"*\", which is ignored; "+
					"the container only reaches the hosts you list", wf.Name))
			}
			continue
		}
		if r, err := egress.ParseRule(h); err == nil {
			rules = append(rules, r)
		}
	}
	// A non-empty list restricts the container to exactly what it names.
	if len(rules) > 0 && !egress.Allowed(rules, "api.anthropic.com:443") {
		for _, st := range wf.Steps {
			if st.Type == domain.StepTypeAgent {
				warns = append(warns, fmt.Sprintf("workflow %q: container.network_allow does not list api.anthropic.com, "+
					"which the prompt step %q's agent needs to reach the model API", wf.Name, st.Name))
				break
			}
		}
	}
	return warns
}
