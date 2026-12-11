package module

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// ScopeKind names where a group of binds was written.
type ScopeKind string

const (
	ScopeStep     ScopeKind = "step"
	ScopeWorkflow ScopeKind = "workflow"
	ScopeFile     ScopeKind = "file"
	ScopeRoot     ScopeKind = "project"
)

// Scope is the binds written at one position.
type Scope struct {
	Kind ScopeKind
	// Module is the module the binds were written in; "" for project files.
	// A bare-name target written inside a module may name one of that
	// module's own workflows.
	Module string
	Binds  []domain.Bind
}

// Frame is the bind scopes contributed by one call level: the calling step,
// the workflow containing it, and that workflow's file (innermost first).
type Frame struct {
	Workflow string
	// Module is the module Workflow belongs to ("" for project workflows). A
	// "m::w" call made from inside m may reach m's private workflows.
	Module string
	Step   string
	Scopes []Scope
}

// CallStack lists frames outermost first; the last frame is the call site
// being resolved. It is what gets propagated to child runs.
type CallStack []Frame

// Push returns a new stack with f appended, leaving s untouched.
func (s CallStack) Push(f Frame) CallStack {
	out := make(CallStack, len(s)+1)
	copy(out, s)
	out[len(s)] = f
	return out
}

// EncodeStack serializes a call stack for hand-off to a container run.
func EncodeStack(s CallStack) (string, error) {
	b, err := json.Marshal(s)
	return string(b), err
}

// DecodeStack is the inverse of EncodeStack. Empty input is an empty stack.
func DecodeStack(raw string) (CallStack, error) {
	if raw == "" {
		return nil, nil
	}
	var s CallStack
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return nil, fmt.Errorf("decode bind scope: %w", err)
	}
	return s, nil
}

// StackEnv is the environment variable carrying an encoded call stack into a
// container run.
const StackEnv = "CLOCHE_BIND_SCOPE"

type stackKey struct{}

// WithStack attaches the call stack to ctx so child runs inherit it.
func WithStack(ctx context.Context, s CallStack) context.Context {
	return context.WithValue(ctx, stackKey{}, s)
}

// StackFromContext returns the call stack carried by ctx, if any.
func StackFromContext(ctx context.Context) CallStack {
	s, _ := ctx.Value(stackKey{}).(CallStack)
	return s
}

// FrameFor builds the frame for step (which may be nil) of wf, reading
// file-level binds from the module or project registry.
func (r *Registry) FrameFor(wf *domain.Workflow, step *domain.Step) Frame {
	f := Frame{Workflow: wf.Name, Module: wf.Module}
	var fileBinds []domain.Bind
	if r != nil {
		if wf.Module != "" {
			if m, ok := r.Modules[wf.Module]; ok {
				fileBinds = m.FileBinds[wf.SourceFile]
			}
		} else {
			fileBinds = r.FileBinds[wf.SourceFile]
		}
	}
	if step != nil {
		f.Step = step.Name
		if len(step.Binds) > 0 {
			f.Scopes = append(f.Scopes, Scope{Kind: ScopeStep, Module: wf.Module, Binds: step.Binds})
		}
	}
	if len(wf.Binds) > 0 {
		f.Scopes = append(f.Scopes, Scope{Kind: ScopeWorkflow, Module: wf.Module, Binds: wf.Binds})
	}
	if len(fileBinds) > 0 {
		f.Scopes = append(f.Scopes, Scope{Kind: ScopeFile, Module: wf.Module, Binds: fileBinds})
	}
	return f
}

// ErrSlotNotFound is wrapped by ResolveSlot's error when nothing — no bind,
// project workflow or built-in — provides the slot.
var ErrSlotNotFound = errors.New("slot not found")

// NotExportedError reports a "m::w" reference to a workflow that module m does
// not offer to the caller.
type NotExportedError struct{ Module, Workflow string }

func (e *NotExportedError) Error() string {
	return fmt.Sprintf("module %q does not export %q", e.Module, e.Workflow)
}

// AmbiguousSlotError reports that interface binds in one scope point at several
// modules that all provide the slot, and nothing else chooses between them.
type AmbiguousSlotError struct {
	Slot    string
	Modules []string // sorted
}

func (e *AmbiguousSlotError) Error() string {
	refs := make([]string, len(e.Modules))
	for i, m := range e.Modules {
		refs[i] = fmt.Sprintf("%q", m+domain.ModuleRefSep+e.Slot)
	}
	return fmt.Sprintf("%q is provided by bound modules %s: write %s",
		e.Slot, joinList(e.Modules, "and"), joinList(refs, "or"))
}

// joinList renders "a", "a or b", "a, b or c".
func joinList(items []string, conj string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	last := len(items) - 1
	return strings.Join(items[:last], ", ") + " " + conj + " " + items[last]
}

// Resolved is the outcome of ResolveSlot.
type Resolved struct {
	Workflow *domain.Workflow
	// Source describes where the choice came from, e.g. "bind in file
	// security.cloche", "project workflow" or "built-in".
	Source string
	// Env is the literal project settings of the call (nil if none): the
	// module block of the module providing Workflow, overlaid by the winning
	// bind's settings (for "m::w", those of a root bind pointing w at m).
	// Callers merge it over the enclosing call's env and under the call's
	// `with` env.
	Env map[string]string
}

// Resolver resolves slots against a registry, the project's workflows, and
// the built-ins.
type Resolver struct {
	Registry *Registry
	Project  map[string]*domain.Workflow
	Builtin  func(name string) (*domain.Workflow, bool)
}

// ResolveSlot picks the workflow for slot at the call site at the top of
// stack. A "m::w" slot names module m's workflow w directly: no bind affects
// which workflow it is (see Resolved.Env for its settings). A bare name resolves in the order: step → workflow → file → caller frames … → project.cloche
// root → project workflow → built-in. The innermost bind wins, except that a
// bind! overrides every bind beneath it, and among competing bind!s the
// outermost wins. An interface bind covers only its module's exports, and
// interface binds in the winning scope that point at different providers of
// slot yield an *AmbiguousSlotError. When no bind covers slot but one names a
// module that exports it without declaring the bound interface, the result is
// an *UndeclaredInterfaceError rather than a silent fallback.
func (rs *Resolver) ResolveSlot(stack CallStack, slot string) (*Resolved, error) {
	if mod, name, ok := strings.Cut(slot, domain.ModuleRefSep); ok {
		return rs.resolveModuleRef(stack, mod, name)
	}
	var ambiguous []string // set when the chosen bind is one of several providers
	var chosen *domain.Bind
	var chosenScope Scope
	var chosenFrame string
	var forced bool
	var undeclared error // the innermost bind lacking its interface declaration
	var considerScope func(sc Scope, frame string, match func(domain.Bind) bool) bool

	consider := func(sc Scope, frame string) {
		// A per-slot bind beats an interface bind in the same scope, so look
		// for exact matches first and fall back to interface matches.
		before := chosen
		if !considerScope(sc, frame, func(b domain.Bind) bool { return b.Slot == slot && rs.Registry.interfaceModule(b) == nil }) {
			considerScope(sc, frame, func(b domain.Bind) bool { return rs.Registry.offers(b, slot) })
			if chosen != before {
				ambiguous = rs.interfaceProviders(sc, slot)
			}
		} else if chosen != before {
			ambiguous = nil
		}
		for _, b := range sc.Binds {
			if undeclared == nil && rs.Registry.meantToOffer(b, slot) {
				_, err := rs.resolveTarget(b, sc)
				undeclared = fmt.Errorf("slot %q: bind in %s scope (%s): %w", slot, sc.Kind, frame, err)
			}
		}
	}
	considerScope = func(sc Scope, frame string, match func(domain.Bind) bool) bool {
		found := false
		// Walk each scope back to front so the last duplicate wins.
		for i := len(sc.Binds) - 1; i >= 0; i-- {
			b := sc.Binds[i]
			if !match(b) {
				continue
			}
			found = true
			switch {
			case b.Force:
				// Visited innermost first, so a later bind! is further out
				// and replaces an earlier one: the outermost bind! wins.
				chosen, chosenScope, chosenFrame, forced = &b, sc, frame, true
			case !forced && chosen == nil:
				// The first normal bind seen is the innermost.
				chosen, chosenScope, chosenFrame = &b, sc, frame
			}
		}
		return found
	}
	for i := len(stack) - 1; i >= 0; i-- {
		fr := stack[i]
		label := fr.Workflow
		if fr.Step != "" {
			label += "/" + fr.Step
		}
		for _, sc := range fr.Scopes {
			consider(sc, label)
		}
	}
	if rs.Registry != nil && len(rs.Registry.Root) > 0 {
		consider(Scope{Kind: ScopeRoot, Binds: rs.Registry.Root}, "project.cloche")
	}

	if len(ambiguous) > 1 {
		return nil, &AmbiguousSlotError{Slot: slot, Modules: ambiguous}
	}
	if chosen != nil {
		var wf *domain.Workflow
		var err error
		if rs.Registry.offers(*chosen, slot) {
			wf, err = rs.Registry.Export(chosen.Target, slot)
		} else {
			wf, err = rs.resolveTarget(*chosen, chosenScope)
		}
		if err != nil {
			return nil, fmt.Errorf("slot %q: bind in %s scope (%s): %w", slot, chosenScope.Kind, chosenFrame, err)
		}
		return &Resolved{Workflow: wf, Source: fmt.Sprintf("bind in %s scope (%s)", chosenScope.Kind, chosenFrame), Env: MergeEnv(rs.Registry.blockEnv(wf.Module), chosen.Env)}, nil
	}
	if undeclared != nil {
		return nil, undeclared
	}
	if wf, ok := rs.Project[slot]; ok {
		return &Resolved{Workflow: wf, Source: "project workflow"}, nil
	}
	if rs.Builtin != nil {
		if wf, ok := rs.Builtin(slot); ok {
			return &Resolved{Workflow: wf, Source: "built-in"}, nil
		}
	}
	return nil, fmt.Errorf("workflow %q not found: no bind, project workflow, or built-in: %w", slot, ErrSlotNotFound)
}

// interfaceProviders returns the sorted modules that the interface binds of sc
// offer for slot. A bind! beats the plain binds beside it, so when any is forced
// only the forced ones compete.
func (rs *Resolver) interfaceProviders(sc Scope, slot string) []string {
	plain, forced := map[string]bool{}, map[string]bool{}
	for _, b := range sc.Binds {
		if !rs.Registry.offers(b, slot) {
			continue
		}
		if b.Force {
			forced[b.Target] = true
		} else {
			plain[b.Target] = true
		}
	}
	if len(forced) > 0 {
		return sortedKeys(forced)
	}
	return sortedKeys(plain)
}

// resolveModuleRef resolves "mod::name": an export of mod, or any of its
// workflows when the call site is inside mod.
func (rs *Resolver) resolveModuleRef(stack CallStack, mod, name string) (*Resolved, error) {
	reg := rs.Registry
	if reg == nil {
		reg = &Registry{}
	}
	res := &Resolved{Source: "module reference"}
	env := func() map[string]string { return MergeEnv(reg.blockEnv(mod), reg.rootBindEnv(mod, name)) }
	if m, ok := reg.Modules[mod]; ok {
		inside := len(stack) > 0 && stack[len(stack)-1].Module == mod
		if wf, ok := m.Workflows[name]; ok && inside {
			res.Workflow, res.Env = wf, env()
			return res, nil
		}
		if !m.Exported(name) {
			return nil, &NotExportedError{Module: mod, Workflow: name}
		}
	}
	wf, err := reg.Export(mod, name) // also reports an uninstalled module
	if err != nil {
		return nil, err
	}
	res.Workflow, res.Env = wf, env()
	return res, nil
}

// resolveTarget resolves a bind's right-hand side: `module::workflow` (or
// `module:workflow`), a bare module name (exporting a workflow named after the slot), or a workflow name.
func (rs *Resolver) resolveTarget(b domain.Bind, sc Scope) (*domain.Workflow, error) {
	reg := rs.Registry
	if reg == nil {
		reg = &Registry{}
	}
	if mod, name, ok := splitTarget(b.Target); ok {
		return reg.Export(mod, name)
	}

	m, isModule := reg.Modules[b.Target]
	var local *domain.Workflow
	if sc.Module != "" {
		if m, ok := reg.Modules[sc.Module]; ok {
			local = m.Workflows[b.Target]
		}
	}
	if local == nil {
		local = rs.Project[b.Target]
	}
	if isModule && local != nil {
		return nil, fmt.Errorf("ambiguous target %q: both an installed module and a workflow; use %q to pick the module's export", b.Target, b.Target+domain.ModuleRefSep+b.Slot)
	}
	if isModule {
		if !m.Exported(b.Slot) {
			return nil, &UndeclaredInterfaceError{Module: b.Target, Name: b.Slot, Declared: m.Interface}
		}
		return reg.Export(b.Target, b.Slot)
	}
	if local != nil {
		return local, nil
	}
	return nil, fmt.Errorf("target %q must be an installed module or a workflow", b.Target)
}

// splitTarget splits a `module::workflow` or `module:workflow` bind target.
func splitTarget(t string) (mod, name string, ok bool) {
	mod, name, ok = strings.Cut(t, ":")
	if !ok {
		return "", "", false
	}
	return mod, strings.TrimPrefix(name, ":"), true
}

// targetModule returns the module a bind target would name: the part before
// the separator, or the whole of a bare target.
func targetModule(t string) string {
	mod, _, _ := strings.Cut(t, ":")
	return mod
}
