package web

import (
	"context"
	"errors"
	"fmt"
	"github.com/swordsmanluke/cloche/internal/config"
	"log"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dsl"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/module"
	"github.com/swordsmanluke/cloche/internal/promptrev"
)

// The data behind the project page's Workflows tab: the project's own
// .cloche/*.cloche files and the workflows its modules export, with the files
// their steps run and the git revision of each.

const kindModule = "module" // a workflow's kind is "container", "host" or this

// projectWorkflowData is what the Workflows tab draws, sent to
// static/project-workflows.js as JSON.
type projectWorkflowData struct {
	Workflows []projectWorkflow `json:"workflows"` // in tab order
	// NoModules replaces the default text of an empty Modules toggle.
	NoModules string `json:"noModules,omitempty"`

	// Rendered by the template, not the script.
	Notices []string `json:"-"` // things wrong that no single workflow shows
	Empty   string   `json:"-"` // why there is nothing at all, and what to do
	// Building: the first build of these files is still running.
	Building bool `json:"-"`
	// Failed: why the build failed, and what to do.
	Failed string `json:"-"`
}

type projectWorkflow struct {
	Name     string `json:"name"` // of an unreadable file, its base name
	Kind     string `json:"kind"`
	Module   string `json:"module,omitempty"` // the module providing it
	File     string `json:"file"`
	Revision string `json:"revision"` // "" when the file was never committed
	Source   string `json:"source"`
	Problem  string `json:"problem,omitempty"` // why there is no graph
	// Description is the workflow's documentation string, if it has one.
	Description string `json:"description,omitempty"`
	// entry_step, steps and wires are the shape static/workflow-dag.js lays out.
	EntryStep string        `json:"entry_step"`
	Steps     []projectStep `json:"steps"`
	Wires     []projectWire `json:"wires"`
	TrendsURL string        `json:"trendsURL"`
}

type projectStep struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"` // the step's documentation string
	Type        string `json:"type"`                  // domain.StepType: "agent", "script", "poll" or "workflow"
	Timeout     string `json:"timeout"`
	File        string `json:"file,omitempty"` // prompt or script file; empty for an inline one
	Revision    string `json:"revision,omitempty"`
	Edited      string `json:"edited,omitempty"`  // "Nov 19", the date of Revision
	Source      string `json:"source"`            // the prompt, script or command the step runs
	Problem     string `json:"problem,omitempty"` // why the file cannot be shown
}

type projectWire struct {
	From   string `json:"from"`
	Result string `json:"result"`
	To     string `json:"to"`
	Join   string `json:"join,omitempty"` // "all" or "any" for a collect
}

// foundWorkflow is a workflow of the project's own files, or a file that could
// not be read (wf is nil).
type foundWorkflow struct {
	name, kind    string
	file          string // relative to the project, e.g. ".cloche/develop.cloche"
	root, rel     string // where the file really is
	source        string
	wf            *domain.Workflow
	problem       string
	declaredIndex int // position in its file
}

var (
	workflowDeclRe = regexp.MustCompile(`(?m)^[ \t]*workflow[ \t]+([A-Za-z0-9_-]+)`)
	hostBlockRe    = regexp.MustCompile(`(?m)^[ \t]*host[ \t]*\{`)
)

// scanProjectWorkflows reads the project's .cloche files, by file name. The
// System page and the project's Workflows tab both count from it.
func scanProjectWorkflows(dir string) (found []foundWorkflow, notices []string) {
	paths, err := filepath.Glob(filepath.Join(dir, ".cloche", "*.cloche"))
	if err != nil {
		return nil, []string{"The .cloche directory could not be listed: " + err.Error()}
	}
	definedIn := map[string]string{}

	// scan reads one directory's files. root is the directory the files are
	// read within, label prefixes the file names shown. User workflows replace
	// a same-named project one instead of clashing with it.
	readName := func(user bool, path string) string {
		if user {
			return filepath.Base(path)
		}
		return ".cloche/" + filepath.Base(path)
	}
	scan := func(root, label string, paths []string, user bool) {
		for _, path := range paths {
			f := foundWorkflow{file: label + filepath.Base(path), kind: string(domain.LocationContainer),
				name: strings.TrimSuffix(filepath.Base(path), ".cloche")}
			data, realRoot, rel, err := readWithin(root, readName(user, path))
			if err != nil {
				f.problem = readProblem("workflow", f.file, err)
				found = append(found, f)
				continue
			}
			f.root, f.rel, f.source = realRoot, rel, string(data)
			parsed, err := dsl.ParseFile(f.source, dsl.WithSourceFile(path), dsl.WithAllowEmpty())
			if err != nil {
				if hostBlockRe.MatchString(f.source) {
					f.kind = string(domain.LocationHost)
				}
				f.problem = unparsable(f.file, err)
				found = append(found, f)
				continue
			}
			var declared []string
			for _, m := range workflowDeclRe.FindAllStringSubmatch(f.source, -1) {
				declared = append(declared, m[1])
			}
			names := make([]string, 0, len(parsed.Workflows))
			for name := range parsed.Workflows {
				names = append(names, name)
			}
			sort.Strings(names)
			for _, name := range names {
				if prev, dup := definedIn[name]; dup {
					if !user || strings.HasPrefix(prev, label) {
						notices = append(notices, fmt.Sprintf("Workflow %q is defined in both %s and %s. Only the first is shown; rename one of them.", name, prev, f.file))
						continue
					}
					found = slices.DeleteFunc(found, func(o foundWorkflow) bool { return o.wf != nil && o.name == name })
				}
				definedIn[name] = f.file
				w := f
				w.name, w.wf, w.kind = name, parsed.Workflows[name], string(parsed.Workflows[name].Location)
				w.declaredIndex = slices.Index(declared, name)
				found = append(found, w)
			}
		}
	}
	scan(dir, ".cloche/", paths, false)
	if userDir := config.UserDir(dir); userDir != "" {
		userPaths, _ := filepath.Glob(filepath.Join(userDir, "*.cloche"))
		userPaths = slices.DeleteFunc(userPaths, func(p string) bool { return filepath.Base(p) == module.ProjectFile })
		scan(userDir, homeRelative(userDir)+"/", userPaths, true)
	}
	return found, notices
}

func unparsable(file string, err error) string {
	return fmt.Sprintf("%s could not be read: %v. Fix the file, check it with `cloche validate`, then reload.", file, err)
}

// projectWorkflowCount counts the workflows the project's own .cloche files
// define (not built-ins or module workflows).
func projectWorkflowCount(dir string) int {
	found, _ := scanProjectWorkflows(dir)
	n := 0
	for _, f := range found {
		if f.wf != nil {
			n++
		}
	}
	return n
}

func projectModuleCount(dir string) int {
	reg, err := module.Load(dir)
	if err != nil {
		log.Printf("web: project page: loading modules of %s: %v", dir, err)
		return 0
	}
	return len(reg.Modules) + len(reg.Ignored)
}

// modulesProblem says why the modules could not be loaded, and what to do.
func modulesProblem(err error) string {
	return fmt.Sprintf("Modules could not be loaded: %v. Fix that, check with `cloche validate`, then reload.", err)
}

// workflowReader builds one request's projectWorkflowData.
type workflowReader struct {
	ctx       context.Context
	dir, slug string
	revision  func(dir, relPath string) string
	revisions map[string][2]string // file -> revision, date
	// The project's workflows by name: what a workflow step's default timeout
	// is derived from.
	project map[string]*domain.Workflow
}

func (h *Handler) projectWorkflows(ctx context.Context, dir, slug string) projectWorkflowData {
	r := &workflowReader{ctx: ctx, dir: dir, slug: slug, revision: h.fileRevision,
		revisions: map[string][2]string{}, project: map[string]*domain.Workflow{}}
	if r.revision == nil {
		r.revision = promptrev.GitRevision
	}

	data := projectWorkflowData{Workflows: []projectWorkflow{}}
	found, notices := scanProjectWorkflows(dir)
	data.Notices = notices
	for _, f := range found {
		if f.wf != nil {
			r.project[f.name] = f.wf
		}
	}
	r.sortByAge(found)
	for _, f := range found {
		w := projectWorkflow{Name: f.name, Kind: f.kind, File: f.file, Source: f.source, Problem: f.problem}
		if f.root != "" {
			w.Revision, _ = r.revisionOf(f.root, f.rel)
		}
		if f.wf != nil {
			r.fill(&w, f.wf, nil)
		}
		data.Workflows = append(data.Workflows, w)
	}
	r.addModules(&data)

	if len(data.Workflows) == 0 {
		data.Empty = emptyReason(dir)
	}
	return data
}

func emptyReason(dir string) string {
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return "No workflows were found: the project directory " + homeRelative(dir) + " does not exist. Restore it and reload, or use Remove project above."
	}
	if _, err := os.Stat(filepath.Join(dir, ".cloche")); errors.Is(err, os.ErrNotExist) {
		return "No workflows were found: " + homeRelative(dir) + " has no .cloche directory. Run `cloche init` there, then reload."
	}
	return "No workflows were found in .cloche/. Add a .cloche workflow file there (`cloche init` writes starter files and keeps existing ones), then reload."
}

// sortByAge orders the tabs by when each file first entered git history, so
// that they keep their places as the project grows. Uncommitted files follow,
// by name; workflows sharing a file keep their order in it.
func (r *workflowReader) sortByAge(found []foundWorkflow) {
	age := map[string]int{}
	out := r.git(r.dir, "log", "--reverse", "--no-renames", "--diff-filter=A", "--format=", "--name-only", "--relative", "--", ".cloche")
	for _, file := range strings.Fields(out) {
		if _, ok := age[file]; !ok {
			age[file] = len(age)
		}
	}
	rank := func(f foundWorkflow) int {
		if n, ok := age[f.file]; ok {
			return n
		}
		return len(age)
	}
	sort.SliceStable(found, func(i, j int) bool {
		a, b := found[i], found[j]
		if x, y := rank(a), rank(b); x != y {
			return x < y
		}
		if a.file != b.file {
			return a.file < b.file
		}
		return a.declaredIndex < b.declaredIndex
	})
}

// addModules appends the workflows every installed module exports.
func (r *workflowReader) addModules(data *projectWorkflowData) {
	reg, err := module.Load(r.dir)
	if err != nil {
		data.NoModules = modulesProblem(err)
		data.Notices = append(data.Notices, data.NoModules)
		return
	}
	names, mods := installedModules(reg)
	for _, name := range names {
		mod := mods[name]
		for _, export := range mod.Exports {
			w := projectWorkflow{Name: export, Kind: kindModule, Module: name, File: r.display(mod.Dir)}
			wf := mod.Workflows[export]
			switch {
			case wf == nil:
				w.Problem = fmt.Sprintf("Module %s exports %q but defines no such workflow. Fix its module.toml, or update the module, then reload.", name, export)
			default:
				w.File = r.display(wf.SourceFile)
				// A vendored module is part of the project, so it may not
				// link away from it; a local-path module lives where it likes.
				var err error
				if !mod.Local {
					_, _, err = within(r.dir, mod.Dir)
				}
				var src []byte
				var root, rel string
				if err == nil {
					src, root, rel, err = readWithin(mod.Dir, wf.SourceFile)
				}
				if err != nil {
					w.Problem = readProblem("workflow", w.File, err)
					break
				}
				w.Source = string(src)
				w.Revision, _ = r.revisionOf(root, rel)
				r.fill(&w, wf, mod)
			}
			data.Workflows = append(data.Workflows, w)
		}
	}
}

// display is a path as the page shows it: relative to the project when inside.
func (r *workflowReader) display(path string) string {
	if rel, err := filepath.Rel(r.dir, path); err == nil && filepath.IsLocal(rel) {
		return filepath.ToSlash(rel)
	}
	return homeRelative(path)
}

// fill adds the graph and steps of wf, which mod provides (nil for the
// project's own).
func (r *workflowReader) fill(w *projectWorkflow, wf *domain.Workflow, mod *module.Module) {
	w.EntryStep = wf.EntryStep
	w.Description = wf.Description
	w.TrendsURL = "/trends?" + url.Values{"project": {r.slug}, "workflow": {wf.Name}}.Encode()

	w.Wires = []projectWire{}
	for _, wire := range wf.Wiring {
		if !wire.Implicit {
			w.Wires = append(w.Wires, projectWire{From: wire.From, Result: wire.Result, To: wire.To})
		}
	}
	for _, c := range wf.Collects {
		for _, cond := range c.Conditions {
			w.Wires = append(w.Wires, projectWire{From: cond.Step, Result: cond.Result, To: c.To, Join: string(c.Mode)})
		}
	}

	for _, name := range stepOrder(wf, w.Wires) {
		w.Steps = append(w.Steps, r.step(wf.Steps[name], mod))
	}
	if len(w.Steps) == 0 {
		w.Problem = "Workflow " + wf.Name + " has no steps. Add one to " + w.File + ", then reload."
	}
}

// stepOrder lists the steps breadth first from the entry step, then any the
// wires do not reach, by name.
func stepOrder(wf *domain.Workflow, wires []projectWire) []string {
	var order []string
	seen := map[string]bool{}
	add := func(name string) {
		if wf.Steps[name] != nil && !seen[name] {
			seen[name] = true
			order = append(order, name)
		}
	}
	add(wf.EntryStep)
	for i := 0; i < len(order); i++ {
		for _, w := range wires {
			if w.From == order[i] {
				add(w.To)
			}
		}
	}
	rest := make([]string, 0, len(wf.Steps))
	for name := range wf.Steps {
		rest = append(rest, name)
	}
	sort.Strings(rest)
	for _, name := range rest {
		add(name)
	}
	return order
}

func (r *workflowReader) step(s *domain.Step, mod *module.Module) projectStep {
	out := projectStep{Name: s.Name, Description: s.Description, Type: string(s.Type), Timeout: r.timeout(s)}
	root := r.dir
	if mod != nil {
		root = mod.Dir
	}
	switch s.Type {
	case domain.StepTypeAgent:
		out.Source = s.Config["prompt"]
		if path, ok := promptrev.ResolveFile(out.Source); ok {
			r.showFile(&out, "prompt", root, path)
		}
	case domain.StepTypeWorkflow:
		out.Source = fmt.Sprintf("workflow_name = %q", s.Config["workflow_name"])
	default:
		out.Source = s.Config["run"]
		if s.Type == domain.StepTypePoll {
			out.Source = s.Config["poll"]
		}
		if path, ok := promptrev.ResolveFile(out.Source); ok {
			r.showFile(&out, "script", root, path)
		} else if scriptRoot, path := scriptOf(out.Source, r.dir, mod); path != "" {
			r.showFile(&out, "script", scriptRoot, path)
		}
	}
	return out
}

// scriptOf finds the script file a command runs: one under the project's
// .cloche/scripts/ in dir, or under the module's directory ($CLOCHE_MODULE_DIR). The
// first that exists wins; otherwise the first named, to report it missing.
func scriptOf(command, dir string, mod *module.Module) (root, path string) {
	var missingRoot, missing string
	for _, field := range strings.Fields(command) {
		field = strings.Trim(field, `"';()`)
		fileRoot, rel := dir, field
		if rest, ok := strings.CutPrefix(strings.ReplaceAll(field, "${CLOCHE_MODULE_DIR}", "$CLOCHE_MODULE_DIR"), "$CLOCHE_MODULE_DIR"); ok {
			if mod == nil {
				continue
			}
			fileRoot, rel = mod.Dir, strings.TrimLeft(strings.TrimPrefix(rest, `"`), "/")
		} else if !strings.HasPrefix(filepath.ToSlash(filepath.Clean(field)), ".cloche/scripts/") {
			continue
		}
		if info, err := os.Stat(filepath.Join(fileRoot, rel)); err == nil {
			if !info.IsDir() {
				return fileRoot, rel
			}
		} else if missing == "" {
			missingRoot, missing = fileRoot, rel
		}
	}
	return missingRoot, missing
}

// showFile makes the step show the file at path (relative to root).
func (r *workflowReader) showFile(s *projectStep, what, root, path string) {
	if root == r.dir && !filepath.IsAbs(path) {
		// A file the project lacks may come from the user's mirror of .cloche.
		if rel, ok := strings.CutPrefix(filepath.ToSlash(filepath.Clean(path)), ".cloche/"); ok {
			if u, found := config.ResolveFile(r.dir, config.UserDir(r.dir), rel); found && !strings.HasPrefix(u, r.dir+string(filepath.Separator)) {
				root, path = filepath.Dir(u), filepath.Base(u)
			}
		}
	}
	shown := path
	if !filepath.IsAbs(path) {
		shown = r.display(filepath.Join(root, path))
	}
	s.File, s.Source = shown, ""
	data, realRoot, rel, err := readWithin(root, path)
	if err != nil {
		s.Problem = readProblem(what, shown, err)
		return
	}
	s.Source = string(data)
	var date string
	s.Revision, date = r.revisionOf(realRoot, rel)
	if t, err := time.Parse(time.RFC3339, date); err == nil {
		s.Edited = shortDate(t)
		if t.Year() != time.Now().Year() {
			s.Edited = t.Format("Jan 2, 2006")
		}
	}
}

// revisionOf returns the short commit that last changed a file, marked when
// the file has changed since, and that commit's date.
func (r *workflowReader) revisionOf(root, rel string) (revision, date string) {
	key := filepath.Join(root, rel)
	if v, ok := r.revisions[key]; ok {
		return v[0], v[1]
	}
	if sha := r.revision(root, rel); sha != "" {
		revision = shortRev(sha)
		date = strings.TrimSpace(r.git(root, "show", "-s", "--format=%aI", sha))
		if r.git(root, "status", "--porcelain", "--untracked-files=no", "--", rel) != "" {
			revision += " + uncommitted changes"
		}
	}
	r.revisions[key] = [2]string{revision, date}
	return revision, date
}

// git runs a read-only git command in dir; "" when it fails (no repository).
func (r *workflowReader) git(dir string, args ...string) string {
	cmd := exec.CommandContext(r.ctx, "git", append([]string{"--no-optional-locks", "--literal-pathspecs"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return string(out)
}

// timeout is the timeout the engine applies to the step.
func (r *workflowReader) timeout(s *domain.Step) string {
	if raw := s.Config["timeout"]; raw != "" {
		if _, err := time.ParseDuration(raw); err == nil {
			return raw
		}
	}
	def := engine.DefaultStepTimeout
	if target := r.project[s.Config["workflow_name"]]; s.Type == domain.StepTypeWorkflow && target != nil {
		def = target.SumStepTimeouts(def, nil) + domain.WorkflowStepTimeoutOverhead
	}
	d := s.EffectiveTimeout(def)
	switch {
	case d >= 24*time.Hour && d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d%time.Minute == 0:
		return fmt.Sprintf("%dm", d/time.Minute)
	}
	return d.String()
}
