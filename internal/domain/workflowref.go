package domain

import (
	"fmt"
	"regexp"
	"strings"
)

// ModuleRefSep separates the halves of a "module::workflow" reference.
const ModuleRefSep = "::"

// refName matches a name as the DSL lexes identifiers.
var refName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(-[A-Za-z0-9_]+)*$`)

// SplitWorkflowRef splits a workflow_name value. "m::w" yields ("m", "w");
// a value without a colon is a bare name and yields ("", ref).
func SplitWorkflowRef(ref string) (module, name string, err error) {
	if !strings.Contains(ref, ":") {
		return "", ref, nil
	}
	module, name, found := strings.Cut(ref, ModuleRefSep)
	if !found {
		if m, w, _ := strings.Cut(ref, ":"); refName.MatchString(m) && refName.MatchString(w) {
			return "", "", fmt.Errorf("workflow_name %q: a single \":\" is not allowed; write %q", ref, m+ModuleRefSep+w)
		}
		return "", "", fmt.Errorf("workflow_name %q: a single \":\" is not allowed; write \"module::workflow\"", ref)
	}
	if !refName.MatchString(module) || !refName.MatchString(name) {
		return "", "", fmt.Errorf("workflow_name %q: expected \"module::workflow\", with a name on both sides of a single \"::\"", ref)
	}
	return module, name, nil
}
