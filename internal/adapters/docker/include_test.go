package docker

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func put(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newRepo(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "init", "-q")
}

func TestIncludeMatches(t *testing.T) {
	cases := []struct {
		name  string
		lines string
		file  string
		want  bool
	}{
		{"exact", "local/seed.db\n", "local/seed.db", true},
		{"other file", "local/seed.db\n", "local/other.db", false},
		{"glob", "data/*.csv\n", "data/a.csv", true},
		{"negation removes", "data/*.csv\n!data/secret.csv\n", "data/secret.csv", false},
		{"negation keeps others", "data/*.csv\n!data/secret.csv\n", "data/a.csv", true},
		{"dir pattern covers children", "cache/\n", "cache/x/y.bin", true},
		{"dir negation inside dir", "cache/\n!cache/keep.txt\n", "cache/keep.txt", false},
		{"basename anywhere", "*.pack\n", "a/b/c.pack", true},
		{"comment ignored", "# data/a.csv\n", "data/a.csv", false},
		{"negation alone selects nothing", "!data/a.csv\n", "data/a.csv", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			put(t, dir, IncludeFileName, c.lines)
			pats, err := parsePatternFile(filepath.Join(dir, IncludeFileName))
			if err != nil {
				t.Fatal(err)
			}
			if got := includeMatches(pats, c.file); got != c.want {
				t.Errorf("includeMatches(%q, %q) = %v, want %v", c.lines, c.file, got, c.want)
			}
		})
	}
}

func TestAnalyzeInclude_UntrackedVsIgnored(t *testing.T) {
	dir := t.TempDir()
	newRepo(t, dir)
	put(t, dir, ".gitignore", "build/\n")
	put(t, dir, "src/main.go", "package main")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "init")
	put(t, dir, "local/seed.db", "x")     // untracked
	put(t, dir, "build/cache.bin", "y")   // ignored
	put(t, dir, "scratch/notes.txt", "z") // untracked, not named
	put(t, dir, IncludeFileName, "local/seed.db\nbuild/cache.bin\n")

	rep, err := AnalyzeInclude(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"build/cache.bin", "local/seed.db"}
	if !reflect.DeepEqual(rep.Files, want) {
		t.Errorf("files = %v, want %v", rep.Files, want)
	}
	if len(rep.Warnings) != 0 {
		t.Errorf("good file must be silent, got %v", rep.Warnings)
	}
}

func TestAnalyzeInclude_Warnings(t *testing.T) {
	dir := t.TempDir()
	newRepo(t, dir)
	put(t, dir, "src/main.go", "package main")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "init")
	put(t, dir, IncludeFileName, "# header\nnope/missing.txt\nsrc/main.go\n")

	rep, err := AnalyzeInclude(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Files) != 0 {
		t.Errorf("files = %v, want none", rep.Files)
	}
	if len(rep.Warnings) != 2 {
		t.Fatalf("warnings = %v", rep.Warnings)
	}
	if !strings.Contains(rep.Warnings[0], "line 2") || !strings.Contains(rep.Warnings[0], "matches no") {
		t.Errorf("first warning: %q", rep.Warnings[0])
	}
	if !strings.Contains(rep.Warnings[1], "line 3") || !strings.Contains(rep.Warnings[1], "tracked path") {
		t.Errorf("second warning: %q", rep.Warnings[1])
	}
}

func TestAnalyzeInclude_NegationOnlyAffectsFiles(t *testing.T) {
	dir := t.TempDir()
	newRepo(t, dir)
	put(t, dir, "README", "r")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "init")
	put(t, dir, "data/a.csv", "a")
	put(t, dir, "data/secret.csv", "s")
	put(t, dir, IncludeFileName, "data/*.csv\n!data/secret.csv\n")
	rep, err := AnalyzeInclude(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"data/a.csv"}; !reflect.DeepEqual(rep.Files, want) {
		t.Errorf("files = %v, want %v", rep.Files, want)
	}
	if len(rep.Warnings) != 0 {
		t.Errorf("warnings = %v", rep.Warnings)
	}
}

func TestAnalyzeInclude_SymlinksRefused(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	put(t, outside, "secret", "top")
	newRepo(t, dir)
	put(t, dir, "README", "r")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "init")
	if err := os.MkdirAll(filepath.Join(dir, "local"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(dir, "local/link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "local/dirlink")); err != nil {
		t.Fatal(err)
	}
	put(t, dir, "local/real.txt", "ok")
	put(t, dir, IncludeFileName, "local/\n")

	rep, err := AnalyzeInclude(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"local/real.txt"}; !reflect.DeepEqual(rep.Files, want) {
		t.Errorf("files = %v, want %v (symlinks must be refused)", rep.Files, want)
	}
}

func TestAnalyzeInclude_MultiRepo(t *testing.T) {
	dir := t.TempDir()
	newRepo(t, dir)
	put(t, dir, "README", "r")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "init")
	api := filepath.Join(dir, "services/api")
	newRepo(t, api)
	put(t, api, "main.go", "package main")
	gitIn(t, api, "add", "-A")
	gitIn(t, api, "commit", "-qm", "init")
	put(t, api, ".env.local", "A=1")
	put(t, dir, IncludeFileName, "services/api/.env.local\nservices/api/main.go\n")

	rep, err := AnalyzeInclude(dir, []string{"services/api"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"services/api/.env.local"}; !reflect.DeepEqual(rep.Files, want) {
		t.Errorf("files = %v, want %v", rep.Files, want)
	}
	// main.go is tracked in the nested repo.
	if len(rep.Warnings) != 1 || !strings.Contains(rep.Warnings[0], "tracked path") {
		t.Errorf("warnings = %v", rep.Warnings)
	}

	// Without declaring the repo, the nested repo's files are not resolved.
	rep, err = AnalyzeInclude(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Files) != 0 {
		t.Errorf("undeclared nested repo resolved files: %v", rep.Files)
	}
}

func TestAnalyzeInclude_NoFile(t *testing.T) {
	dir := t.TempDir()
	rep, err := AnalyzeInclude(dir, nil)
	if err != nil || len(rep.Files)+len(rep.Warnings) != 0 {
		t.Errorf("rep=%+v err=%v", rep, err)
	}
}

func untarAll(t *testing.T, data []byte) map[string]string {
	t.Helper()
	out := map[string]string{}
	tr := tar.NewReader(bytes.NewReader(data))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		out[h.Name] = string(b)
		if h.Uid != 0 || h.Gid != 0 {
			t.Errorf("%s carries host uid/gid %d/%d", h.Name, h.Uid, h.Gid)
		}
	}
}

func TestIncludeCopy_UntrackedIgnoredNegationMultiRepo(t *testing.T) {
	dir := t.TempDir()
	newRepo(t, dir)
	put(t, dir, "src/main.go", "package main")
	put(t, dir, ".gitignore", "build/\n")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "i")
	newRepo(t, filepath.Join(dir, "services/api"))
	put(t, dir, "local/seed.db", "seed")
	put(t, dir, "build/cache.bin", "cache")
	put(t, dir, "data/a.csv", "a")
	put(t, dir, "data/secret.csv", "s")
	put(t, dir, "services/api/.env.local", "env")
	put(t, dir, "scratch/notes.txt", "n")
	put(t, dir, IncludeFileName, "local/seed.db\nbuild/cache.bin\ndata/*.csv\n!data/secret.csv\nservices/api/.env.local\nsrc/main.go\n")

	files, err := includeFilesFor(GitIncludeResolver{}, dir, []string{"services/api"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	digests, err := WriteIncludeTar(&buf, dir, files)
	if err != nil {
		t.Fatal(err)
	}
	got := untarAll(t, buf.Bytes())
	want := map[string]string{"local/seed.db": "seed", "build/cache.bin": "cache", "data/a.csv": "a", "services/api/.env.local": "env"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("tar = %v, want %v", got, want)
	}
	if len(digests) != len(want) {
		t.Errorf("digests = %v", digests)
	}
}

func TestIncludeCopy_RepoSelectionScopesIncludes(t *testing.T) {
	dir := t.TempDir()
	newRepo(t, dir)
	newRepo(t, filepath.Join(dir, "services/api"))
	put(t, dir, "services/api/.env.local", "env")
	put(t, dir, "local/seed.db", "seed")
	put(t, dir, IncludeFileName, "services/api/.env.local\nlocal/seed.db\n")
	files, err := includeFilesFor(GitIncludeResolver{}, dir, []string{"services/api"}, excludePatterns([]string{"services/api"}))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(files, []string{"local/seed.db"}) {
		t.Errorf("files = %v", files)
	}
}

func TestWriteIncludeTar_NeverFollowsLinks(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	put(t, outside, "secret.txt", "TOP SECRET")
	newRepo(t, dir)
	put(t, dir, "ok.txt", "ok")
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "linkdir")); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	// Even handed the paths directly (a stale or hostile list), nothing leaks.
	digests, err := WriteIncludeTar(&buf, dir, []string{"ok.txt", "link", "linkdir/secret.txt", "../x", "missing"})
	if err != nil {
		t.Fatal(err)
	}
	got := untarAll(t, buf.Bytes())
	if !reflect.DeepEqual(got, map[string]string{"ok.txt": "ok"}) || len(digests) != 1 {
		t.Errorf("tar = %v digests = %v", got, digests)
	}
}

func TestIncludeManifest_UnchangedDroppedEditedKept(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "local/seed.db", "seed")
	put(t, dir, "local/edited.db", "v1")
	var buf bytes.Buffer
	digests, err := WriteIncludeTar(&buf, dir, []string{"local/seed.db", "local/edited.db"})
	if err != nil {
		t.Fatal(err)
	}
	// The result worktree is what the container ended with.
	put(t, dir, "local/edited.db", "v2")
	got, err := UntouchedManifestFiles(digests, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"local/seed.db"}) {
		t.Errorf("untouched = %v", got)
	}
}
