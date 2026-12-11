package module

import (
	"fmt"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// An interface is the name a module declares in module.toml (`interface =
// "qa"`). `bind qa = <module>` binds every export of a module declaring it.

// Interfaces maps each interface declared by a loaded module to the sorted
// names of the modules declaring it. Ignored modules declare nothing.
func (r *Registry) Interfaces() map[string][]string {
	out := map[string][]string{}
	for _, name := range r.Names() {
		if i := r.Modules[name].Interface; i != "" {
			out[i] = append(out[i], name)
		}
	}
	return out
}

// interfaceModule returns the module b binds as an interface, or nil when b is
// not an interface bind. Safe on a nil registry.
func (r *Registry) interfaceModule(b domain.Bind) *Module {
	if r == nil {
		return nil
	}
	if m := r.Modules[b.Target]; m != nil && m.Interface != "" && m.Interface == b.Slot {
		return m
	}
	return nil
}

// offers reports whether b is an interface bind covering slot.
func (r *Registry) offers(b domain.Bind, slot string) bool {
	m := r.interfaceModule(b)
	return m != nil && m.Exported(slot)
}

// meantToOffer reports whether b looks like an interface bind that would cover
// slot if its module declared the interface: the target is a module that
// exports slot, but neither declares nor exports the bound name.
func (r *Registry) meantToOffer(b domain.Bind, slot string) bool {
	if r == nil || r.interfaceModule(b) != nil {
		return false
	}
	m := r.Modules[b.Target]
	return m != nil && !m.Exported(b.Slot) && m.Exported(slot)
}

// UndeclaredInterfaceError reports a bind of a bare module name that the module
// satisfies neither way: it does not export the bound name, nor declare it as
// its interface.
type UndeclaredInterfaceError struct {
	Module   string
	Name     string // the bound name
	Declared string // the module's interface, "" when module.toml has none
}

func (e *UndeclaredInterfaceError) Error() string {
	if e.Declared == "" {
		return fmt.Sprintf("module %q does not export workflow %q, and its %s has no `interface` line: to bind it as an interface, update the module so that it declares interface = %q (`cloche module update %s` for a module added from git)",
			e.Module, e.Name, ManifestFile, e.Name, e.Module)
	}
	return fmt.Sprintf("module %q does not export workflow %q and does not declare interface %q (it declares %q)",
		e.Module, e.Name, e.Name, e.Declared)
}
