package features_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initWorkflowsCacheModulesScenarios) }

// modWorkflow is a module workflow named name whose only step is entry.
func modWorkflow(name, entry string) string {
	return fmt.Sprintf("workflow %[1]s {\n  step %[2]s { run = \"true\"\n    results = [success, fail] }\n  %[2]s:success -> done\n  %[2]s:fail -> abort\n}\n", name, entry)
}

func modManifest(name string, exports ...string) string {
	quoted := make([]string, len(exports))
	for i, e := range exports {
		quoted[i] = fmt.Sprintf("%q", e)
	}
	return fmt.Sprintf("name = %q\nexports = [%s]\n", name, strings.Join(quoted, ", "))
}

func writeModFile(path, text string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(text), 0o644)
}

func initWorkflowsCacheModulesScenarios(ctx *godog.ScenarioContext) {
	var w *wfCacheWorld
	var doc, localDir string
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		w, doc, localDir = &wfCacheWorld{}, "", ""
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		w.close()
		return c, nil
	})

	vendored := func(name string) string { return filepath.Join(w.dir, ".cloche", "modules", name) }
	// writeModule writes a module with an exported workflow wf and a private
	// workflow "extra", under root.
	writeModule := func(root, name, wf string) error {
		if err := writeModFile(filepath.Join(root, "module.toml"), modManifest(name, wf)); err != nil {
			return err
		}
		if err := writeModFile(filepath.Join(root, wf+".cloche"), modWorkflow(wf, "first")); err != nil {
			return err
		}
		return writeModFile(filepath.Join(root, "extra.cloche"), modWorkflow("extra", "hidden"))
	}

	ctx.Step(`^a project with a vendored module "([^"]*)" that has a workflow "([^"]*)"$`, func(name, wf string) error {
		if err := w.setup(false, nil); err != nil {
			return err
		}
		return writeModule(vendored(name), name, wf)
	})
	ctx.Step(`^a project with no modules$`, func() error { return w.setup(false, nil) })
	ctx.Step(`^a project with a local-path module "([^"]*)" located outside \.cloche$`, func(name string) error {
		if err := w.setup(false, nil); err != nil {
			return err
		}
		localDir = filepath.Join(w.root, "local-"+name)
		if err := writeModule(localDir, name, "deploy"); err != nil {
			return err
		}
		lock := fmt.Sprintf("[[module]]\nname = %q\nsource = \"path:%s\"\n", name, filepath.ToSlash(localDir))
		return writeModFile(filepath.Join(w.dir, ".cloche", "modules.lock"), lock)
	})

	ctx.Step(`^the user has opened the Workflows tab$`, func() error {
		if err := w.open(); err != nil {
			return err
		}
		if err := w.waitBuilt(); err != nil {
			return err
		}
		if n := w.buildCount(); n != 1 {
			return fmt.Errorf("the first load started %d builds, want 1", n)
		}
		return nil
	})
	ctx.Step(`^the user reloads the Workflows tab$`, func() error {
		if err := w.open(); err != nil {
			return err
		}
		if err := w.waitBuilt(); err != nil {
			return err
		}
		return w.open()
	})

	ctx.Step(`^the module's "([^"]*)" workflow file is edited to add a new step$`, func(wf string) error {
		return writeModFile(filepath.Join(vendored("shared"), wf+".cloche"), modWorkflow(wf, "brand_new_step"))
	})
	ctx.Step(`^the Workflows tab shows the new step in the module's "([^"]*)" workflow$`, func(wf string) error {
		return w.checkContains(`"name":"brand_new_step"`, `"module":"shared"`, `"name":"`+wf+`"`)
	})

	ctx.Step(`^the module's module\.toml is edited$`, func() error {
		return writeModFile(filepath.Join(vendored("shared"), "module.toml"), modManifest("shared", "deploy", "extra"))
	})
	ctx.Step(`^the Workflows tab reflects the edited module manifest$`, func() error {
		return w.checkContains(`"name":"extra"`, `"module":"shared"`)
	})

	ctx.Step(`^the user adds a module "([^"]*)" with a workflow "([^"]*)"$`, func(name, wf string) error {
		return writeModule(vendored(name), name, wf)
	})
	ctx.Step(`^the Workflows tab lists the "([^"]*)" workflow from module "([^"]*)"$`, func(wf, name string) error {
		return w.checkContains(`"name":"`+wf+`"`, `"module":"`+name+`"`)
	})

	ctx.Step(`^the user removes the module "([^"]*)"$`, func(name string) error {
		return os.RemoveAll(vendored(name))
	})
	ctx.Step(`^the Workflows tab no longer lists module "([^"]*)"$`, func(name string) error {
		if strings.Contains(w.body, `"module":"`+name+`"`) {
			return fmt.Errorf("the page still lists module %q", name)
		}
		return w.checkContains(`id="pw-data"`, `"name":"develop"`)
	})

	ctx.Step(`^only \.cloche/modules\.lock is changed$`, func() error {
		return writeModFile(filepath.Join(w.dir, ".cloche", "modules.lock"), "# repinned\n")
	})
	ctx.Step(`^the Workflows tab is rebuilt rather than served from the cache$`, func() error {
		if n := w.buildCount(); n != 2 {
			return fmt.Errorf("the workflows were built %d times, want 2", n)
		}
		return nil
	})

	ctx.Step(`^a workflow file in the local module directory is edited$`, func() error {
		return writeModFile(filepath.Join(localDir, "deploy.cloche"), modWorkflow("deploy", "edited_local_step"))
	})
	ctx.Step(`^the Workflows tab shows the edited workflow from module "([^"]*)"$`, func(name string) error {
		return w.checkContains(`"name":"edited_local_step"`, `"module":"`+name+`"`)
	})

	ctx.Step(`^a module workflow file is rewritten with identical content$`, func() error {
		return writeModFile(filepath.Join(vendored("shared"), "deploy.cloche"), modWorkflow("deploy", "first"))
	})
	ctx.Step(`^the Workflows tab is served from the cache$`, func() error {
		if n := w.buildCount(); n != 1 {
			return fmt.Errorf("the workflows were built %d times, want 1", n)
		}
		if w.showsSpinner() {
			return errors.New("the page shows the spinner for unchanged module files")
		}
		return w.checkContains(`"module":"shared"`)
	})

	ctx.Step(`^the user reads the Workflows tab cache paragraph in docs/web\-dashboard\.md$`, func() error {
		data, err := os.ReadFile(filepath.Join("..", "docs", "web-dashboard.md"))
		if err != nil {
			return err
		}
		doc = string(data)
		return nil
	})
	ctx.Step(`^it names \.cloche/modules\.lock, the files under \.cloche/modules/ and local\-path module directories$`, func() error {
		_, rest, ok := strings.Cut(doc, "The built view is cached by")
		if !ok {
			return errors.New("docs/web-dashboard.md has no cache paragraph")
		}
		para, _, _ := strings.Cut(rest, "\n\n")
		flat := strings.Join(strings.Fields(para), " ")
		for _, want := range []string{".cloche/modules.lock", ".cloche/modules/", "local-path module"} {
			if !strings.Contains(flat, want) {
				return fmt.Errorf("the cache paragraph does not mention %q", want)
			}
		}
		return nil
	})
}

// checkContains checks the last page's embedded data holds every fragment.
func (w *wfCacheWorld) checkContains(wants ...string) error {
	for _, want := range wants {
		if !strings.Contains(w.body, want) {
			return fmt.Errorf("the page does not contain %s", want)
		}
	}
	return nil
}
