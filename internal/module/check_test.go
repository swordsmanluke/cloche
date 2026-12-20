package module_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/builtin"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dsl"
	"github.com/swordsmanluke/cloche/internal/module"
)

func parseProject(t *testing.T, dir string, files map[string]string) map[string]*domain.Workflow {
	t.Helper()
	out := map[string]*domain.Workflow{}
	for name, src := range files {
		p := filepath.Join(dir, ".cloche", name)
		write(t, p, src)
		if name == module.ProjectFile {
			continue
		}
		wfs, err := dsl.ParseAll(src, dsl.WithSourceFile(p))
		require.NoError(t, err)
		for n, wf := range wfs {
			out[n] = wf
		}
	}
	return out
}

func anyContains(list []string, sub string) bool {
	for _, s := range list {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

const reviewMod = `workflow code-review {
  contract {
    kv: child_branch
    env: REVIEW_MODEL
    out: review_path
  }
  step r {
    run = "true"
    results = [success, fail]
  }
  r:success -> done
  r:fail -> abort
}
`

func installModule(t *testing.T, dir, name, toml, src string, readme bool) {
	mod := filepath.Join(dir, ".cloche", "modules", name)
	write(t, filepath.Join(mod, "module.toml"), toml)
	write(t, filepath.Join(mod, "m.cloche"), src)
	if readme {
		write(t, filepath.Join(mod, "README.md"), "# "+name)
	}
}

// loadByBlock writes a project.cloche that loads names without binding them.
func loadByBlock(t *testing.T, dir string, names ...string) {
	t.Helper()
	var src string
	for _, n := range names {
		src += "module " + n + " { }\n"
	}
	write(t, filepath.Join(dir, ".cloche", module.ProjectFile), src)
}

func callerSrc(with string, prelude string) string {
	return `workflow main {
  step prep {
    run = "true"
    results = [success, fail]
  }
  step review {
    workflow_name = "code-review"
    ` + with + `
    results = [success, fail]
  }
  ` + prelude + `
  prep:success -> review
  prep:fail -> abort
  review:success -> done
  review:fail -> abort
}
`
}

func TestCheck_ModuleManifest(t *testing.T) {
	dir := t.TempDir()
	installModule(t, dir, "rev", `name = "rev"
exports = ["code-review", "ghost"]
requires = ["definitely-not-a-binary-xyz"]
credentials = ["CLOCHE_TEST_CRED_UNSET"]
`, `workflow code-review {
  step r {
    run = "true"
    results = [success, fail]
  }
  r:success -> done
  r:fail -> abort
}
`, false)
	loadByBlock(t, dir, "rev")
	rep := module.Check(dir, nil, nil)
	assert.True(t, anyContains(rep.Errors, `exports "ghost"`), rep.Errors)
	assert.True(t, anyContains(rep.Errors, "missing README"), rep.Errors)
	assert.True(t, anyContains(rep.Errors, "definitely-not-a-binary-xyz"), rep.Errors)
	assert.True(t, anyContains(rep.Warnings, "no contract"), rep.Warnings)
	assert.True(t, anyContains(rep.Warnings, "CLOCHE_TEST_CRED_UNSET"), rep.Warnings)
}

func TestCheck_LockHashDrift(t *testing.T) {
	dir := t.TempDir()
	loadByBlock(t, dir, "rev")
	installModule(t, dir, "rev", "name = \"rev\"\nexports = [\"code-review\"]\n", reviewMod, true)
	hash, err := module.ContentHash(filepath.Join(dir, ".cloche", "modules", "rev"))
	require.NoError(t, err)
	write(t, filepath.Join(dir, ".cloche", "modules.lock"), "[[module]]\nname = \"rev\"\nsource = \"git@example.com:x/rev.git\"\nhash = \""+hash+"\"\n")
	assert.False(t, anyContains(module.Check(dir, nil, nil).Warnings, "modules.lock"))

	write(t, filepath.Join(dir, ".cloche", "modules", "rev", "README.md"), "edited")
	assert.True(t, anyContains(module.Check(dir, nil, nil).Warnings, "modules.lock"))
}

func TestCheck_BindTargets(t *testing.T) {
	dir := t.TempDir()
	installModule(t, dir, "rev", "name = \"rev\"\nexports = [\"code-review\"]\n", reviewMod, true)
	proj := parseProject(t, dir, map[string]string{
		"main.cloche":    callerSrc("", "") + "workflow rev {\n  step a {\n    run = \"true\"\n    results = [success, fail]\n  }\n  a:success -> done\n  a:fail -> abort\n}\n",
		"project.cloche": "bind code-review = rev\nbind lint = nowhere\n",
	})
	rep := module.Check(dir, proj, nil)
	assert.True(t, anyContains(rep.Errors, "ambiguous"), rep.Errors)
	assert.True(t, anyContains(rep.Errors, "nowhere"), rep.Errors)
}

func TestCheck_Contracts(t *testing.T) {
	setup := func(t *testing.T, with, prelude string) *module.Report {
		dir := t.TempDir()
		installModule(t, dir, "rev", "name = \"rev\"\nexports = [\"code-review\"]\n", reviewMod, true)
		proj := parseProject(t, dir, map[string]string{
			"main.cloche":    callerSrc(with, prelude),
			"project.cloche": "bind code-review = rev\n",
		})
		return module.Check(dir, proj, nil)
	}

	rep := setup(t, "", "")
	assert.True(t, anyContains(rep.Warnings, "requires kv:child_branch"), rep.Warnings)
	assert.True(t, anyContains(rep.Warnings, "requires env:REVIEW_MODEL"), rep.Warnings)

	rep = setup(t, "with {\n      child_branch from branch\n      env.REVIEW_MODEL = \"opus\"\n    }", "")
	assert.Empty(t, rep.Errors)
	assert.Empty(t, rep.Warnings)

	rep = setup(t, "with {\n      child_branch from branch\n      env.REVIEW_MODEL = \"opus\"\n      x from out.nope\n    }", "")
	assert.True(t, anyContains(rep.Errors, "out.nope"), rep.Errors)
}

func TestCheck_ScriptProvidedInputWarns(t *testing.T) {
	dir := t.TempDir()
	installModule(t, dir, "rev", "name = \"rev\"\nexports = [\"code-review\"]\n", reviewMod, true)
	proj := parseProject(t, dir, map[string]string{
		"main.cloche":    callerSrc("with {\n      env.REVIEW_MODEL = \"opus\"\n    }", ""),
		"project.cloche": "bind code-review = rev\n",
	})
	rep := module.Check(dir, proj, nil)
	assert.Empty(t, rep.Errors)
	assert.True(t, anyContains(rep.Warnings, "upstream script step"), rep.Warnings)
}

func TestCheck_ResultsMustBeWired(t *testing.T) {
	dir := t.TempDir()
	installModule(t, dir, "rev", "name = \"rev\"\nexports = [\"code-review\"]\n", reviewMod, true)
	src := strings.Replace(callerSrc("", ""), "  review:fail -> abort\n", "", 1)
	proj := parseProject(t, dir, map[string]string{
		"main.cloche":    src,
		"project.cloche": "bind code-review = rev\n",
	})
	assert.True(t, anyContains(module.Check(dir, proj, nil).Errors, `result "fail"`))
}

func TestCheck_NoModules(t *testing.T) {
	rep := module.Check(t.TempDir(), nil, nil)
	assert.Empty(t, rep.Errors)
	assert.Empty(t, rep.Warnings)
}

func TestCheck_UnprovidedInputIsError(t *testing.T) {
	dir := t.TempDir()
	installModule(t, dir, "rev", "name = \"rev\"\nexports = [\"code-review\"]\n", reviewMod, true)
	proj := parseProject(t, dir, map[string]string{
		"main.cloche": `workflow main {
  step review {
    workflow_name = "code-review"
    results = [success, fail]
  }
  review:success -> done
  review:fail -> abort
}
`,
		"project.cloche": "bind code-review = rev\n",
	})
	rep := module.Check(dir, proj, nil)
	assert.True(t, anyContains(rep.Errors, "requires kv:child_branch, which nothing provides"), rep.Errors)
}

func TestCheck_InterfaceBinds(t *testing.T) {
	const qaMod = `workflow ask { step a { run = "true" results = [success, fail] } a:success -> done a:fail -> abort }
workflow await-answer { step a { run = "true" results = [success, fail] } a:success -> done a:fail -> abort }
workflow read-answer { step a { run = "true" results = [success, fail] } a:success -> done a:fail -> abort }
`
	run := func(t *testing.T, projectCloche string, files map[string]string) *module.Report {
		dir := t.TempDir()
		installModule(t, dir, "saga", "name = \"saga\"\ninterface = \"qa\"\nexports = [\"ask\", \"await-answer\", \"read-answer\"]\ncredentials = [\"SAGA_TOKEN\"]\n", qaMod, true)
		installModule(t, dir, "partial", "name = \"partial\"\nexports = [\"ask\"]\n", `workflow ask { step a { run = "true" results = [success, fail] } a:success -> done a:fail -> abort }`, true)
		if files == nil {
			files = map[string]string{}
		}
		files[module.ProjectFile] = projectCloche
		return module.Check(dir, parseProject(t, dir, files), nil)
	}

	t.Run("ok", func(t *testing.T) {
		rep := run(t, "bind qa = saga\n", nil)
		assert.Empty(t, rep.Errors)
	})
	t.Run("module without the interface", func(t *testing.T) {
		rep := run(t, "bind qa = partial\n", nil)
		require.Len(t, rep.Errors, 1, rep.Errors)
		assert.Contains(t, rep.Errors[0], `module "partial"`)
		assert.Contains(t, rep.Errors[0], "update the module")
	})
	t.Run("declared interface with a non-module target", func(t *testing.T) {
		rep := run(t, "module saga { }\nbind qa = saga:ask\n", nil)
		assert.True(t, anyContains(rep.Errors, "must be an installed module"), rep.Errors)
	})
	t.Run("non-module target", func(t *testing.T) {
		rep := run(t, "bind qa = some-wf\n", nil)
		assert.True(t, anyContains(rep.Errors, "must be an installed module"), rep.Errors)
	})
	t.Run("interface names are not workflow names", func(t *testing.T) {
		wf := map[string]string{"main.cloche": "workflow qa {\n  step a {\n    run = \"true\"\n    results = [success]\n  }\n  a:success -> done\n}\n"}
		rep := run(t, "module saga { }\n", wf)
		assert.True(t, anyContains(rep.Errors, `"qa" is the name of an interface (declared by module saga)`), rep.Errors)
		// saga is ignored here, so it declares nothing.
		assert.Empty(t, run(t, "", wf).Errors)
	})
	t.Run("credential warning", func(t *testing.T) {
		rep := run(t, "bind qa = saga { env.SAGA_TOKEN = \"x\" }\n", nil)
		assert.Empty(t, rep.Errors)
		assert.True(t, anyContains(rep.Warnings, "SAGA_TOKEN"), rep.Warnings)

		// A module block that sets it draws the same warning.
		const tail = "sets SAGA_TOKEN, which module"
		after := func(rep *module.Report) string {
			for _, w := range rep.Warnings {
				if _, rest, ok := strings.Cut(w, tail); ok {
					return rest
				}
			}
			return ""
		}
		fromBlock := run(t, "module saga { env.SAGA_TOKEN = \"x\" }\n", nil)
		assert.Empty(t, fromBlock.Errors)
		assert.NotEmpty(t, after(rep))
		assert.Equal(t, after(rep), after(fromBlock))
	})
}

// slackCaller is a host workflow calling "slack::ask".
const slackCaller = `workflow dev {
  host { }
  step s {
    workflow_name = "slack::ask"
    results = [success, fail]
  }
  s:success -> done
  s:fail -> abort
}
`

func TestCheck_ModuleNotLoaded(t *testing.T) {
	dir := t.TempDir()
	installModule(t, dir, "slack", "name = \"slack\"\nexports = [\"ask\"]\n", `workflow ask { step a { run = "true" results = [success, fail] } a:success -> done a:fail -> abort }`, true)
	proj := parseProject(t, dir, map[string]string{"dev.cloche": slackCaller})
	rep := module.Check(dir, proj, nil)
	assert.True(t, anyContains(rep.Errors, `module "slack" is not loaded`), rep.Errors)

	loadByBlock(t, dir, "slack")
	assert.Empty(t, module.Check(dir, proj, nil).Errors)
}

func TestCheck_IgnoredModuleIsNotCheckedUntilLoaded(t *testing.T) {
	dir := t.TempDir()
	// A missing binary, an unset credential, no README and an export named like a built-in workflow.
	installModule(t, dir, "audit", "name = \"audit\"\nexports = [\"handle-notification\"]\nrequires = [\"definitely-not-a-binary-xyz\"]\ncredentials = [\"CLOCHE_TEST_CRED_UNSET\"]\n",
		`workflow handle-notification { step a { run = "true" results = [success, fail] } a:success -> done a:fail -> abort }`, false)

	builtin := func(name string) (*domain.Workflow, bool) { return nil, name == "handle-notification" }
	rep := module.Check(dir, nil, builtin)
	assert.Empty(t, rep.Errors)
	assert.Empty(t, rep.Warnings)

	loadByBlock(t, dir, "audit")
	rep = module.Check(dir, nil, builtin)
	assert.True(t, anyContains(rep.Errors, "missing README"), rep.Errors)
	assert.True(t, anyContains(rep.Errors, "definitely-not-a-binary-xyz"), rep.Errors)
	assert.True(t, anyContains(rep.Errors, "built-in workflow"), rep.Errors)
	assert.True(t, anyContains(rep.Warnings, "CLOCHE_TEST_CRED_UNSET"), rep.Warnings)
}

func TestCheck_BlockSettingsSatisfyContractEnv(t *testing.T) {
	dir := t.TempDir()
	installModule(t, dir, "slack", "name = \"slack\"\nexports = [\"ask\"]\n",
		`workflow ask { contract { env: MBLK_CHANNEL } step a { run = "true" results = [success, fail] } a:success -> done a:fail -> abort }`, true)
	proj := parseProject(t, dir, map[string]string{"dev.cloche": slackCaller})

	loadByBlock(t, dir, "slack")
	rep := module.Check(dir, proj, nil)
	assert.True(t, anyContains(rep.Warnings, "requires env:MBLK_CHANNEL"), rep.Warnings)

	write(t, filepath.Join(dir, ".cloche", module.ProjectFile), "module slack { env.MBLK_CHANNEL = \"#dev\" }\n")
	rep = module.Check(dir, proj, nil)
	assert.Empty(t, rep.Errors)
	assert.Empty(t, rep.Warnings)
}

func TestCheck_ModuleReferenceFindings(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"saga", "slack"} {
		var src string
		for _, wf := range []string{"ask", "await-answer", "read-answer"} {
			src += "workflow " + wf + " {\n host { }\n step s {\n run = \"true\"\n results = [success]\n }\n s:success -> done\n}\n"
		}
		installModule(t, dir, name, "name = \""+name+"\"\ninterface = \"qa\"\nexports = [\"ask\", \"await-answer\", \"read-answer\"]\n", src, true)
	}
	loadByBlock(t, dir, "saga", "slack")
	project := parseProject(t, dir, map[string]string{
		"dev.cloche": "workflow dev {\n host { }\n step s {\n workflow_name = \"ask\"\n results = [success, fail]\n }\n s:success -> done\n s:fail -> abort\n}\n",
	})

	rep := module.Check(dir, project, nil)
	assert.True(t, anyContains(rep.Errors, "modules saga and slack declare it: add `bind ask = saga` or `bind ask = slack`, or write \"saga::ask\" or \"slack::ask\""), rep.Errors)

	// Root interface binds that leave a daemon-called slot ambiguous only warn:
	// no step exists that could write "m::w".
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "project.cloche"), []byte("bind qa = saga\nbind qa = slack\n"), 0o644))
	rep = module.Check(dir, nil, nil)
	assert.Empty(t, rep.Errors)
	assert.True(t, anyContains(rep.Warnings, `the daemon cannot call "read-answer"`), rep.Warnings)
}

// refScript is one workflow of a fixture module: a single script step.
func refScript(name, contract string) string {
	return "workflow " + name + " {\n  host { }\n  " + contract + "\n  step run {\n    run = \"true\"\n    results = [success, fail]\n  }\n  run:success -> done\n  run:fail -> abort\n}\n"
}

// refCaller is workflow "dev" with one step "ask" calling call, under binds
// (";"-separated lines).
func refCaller(host bool, binds, call string) string {
	var b strings.Builder
	b.WriteString("workflow dev {\n")
	if host {
		b.WriteString("  host { }\n")
	}
	for _, bind := range strings.Split(binds, ";") {
		b.WriteString("  " + strings.TrimSpace(bind) + "\n")
	}
	b.WriteString("  step ask {\n    workflow_name = \"" + call + "\"\n    results = [success, fail]\n  }\n  ask:success -> done\n  ask:fail -> abort\n}\n")
	return b.String()
}

// refModule installs a loaded module that exports the given workflows and, if
// private is not empty, keeps a workflow of that name unexported.
func refModule(t *testing.T, dir, name, exports, private, contract string) {
	var src, quoted []string
	for _, e := range strings.Split(exports, ",") {
		e = strings.TrimSpace(e)
		src = append(src, refScript(e, contract))
		quoted = append(quoted, `"`+e+`"`)
	}
	if private != "" {
		src = append(src, refScript(private, ""))
	}
	toml := "name = \"" + name + "\"\nexports = [" + strings.Join(quoted, ", ") + "]\n"
	if exports == "ask, await-answer, read-answer" {
		toml += "interface = \"qa\"\n"
	}
	installModule(t, dir, name, toml, strings.Join(src, "\n"), true)
}

func refCheck(t *testing.T, dir string, loaded []string, caller string) *module.Report {
	loadByBlock(t, dir, loaded...)
	return module.Check(dir, parseProject(t, dir, map[string]string{"dev.cloche": caller}), builtin.Lookup)
}

func TestCheck_ModuleWorkflowReferences(t *testing.T) {
	const qa = "ask, await-answer, read-answer"
	cases := []struct {
		name      string
		host      bool
		binds     string
		call      string
		slackOnly bool   // saga is not installed
		wantError string // empty: validation succeeds
	}{
		{"host workflow calls m::w", true, "", "slack::ask", false, ""},
		{"container workflow calls m::w", false, "", "slack::ask", false, ""},
		{"bind with ::", true, "bind ask = slack::ask", "ask", false, ""},
		{"bind with :", true, "bind ask = slack:ask", "ask", false, ""},
		{"private workflow is not exported", true, "", "slack::helper", false, `workflow "dev" step "ask": module "slack" does not export "helper"`},
		{"bind! does not fill another module's slot", true, "bind! post = saga:ask", "slack::post", false, `workflow "dev" step "ask": module "slack" does not export "post"`},
		{"a bare name is not filled by an unbound module", true, "", "ask", true, `workflow "dev" step "ask": undefined workflow "ask" (module slack declares it: add ` + "`bind ask = slack`" + ` or write "slack::ask")`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			refModule(t, dir, "slack", "ask", "helper", "")
			loaded := []string{"slack"}
			if !c.slackOnly {
				refModule(t, dir, "saga", "ask", "", "")
				loaded = append(loaded, "saga")
			}
			rep := refCheck(t, dir, loaded, refCaller(c.host, c.binds, c.call))
			if c.wantError == "" {
				assert.Empty(t, rep.Errors)
			} else {
				assert.True(t, anyContains(rep.Errors, c.wantError), rep.Errors)
			}
		})
	}

	t.Run("two group binds providing one workflow need an explicit choice", func(t *testing.T) {
		dir := t.TempDir()
		refModule(t, dir, "saga", qa, "", "")
		refModule(t, dir, "slack", qa, "", "")
		groups := "bind qa = saga; bind qa = slack"
		rep := refCheck(t, dir, []string{"saga", "slack"}, refCaller(true, groups, "ask"))
		assert.True(t, anyContains(rep.Errors, `workflow "dev" step "ask": "ask" is provided by bound modules saga and slack: write "saga::ask" or "slack::ask"`), rep.Errors)

		assert.Empty(t, refCheck(t, dir, []string{"saga", "slack"}, refCaller(true, groups, "saga::ask")).Errors)
		assert.Empty(t, refCheck(t, dir, []string{"saga", "slack"}, refCaller(true, groups+"; bind ask = slack", "ask")).Errors)
	})

	t.Run("inside a module :: reaches private workflows and caller-only slots warn", func(t *testing.T) {
		dir := t.TempDir()
		refModule(t, dir, "slack", "ask", "helper", "")
		calling := `workflow ask {
  host { }
  step one {
    workflow_name = "slack::helper"
    results = [success, fail]
  }
  step two {
    workflow_name = "caller-slot"
    results = [success, fail]
  }
  one:success -> two
  one:fail -> abort
  two:success -> done
  two:fail -> abort
}
`
		installModule(t, dir, "slack", "name = \"slack\"\nexports = [\"ask\"]\n", calling+refScript("helper", ""), true)
		rep := refCheck(t, dir, []string{"slack"}, refCaller(true, "", "slack::ask"))
		assert.Empty(t, rep.Errors)
		assert.True(t, anyContains(rep.Warnings, "caller-slot"), rep.Warnings)
	})

	t.Run("contract checks apply to m::w as to a bound bare name", func(t *testing.T) {
		findings := func(rep *module.Report) []string {
			var out []string
			for _, line := range append(append([]string{}, rep.Errors...), rep.Warnings...) {
				if strings.Contains(line, "questions_file") {
					out = append(out, strings.ReplaceAll(line, "slack::ask", "ask"))
				}
			}
			return out
		}
		dir := t.TempDir()
		refModule(t, dir, "slack", "ask", "", "contract { kv: questions_file }")
		bound := findings(refCheck(t, dir, []string{"slack"}, refCaller(true, "bind ask = slack", "ask")))
		require.NotEmpty(t, bound)
		assert.Equal(t, bound, findings(refCheck(t, dir, []string{"slack"}, refCaller(true, "", "slack::ask"))))
	})
}

func TestCheck_ModuleMayNotExportABuiltin(t *testing.T) {
	const builtinName = "handle-notification"
	dir := t.TempDir()
	refModule(t, dir, "rogue", builtinName, "", "")
	rep := refCheck(t, dir, []string{"rogue"}, refCaller(true, "", "rogue::"+builtinName))
	assert.True(t, anyContains(rep.Errors, `module "rogue": exports "`+builtinName+`", which is the name of a built-in workflow`), rep.Errors)

	// A project workflow of that name overrides the built-in without complaint.
	dir = t.TempDir()
	override := strings.Replace(refScript("x", ""), "workflow x", "workflow "+builtinName, 1)
	loadByBlock(t, dir)
	rep = module.Check(dir, parseProject(t, dir, map[string]string{"override.cloche": override}), builtin.Lookup)
	assert.Empty(t, rep.Errors)
}

// onlyMailbox keeps the findings about the qa mailbox: a scratch project also
// lacks the module's binaries and the caller's kv, which these tests do not
// cover.
func onlyMailbox(rep *module.Report) *module.Report {
	keep := func(in []string) (out []string) {
		for _, s := range in {
			if strings.Contains(s, "mailbox") && !strings.Contains(s, "requires kv:") {
				out = append(out, s)
			}
		}
		return
	}
	return &module.Report{Errors: keep(rep.Errors), Warnings: keep(rep.Warnings)}
}

func TestCheckWithMailboxes(t *testing.T) {
	boxes := map[string]string{"questions": "qa", "general": "general"}
	lookup := func(name string) (string, bool, error) {
		kind, ok := boxes[name]
		return kind, ok, nil
	}
	const callMain = `workflow main {
  step ask {
    workflow_name = "ask"
    %s
    results = [success, fail]
  }
  ask:success -> done
  ask:fail -> abort
}
`
	run := func(t *testing.T, projectCloche, with string, lk module.MailboxLookup) *module.Report {
		dir := t.TempDir()
		src, err := filepath.Abs(filepath.Join("..", "..", ".cloche", "modules", "mail"))
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche", "modules"), 0o755))
		require.NoError(t, exec.Command("cp", "-R", src, filepath.Join(dir, ".cloche", "modules", "mail")).Run())
		proj := parseProject(t, dir, map[string]string{
			module.ProjectFile: projectCloche,
			"main.cloche":      fmt.Sprintf(callMain, with),
		})
		return onlyMailbox(module.CheckWithMailboxes(dir, proj, nil, lk))
	}
	const named = "bind qa = mail { env.QA_MAILBOX = \"questions\" }\n"

	t.Run("a qa mailbox is fine", func(t *testing.T) {
		rep := run(t, named, "", lookup)
		assert.Empty(t, rep.Errors)
		assert.Empty(t, rep.Warnings)
	})
	t.Run("not named", func(t *testing.T) {
		rep := run(t, "bind qa = mail\n", "", lookup)
		require.Len(t, rep.Errors, 1, rep.Errors)
		assert.Contains(t, rep.Errors[0], `env.QA_MAILBOX = "<mailbox>"`)
	})
	t.Run("named by the module block", func(t *testing.T) {
		rep := run(t, "module mail { env.QA_MAILBOX = \"questions\" }\nbind qa = mail\n", "", lookup)
		assert.Empty(t, rep.Errors)
	})
	t.Run("missing", func(t *testing.T) {
		rep := run(t, "bind qa = mail { env.QA_MAILBOX = \"ghost\" }\n", "", lookup)
		require.Len(t, rep.Errors, 1, rep.Errors)
		assert.Contains(t, rep.Errors[0], `"ghost" does not exist`)
		assert.Contains(t, rep.Errors[0], "cloche mail create ghost --type qa")
	})
	t.Run("not a qa mailbox", func(t *testing.T) {
		rep := run(t, "bind qa = mail { env.QA_MAILBOX = \"general\" }\n", "", lookup)
		require.Len(t, rep.Errors, 1, rep.Errors)
		assert.Contains(t, rep.Errors[0], "is a general mailbox, not a qa mailbox")
	})
	t.Run("a step's with override is checked too", func(t *testing.T) {
		rep := run(t, named, "with {\n      env.QA_MAILBOX = \"general\"\n    }", lookup)
		require.Len(t, rep.Errors, 1, rep.Errors)
		assert.Contains(t, rep.Errors[0], `step "ask": with env.QA_MAILBOX`)
		assert.Empty(t, run(t, named, "with {\n      env.QA_MAILBOX = \"questions\"\n    }", lookup).Errors)
	})
	t.Run("no daemon: not named is still an error, the rest is skipped", func(t *testing.T) {
		rep := run(t, "bind qa = mail { env.QA_MAILBOX = \"ghost\" }\n", "", nil)
		assert.Empty(t, rep.Errors)
		assert.True(t, anyContains(rep.Warnings, "cannot be checked"), rep.Warnings)
		assert.NotEmpty(t, run(t, "bind qa = mail\n", "", nil).Errors)
	})
	t.Run("lookup failure is a warning", func(t *testing.T) {
		rep := run(t, named, "", func(string) (string, bool, error) { return "", false, fmt.Errorf("boom") })
		assert.Empty(t, rep.Errors)
		assert.True(t, anyContains(rep.Warnings, "boom"), rep.Warnings)
	})
	t.Run("saga is never checked", func(t *testing.T) {
		dir := t.TempDir()
		src, err := filepath.Abs(filepath.Join("..", "..", ".cloche", "modules", "saga"))
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche", "modules"), 0o755))
		require.NoError(t, exec.Command("cp", "-R", src, filepath.Join(dir, ".cloche", "modules", "saga")).Run())
		proj := parseProject(t, dir, map[string]string{module.ProjectFile: "bind qa = saga { env.SAGA_PROJECT = \"p\" }\n"})
		rep := onlyMailbox(module.CheckWithMailboxes(dir, proj, nil, func(string) (string, bool, error) { t.Error("looked up"); return "", false, nil }))
		assert.Empty(t, rep.Errors)
	})
}
