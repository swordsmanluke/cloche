package module_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
