package features_test

import (
	"context"
	"fmt"
	"html"
	"maps"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/adapters/web/systemtest"
	"github.com/swordsmanluke/cloche/internal/module"
)

func init() { registerScenarios(initProjectModulesTableScenarios) }

// The scenarios run the real handler over HTTP on a real daemon and load the
// pages with their scripts in jsdom, like the project page scenarios (ppWorld).
// With no browser the overflow step checks the served stylesheet.
func initProjectModulesTableScenarios(ctx *godog.ScenarioContext) {
	w := &pmWorld{page: &ppWorld{}}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		w.page.close()
		*w.page = ppWorld{}
		w.installed = nil
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.page.close()
		return c, nil
	})

	// L1: the table and its workflow chips
	ctx.Step(`^a modules tab daemon with a project "([^"]*)" that has these modules installed:$`, w.daemon)
	ctx.Step(`^the visitor opens the modules tab of "([^"]*)"$`, w.open)
	ctx.Step(`^the modules tab columns are "([^"]*)"$`, w.columnsAre)
	ctx.Step(`^the modules tab lists each installed module with its name, a description, its workflow chips and its requirements$`, w.listsInstalled)
	ctx.Step(`^the modules tab count equals the number of rows$`, w.countEqualsRows)
	ctx.Step(`^the modules tab has no project picker$`, w.page.noPicker)
	ctx.Step(`^the System page shows no modules table$`, w.systemHasNone)
	ctx.Step(`^the visitor follows the modules tab chip "([^"]*)" in the "([^"]*)" row$`, w.followChip)
	ctx.Step(`^the project's Workflows tab is shown with the "([^"]*)" toggle chosen$`, w.toggleChosen)
	ctx.Step(`^the graph shown from the modules tab is "([^"]*)" from "([^"]*)"$`, w.graphIs)
	ctx.Step(`^the visitor follows a modules tab link to workflow "([^"]*)" of module "([^"]*)" in "([^"]*)"$`, w.followUnknown)
	ctx.Step(`^the project's Workflows tab shows the same view as when opened without a link target$`, w.defaultView)
	ctx.Step(`^at widths 375 and 1440 pixels the modules table scrolls inside its panel and the page does not overflow$`, w.noOverflow)
	ctx.Step(`^every modules tab Bound pill states "All N bound", "N of M" or "Not bound" in words$`, w.pillsInWords)

	// L2: the project's real modules
	ctx.Step(`^the modules tab project "([^"]*)" also has a local path module "([^"]*)" described as "([^"]*)" providing "([^"]*)" with no requirements$`, w.addPathModule)
	ctx.Step(`^the modules tab lists the same modules in the same order as "cloche module list"$`, w.matchesModuleList)
	ctx.Step(`^each modules tab row shows the description, workflows and requirements its module declares$`, w.rowsMatchManifests)
	ctx.Step(`^the modules tab row "([^"]*)" shows a dash under Requires$`, w.dashUnderRequires)
	ctx.Step(`^a modules tab project "([^"]*)" with no modules installed$`, w.emptyProject)
	ctx.Step(`^the modules tab says there are no modules and suggests "([^"]*)"$`, w.saysNone)
	ctx.Step(`^the modules tab count is (\d+)$`, w.countIs)
	ctx.Step(`^the "([^"]*)" module of modules tab project "([^"]*)" has a broken module\.toml$`, w.breakManifest)
	ctx.Step(`^the modules tab shows why the modules could not be loaded and suggests "([^"]*)"$`, w.saysWhy)
	ctx.Step(`^the modules tab does not claim there are no modules$`, w.doesNotSayNone)

	// L3: real bind resolution
	ctx.Step(`^modules tab project "([^"]*)" binds every "([^"]*)" workflow$`, w.bindEvery)
	ctx.Step(`^modules tab project "([^"]*)" binds "([^"]*)" and "([^"]*)" to "([^"]*)"$`, w.bindTwo)
	ctx.Step(`^the modules tab Bound pills read:$`, w.pillsRead)
	ctx.Step(`^the modules tab pill "([^"]*)" is muted$`, w.pillMuted)
	ctx.Step(`^modules tab project "([^"]*)" binds "([^"]*)" with (.+)$`, w.bindWith)
	ctx.Step(`^the modules tab Bound pill for "([^"]*)" reads "([^"]*)"$`, w.pillReads)
}

type pmModule struct {
	name, requires string
	workflows      []string
}

type pmWorld struct {
	page      *ppWorld // the daemon and the page being looked at
	installed []pmModule
}

func (w *pmWorld) daemon(project string, table *godog.Table) error {
	p := w.page
	var err error
	if p.d, err = systemtest.New(web.DaemonInfo{Version: "v0.0.0", Addr: "localhost:8080"}); err != nil {
		return err
	}
	p.server = httptest.NewServer(p.d.Handler)
	p.project = project
	if err := p.d.AddProject(systemtest.Project{Name: project}); err != nil {
		return err
	}
	for _, row := range table.Rows[1:] {
		m := pmModule{name: row.Cells[0].Value, requires: row.Cells[2].Value,
			workflows: strings.Split(row.Cells[1].Value, ", ")}
		w.installed = append(w.installed, m)
		if err := w.install(project, m); err != nil {
			return err
		}
	}
	return nil
}

// install vendors the module into the project and records it in modules.lock,
// as `cloche module add` does. In the requires column the
// upper-case names are env vars (credentials), the rest binaries.
func (w *pmWorld) install(project string, m pmModule) error {
	dir := filepath.Join(w.page.d.Dir(project), ".cloche", "modules", m.name)
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var requires, credentials, exports []string
	for _, r := range strings.Split(m.requires, " · ") {
		if r == strings.ToUpper(r) {
			credentials = append(credentials, fmt.Sprintf("%q", r))
		} else {
			requires = append(requires, fmt.Sprintf("%q", r))
		}
	}
	for _, name := range m.workflows {
		exports = append(exports, fmt.Sprintf("%q", name))
		src := fmt.Sprintf("workflow %s {\n  host {}\n  step work {\n    run     = \"true\"\n    results = [success]\n  }\n  work:success -> done\n}\n", name)
		if err := os.WriteFile(filepath.Join(dir, name+".cloche"), []byte(src), 0o644); err != nil {
			return err
		}
	}
	// The interfaces the real modules declare, so `bind qa = saga` covers saga.
	iface := map[string]string{"saga": "qa", "beads-tasks": "tasks", "github-tasks": "tasks"}[m.name]
	manifest := fmt.Sprintf("name = %q\ninterface = %q\ndescription = \"The %s module\"\nexports = [%s]\nrequires = [%s]\ncredentials = [%s]\n",
		m.name, iface, m.name, strings.Join(exports, ", "), strings.Join(requires, ", "), strings.Join(credentials, ", "))
	if err := os.WriteFile(filepath.Join(dir, "module.toml"), []byte(manifest), 0o644); err != nil {
		return err
	}
	root := w.page.d.Dir(project)
	entries, err := module.ReadLock(root)
	if err != nil {
		return err
	}
	return module.WriteLock(root, append(entries, module.LockEntry{Name: m.name, Source: "https://example.com/" + m.name + ".git"}))
}

func (w *pmWorld) open(project string) error { return w.page.load("/" + project + "/modules") }

var (
	pmHeadRe = regexp.MustCompile(`<span role="columnheader">([^<]*)</span>`)
	pmRowRe  = regexp.MustCompile(`(?s)data-module="([^"]*)">\s*<div role="row" class="row pm-row">\s*<span role="cell" class="pm-module"><b>[^<]*</b><span class="pm-desc">([^<]*)</span></span>\s*` +
		`<span role="cell" class="pm-chips">(.*?)</span>\s*<span role="cell"><span class="pill pm-bound [\w-]+">([^<]*)</span></span>\s*` +
		`<span role="cell" class="mono pm-requires">([^<]*)</span>`)
	pmChipRe = regexp.MustCompile(`<a class="btn pm-chip" href="([^"]*)" data-workflow="[^"]*">([^<]*)</a>`)
)

type pmRow struct {
	name, description, pill, requires string
	chips                             []string
	hrefs                             map[string]string
}

func (w *pmWorld) rows() []pmRow {
	var rows []pmRow
	for _, m := range pmRowRe.FindAllStringSubmatch(w.page.page, -1) {
		row := pmRow{name: m[1], description: m[2], pill: m[4], requires: html.UnescapeString(m[5]), hrefs: map[string]string{}}
		for _, c := range pmChipRe.FindAllStringSubmatch(m[3], -1) {
			row.chips = append(row.chips, c[2])
			row.hrefs[c[2]] = html.UnescapeString(c[1])
		}
		rows = append(rows, row)
	}
	return rows
}

func (w *pmWorld) columnsAre(list string) error {
	var got []string
	for _, m := range pmHeadRe.FindAllStringSubmatch(w.page.page, -1) {
		got = append(got, m[1])
	}
	if strings.Join(got, ", ") != list {
		return fmt.Errorf("columns %v, want %s", got, list)
	}
	return nil
}

func (w *pmWorld) listsInstalled() error {
	rows := w.rows()
	for _, m := range w.installed {
		i := slices.IndexFunc(rows, func(r pmRow) bool { return r.name == m.name })
		if i < 0 {
			return fmt.Errorf("no row for %s", m.name)
		}
		if r := rows[i]; r.description == "" || !slices.Equal(r.chips, m.workflows) || r.requires != m.requires {
			return fmt.Errorf("row %+v, want %+v", r, m)
		}
	}
	return nil
}

func (w *pmWorld) countEqualsRows() error {
	_, count, err := w.page.tab("Modules")
	if err == nil && (count != len(w.rows()) || count == 0) {
		err = fmt.Errorf("tab counts %d, table has %d rows", count, len(w.rows()))
	}
	return err
}

func (w *pmWorld) systemHasNone() error {
	code, page, err := w.page.get("/system?idle=1")
	if err != nil {
		return err
	}
	if code != 200 || strings.Contains(page, "pm-row") || strings.Contains(page, "Provides these workflows") {
		return fmt.Errorf("System (%d) shows a modules table", code)
	}
	return nil
}

func (w *pmWorld) followChip(workflow, module string) error {
	for _, r := range w.rows() {
		if href := r.hrefs[workflow]; r.name == module && href != "" {
			return w.page.load(href)
		}
	}
	return fmt.Errorf("no chip %s in the %s row", workflow, module)
}

func (w *pmWorld) toggleChosen(kind string) error {
	if !strings.HasPrefix(w.page.path, "/"+w.page.project+"/workflows") || w.page.view.ChosenKind != kind {
		return fmt.Errorf("%s has %q chosen", w.page.path, w.page.view.ChosenKind)
	}
	return nil
}

func (w *pmWorld) graphIs(workflow, module string) error {
	v := w.page.view
	if v.ChosenWorkflow != module+"/"+workflow || !strings.Contains(v.FilePath, "modules/"+module+"/"+workflow+".cloche") || len(v.GraphSteps) == 0 {
		return fmt.Errorf("chosen %q, path %q, steps %v", v.ChosenWorkflow, v.FilePath, v.GraphSteps)
	}
	return nil
}

func (w *pmWorld) followUnknown(workflow, module, project string) error {
	return w.page.load("/" + project + "/workflows?module=" + module + "&workflow=" + workflow)
}

func (w *pmWorld) defaultView() error {
	linked := w.page.view
	if err := w.page.load("/" + w.page.project + "/workflows"); err != nil {
		return err
	}
	plain := w.page.view
	if linked.ChosenKind != plain.ChosenKind || linked.ChosenWorkflow != plain.ChosenWorkflow ||
		linked.FilePath != plain.FilePath || !slices.Equal(linked.GraphSteps, plain.GraphSteps) || len(plain.GraphSteps) == 0 {
		return fmt.Errorf("linked view %q %q %q, plain view %q %q %q", linked.ChosenKind, linked.ChosenWorkflow, linked.FilePath,
			plain.ChosenKind, plain.ChosenWorkflow, plain.FilePath)
	}
	return nil
}

func (w *pmWorld) noOverflow() error {
	if !regexp.MustCompile(`(?s)<section class="panel" aria-label="Modules"[^>]*>\s*<div role="table"`).MatchString(w.page.page) {
		return fmt.Errorf("the table is not inside a panel")
	}
	_, css, err := w.page.get("/static/style.css")
	if err != nil {
		return err
	}
	for _, rule := range []string{
		`\.rd \.panel \{[^}]*min-width: 0;[^}]*overflow-x: auto`, // the panel scrolls, not the page
		`\.rd \.pm-row \{[^}]*--row-min: \d+px`,
		`\.rd \.pm-chips \{[^}]*flex-wrap: wrap`,
	} {
		if !regexp.MustCompile(rule).MatchString(css) {
			return fmt.Errorf("stylesheet lacks %s", rule)
		}
	}
	return nil
}

func (w *pmWorld) pillsInWords() error {
	rows := w.rows()
	words := regexp.MustCompile(`^(All \d+ bound|\d+ of \d+|Not bound)$`)
	for _, r := range rows {
		if !words.MatchString(r.pill) {
			return fmt.Errorf("%s pill reads %q", r.name, r.pill)
		}
	}
	if len(rows) == 0 {
		return fmt.Errorf("no pills")
	}
	return nil
}

func (w *pmWorld) addPathModule(project, name, description, workflow string) error {
	dir := filepath.Join(w.page.d.Root, "local-modules", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for file, content := range map[string]string{
		"module.toml":        fmt.Sprintf("name = %q\ndescription = %q\nexports = [%q]\n", name, description, workflow),
		workflow + ".cloche": fmt.Sprintf("workflow %s {\n  host {}\n  step work {\n    run     = \"true\"\n    results = [success]\n  }\n  work:success -> done\n}\n", workflow),
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
			return err
		}
	}
	_, err := module.Add(w.page.d.Dir(project), module.Spec{Path: dir})
	return err
}

// matchesModuleList compares the rows with the names the real CLI prints.
func (w *pmWorld) matchesModuleList() error {
	bin, err := questionsBinary()
	if err != nil {
		return err
	}
	out, err := exec.Command(bin, "module", "list", "--project", w.page.d.Dir(w.page.project)).CombinedOutput()
	if err != nil {
		return fmt.Errorf("cloche module list: %v\n%s", err, out)
	}
	var listed, shown []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n")[1:] {
		listed = append(listed, strings.Fields(line)[0])
	}
	for _, r := range w.rows() {
		shown = append(shown, r.name)
	}
	if len(listed) == 0 || !slices.Equal(listed, shown) {
		return fmt.Errorf("table shows %v, cloche module list %v", shown, listed)
	}
	return nil
}

// rowsMatchManifests compares each row with its module.toml on disk.
func (w *pmWorld) rowsMatchManifests() error {
	reg, err := module.Load(w.page.d.Dir(w.page.project))
	if err != nil {
		return err
	}
	// Installed modules: the loaded ones and those nothing binds.
	mods := maps.Clone(reg.Modules)
	maps.Copy(mods, reg.Ignored)
	rows := w.rows()
	if len(rows) != len(mods) {
		return fmt.Errorf("%d rows for %d modules", len(rows), len(mods))
	}
	for _, r := range rows {
		m := mods[r.name]
		if m == nil {
			return fmt.Errorf("row %q is not an installed module", r.name)
		}
		requires := strings.Join(slices.Concat(m.Requires, m.Credentials), " · ")
		if requires == "" {
			requires = "—"
		}
		if html.UnescapeString(r.description) != m.Description || !slices.Equal(r.chips, m.Exports) || r.requires != requires {
			return fmt.Errorf("row %+v, manifest %+v", r, m.Manifest)
		}
	}
	return nil
}

func (w *pmWorld) dashUnderRequires(name string) error {
	for _, r := range w.rows() {
		if r.name == name {
			if r.requires != "—" {
				return fmt.Errorf("%s requires %q", name, r.requires)
			}
			return nil
		}
	}
	return fmt.Errorf("no row for %s", name)
}

// emptyProject adds a project and removes the tracker module it comes with.
func (w *pmWorld) emptyProject(project string) error {
	if err := w.page.d.AddProject(systemtest.Project{Name: project}); err != nil {
		return err
	}
	w.page.project = project
	cloche := filepath.Join(w.page.d.Dir(project), ".cloche")
	if err := os.Remove(filepath.Join(cloche, "project.cloche")); err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(cloche, "modules"))
}

func (w *pmWorld) saysNone(command string) error {
	if !strings.Contains(w.page.page, "This project has no modules") || !strings.Contains(w.page.page, command) || len(w.rows()) != 0 {
		return fmt.Errorf("no empty state suggesting %q", command)
	}
	return nil
}

func (w *pmWorld) countIs(want int) error {
	_, count, err := w.page.tab("Modules")
	if err == nil && count != want {
		err = fmt.Errorf("tab counts %d, want %d", count, want)
	}
	return err
}

func (w *pmWorld) breakManifest(name, project string) error {
	return os.WriteFile(filepath.Join(w.page.d.Dir(project), ".cloche", "modules", name, "module.toml"), []byte("name = \n"), 0o644)
}

func (w *pmWorld) saysWhy(command string) error {
	for _, want := range []string{"Modules could not be loaded", "module.toml", command} {
		if !strings.Contains(w.page.page, want) {
			return fmt.Errorf("the page does not say %q", want)
		}
	}
	return nil
}

func (w *pmWorld) doesNotSayNone() error {
	if strings.Contains(w.page.page, "This project has no modules") {
		return fmt.Errorf("the page claims there are no modules")
	}
	return nil
}

// writeCloche writes a file of the project's .cloche directory.
func (w *pmWorld) writeCloche(project, file, content string) error {
	return os.WriteFile(filepath.Join(w.page.d.Dir(project), ".cloche", file), []byte(content), 0o644)
}

// addBinds appends to project.cloche, which already binds list-tasks.
func (w *pmWorld) addBinds(project, binds string) error {
	path := filepath.Join(w.page.d.Dir(project), ".cloche", "project.cloche")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, binds...), 0o644)
}

func (w *pmWorld) bindEvery(project, name string) error {
	for _, m := range w.installed {
		if m.name != name {
			continue
		}
		var binds strings.Builder
		for _, wf := range m.workflows {
			fmt.Fprintf(&binds, "bind %s = %s\n", wf, name)
		}
		return w.addBinds(project, binds.String())
	}
	return fmt.Errorf("module %s is not installed", name)
}

func (w *pmWorld) bindTwo(project, first, second, name string) error {
	return w.addBinds(project, fmt.Sprintf("bind %s = %s\nbind %s = %s\n", first, name, second, name))
}

// bindWith binds the module in the place the example names.
func (w *pmWorld) bindWith(project, name, how string) error {
	const caller = "workflow caller {\n  host {}\n%s  step ask {\n    workflow_name = \"ask\"\n%s  }\n  ask:success -> done\n  ask:fail -> abort\n}\n"
	bind := "bind ask = " + name + "\n"
	switch how {
	case "an interface bind in project.cloche":
		return w.addBinds(project, "bind qa = "+name+"\n")
	case "one workflow bound for a whole file":
		return w.writeCloche(project, "caller.cloche", bind+fmt.Sprintf(caller, "", ""))
	case "one workflow bound inside a workflow":
		return w.writeCloche(project, "caller.cloche", fmt.Sprintf(caller, bind, ""))
	case "one workflow bound on a single step":
		return w.writeCloche(project, "caller.cloche", fmt.Sprintf(caller, "", bind))
	}
	return fmt.Errorf("unknown bind %q", how)
}

func (w *pmWorld) pillReads(name, pill string) error {
	for _, r := range w.rows() {
		if r.name == name {
			if r.pill != pill {
				return fmt.Errorf("%s pill reads %q, want %q", name, r.pill, pill)
			}
			return nil
		}
	}
	return fmt.Errorf("no row for %s", name)
}

func (w *pmWorld) pillsRead(table *godog.Table) error {
	for _, row := range table.Rows[1:] {
		if err := w.pillReads(row.Cells[0].Value, row.Cells[1].Value); err != nil {
			return err
		}
	}
	return nil
}

func (w *pmWorld) pillMuted(pill string) error {
	if !strings.Contains(w.page.page, `<span class="pill pm-bound p-mute">`+pill+`</span>`) {
		return fmt.Errorf("no muted pill %q", pill)
	}
	return nil
}
