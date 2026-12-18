package config

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dsl"
)

// projectFile is the root bind scope file; it holds no workflows.
const projectFile = "project.cloche"

// WorkflowFile is one workflow found in a project's .cloche directory or in
// the user's override directory.
type WorkflowFile struct {
	Name     string
	Path     string // path of the .cloche file defining it
	User     bool   // defined in the user directory
	Workflow *domain.Workflow
}

// WorkflowFiles lists the workflows of <projectDir>/.cloche and of userDir
// (which may be ""), sorted by name. A user workflow replaces a project one of
// the same name and otherwise adds to the set. Unreadable and unparsable
// files are skipped; `cloche validate` reports them.
func WorkflowFiles(projectDir, userDir string) []WorkflowFile {
	byName := map[string]WorkflowFile{}
	scan := func(dir string, user bool) {
		if dir == "" {
			return
		}
		paths, _ := filepath.Glob(filepath.Join(dir, "*.cloche"))
		sort.Strings(paths)
		for _, p := range paths {
			if filepath.Base(p) == projectFile {
				continue
			}
			data, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			wfs, err := dsl.ParseAll(string(data), dsl.WithSourceFile(p))
			if err != nil {
				continue
			}
			for name, wf := range wfs {
				if prev, dup := byName[name]; dup && prev.User == user {
					continue // first file wins within one directory
				}
				byName[name] = WorkflowFile{Name: name, Path: p, User: user, Workflow: wf}
			}
		}
	}
	if projectDir != "" {
		scan(filepath.Join(projectDir, ".cloche"), false)
	}
	scan(userDir, true)
	out := make([]WorkflowFile, 0, len(byName))
	for _, w := range byName {
		out = append(out, w)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// UserWorkflowFiles lists only the workflows defined in userDir.
func UserWorkflowFiles(userDir string) []WorkflowFile {
	var out []WorkflowFile
	for _, w := range WorkflowFiles("", userDir) {
		if w.User {
			out = append(out, w)
		}
	}
	return out
}

// WorkflowPath returns the file <name>.cloche, preferring the user directory
// over the project's .cloche. ok is false when neither has it.
func WorkflowPath(projectDir, userDir, name string) (string, bool) {
	if userDir != "" {
		p := filepath.Join(userDir, name+".cloche")
		if isFile(p) {
			return p, true
		}
	}
	p := filepath.Join(projectDir, ".cloche", name+".cloche")
	return p, isFile(p)
}

// ResolveFile resolves rel, a path relative to .cloche (a prompt or script
// reference), to the project's copy first and the user directory's mirror
// second. ok is false when neither exists.
func ResolveFile(projectDir, userDir, rel string) (string, bool) {
	p := filepath.Join(projectDir, ".cloche", filepath.FromSlash(rel))
	if isFile(p) {
		return p, true
	}
	if userDir != "" {
		u := filepath.Join(userDir, filepath.FromSlash(rel))
		if isFile(u) {
			return u, true
		}
	}
	return "", false
}

func isFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// ResolveRunRefs rewrites each word of a `run` command that names a file under
// .cloche/ (".cloche/scripts/x.sh", "./.cloche/...", bare or wrapped in one
// pair of single or double quotes) to the user directory's copy when workDir
// (where the command runs) has no such file and userDir has. The substituted
// path is single-quoted for the shell. Words are separated by any whitespace,
// which is preserved, as is everything else.
func ResolveRunRefs(cmd, workDir, userDir string) string {
	if userDir == "" || !strings.Contains(cmd, ".cloche/") {
		return cmd
	}
	var out strings.Builder
	var word strings.Builder
	var quote rune
	flush := func() {
		if word.Len() == 0 {
			return
		}
		out.WriteString(resolveWord(word.String(), workDir, userDir))
		word.Reset()
	}
	for _, r := range cmd {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
			word.WriteRune(r)
		case r == '\'' || r == '"':
			quote = r
			word.WriteRune(r)
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			flush()
			out.WriteRune(r)
		default:
			word.WriteRune(r)
		}
	}
	flush()
	return out.String()
}

// resolveWord returns the shell-quoted user-dir path for a word that is a
// .cloche/ reference present only in userDir, or the word unchanged.
func resolveWord(w, workDir, userDir string) string {
	name := w
	if n := len(w); n >= 2 && (w[0] == '\'' || w[0] == '"') && w[n-1] == w[0] {
		name = w[1 : n-1]
	}
	if strings.ContainsAny(name, "'\"\\$`") {
		return w
	}
	rel, ok := strings.CutPrefix(strings.TrimPrefix(name, "./"), ".cloche/")
	if !ok || rel == "" {
		return w
	}
	if _, found := ResolveFile(workDir, "", rel); found {
		return w
	}
	if u, found := ResolveFile("", userDir, rel); found {
		return shellQuote(u)
	}
	return w
}

// shellQuote wraps s in single quotes, escaping embedded single quotes.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
