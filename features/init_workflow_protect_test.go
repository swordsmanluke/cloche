//go:build !windows

package features_test

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// protectWorld is one scenario's git project, stub agent and the result of
// running `cloche init-workflow --agent <stub>` in it.
type protectWorld struct {
	proj      string
	custom    map[string]string // customised file -> content
	agentPath string
	output    string
	runErr    error
	ran       bool
	fileOrig  map[string]string
}

func (w *protectWorld) path(rel string) string { return filepath.Join(w.proj, rel) }

func (w *protectWorld) sh(dir string, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s %v: %v\n%s", name, args, err, out)
	}
	return nil
}

func (w *protectWorld) writeFile(rel, content string) error {
	if err := os.MkdirAll(filepath.Dir(w.path(rel)), 0755); err != nil {
		return err
	}
	return os.WriteFile(w.path(rel), []byte(content), 0644)
}

// setupAgent writes a stub agent script whose body is the given shell lines,
// run with the project as its working directory.
func (w *protectWorld) setupAgent(body string) error {
	dir, err := os.MkdirTemp("", "protect-agent-")
	if err != nil {
		return err
	}
	w.agentPath = filepath.Join(dir, "stub-agent")
	return os.WriteFile(w.agentPath, []byte("#!/bin/sh\ncat >/dev/null\n"+body), 0755)
}

func (w *protectWorld) read(rel string) (string, error) {
	b, err := os.ReadFile(w.path(rel))
	return string(b), err
}

// checkOutsideWarning requires a warning line naming rel as changed outside .cloche/.
func (w *protectWorld) checkOutsideWarning(rel string) error {
	if !strings.Contains(w.output, "changed files outside .cloche/") {
		return fmt.Errorf("no outside-.cloche warning in output:\n%s", w.output)
	}
	if !bytes.Contains([]byte(w.output), []byte("  "+rel+"\n")) {
		return fmt.Errorf("warning does not list %s:\n%s", rel, w.output)
	}
	return nil
}
