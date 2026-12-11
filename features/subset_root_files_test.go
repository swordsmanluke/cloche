package features_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"

	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
)

// Step definitions for subset_root_files.feature. The behaviour scenarios reuse
// the monorepo landing check's world: the real daemon executor, push seed and
// fetch-based extraction, with a local directory standing in for the container.

func init() { registerScenarios(initSubsetRootFilesScenarios) }

type rootFilesWorld struct {
	landingWorld
	doc string // the USAGE.md passage being read, whitespace collapsed
}

func (w *rootFilesWorld) monorepoWithRootFiles(a, b string) error {
	// shared lists go.mod only, so neither a nor b is in billing's path set.
	if err := w.monorepo("", "", "", "go.mod"); err != nil {
		return err
	}
	for _, f := range []string{a, b} {
		if _, err := w.git(w.repo, "cat-file", "-e", w.base+":"+f); err != nil {
			return fmt.Errorf("the monorepo does not track %s: %w", f, err)
		}
	}
	return nil
}

// wrapperProject builds a wrapper whose root is a configured repository, with
// one nested repository "app".
func (w *rootFilesWorld) wrapperProject(a, b, dir string) error {
	var err error
	if w.tmp, err = os.MkdirTemp("", "rootfiles-"); err != nil {
		return err
	}
	w.repo = filepath.Join(w.tmp, "project")
	app := filepath.Join(w.repo, "repos", "app")
	files := map[string]string{
		a:                   "base " + a + "\n",
		b:                   ".cloche/\nrepos/\n",
		dir + "/guide.txt":  "wrapper only\n",
		"repos/app/main.go": "package main\n",
		".cloche/config.toml": "[[repositories]]\nname = \"wrapper\"\npath = \".\"\n\n" +
			"[[repositories]]\nname = \"app\"\npath = \"repos/app\"\n",
	}
	for p, content := range files {
		if err := writeIn(w.repo, p, content); err != nil {
			return err
		}
	}
	if err := w.commitAll(app); err != nil {
		return err
	}
	if err := w.commitAll(w.repo); err != nil {
		return err
	}
	appBase, err := w.git(app, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	w.nested = []adaptgrpc.ChildRepoSeed{{Name: "app", Path: "repos/app", Seed: adaptgrpc.RepoSeed{SHA: appBase, Branch: "main"}}}
	return w.open()
}

// start runs the container workflow of a run selecting repo.
func (w *rootFilesWorld) start(repo string) error {
	if err := w.addRun(repo); err != nil {
		return err
	}
	return w.extractFirst()
}

func (w *rootFilesWorld) holds(a, b string) error {
	for _, f := range []string{a, b} {
		if _, err := os.Stat(filepath.Join(w.runs[0].ws, f)); err != nil {
			return fmt.Errorf("the container lacks %s: %w", f, err)
		}
	}
	return nil
}

// leftOut checks that neither dir nor the contents of its files at the base
// commit reached the container.
func (w *rootFilesWorld) leftOut(dir string) error {
	ws := w.runs[0].ws
	if _, err := os.Stat(filepath.Join(ws, dir)); !os.IsNotExist(err) {
		return fmt.Errorf("the container holds %s (stat error: %v)", dir, err)
	}
	out, err := w.git(w.repo, "ls-tree", "-r", w.base, "--", dir)
	if err != nil {
		return err
	}
	if out == "" {
		return fmt.Errorf("%s is not tracked at the base commit", dir)
	}
	for _, line := range strings.Split(out, "\n") {
		blob := strings.Fields(line)[2]
		if _, err := w.git(ws, "cat-file", "-e", blob); err == nil {
			return fmt.Errorf("the container holds the contents of %s", line)
		}
	}
	return nil
}

// readSection loads the section of docs/<name> under heading, up to the next
// heading of the same or a higher level.
func (w *rootFilesWorld) readSection(name, heading string) error {
	data, err := os.ReadFile(filepath.Join(gtmRepoRoot(), "docs", name))
	if err != nil {
		return err
	}
	_, body, ok := strings.Cut(string(data), "\n"+heading+"\n")
	if !ok {
		return fmt.Errorf("%s has no %q section", name, heading)
	}
	ends := []string{"\n## "}
	if strings.HasPrefix(heading, "### ") {
		ends = append(ends, "\n### ")
	}
	for _, next := range ends {
		body, _, _ = strings.Cut(body, next)
	}
	w.doc = strings.Join(strings.Fields(body), " ")
	return nil
}

func (w *rootFilesWorld) says(phrases ...string) error {
	for _, p := range phrases {
		if !strings.Contains(w.doc, p) {
			return fmt.Errorf("the section does not say %q:\n%s", p, w.doc)
		}
	}
	return nil
}

func initSubsetRootFilesScenarios(ctx *godog.ScenarioContext) {
	w := &rootFilesWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = rootFilesWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		return c, nil
	})

	ctx.Step(`^a monorepo with root files "([^"]*)" and "([^"]*)" that no component or shared path lists$`, w.monorepoWithRootFiles)
	ctx.Step(`^a components run starts for one component of that monorepo$`, func() error { return w.start("billing") })
	ctx.Step(`^the run's container holds "([^"]*)" and "([^"]*)"$`, w.holds)
	ctx.Step(`^the other components' directories and file contents are not in the container$`, func() error {
		return w.leftOut("services/ledger")
	})
	ctx.Step(`^a wrapper project whose root tracks "([^"]*)", "([^"]*)" and a "([^"]*)" directory$`, w.wrapperProject)
	ctx.Step(`^a run starts that does not select the wrapper root$`, func() error { return w.start("app") })
	ctx.Step(`^the run's wrapper root holds "([^"]*)" and "([^"]*)"$`, w.holds)
	ctx.Step(`^the wrapper root's "([^"]*)" directory and its file contents are not in the container$`, w.leftOut)
	ctx.Step(`^a components run edits "([^"]*)" and is extracted$`, func(file string) error {
		if err := w.addRun("billing"); err != nil {
			return err
		}
		w.runs[0].edit(file)
		return w.extractFirst()
	})
	ctx.Step(`^the root file extraction fails naming "([^"]*)"$`, w.failsNamingOne)

	ctx.Step(`^a reader opens the "([^"]*)" section of USAGE\.md$`, func(name string) error {
		return w.readSection("USAGE.md", "### `"+name+"`")
	})
	ctx.Step(`^it says every root-level tracked file is delivered whatever "([^"]*)" lists$`, func(key string) error {
		return w.says("every root-level tracked file of that repository", "whatever `"+key+"` lists")
	})
	ctx.Step(`^it says directories outside the path set, and their blobs, are left out$`, func() error {
		return w.says("Directories outside the path set, and their blobs, are left out")
	})
	ctx.Step(`^it says an edit to a root file outside the landable set fails the run$`, func() error {
		return w.says("editing or deleting a root file outside the landable set fails the run")
	})
	ctx.Step(`^it says a root file listed in "([^"]*)" lands$`, func(key string) error {
		return w.says("A root file listed in `" + key + "`")
	})
	ctx.Step(`^a reader looks up the trimmed wrapper root in USAGE\.md$`, func() error {
		return w.readSection("USAGE.md", "### The trimmed wrapper root")
	})
	ctx.Step(`^it says the wrapper root gets every root-level tracked file besides "([^"]*)", "([^"]*)", "([^"]*)" and "([^"]*)"$`, func(a, b, c, d string) error {
		return w.says("every root-level tracked file", "`"+a+"`", "`"+b+"`", "`"+c+"`", "`"+d+"`")
	})
	ctx.Step(`^it says the wrapper root's other directories, and their blobs, are left out$`, func() error {
		return w.says("The root's other directories, and their blobs, are left out")
	})
	ctx.Step(`^it says a host-dispatched run silently drops an edit to a root file of an unselected wrapper root$`, func() error {
		return w.says("**Host-dispatched runs**", "silently dropped")
	})

	ctx.Step(`^a reader opens "([^"]*)" in the monorepo subset design doc$`, func(name string) error {
		return w.readSection("plans/2026-11-30-monorepo-subset-design.md", "## "+name)
	})
	ctx.Step(`^it says components runs and the trimmed wrapper root receive every root-level tracked file, citing "([^"]*)"$`, func(ruling string) error {
		return w.says("they are always delivered ("+ruling+")",
			"A components run gets every root-level tracked file",
			"The trimmed wrapper root gets every root-level tracked file")
	})
	ctx.Step(`^it says an edit to a root file outside a components run's landable set fails the run$`, func() error {
		return w.says("editing or deleting a root file outside the landable set fails the run")
	})
	ctx.Step(`^it says a host-dispatched run silently drops an unselected wrapper root edit, citing "([^"]*)"$`, func(ruling string) error {
		return w.says("host-dispatched run.** The unselected root is never extracted", "silently dropped", "("+ruling+")")
	})
}
