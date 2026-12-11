package module_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/module"
)

func TestResolveSlot_ModuleRef(t *testing.T) {
	r := newResolver()
	forced := fr("dev", sc(module.ScopeWorkflow, "", bind("review", "quick-review", true)))

	got, err := r.ResolveSlot(module.CallStack{forced}, "ruby-review::review")
	require.NoError(t, err)
	assert.Equal(t, "ruby-review", got.Workflow.Module, "bind! is not consulted")
	assert.Nil(t, got.Env)

	var notExported *module.NotExportedError
	_, err = r.ResolveSlot(module.CallStack{forced}, "ruby-review::rubocop")
	assert.ErrorAs(t, err, &notExported)

	// Private workflows are reachable only from a call site inside the module,
	// not from a project workflow that module called.
	inside := module.Frame{Workflow: "review", Module: "ruby-review"}
	got, err = r.ResolveSlot(module.CallStack{inside}, "ruby-review::rubocop")
	require.NoError(t, err)
	assert.Equal(t, "rubocop", got.Workflow.Name)
	_, err = r.ResolveSlot(module.CallStack{inside, forced}, "ruby-review::rubocop")
	assert.ErrorAs(t, err, &notExported)

	_, err = r.ResolveSlot(nil, "absent::review")
	assert.ErrorContains(t, err, `module "absent" is not installed`)
}

func TestResolveSlot_ColonSpellingsOfBindTargets(t *testing.T) {
	for _, target := range []string{"ruby-review:review", "ruby-review::review"} {
		got, err := newResolver().ResolveSlot(module.CallStack{fr("dev", sc(module.ScopeStep, "", bind("x", target, false)))}, "x")
		require.NoError(t, err, target)
		assert.Equal(t, "review", got.Workflow.Name, target)
	}
}

func TestResolveSlot_TwoGroupProviders(t *testing.T) {
	r := groupResolver()
	for _, name := range []string{"saga", "slack"} {
		wfs := map[string]*domain.Workflow{}
		for _, slot := range qaSlots {
			wfs[slot] = wfn(slot, name)
		}
		r.Registry.Modules[name] = &module.Module{Manifest: module.Manifest{Name: name, Interface: "qa", Exports: qaSlots}, Workflows: wfs}
	}
	group := func(target string, force bool) domain.Bind {
		return domain.Bind{Slot: "qa", Target: target, Force: force}
	}
	both := sc(module.ScopeWorkflow, "", group("slack", false), group("saga", false))
	resolve := func(scopes ...module.Scope) (*module.Resolved, error) {
		return r.ResolveSlot(module.CallStack{fr("dev", scopes...)}, "ask")
	}

	var amb *module.AmbiguousSlotError
	_, err := resolve(both)
	require.ErrorAs(t, err, &amb)
	assert.Equal(t, []string{"saga", "slack"}, amb.Modules)

	for name, scopes := range map[string][]module.Scope{
		"per-slot bind in the same scope": {sc(module.ScopeWorkflow, "", group("saga", false), group("slack", false), bind("ask", "slack", false))},
		"inner scope":                     {sc(module.ScopeStep, "", group("slack", false)), both},
		"outer bind!":                     {both, sc(module.ScopeFile, "", bind("ask", "slack", true))},
		"bind! beside a plain bind":       {sc(module.ScopeWorkflow, "", group("slack", true), group("saga", false))},
		"same module twice":               {sc(module.ScopeWorkflow, "", group("slack", false), group("slack", false))},
	} {
		got, err := resolve(scopes...)
		require.NoError(t, err, name)
		assert.Equal(t, "slack", got.Workflow.Module, name)
	}

	// An outer ambiguity forced onto an inner choice is still ambiguous.
	_, err = resolve(sc(module.ScopeStep, "", bind("ask", "slack", false)),
		sc(module.ScopeFile, "", group("saga", true), group("slack", true)))
	assert.ErrorAs(t, err, &amb)
}
