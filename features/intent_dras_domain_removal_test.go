package features_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/intent"
	"github.com/swordsmanluke/cloche/internal/intent/scan"
)

func init() { registerScenarios(initIntentDrasDomainRemovalScenarios) }

type drasDomainWorld struct {
	root     string
	store    *intent.Store
	domains  *intent.DomainMap
	scanText string
	files    []string // tracked intent files other than retired requirements
	csv      string
	problems []string
}

func (w *drasDomainWorld) names() map[string]bool {
	m := map[string]bool{}
	for _, d := range w.domains.Domains {
		m[d.Name] = true
	}
	return m
}

func (w *drasDomainWorld) registry() error {
	w.root = removalRepoRoot()
	w.store = intent.NewStore(w.root)
	dm, err := w.store.LoadDomains()
	w.domains = dm
	return err
}

func (w *drasDomainWorld) scanState() error {
	w.root = removalRepoRoot()
	b, err := os.ReadFile(filepath.Join(w.root, ".cloche/intent/scan-state.yaml"))
	w.scanText = string(b)
	return err
}

func (w *drasDomainWorld) noDomain(name string) error {
	if w.names()[name] {
		return fmt.Errorf("domains.yaml still lists %q", name)
	}
	return nil
}

func (w *drasDomainWorld) noPath(needles ...string) error {
	for _, d := range w.domains.Domains {
		for _, p := range d.Paths {
			for _, n := range needles {
				if strings.Contains(p, n) {
					return fmt.Errorf("domain %s path %q mentions %q", d.Name, p, n)
				}
			}
		}
	}
	return nil
}

func (w *drasDomainWorld) noHash(path string) error {
	if strings.Contains(w.scanText, path) {
		return fmt.Errorf("scan-state.yaml still mentions %q", path)
	}
	return nil
}

func (w *drasDomainWorld) trackedIntentFiles(dir string) error {
	w.root = removalRepoRoot()
	out, err := exec.Command("git", "-C", w.root, "ls-files", "--", dir).Output()
	if err != nil {
		return err
	}
	reqs, err := intent.NewStore(w.root).ListRequirements()
	if err != nil {
		return err
	}
	retiredFile := map[string]bool{}
	for _, r := range reqs {
		if retired(r) {
			retiredFile[filepath.ToSlash(filepath.Join(dir, "requirements", r.ID+".md"))] = true
		}
	}
	w.files = nil
	for _, f := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if f == "" || retiredFile[f] {
			continue
		}
		if _, err := os.Stat(filepath.Join(w.root, f)); err != nil {
			continue // pending deletion
		}
		w.files = append(w.files, f)
	}
	return nil
}

func (w *drasDomainWorld) noneMention(word string) error {
	for _, f := range w.files {
		b, err := os.ReadFile(filepath.Join(w.root, f))
		if err != nil {
			return err
		}
		if strings.Contains(strings.ToLower(string(b)), strings.ToLower(word)) {
			return fmt.Errorf("%s mentions %q", f, word)
		}
	}
	return nil
}

func (w *drasDomainWorld) stillLists(a, b, c string) error {
	for _, n := range []string{a, b, c} {
		if !w.names()[n] {
			return fmt.Errorf("domain %q is missing from domains.yaml", n)
		}
	}
	return nil
}

func (w *drasDomainWorld) checksRun() error {
	if w.csv != "" {
		_, w.problems = scan.ParseCandidatesCSV([]byte(w.csv), w.names(), scan.RepoRule{}, time.Now())
		return nil
	}
	// Check the project's own requirements against the registry, as the
	// scan's CSV validation does for candidates.
	reqs, err := w.store.ListRequirements()
	if err != nil {
		return err
	}
	w.problems = nil
	for _, r := range reqs {
		if r.Status != intent.StatusActive {
			continue
		}
		for _, d := range r.Scope.Domains {
			if !w.names()[d] {
				w.problems = append(w.problems, fmt.Sprintf("%s names unknown domain %q", r.ID, d))
			}
		}
	}
	return nil
}

func (w *drasDomainWorld) noUnknown() error {
	if len(w.problems) > 0 {
		return fmt.Errorf("unknown-domain errors: %v", w.problems)
	}
	return nil
}

func (w *drasDomainWorld) activeNaming(domain string) error {
	w.csv = scan.CandidatesCSVHeader + "\n" +
		"A statement,why,domain," + domain + ",hint one;hint two,high,doc,docs/x.md,\n"
	return nil
}

func (w *drasDomainWorld) reported(domain string) error {
	want := fmt.Sprintf("unknown domain %q", domain)
	for _, p := range w.problems {
		if strings.Contains(p, want) && strings.Contains(p, "candidate 1") {
			return nil
		}
	}
	return fmt.Errorf("no %s problem against the requirement in %v", want, w.problems)
}

func initIntentDrasDomainRemovalScenarios(ctx *godog.ScenarioContext) {
	w := &drasDomainWorld{}
	ctx.Step(`^the intent domain registry$`, w.registry)
	ctx.Step(`^the cleaned intent domain registry$`, w.registry)
	ctx.Step(`^the intent scan state$`, w.scanState)
	ctx.Step(`^it has no domain named "([^"]*)"$`, w.noDomain)
	ctx.Step(`^no domain path mentions "([^"]*)", "([^"]*)", "([^"]*)" or "([^"]*)"$`,
		func(a, b, c, d string) error { return w.noPath(a, b, c, d) })
	ctx.Step(`^it has no hash for "([^"]*)"$`, w.noHash)
	ctx.Step(`^the tracked files under "([^"]*)" other than retired requirements$`, w.trackedIntentFiles)
	ctx.Step(`^none of them mention "([^"]*)"$`, w.noneMention)
	ctx.Step(`^it still lists the "([^"]*)", "([^"]*)" and "([^"]*)" domains$`, w.stillLists)
	ctx.Step(`^the intent checks run$`, w.checksRun)
	ctx.Step(`^they report no unknown-domain errors for active requirements$`, w.noUnknown)
	ctx.Step(`^an active requirement that names the domain "([^"]*)"$`, func(d string) error {
		if err := w.registry(); err != nil {
			return err
		}
		return w.activeNaming(d)
	})
	ctx.Step(`^the unknown domain "([^"]*)" is reported against that requirement$`, w.reported)
}
