package features_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// Step definitions for web_redesign_foundation.feature. The L1 steps run the
// real web handler. They have no browser, so the colour, size, scroll and
// focus steps check the served stylesheet and markup; the rendered results are
// measured by internal/adapters/web/web-redesign-layout.test.js. L2 steps are
// still pending.

func init() { registerScenarios(initWebRedesignFoundationScenarios) }

func initWebRedesignFoundationScenarios(ctx *godog.ScenarioContext) {
	w := &webRedesignWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = webRedesignWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		return c, nil
	})

	ctx.Step(`^the web dashboard is serving a project in directory "([^"]*)"$`, w.serveProject)
	ctx.Step(`^the user opens the dashboard address "([^"]*)"$`, w.open)
	ctx.Step(`^the project console for "([^"]*)" is shown$`, w.projectConsoleShown)
	ctx.Step(`^the console sits under the shared header on its project page$`, w.consoleUnderHeader)
	ctx.Step(`^the console is drawn in the redesign colours$`, w.consoleUsesRedesignColours)
	ctx.Step(`^the console controls keep the sizes they had before the redesign$`, w.consoleControlsKeepSizes)
	ctx.Step(`^loading "([^"]*)", "([^"]*)", "([^"]*)" and "([^"]*)" requests nothing from any other host$`, w.noRequestsToOtherHosts)
	ctx.Step(`^the IBM Plex Sans and IBM Plex Mono fonts are served by the dashboard itself$`, w.fontsServedByDashboard)
	ctx.Step(`^the web dashboard has activity in the System pseudo-project$`, w.systemPseudoProjectHasActivity)
	ctx.Step(`^the dashboard address "([^"]*)" still shows the new "([^"]*)" page$`, w.addressStillShowsNewPage)
	ctx.Step(`^the dashboard address "([^"]*)" shows the System pseudo-project console$`, w.addressShowsSystemConsole)
	ctx.Step(`^the dashboard address "([^"]*)" shows the project console for "([^"]*)"$`, w.addressShowsProjectConsole)
}

// webRedesignWorld is one scenario's dashboard and the page it last opened.
type webRedesignWorld struct {
	store  *sqlite.Store
	server *httptest.Server
	path   string
	page   string
	css    string
	opts   []web.HandlerOption // extra options of the handler under test
}

func (w *webRedesignWorld) close() {
	if w.server != nil {
		w.server.Close()
	}
	if w.store != nil {
		w.store.Close()
	}
}

func (w *webRedesignWorld) serveProject(dir string) error {
	store, err := w.openStore()
	if err != nil {
		return err
	}
	run := domain.NewRun("run-web-redesign", "develop")
	run.ProjectDir = dir
	if err := store.CreateRun(context.Background(), run); err != nil {
		return err
	}
	return w.startServer()
}

// openStore returns the scenario's store, creating it on first use so a
// scenario can combine a project with System pseudo-project activity.
func (w *webRedesignWorld) openStore() (*sqlite.Store, error) {
	if w.store != nil {
		return w.store, nil
	}
	store, err := sqlite.NewStore(":memory:")
	w.store = store
	return store, err
}

func (w *webRedesignWorld) startServer() error {
	if w.server != nil {
		return nil
	}
	h, err := web.NewHandler(w.store, w.store, w.opts...)
	if err != nil {
		return err
	}
	w.server = httptest.NewServer(h)
	w.css, err = w.get("/static/style.css")
	return err
}

func (w *webRedesignWorld) get(path string) (string, error) {
	resp, err := http.Get(w.server.URL + path)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET %s: status %d", path, resp.StatusCode)
	}
	return string(body), nil
}

func (w *webRedesignWorld) open(path string) error {
	page, err := w.get(path)
	w.path, w.page = path, page
	return err
}

var (
	webRedesignHeaderRe  = regexp.MustCompile(`(?s)<header class="rd-header">(.*?)</header>`)
	webRedesignLinkRe    = regexp.MustCompile(`<a href="([^"]*)"([^>]*)>([^<]*)</a>`)
	webRedesignCommentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)
	webRedesignRuleRe    = regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`)
)

func (w *webRedesignWorld) header() (string, error) {
	m := webRedesignHeaderRe.FindStringSubmatch(w.page)
	if m == nil {
		return "", fmt.Errorf("%s has no redesign header", w.path)
	}
	return m[1], nil
}

type webRedesignRule struct{ selector, body string }

// rules returns the stylesheet's rules, one per selector of a selector list.
func (w *webRedesignWorld) rules() []webRedesignRule {
	var rules []webRedesignRule
	for _, m := range webRedesignRuleRe.FindAllStringSubmatch(webRedesignCommentRe.ReplaceAllString(w.css, ""), -1) {
		for _, sel := range strings.Split(m[1], ",") {
			rules = append(rules, webRedesignRule{strings.TrimSpace(sel), m[2]})
		}
	}
	return rules
}

// declared returns the value the rules for exactly this selector give prop,
// the last declaration winning.
func (w *webRedesignWorld) declared(selector, prop string) string {
	value := ""
	for _, r := range w.rules() {
		if r.selector != selector {
			continue
		}
		for _, decl := range strings.Split(r.body, ";") {
			name, v, ok := strings.Cut(decl, ":")
			if ok && strings.TrimSpace(name) == prop {
				value = strings.TrimSpace(v)
			}
		}
	}
	return value
}

func (w *webRedesignWorld) wantDeclared(selector, prop, want string) error {
	if got := w.declared(selector, prop); got != want {
		return fmt.Errorf("%s { %s } is %q, want %q", selector, prop, got, want)
	}
	return nil
}

func (w *webRedesignWorld) projectConsoleShown(slug string) error {
	// A project named after a page opens at its suffixed slug, "parent--name".
	if first := strings.SplitN(strings.TrimPrefix(w.path, "/"), "/", 2)[0]; strings.HasSuffix(first, "--"+slug) {
		slug = first
	}
	// The project's page is its Tasks tab under the project header.
	for _, want := range []string{`class="pp-tabs"`, `aria-current="page">Tasks <`, `<a href="/` + slug + `"`} {
		if !strings.Contains(w.page, want) {
			return fmt.Errorf("%s is not the %q project page: missing %s", w.path, slug, want)
		}
	}
	return nil
}

func (w *webRedesignWorld) consoleUnderHeader() error {
	header, tabs := strings.Index(w.page, `class="rd-header"`), strings.Index(w.page, `class="pp-tabs"`)
	if header < 0 || tabs < header {
		return fmt.Errorf("the project page has no shared header above it")
	}
	return nil
}

func (w *webRedesignWorld) consoleUsesRedesignColours() error {
	if !strings.Contains(w.page, `href="/static/style.css"`) {
		return fmt.Errorf("console does not load the shared stylesheet")
	}
	for token, value := range map[string]string{
		"--bg": "#0f1412", "--pnl": "#151b18", "--pnl2": "#1b2320",
		"--ln": "#26302b", "--ln-strong": "#3a4640",
		"--tx": "#d8ded9", "--tx2": "#aab5ae", "--mu": "#8a968f",
		"--ac": "#e0a458", "--ac-text": "#e9b877",
		"--ok": "#6fcf97", "--ok-bg": "#12301f", "--ok-fg": "#86d9a8",
		"--bad": "#ef7c72", "--bad-bg": "#3a1a17", "--bad-fg": "#f5a39b",
		"--warn-bg": "#3a2c16", "--warn-fg": "#e9b877",
		"--run": "#5aa9ff", "--info-bg": "#16293f", "--info-fg": "#8cc2ff",
	} {
		if err := w.wantDeclared(":root", token, value); err != nil {
			return err
		}
	}
	return nil
}

// consoleControlsKeepSizes checks that the redesign's sizing rules cannot
// reach the console: they are all scoped to .rd, and the console's own button
// rules are as they were.
func (w *webRedesignWorld) consoleControlsKeepSizes() error {
	shared := regexp.MustCompile(`\.(lnk|pill|panel|row|num)($|[^-\w])`)
	for _, r := range w.rules() {
		if (shared.MatchString(r.selector) || strings.Contains(r.body, "min-height: 44px")) &&
			!strings.HasPrefix(r.selector, ".rd") {
			return fmt.Errorf("redesign rule %q is not scoped to .rd", r.selector)
		}
	}
	for _, want := range []struct{ selector, prop, value string }{
		{".btn", "padding", "0.35em 0.75em"},
		{".btn", "font-size", "var(--fs-sm)"},
		{".btn", "min-height", ""},
		{".mono", "font-size", "var(--fs-sm)"},
	} {
		if err := w.wantDeclared(want.selector, want.prop, want.value); err != nil {
			return err
		}
	}
	return nil
}

// noHorizontalScroll checks that nothing on the pages demands more than the
// viewport: the header wraps, panels scroll their own content, and only the
// row grid (inside a panel) has a larger fixed width.
func (w *webRedesignWorld) noHorizontalScroll(first, second, third string, width int) error {
	for _, path := range []string{first, second, third} {
		if err := w.open(path); err != nil {
			return err
		}
		if !strings.Contains(w.page, `content="width=device-width, initial-scale=1"`) {
			return fmt.Errorf("%s has no device-width viewport", path)
		}
	}
	if err := w.wantDeclared(".rd-header", "flex-wrap", "wrap"); err != nil {
		return err
	}
	if err := w.wantDeclared(".rd .panel", "overflow-x", "auto"); err != nil {
		return err
	}
	fixed := regexp.MustCompile(`(?:^|;)\s*(?:min-)?width:\s*(\d+)px`)
	for _, r := range w.rules() {
		if !strings.HasPrefix(r.selector, ".rd") {
			continue
		}
		for _, m := range fixed.FindAllStringSubmatch(r.body, -1) {
			if n, _ := strconv.Atoi(m[1]); n > width {
				return fmt.Errorf("%s is %dpx wide, more than the %dpx screen", r.selector, n, width)
			}
		}
	}
	return nil
}

// webRedesignRefRe finds the addresses a page or stylesheet makes the browser
// load or follow.
var webRedesignRefRe = regexp.MustCompile(`(?:\b(?:href|src)="|url\("?|@import\s+"?)([^"')\s;]+)`)

func (w *webRedesignWorld) noRequestsToOtherHosts(first, second, third, fourth string) error {
	scripts := regexp.MustCompile(`<script src="([^"]+)"`)
	assets := map[string]bool{"/static/style.css": true}
	for _, path := range []string{first, second, third, fourth} {
		if err := w.open(path); err != nil {
			return err
		}
		if err := webRedesignAllLocal(path, w.page); err != nil {
			return err
		}
		for _, m := range scripts.FindAllStringSubmatch(w.page, -1) {
			assets[m[1]] = true
		}
	}
	remote := regexp.MustCompile(`["'\x60](?:https?:)?//[\w.-]+\.[a-z]{2,}`)
	for asset := range assets {
		body, err := w.get(asset)
		if err != nil {
			return err
		}
		if strings.HasSuffix(asset, ".css") {
			if err := webRedesignAllLocal(asset, body); err != nil {
				return err
			}
			continue
		}
		// The SVG namespace is an identifier, never fetched.
		body = strings.ReplaceAll(body, "'http://www.w3.org/2000/svg'", "")
		if m := remote.FindString(body); m != "" {
			return fmt.Errorf("%s names another host: %s", asset, m)
		}
	}
	return nil
}

func webRedesignAllLocal(from, body string) error {
	for _, m := range webRedesignRefRe.FindAllStringSubmatch(body, -1) {
		ref, err := url.Parse(m[1])
		if err != nil {
			return err
		}
		if ref.Host != "" || ref.Scheme != "" {
			return fmt.Errorf("%s loads %s", from, m[1])
		}
	}
	return nil
}

func (w *webRedesignWorld) fontsServedByDashboard() error {
	for _, family := range []string{"IBM Plex Sans", "IBM Plex Mono"} {
		face := regexp.MustCompile(`@font-face\s*\{[^}]*"` + family + `"[^}]*url\("(/static/fonts/[^"]+)"\)`)
		files := face.FindAllStringSubmatch(w.css, -1)
		if len(files) == 0 {
			return fmt.Errorf("no self-hosted @font-face for %s", family)
		}
		for _, m := range files {
			if _, err := w.get(m[1]); err != nil {
				return err
			}
		}
	}
	return nil
}

func (w *webRedesignWorld) systemPseudoProjectHasActivity() error {
	store, err := w.openStore()
	if err != nil {
		return err
	}
	// A run with no ProjectDir belongs to the System pseudo-project.
	// A user-initiated task, so the System project has a Task page to open.
	ctx := context.Background()
	task := &domain.Task{ID: "user-6ve8", Title: "develop (user-initiated)", Source: domain.TaskSourceUserInitiated, CreatedAt: time.Now()}
	if err := store.SaveTask(ctx, task); err != nil {
		return err
	}
	run := domain.NewRun("run-web-redesign-system", "develop")
	run.TaskID = task.ID
	if err := store.CreateRun(ctx, run); err != nil {
		return err
	}
	w.opts = append(w.opts, web.WithTaskStore(store))
	return w.startServer()
}

// userSwitchesTabAndReloads reloads the Task page with another tab selected:
// the task lives in the address, so the server must find it again.
func (w *webRedesignWorld) userSwitchesTabAndReloads() error {
	return w.open(strings.Replace(w.path, "tab=runs", "tab=tasks", 1))
}

// consoleLinksStartWith checks the address and that the System project is
// still listed under its own slug.
func (w *webRedesignWorld) consoleLinksStartWith(prefix string) error {
	if !strings.HasPrefix(w.path, prefix+"/") {
		return fmt.Errorf("address %q does not start with %s", w.path, prefix)
	}
	if !strings.Contains(w.page, `href="`+prefix) {
		return fmt.Errorf("%s has no link under %s", w.path, prefix)
	}
	projects, err := w.get("/api/projects")
	if err != nil {
		return err
	}
	if !strings.Contains(projects, `"slug":"`+strings.TrimPrefix(prefix, "/")+`"`) {
		return fmt.Errorf("/api/projects has no %s tab: %s", prefix, projects)
	}
	return nil
}

func (w *webRedesignWorld) addressStillShowsNewPage(path, page string) error {
	if err := w.open(path); err != nil {
		return err
	}
	// Each page renders its own <h1> under the shared header.
	if !strings.Contains(w.page, "<h1>"+page+"</h1>") {
		return fmt.Errorf("%s is not the %s page", path, page)
	}
	return nil
}

// addressShowsSystemConsole: the System pseudo-project has no project page of
// its own now; its address leads to the System page.
func (w *webRedesignWorld) addressShowsSystemConsole(path string) error {
	if err := w.open(path); err != nil {
		return err
	}
	if !strings.Contains(w.page, "<h1>System</h1>") {
		return fmt.Errorf("%s does not lead to the System page", path)
	}
	return nil
}

func (w *webRedesignWorld) addressShowsProjectConsole(path, name string) error {
	if err := w.open(path); err != nil {
		return err
	}
	if !strings.Contains(w.page, "<title>"+name) {
		return fmt.Errorf("%s is not the console for %q", path, name)
	}
	return w.projectConsoleShown(strings.TrimPrefix(path, "/"))
}
