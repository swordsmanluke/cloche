package module

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dsl"
)

func compatWorkflow(name, body string) string {
	return fmt.Sprintf("workflow %s {\n  host { }\n  %s\n  step s {\n    run = \"true\"\n    results = [success, fail]\n  }\n  s:success -> done\n  s:fail -> abort\n}\n", name, body)
}

// compatProject writes a project with two qa providers, "full" (ask,
// read-answer) and "part" (ask only), plus files under .cloche/, and returns
// its directory and parsed project workflows.
func compatProject(t *testing.T, files map[string]string) (string, map[string]*domain.Workflow) {
	t.Helper()
	dir := t.TempDir()
	all := map[string]string{
		"modules/full/module.toml": "name = \"full\"\ninterface = \"qa\"\nexports = [\"ask\", \"read-answer\"]\n",
		"modules/full/README.md":   "full\n",
		"modules/full/w.cloche":    compatWorkflow("ask", "contract { }") + compatWorkflow("read-answer", "contract { }"),
		"modules/part/module.toml": "name = \"part\"\ninterface = \"qa\"\nexports = [\"ask\"]\n",
		"modules/part/README.md":   "part\n",
		// task_id is seeded into every run, so requiring it is not extra.
		"modules/part/w.cloche": compatWorkflow("ask", "contract { kv: task_id }"),
	}
	for k, v := range files {
		all[k] = v
	}
	project := map[string]*domain.Workflow{}
	for rel, content := range all {
		path := filepath.Join(dir, ".cloche", rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(rel, "/") || rel == ProjectFile {
			continue
		}
		f, err := dsl.ParseFile(content, dsl.WithSourceFile(path))
		if err != nil {
			t.Fatal(err)
		}
		for name, wf := range f.Workflows {
			project[name] = wf
		}
	}
	return dir, project
}

// The error for a call bound to a provider lacking the workflow follows the
// bind that wins for the interface.
func TestCheckBoundExport(t *testing.T) {
	const want = `bind qa = part: module "part" does not export "read-answer"`
	call := func(binds string) string {
		return fmt.Sprintf("workflow dev {\n  host { }\n  %s\n  step call {\n    workflow_name = \"read-answer\"\n    results = [success, fail]\n  }\n  call:success -> done\n  call:fail -> abort\n}\n", binds)
	}
	for _, tc := range []struct {
		name, root, binds string
		errs              bool
	}{
		{"inner bind falls through to the root provider", "bind qa = full", "bind qa = part", true},
		{"nothing else provides it", "module full { }", "bind qa = part", true},
		{"root bind! overrides the inner bind", "bind! qa = full", "bind qa = part", false},
		{"root bind! of the partial provider", "bind qa = full\nbind! qa = part", "bind qa = full", true},
		{"per-slot bind chooses", "bind qa = full", "bind qa = part\n  bind read-answer = full", false},
		{"both bound in one scope", "bind qa = full\nbind qa = part", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// aa.cloche makes full the definition when project.cloche binds none.
			dir, project := compatProject(t, map[string]string{
				ProjectFile:  tc.root + "\n",
				"aa.cloche":  "bind qa = full\n" + compatWorkflow("other", ""),
				"dev.cloche": call(tc.binds),
			})
			errs := strings.Join(Check(dir, project, nil).Errors, "\n")
			if got := strings.Contains(errs, want); got != tc.errs {
				t.Errorf("error reported = %v, want %v:\n%s", got, tc.errs, errs)
			}
		})
	}
}

// Within the files after project.cloche, workflow and step binds count, and the
// first file by name defines the interface.
func TestInterfaceDefinitionFromScopedBinds(t *testing.T) {
	dir, project := compatProject(t, map[string]string{
		"a.cloche": compatWorkflow("one", "bind qa = part"),
		"b.cloche": "bind qa = full\n" + compatWorkflow("two", ""),
	})
	reg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if def := interfaceDefinitions(reg, project)["qa"]; def == nil || def.Name != "part" {
		t.Fatalf("definition = %+v, want part", def)
	}
	// full has everything part defines, and part's extra kv are seeded.
	for _, w := range Check(dir, project, nil).Warnings {
		if strings.Contains(w, "differs from interface") {
			t.Errorf("unexpected warning: %s", w)
		}
	}
}
