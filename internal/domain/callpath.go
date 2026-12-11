package domain

import (
	"path/filepath"
	"strings"
)

// A step run by a workflow_name call is identified by its call path: the
// calling steps' names and its own, joined with CallPathSep
// ("develop:consult:wait-for-answer"). A run's own steps keep their bare
// names. Step records, poll sessions and records, and step inputs use that
// identity; step logs nest one directory per calling step.
const CallPathSep = ":"

// StepCallPathKey is the step config key telling the in-container agent which
// call a step belongs to (the joined call path, "" for the run's own steps),
// so it can also keep that call's logs under CallLogsDir.
const StepCallPathKey = "cloche.call_path"

// CallLogsDir is the directory under a container's .cloche/output holding one
// tree of logs per call; RootCallDir is the run's own steps' place in it.
const (
	CallLogsDir = "calls"
	RootCallDir = ".root"
)

// QualifiedStepName joins a call path and a step name.
func QualifiedStepName(calls []string, step string) string {
	return strings.Join(append(append([]string(nil), calls...), step), CallPathSep)
}

// TopStepName is the run's own step that a step identity belongs to: the
// first element of its call path.
func TopStepName(name string) string {
	top, _, _ := strings.Cut(name, CallPathSep)
	return top
}

// LeafStepName is the step's own name, without its call path.
func LeafStepName(name string) string {
	return name[strings.LastIndex(name, CallPathSep)+1:]
}

// StepLogDir splits a step identity into the directory its log lives in,
// under root, and its own name. ok is false when a part could leave root.
func StepLogDir(root, name string) (dir, step string, ok bool) {
	parts := strings.Split(name, CallPathSep)
	for _, p := range parts {
		if p == "" || p == "." || p == ".." || strings.ContainsAny(p, `/\`) {
			return "", "", false
		}
	}
	last := len(parts) - 1
	return filepath.Join(append([]string{root}, parts[:last]...)...), parts[last], true
}
