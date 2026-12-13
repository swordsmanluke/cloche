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

// qaDefinition makes "full" the definition of qa: its ask takes kv
// questions_file and writes out answers_path, and it also has read-answer.
var qaDefinition = map[string]string{
	"modules/full/w.cloche": compatWorkflow("ask", "contract { kv: questions_file out: answers_path }") + compatWorkflow("read-answer", "contract { }"),
}

// qaProvider adds a qa provider "slack" whose ask has the contract ask, and
// read-answer too when readAnswer is set.
func qaProvider(files map[string]string, ask string, readAnswer bool) map[string]string {
	out := map[string]string{ProjectFile: "bind qa = full\nmodule slack { }\n"}
	for k, v := range qaDefinition {
		out[k] = v
	}
	exports, src := `["ask"]`, compatWorkflow("ask", "contract { "+ask+" }")
	if readAnswer {
		exports, src = `["ask", "read-answer"]`, src+compatWorkflow("read-answer", "contract { }")
	}
	out["modules/slack/module.toml"] = "name = \"slack\"\ninterface = \"qa\"\nexports = " + exports + "\n"
	out["modules/slack/README.md"] = "slack\n"
	out["modules/slack/w.cloche"] = src
	for k, v := range files {
		out[k] = v
	}
	return out
}

const qaAsk = "kv: questions_file out: answers_path"

func TestCheck_LoadedProviderDifferingFromTheDefinitionWarns(t *testing.T) {
	for _, tc := range []struct {
		name, ask, subject string
		readAnswer         bool
	}{
		{"does not export read-answer", qaAsk, "read-answer", false},
		{"requires an extra kv", qaAsk + " kv: channel", "channel", true},
		{"does not write an out", "kv: questions_file", "answers_path", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, project := compatProject(t, qaProvider(nil, tc.ask, tc.readAnswer))
			rep := Check(dir, project, nil)
			if len(rep.Errors) > 0 {
				t.Errorf("errors: %v", rep.Errors)
			}
			var found bool
			for _, w := range rep.Warnings {
				found = found || strings.Contains(w, `module "slack": differs from interface "qa"`) && strings.Contains(w, tc.subject)
			}
			if !found {
				t.Errorf("no warning about slack and %q: %v", tc.subject, rep.Warnings)
			}
		})
	}
}

const compatCaller = "workflow dev {\n  host { }\n  %s\n  step call {\n    workflow_name = %q\n    with {\n      questions_file = \"q.json\"\n      %s\n    }\n    results = [success, fail]\n  }\n  call:success -> done\n  call:fail -> abort\n}\n"

// A call that a provider cannot serve is an error, besides the warning that it
// differs from the definition (a missing read-answer is TestCheckBoundExport).
func TestCheck_ProviderCannotSatisfyTheCallsReachingIt(t *testing.T) {
	for _, tc := range []struct {
		name, ask, with, subject string
	}{
		{"extra kv the call does not supply", qaAsk + " kv: channel", "", "channel"},
		{"out the provider does not write", "kv: questions_file", "got from out.answers_path", "answers_path"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, project := compatProject(t, qaProvider(map[string]string{
				"dev.cloche": fmt.Sprintf(compatCaller, "bind qa = slack", "ask", tc.with),
			}, tc.ask, true))
			errs := strings.Join(Check(dir, project, nil).Errors, "\n")
			if !strings.Contains(errs, tc.subject) {
				t.Errorf("want an error mentioning %q, got:\n%s", tc.subject, errs)
			}
		})
	}
}

func TestCheck_CallsAProviderSatisfiesLeaveOnlyAWarning(t *testing.T) {
	for _, tc := range []struct{ name, binds, call string }{
		{"a bind", "bind qa = slack", "ask"},
		{"a direct reference", "", "slack::ask"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, project := compatProject(t, qaProvider(map[string]string{
				"dev.cloche": fmt.Sprintf(compatCaller, tc.binds, tc.call, ""),
			}, qaAsk, false))
			rep := Check(dir, project, nil)
			if len(rep.Errors) > 0 {
				t.Errorf("errors: %v", rep.Errors)
			}
			var found bool
			for _, w := range rep.Warnings {
				found = found || strings.Contains(w, `module "slack": differs from interface "qa"`) && strings.Contains(w, "read-answer")
			}
			if !found {
				t.Errorf("no warning about slack and read-answer: %v", rep.Warnings)
			}
		})
	}
}

// Providers that differ only in env, or are not loaded, draw nothing.
func TestCheck_ProviderDifferingOnlyInEnvOrNotLoadedDrawsNothing(t *testing.T) {
	files := qaProvider(map[string]string{
		"modules/stale/module.toml": "name = \"stale\"\ninterface = \"qa\"\nexports = [\"ask\"]\n",
		"modules/stale/README.md":   "stale\n",
		"modules/stale/w.cloche":    compatWorkflow("ask", "contract { "+qaAsk+" }"),
	}, qaAsk+" env: OTHER_CHANNEL", true)
	dir, project := compatProject(t, files)
	rep := Check(dir, project, nil)
	for _, f := range append(rep.Errors, rep.Warnings...) {
		if strings.Contains(f, "slack") || strings.Contains(f, "stale") {
			t.Errorf("unexpected finding: %s", f)
		}
	}
}
