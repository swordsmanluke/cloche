package module_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/swordsmanluke/cloche/internal/module"
)

func askWF(contract string) string {
	return "workflow ask {\n  contract {\n" + contract + "  }\n  host { }\n  step a {\n    run = \"true\"\n    results = [success, fail]\n  }\n  a:success -> done\n  a:fail -> abort\n}\n"
}

func TestCheckDRAAsk(t *testing.T) {
	good := "    kv:  questions_file\n    out: answers_path\n"
	cases := []struct {
		name    string
		files   map[string]string
		dras    []string
		wantErr string // "" for none
	}{
		{"no DRAs need no ask", map[string]string{}, nil, ""},
		{"no ask", map[string]string{}, []string{"perf"}, `DRAs are defined (.cloche/dras/perf) but no "ask" workflow is: add ` + "`bind qa = <module>`" + ` to .cloche/project.cloche`},
		{"project ask", map[string]string{"ask.cloche": askWF(good)}, []string{"perf"}, ""},
		{"extra kv", map[string]string{"ask.cloche": askWF("    kv:  questions_file\n    kv:  channel\n    out: answers_path\n")}, []string{"perf"}, "kv:channel"},
		{"no answers_path", map[string]string{"ask.cloche": askWF("    kv:  questions_file\n")}, []string{"perf"}, "answers_path"},
		{"seeded kv is fine", map[string]string{"ask.cloche": askWF("    kv:  questions_file\n    kv:  task_id\n    out: answers_path\n")}, []string{"perf"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			proj := parseProject(t, dir, c.files)
			errs := module.CheckDRAAsk(dir, proj, c.dras)
			if c.wantErr == "" {
				assert.Empty(t, errs)
			} else {
				assert.True(t, anyContains(errs, c.wantErr), errs)
			}
		})
	}
}

func TestCheckDRAAsk_LoadedModuleDoesNotCount(t *testing.T) {
	dir := t.TempDir()
	installModule(t, dir, "qa", "name = \"qa\"\nexports = [\"ask\"]\n", askWF("    kv:  questions_file\n    out: answers_path\n"), true)
	loadByBlock(t, dir, "qa")
	assert.True(t, anyContains(module.CheckDRAAsk(dir, nil, []string{"perf"}), "no \"ask\" workflow is"))

	write(t, dir+"/.cloche/"+module.ProjectFile, "bind ask = qa\n")
	assert.Empty(t, module.CheckDRAAsk(dir, nil, []string{"perf"}))
}
