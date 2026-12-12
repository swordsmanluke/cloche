package features_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initUnusedJSONAPIsDocsScenarios) }

const (
	unusedSubTitle = "Endpoints with no in-repo caller"
	unusedBaseRef  = "cloche-base"
)

type unusedAPIWorld struct {
	doc     string // whole web-dashboard.md
	section string // text being read (JSON API section or subsection)
}

func (w *unusedAPIWorld) loadDoc() error {
	b, err := os.ReadFile(filepath.Join(removalRepoRoot(), "docs/web-dashboard.md"))
	if err != nil {
		return err
	}
	w.doc = string(b)
	return nil
}

// headingBody returns the text under a heading until the next heading of the
// same or higher level.
func headingBody(doc, title string) (string, error) {
	lines := strings.Split(doc, "\n")
	for i, l := range lines {
		t := strings.TrimLeft(l, "#")
		level := len(l) - len(t)
		if level == 0 || strings.TrimSpace(t) != title {
			continue
		}
		var out []string
		for _, n := range lines[i+1:] {
			nt := strings.TrimLeft(n, "#")
			if nl := len(n) - len(nt); nl > 0 && nl <= level && strings.HasPrefix(nt, " ") {
				break
			}
			out = append(out, n)
		}
		return strings.Join(out, "\n"), nil
	}
	return "", fmt.Errorf("heading %q not found in docs/web-dashboard.md", title)
}

func (w *unusedAPIWorld) openJSONAPI() (err error) {
	w.section, err = headingBody(w.doc, "JSON API")
	return
}

func (w *unusedAPIWorld) openSub() (err error) {
	w.section, err = headingBody(w.doc, unusedSubTitle)
	return
}

func (w *unusedAPIWorld) hasSubsection() error {
	for _, l := range strings.Split(w.section, "\n") {
		if strings.HasPrefix(l, "### ") && strings.TrimSpace(l[4:]) == unusedSubTitle {
			return nil
		}
	}
	return fmt.Errorf("JSON API section has no ### %q subsection", unusedSubTitle)
}

func (w *unusedAPIWorld) lists(paths ...string) error {
	for _, p := range paths {
		if !strings.Contains(w.section, "`"+p+"`") {
			return fmt.Errorf("subsection does not list %s", p)
		}
	}
	return nil
}

func (w *unusedAPIWorld) contains(subs ...string) error {
	flat := strings.Join(strings.Fields(w.section), " ")
	for _, s := range subs {
		if !strings.Contains(flat, s) {
			return fmt.Errorf("subsection does not say %q", s)
		}
	}
	return nil
}

var listedEndpointRe = regexp.MustCompile("`((?:GET|POST|DELETE|PUT) /[^`]*)`")

func (w *unusedAPIWorld) listedAreRoutes() error {
	b, err := os.ReadFile(filepath.Join(removalRepoRoot(), "internal/adapters/web/handler.go"))
	if err != nil {
		return err
	}
	routes := string(b)
	ms := listedEndpointRe.FindAllStringSubmatch(w.section, -1)
	if len(ms) == 0 {
		return fmt.Errorf("subsection lists no `METHOD /path` endpoints")
	}
	for _, m := range ms {
		if !strings.Contains(routes, `h.route("`+m[1]+`"`) {
			return fmt.Errorf("%s is not a registered route in handler.go", m[1])
		}
	}
	return nil
}

func (w *unusedAPIWorld) stableSentence() error {
	flat := strings.Join(strings.Fields(w.doc), " ")
	i := strings.Index(flat, "JSON endpoints remain stable")
	if i < 0 {
		return fmt.Errorf(`no sentence saying the JSON endpoints "remain stable"`)
	}
	rest := flat[i:]
	if j := strings.Index(rest, ":"); j >= 0 {
		rest = rest[:j]
	}
	w.section = rest
	return nil
}

func (w *unusedAPIWorld) sentenceRefers() error {
	if !strings.Contains(w.section, unusedSubTitle) || !strings.Contains(w.section, "#endpoints-with-no-in-repo-caller") {
		return fmt.Errorf("stable sentence %q does not link to the %q subsection", w.section, unusedSubTitle)
	}
	return nil
}

func unusedGit(args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", removalRepoRoot()}, args...)...).CombinedOutput()
	return string(out), err
}

// unusedGrep greps a ref; git grep exits 1 when nothing matches, which is not an error.
func unusedGrep(pat, ref string) (string, error) {
	out, err := unusedGit("grep", "-hE", pat, ref, "--", "internal/adapters/web", "test/regression")
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("git grep %s %s: %v: %s", pat, ref, err, out)
	}
	return out, nil
}

func (w *unusedAPIWorld) baseExists() error {
	if _, err := unusedGit("rev-parse", "--verify", unusedBaseRef+"^{commit}"); err != nil {
		return fmt.Errorf("base ref %s not available", unusedBaseRef)
	}
	return nil
}

func (w *unusedAPIWorld) nothingRemoved() error {
	// Files: no tracked web handler/test file deleted.
	out, err := unusedGit("diff", "--name-status", "--diff-filter=DR", unusedBaseRef+"..HEAD", "--", "internal/adapters/web", "test", "features")
	if err != nil {
		return fmt.Errorf("git diff: %v: %s", err, out)
	}
	if strings.TrimSpace(out) != "" {
		return fmt.Errorf("files removed or renamed since base:\n%s", out)
	}
	// Routes: every base route line still present.
	removed := func(prefix string, pathspec string, re *regexp.Regexp) error {
		d, err := unusedGit("diff", "-U0", unusedBaseRef+"..HEAD", "--", pathspec)
		if err != nil {
			return fmt.Errorf("git diff: %v: %s", err, d)
		}
		for _, l := range strings.Split(d, "\n") {
			if strings.HasPrefix(l, "-") && !strings.HasPrefix(l, "---") && re.MatchString(l) {
				return fmt.Errorf("%s removed: %s", prefix, l)
			}
		}
		return nil
	}
	if err := removed("route", "internal/adapters/web/handler.go", regexp.MustCompile(`h\.route(Handler)?\(`)); err != nil {
		return err
	}
	if err := removed("handler/test func", "internal/adapters/web", regexp.MustCompile(`^-func `)); err != nil {
		return err
	}
	// Tests/handlers moved within a file would show as -func +func; check by name.
	for _, pat := range []string{`^func \(h \*Handler\) handleAPI`, `^func Test`} {
		before, err := unusedGrep(pat, unusedBaseRef)
		if err != nil {
			return err
		}
		after, err := unusedGrep(pat, "HEAD")
		if err != nil {
			return err
		}
		for _, l := range strings.Split(strings.TrimSpace(before), "\n") {
			if l != "" && !strings.Contains(after, l) {
				return fmt.Errorf("removed since base: %s", l)
			}
		}
	}
	return nil
}

func initUnusedJSONAPIsDocsScenarios(ctx *godog.ScenarioContext) {
	w := &unusedAPIWorld{}
	ctx.Step(`^the web dashboard documentation$`, w.loadDoc)
	ctx.Step(`^a reader opens the "JSON API" section$`, w.openJSONAPI)
	ctx.Step(`^it contains a subsection titled "Endpoints with no in-repo caller"$`, w.hasSubsection)
	ctx.Step(`^a reader opens the "Endpoints with no in-repo caller" subsection$`, w.openSub)
	ctx.Step(`^it lists the step output and step input endpoints$`, func() error {
		return w.lists("GET /api/runs/{id}/steps/{step}/output", "GET /api/runs/{id}/steps/{step}/input")
	})
	ctx.Step(`^it lists the project workflows and workflow step content endpoints$`, func() error {
		return w.lists("GET /api/projects/{name}/workflows", "GET /api/projects/{name}/workflows/{workflow}/steps/{step}/content")
	})
	ctx.Step(`^it lists the run logs endpoint$`, func() error { return w.lists("GET /api/runs/{id}/logs") })
	ctx.Step(`^it lists the attempt stream and attempt logs endpoints$`, func() error {
		return w.lists("GET /api/attempts/{id}/stream", "GET /api/attempts/{id}/logs")
	})
	ctx.Step(`^it lists the project attention endpoint$`, func() error { return w.lists("GET /api/projects/{name}/attention") })
	ctx.Step(`^it lists the run stream endpoint$`, func() error { return w.lists("GET /api/runs/{id}/stream") })
	ctx.Step(`^it says the run stream endpoint is used only by test/regression/testenv\.go$`, func() error {
		for _, l := range strings.Split(w.section, "\n") {
			if strings.Contains(l, "GET /api/runs/{id}/stream") {
				if strings.Contains(l, "used only by `test/regression/testenv.go`") {
					return nil
				}
				return fmt.Errorf("run stream entry does not say it is used only by test/regression/testenv.go: %s", l)
			}
		}
		return fmt.Errorf("run stream entry not found")
	})
	ctx.Step(`^the endpoints in the subsection are compared with the routes in the web handler$`, w.openSub)
	ctx.Step(`^every listed method and path is a registered route$`, w.listedAreRoutes)
	ctx.Step(`^it says the endpoints remain supported for now$`, func() error { return w.contains("remain supported for now") })
	ctx.Step(`^it says they are candidates for deprecation in a future release$`, func() error {
		return w.contains("candidates for deprecation", "in a future release")
	})
	ctx.Step(`^a reader reads the sentence saying the JSON endpoints remain stable$`, w.stableSentence)
	ctx.Step(`^the sentence refers the reader to the "Endpoints with no in-repo caller" subsection$`, w.sentenceRefers)
	ctx.Step(`^the web handler routes and tests as they were at the task base$`, w.baseExists)
	ctx.Step(`^they are compared with the current branch$`, func() error { return nil })
	ctx.Step(`^no route, handler or test has been removed$`, w.nothingRemoved)
}
