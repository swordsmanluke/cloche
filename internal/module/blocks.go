package module

import (
	"fmt"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dsl"
)

// NotLoadedError reports a reference to an installed module that nothing loads.
type NotLoadedError struct{ Module string }

func (e *NotLoadedError) Error() string {
	return fmt.Sprintf("module %q is not loaded: add `module %s { }` to .cloche/%s", e.Module, e.Module, ProjectFile)
}

// UninstalledBlocks returns the names of module blocks that name no installed
// module, in file order.
func (r *Registry) UninstalledBlocks() []string {
	var out []string
	for _, b := range r.Blocks {
		if _, ok := r.Modules[b.Name]; !ok {
			out = append(out, b.Name) // a block loads any installed module
		}
	}
	return out
}

// UninstalledBlock words the error for a block naming a missing module.
func UninstalledBlock(name string) string {
	return fmt.Sprintf("%s: module block names %q, which is not installed", ProjectFile, name)
}

// selectLoaded splits the installed modules (all in r.Modules on entry) into
// loaded and ignored. Loaded modules are those named by a module block or
// targeted by a bind of the project or of another loaded module. A "m::w"
// step loads nothing.
func (r *Registry) selectLoaded(projectBinds []domain.Bind) {
	r.Ignored, r.Modules = r.Modules, make(map[string]*Module)
	var load func(name string)
	loadTargets := func(binds []domain.Bind) {
		for _, b := range binds {
			load(targetModule(b.Target))
		}
	}
	load = func(name string) {
		m, ok := r.Ignored[name]
		if !ok {
			return // already loaded, or not a module
		}
		delete(r.Ignored, name)
		r.Modules[name] = m
		for _, binds := range m.FileBinds {
			loadTargets(binds)
		}
		for _, wf := range m.Workflows {
			loadTargets(workflowBinds(wf))
		}
	}
	for _, b := range r.Blocks {
		load(b.Name)
	}
	loadTargets(projectBinds)
}

// allBinds returns the binds of every scope in a parsed file.
func allBinds(f *dsl.File) []domain.Bind {
	out := append([]domain.Bind(nil), f.Binds...)
	for _, wf := range f.Workflows {
		out = append(out, workflowBinds(wf)...)
	}
	return out
}

// workflowBinds returns the workflow- and step-scope binds of wf.
func workflowBinds(wf *domain.Workflow) []domain.Bind {
	out := append([]domain.Bind(nil), wf.Binds...)
	for _, st := range wf.Steps {
		out = append(out, st.Binds...)
	}
	return out
}

// blockEnv returns the settings of mod's module block. Safe on a nil registry
// and for project workflows (mod "").
func (r *Registry) blockEnv(mod string) map[string]string {
	if r == nil {
		return nil
	}
	for _, b := range r.Blocks {
		if b.Name == mod {
			return b.Env
		}
	}
	return nil
}

// rootBindEnv returns the settings of the project.cloche bind that points
// slot, or an interface covering it, at module mod, so that "mod::slot" and a
// bare slot bound to mod behave alike. As in ResolveSlot, a per-slot bind beats
// an interface bind, the last duplicate wins, and the first bind! beats the rest.
func (r *Registry) rootBindEnv(mod, slot string) map[string]string {
	var perSlot, iface *domain.Bind
	take := func(win **domain.Bind, b *domain.Bind) {
		if *win == nil || !(*win).Force {
			*win = b
		}
	}
	for i := range r.Root {
		b := &r.Root[i]
		switch {
		case targetModule(b.Target) != mod:
		case b.Slot == slot && r.interfaceModule(*b) == nil:
			take(&perSlot, b)
		case r.offers(*b, slot):
			take(&iface, b)
		}
	}
	if perSlot != nil {
		return perSlot.Env
	}
	if iface != nil {
		return iface.Env
	}
	return nil
}
