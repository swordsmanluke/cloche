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
	ctx.Step(`^at widths 375 and 1440 pixels the modules table scrolls inside its panel and the page does not overflow$`, w.noOverflow)
	ctx.Step(`^every modules tab Bound pill states "All N bound", "N of M" or "Not bound" in words$`, w.pillsInWords)

	// L2: the project's real modules

	// L3: real bind resolution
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
