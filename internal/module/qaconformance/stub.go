package qaconformance

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// StubModuleFS is the stub qa module: module.toml, qa.cloche, scripts and the
// qa-stub tool. It is the reference for what a backend module provides.
//
//go:embed stubmodule
var StubModuleFS embed.FS

// StubBackend drives the stub module's workflows with `cloche get|set` replaced
// by a file-backed kv, so the contract runs without a daemon.
type StubBackend struct {
	Runner
}

// InstallStubModule writes the stub module into dir/<name> (executable bits
// set) and returns its path.
func InstallStubModule(dir string) (string, error) {
	return installModule(StubModuleFS, "stubmodule", dir)
}

func installModule(src embed.FS, base, dir string) (string, error) {
	root := filepath.Join(dir, "stub")
	err := fs.WalkDir(src, base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		dst := filepath.Join(root, strings.TrimPrefix(p, base))
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		data, err := src.ReadFile(p)
		if err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if strings.HasSuffix(p, ".sh") || filepath.Base(p) == "qa-stub" || filepath.Base(p) == "cloche-kv" {
			mode = 0o755
		}
		return os.WriteFile(dst, data, mode)
	})
	return root, err
}

// NewStubBackend installs the stub module under a temp dir and returns it as a Backend.
func NewStubBackend() (*StubBackend, error) {
	dir, err := os.MkdirTemp("", "qa-stub-")
	if err != nil {
		return nil, err
	}
	mod, err := InstallStubModule(dir)
	if err != nil {
		return nil, err
	}
	// bin/cloche is the kv stand-in; bin/qa-stub the tool.
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return nil, err
	}
	for src, name := range map[string]string{"cloche-kv": "cloche", "qa-stub": "qa-stub"} {
		if err := os.Symlink(filepath.Join(mod, src), filepath.Join(bin, name)); err != nil {
			return nil, err
		}
	}
	return &StubBackend{Runner: Runner{
		ModuleDir:  mod,
		ProjectDir: filepath.Join(dir, "project"),
		KVDir:      filepath.Join(dir, "kv"),
		Env: []string{
			"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
			"QA_STUB_DIR=" + filepath.Join(dir, "state"),
		},
	}}, nil
}

// Close removes the stub's temp dir.
func (s *StubBackend) Close() { os.RemoveAll(filepath.Dir(s.ModuleDir)) }

// Answer records an answer through the qa-stub tool.
func (s *StubBackend) Answer(id, who, text string) error {
	cmd := exec.Command(filepath.Join(s.ModuleDir, "qa-stub"), "answer", id, who, text)
	cmd.Env = append(os.Environ(), s.Env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("qa-stub answer: %v: %s", err, out)
	}
	return nil
}
