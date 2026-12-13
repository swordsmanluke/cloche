package module_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/module"
)

func TestLoad_LoadedSetFollowsBindsInEveryScope(t *testing.T) {
	step := func(extra string) string {
		return "workflow w {\n " + extra + "\n step s {\n run = \"true\"\n results = [success]\n }\n s:success -> done\n}\n"
	}
	dir := t.TempDir()
	for name, src := range map[string]string{
		"blocked": "bind a = chained\n" + step(""),
		"chained": step("bind b = deeper::w"),
		"deeper":  step(""),
		"rooted":  step(""),
		"filed":   step(""),
		"flowed":  step(""),
		"stepped": step(""),
		"unused":  "bind c = orphan\n" + step(""),
		"orphan":  step(""),
		"called":  step(""),
	} {
		installModule(t, dir, name, "name = \""+name+"\"\nexports = [\"w\"]\n", src, true)
	}
	write(t, filepath.Join(dir, ".cloche", module.ProjectFile), "module blocked { env.X = \"1\" }\nbind r = rooted\n")
	write(t, filepath.Join(dir, ".cloche", "main.cloche"), `bind f = filed
workflow main {
  bind w = flowed:w
  step s {
    bind s = stepped
    workflow_name = "called::w"
    results = [success]
  }
  s:success -> done
}
`)

	reg, err := module.Load(dir)
	require.NoError(t, err)
	assert.Equal(t, []string{"blocked", "chained", "deeper", "filed", "flowed", "rooted", "stepped"}, reg.Names())
	assert.Equal(t, map[string]string{"X": "1"}, reg.Blocks[0].Env)

	_, err = reg.Export("called", "w")
	var notLoaded *module.NotLoadedError
	assert.ErrorAs(t, err, &notLoaded, `a "m::w" step loads nothing`)
	_, err = reg.Export("nosuch", "w")
	assert.ErrorContains(t, err, "not installed")
}

func TestResolveSlot_ModuleSettings(t *testing.T) {
	dir := t.TempDir()
	flow := func(name string) string {
		return "workflow " + name + " {\n host {}\n step s {\n run = \"true\"\n results = [success]\n }\n s:success -> done\n}\n"
	}
	installModule(t, dir, "saga", "name = \"saga\"\ninterface = \"qa\"\nexports = [\"ask\", \"await-answer\", \"read-answer\"]\n",
		flow("ask")+flow("await-answer")+flow("read-answer")+flow("private"), true)
	write(t, filepath.Join(dir, ".cloche", module.ProjectFile), `module saga { env.A = "block" env.B = "block" }
bind qa = saga { env.B = "interface" }
bind await-answer = saga { env.B = "first" }
bind await-answer = saga { env.B = "last" }
bind! read-answer = saga { env.B = "forced" }
bind read-answer = saga { env.B = "plain" }
`)
	reg, err := module.Load(dir)
	require.NoError(t, err)
	rs := &module.Resolver{Registry: reg}

	for slot, want := range map[string]string{
		"ask":          "interface",
		"await-answer": "last",   // a per-slot bind beats the interface bind
		"read-answer":  "forced", // bind! beats the plain bind beside it
	} {
		for _, ref := range []string{slot, "saga::" + slot} {
			res, err := rs.ResolveSlot(nil, ref)
			require.NoError(t, err, ref)
			assert.Equal(t, map[string]string{"A": "block", "B": want}, res.Env, ref)
		}
	}

	inside := module.CallStack{{Workflow: "ask", Module: "saga"}}
	res, err := rs.ResolveSlot(inside, "saga::private")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"A": "block", "B": "block"}, res.Env)
}

func TestResolveSlot_RootBindToAnotherModuleGivesNoSettings(t *testing.T) {
	dir := t.TempDir()
	flow := "workflow ask {\n host {}\n step s {\n run = \"true\"\n results = [success]\n }\n s:success -> done\n}\n"
	for _, name := range []string{"slack", "saga"} {
		installModule(t, dir, name, "name = \""+name+"\"\nexports = [\"ask\"]\n", flow, true)
	}
	write(t, filepath.Join(dir, ".cloche", module.ProjectFile), "bind ask = saga { env.SAGA_PROJECT = \"cloche\" }\nmodule slack { }\n")
	reg, err := module.Load(dir)
	require.NoError(t, err)

	res, err := (&module.Resolver{Registry: reg}).ResolveSlot(nil, "slack::ask")
	require.NoError(t, err)
	assert.NotContains(t, res.Env, "SAGA_PROJECT")
}
