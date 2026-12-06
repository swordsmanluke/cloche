package docker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// stubOverridesManifest replaces readContainerFile for the test duration. A
// nil manifest simulates a container without one.
func stubOverridesManifest(t *testing.T, m *overridesManifest) {
	t.Helper()
	orig := readContainerFile
	readContainerFile = func(_ context.Context, _, p string) ([]byte, error) {
		if p != overridesManifestPath {
			t.Fatalf("unexpected container read of %s", p)
		}
		if m == nil {
			return nil, fmt.Errorf("not there: %w", fs.ErrNotExist)
		}
		return json.Marshal(m)
	}
	t.Cleanup(func() { readContainerFile = orig })
}

func digestOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for p, content := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s: %v", args, out, err)
	}
	return string(out)
}

func TestBuildOverridesManifest(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"CLAUDE.md":             "container rules\n",
		".claude/settings.json": `{"enabledPlugins":{"p@m":true}}`,
	})
	if err := os.Symlink("CLAUDE.md", filepath.Join(dir, "link.md")); err != nil {
		t.Fatal(err)
	}

	m, err := buildOverridesManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"CLAUDE.md":             digestOf("container rules\n"),
		".claude/settings.json": digestOf(`{"enabledPlugins":{"p@m":true}}`),
	}
	if m.Version != overridesManifestVersion || len(m.Files) != len(want) {
		t.Fatalf("manifest = %+v, want version %d and files %v", m, overridesManifestVersion, want)
	}
	for p, d := range want {
		if m.Files[p] != d {
			t.Errorf("Files[%q] = %q, want %q", p, m.Files[p], d)
		}
	}
}

func TestBuildOverridesManifestMissingDir(t *testing.T) {
	m, err := buildOverridesManifest(filepath.Join(t.TempDir(), "nope"))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Files) != 0 || m.Files == nil {
		t.Fatalf("want empty, non-nil Files; got %#v", m.Files)
	}
}

func TestValidManifestPath(t *testing.T) {
	for p, want := range map[string]bool{
		"CLAUDE.md": true, ".claude/settings.json": true,
		"": false, "/etc/passwd": false, "../x": false, "..": false, "a/../b": false, "a//b": false, "./a": false,
	} {
		if got := validManifestPath(p); got != want {
			t.Errorf("validManifestPath(%q) = %v, want %v", p, got, want)
		}
	}
}
