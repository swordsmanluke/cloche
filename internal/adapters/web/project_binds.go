package web

import (
	"maps"
	"slices"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/module"
)

// boundExports finds the module workflows the project's own binds resolve to,
// as module name -> export names. Every place the project can write a bind is
// resolved as a call made there would be: project.cloche alone, then each
// workflow (with its file's binds) and each of its steps. So a bind that
// nothing can reach, such as one overridden by a bind!, does not count. Binds
// written inside modules are not the project's, and a bind that does not
// resolve counts for nothing (`cloche validate` reports it).
func boundExports(dir string, reg *module.Registry) map[string]map[string]bool {
	project := map[string]*domain.Workflow{}
	// The notices and unreadable files are the Workflows tab's to report.
	found, _ := scanProjectWorkflows(dir)
	for _, f := range found {
		if f.wf != nil {
			project[f.name] = f.wf
		}
	}
	resolver := &module.Resolver{Registry: reg, Project: project}

	bound := map[string]map[string]bool{}
	at := func(stack module.CallStack) {
		binds := [][]domain.Bind{reg.Root}
		for _, frame := range stack {
			for _, scope := range frame.Scopes {
				binds = append(binds, scope.Binds)
			}
		}
		for slot := range boundSlots(reg, binds) {
			res, err := resolver.ResolveSlot(stack, slot)
			if err != nil || res.Workflow.Module == "" {
				continue
			}
			if bound[res.Workflow.Module] == nil {
				bound[res.Workflow.Module] = map[string]bool{}
			}
			bound[res.Workflow.Module][res.Workflow.Name] = true
		}
	}
	at(nil)
	for _, wf := range project {
		at(module.CallStack{reg.FrameFor(wf, nil)})
		for _, step := range wf.Steps {
			at(module.CallStack{reg.FrameFor(wf, step)})
		}
	}
	return bound
}

// boundSlots is the slots the binds name, an interface bind (`bind qa = saga`)
// naming every export of its module, as module.BoundSlots counts them.
func boundSlots(reg *module.Registry, scopes [][]domain.Bind) map[string]bool {
	slots := map[string]bool{}
	for _, binds := range scopes {
		for _, b := range binds {
			slots[b.Slot] = true
			if m := reg.Modules[b.Target]; m != nil && !m.Exported(b.Slot) {
				for _, slot := range m.Exports {
					slots[slot] = true
				}
			}
		}
	}
	return slots
}

// installedModules is every installed module of reg by name, loaded or not:
// the registry loads only those a module block or a bind names.
func installedModules(reg *module.Registry) ([]string, map[string]*module.Module) {
	all := maps.Clone(reg.Ignored)
	if all == nil {
		all = map[string]*module.Module{}
	}
	maps.Copy(all, reg.Modules)
	return slices.Sorted(maps.Keys(all)), all
}
