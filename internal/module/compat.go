package module

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// Compatibility between the providers of an interface. The first bound
// implementation defines it: its exports and their contracts. Ignored modules
// are neither definitions nor compared.

// interfaceDefinitions maps each interface the project binds to the module
// defining it: the target of the first interface bind in project.cloche, else
// in the other project files by name. Within a file, top-level binds come
// first, then those of its workflows and steps by name.
func interfaceDefinitions(reg *Registry, project map[string]*domain.Workflow) map[string]*Module {
	defs := map[string]*Module{}
	add := func(binds []domain.Bind) {
		for _, b := range binds {
			if m := reg.interfaceModule(b); m != nil && defs[b.Slot] == nil {
				defs[b.Slot] = m
			}
		}
	}
	add(reg.Root)

	files := map[string]bool{}
	for path := range reg.FileBinds {
		files[path] = true
	}
	for _, wf := range project {
		files[wf.SourceFile] = true
	}
	paths := sortedKeys(files)
	slices.SortStableFunc(paths, func(a, b string) int {
		aRoot, bRoot := filepath.Base(a) == ProjectFile, filepath.Base(b) == ProjectFile
		switch {
		case aRoot == bRoot:
			return strings.Compare(filepath.Base(a), filepath.Base(b))
		case aRoot:
			return -1
		}
		return 1
	})
	for _, path := range paths {
		add(reg.FileBinds[path])
		for _, name := range sortedKeys(project) {
			wf := project[name]
			if wf.SourceFile != path {
				continue
			}
			add(wf.Binds)
			for _, sn := range sortedKeys(wf.Steps) {
				add(wf.Steps[sn].Binds)
			}
		}
	}
	return defs
}

// checkProviders warns about each way a loaded provider of an interface differs
// from its definition. Calls that such a difference breaks are errors of their
// own (checkBoundExport, checkContract, and "m::w" resolution). env: is
// provider configuration and is not compared.
func checkProviders(reg *Registry, defs map[string]*Module, rep *Report) {
	providers := reg.Interfaces()
	for _, iface := range sortedKeys(defs) {
		def := defs[iface]
		for _, name := range providers[iface] {
			p := reg.Modules[name]
			if p == def {
				continue
			}
			differs := func(format string, a ...any) {
				rep.warnf("module %q: differs from interface %q as defined by module %q: "+format,
					append([]any{name, iface, def.Name}, a...)...)
			}
			for _, w := range def.Exports {
				if !p.Exported(w) {
					differs("does not export %q", w)
					continue
				}
				want, got := def.Workflows[w], p.Workflows[w]
				if want == nil || got == nil {
					continue // an export without a workflow: checkModules
				}
				wc, gc := signature(want), signature(got)
				for _, k := range gc.KV {
					if !contains(wc.KV, k) && !seededKeys[k] {
						differs("%q requires extra kv:%s", w, k)
					}
				}
				for _, k := range wc.Out {
					if !contains(gc.Out, k) {
						differs("%q does not write out:%s", w, k)
					}
				}
			}
		}
	}
}

// signature is wf's contract; a workflow without one requires and writes nothing.
func signature(wf *domain.Workflow) domain.Contract {
	if wf.Contract == nil {
		return domain.Contract{}
	}
	return *wf.Contract
}

// checkBoundExport reports a call of an interface workflow that is bound to a
// provider lacking it: the winning interface bind in the call's static scopes
// points at modules none of which export slot, so the call would silently go
// elsewhere. A per-slot bind for slot is an explicit choice and silences it.
func checkBoundExport(reg *Registry, defs map[string]*Module, frame Frame, label, slot string, rep *Report) bool {
	scopes := frame.Scopes
	if len(reg.Root) > 0 {
		scopes = append(slices.Clip(scopes), Scope{Kind: ScopeRoot, Binds: reg.Root})
	}
	reported := false
	for _, iface := range sortedKeys(defs) {
		if !defs[iface].Exported(slot) || chosenElsewhere(reg, scopes, iface, slot) {
			continue
		}
		targets := winningProviders(reg, scopes, iface)
		if slices.ContainsFunc(targets, func(m *Module) bool { return m.Exported(slot) }) {
			continue
		}
		for _, m := range targets {
			rep.errorf("workflow %q step %q: bind %s = %s: module %q does not export %q",
				label, frame.Step, iface, m.Name, m.Name, slot)
			reported = true
		}
	}
	return reported
}

// chosenElsewhere reports whether a bind other than one of interface iface
// covers slot: a per-slot bind, or another interface's bind.
func chosenElsewhere(reg *Registry, scopes []Scope, iface, slot string) bool {
	for _, sc := range scopes {
		for _, b := range sc.Binds {
			if reg.interfaceModule(b) == nil && b.Slot == slot || b.Slot != iface && reg.offers(b, slot) {
				return true
			}
		}
	}
	return false
}

// winningProviders returns the modules bound to iface in the scope that wins
// for it, as ResolveSlot chooses: the innermost, unless a bind! further out
// overrides it. scopes are innermost first.
func winningProviders(reg *Registry, scopes []Scope, iface string) []*Module {
	var plain, forced []*Module
	for _, sc := range scopes {
		var here, hereForced []*Module
		for _, b := range sc.Binds {
			m := reg.interfaceModule(b)
			switch {
			case m == nil || b.Slot != iface:
			case b.Force:
				hereForced = append(hereForced, m)
			default:
				here = append(here, m)
			}
		}
		if plain == nil {
			plain = here
		}
		if hereForced != nil {
			forced = hereForced // the outermost bind! wins
		}
	}
	if forced != nil {
		return forced
	}
	return plain
}
