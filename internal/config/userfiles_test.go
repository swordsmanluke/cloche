package config

import (
	"os"
	"path/filepath"
	"testing"
)

func wf(name, tag string) string {
	return "workflow " + name + " {\n  step build {\n    run = \"echo " + tag + "\"\n    results = [success]\n  }\n  build:success -> done\n}\n"
}

func userSetup(t *testing.T) (project, user string) {
	t.Helper()
	home := t.TempDir()
	project = filepath.Join(t.TempDir(), "proj")
	user = filepath.Join(home, ".config", "cloche", "proj")
	if err := os.MkdirAll(user, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := UserDirFor(home, project); got != user {
		t.Fatalf("UserDirFor = %q, want %q", got, user)
	}
	return project, user
}

func TestWorkflowFilesAddsUserOnlyWorkflow(t *testing.T) {
	project, user := userSetup(t)
	write(t, filepath.Join(project, ".cloche", "a.cloche"), wf("a", "a"))
	write(t, filepath.Join(user, "b.cloche"), wf("b", "b"))

	got := WorkflowFiles(project, user)
	if len(got) != 2 || got[0].Name != "a" || got[0].User || got[1].Name != "b" || !got[1].User {
		t.Fatalf("got %+v", got)
	}
	if got[1].Path != filepath.Join(user, "b.cloche") {
		t.Errorf("path = %s", got[1].Path)
	}
}

func TestWorkflowFilesUserReplacesSameName(t *testing.T) {
	project, user := userSetup(t)
	write(t, filepath.Join(project, ".cloche", "main.cloche"), wf("main", "project"))
	write(t, filepath.Join(user, "main.cloche"), wf("main", "user"))

	got := WorkflowFiles(project, user)
	if len(got) != 1 || !got[0].User || got[0].Path != filepath.Join(user, "main.cloche") {
		t.Fatalf("got %+v", got)
	}
}

func TestWorkflowFilesWithoutUserDir(t *testing.T) {
	project, _ := userSetup(t)
	write(t, filepath.Join(project, ".cloche", "a.cloche"), wf("a", "a"))
	if got := WorkflowFiles(project, ""); len(got) != 1 || got[0].User {
		t.Fatalf("got %+v", got)
	}
}

func TestWorkflowPathPrefersUser(t *testing.T) {
	project, user := userSetup(t)
	write(t, filepath.Join(project, ".cloche", "main.cloche"), wf("main", "p"))
	write(t, filepath.Join(user, "main.cloche"), wf("main", "u"))
	write(t, filepath.Join(project, ".cloche", "p.cloche"), wf("p", "p"))
	if p, ok := WorkflowPath(project, user, "main"); !ok || p != filepath.Join(user, "main.cloche") {
		t.Errorf("main: %s %v", p, ok)
	}
	if p, ok := WorkflowPath(project, user, "p"); !ok || p != filepath.Join(project, ".cloche", "p.cloche") {
		t.Errorf("p: %s %v", p, ok)
	}
	if _, ok := WorkflowPath(project, user, "none"); ok {
		t.Error("none found")
	}
}

func TestResolveFile(t *testing.T) {
	project, user := userSetup(t)
	write(t, filepath.Join(project, ".cloche", "scripts", "both.sh"), "p")
	write(t, filepath.Join(user, "scripts", "both.sh"), "u")
	write(t, filepath.Join(project, ".cloche", "scripts", "proj.sh"), "p")
	write(t, filepath.Join(user, "prompts", "only.md"), "u")

	cases := []struct {
		rel, want, userDir string
		wantOK             bool
	}{
		{"scripts/proj.sh", filepath.Join(project, ".cloche", "scripts", "proj.sh"), user, true},
		{"prompts/only.md", filepath.Join(user, "prompts", "only.md"), user, true},
		{"scripts/both.sh", filepath.Join(project, ".cloche", "scripts", "both.sh"), user, true},
		{"scripts/none.sh", "", user, false},
		{"prompts/only.md", "", "", false},
	}
	for _, c := range cases {
		got, ok := ResolveFile(project, c.userDir, c.rel)
		if got != c.want || ok != c.wantOK {
			t.Errorf("%s: got %q %v, want %q %v", c.rel, got, ok, c.want, c.wantOK)
		}
	}
}

func TestResolveRunRefs(t *testing.T) {
	project, user := userSetup(t)
	write(t, filepath.Join(project, ".cloche", "scripts", "p.sh"), "p")
	write(t, filepath.Join(user, "scripts", "u.sh"), "u")
	userScript := filepath.Join(user, "scripts", "u.sh")
	q := "'" + userScript + "'"
	cases := []struct{ in, want string }{
		{"sh .cloche/scripts/u.sh arg", "sh " + q + " arg"},
		{"sh ./.cloche/scripts/u.sh", "sh " + q},
		{`sh ".cloche/scripts/u.sh" arg`, "sh " + q + " arg"},
		{"sh '.cloche/scripts/u.sh'", "sh " + q},
		{"sh\t.cloche/scripts/u.sh\targ", "sh\t" + q + "\targ"},
		{"sh .cloche/scripts/p.sh", "sh .cloche/scripts/p.sh"},
		{`sh ".cloche/scripts/p.sh"`, `sh ".cloche/scripts/p.sh"`},
		{"sh .cloche/scripts/none.sh", "sh .cloche/scripts/none.sh"},
		{"echo hi", "echo hi"},
	}
	for _, c := range cases {
		if got := ResolveRunRefs(c.in, project, user); got != c.want {
			t.Errorf("%q -> %q, want %q", c.in, got, c.want)
		}
	}
	if got := ResolveRunRefs("sh .cloche/scripts/u.sh", project, ""); got != "sh .cloche/scripts/u.sh" {
		t.Errorf("no user dir: %q", got)
	}
}

func TestResolveRunRefsSpecialCharsInUserDir(t *testing.T) {
	project := t.TempDir()
	for _, dir := range []string{"my home", "it's home"} {
		user := filepath.Join(t.TempDir(), dir)
		write(t, filepath.Join(user, "scripts", "u.sh"), "u")
		want := "sh " + shellQuote(filepath.Join(user, "scripts", "u.sh")) + " arg"
		if got := ResolveRunRefs("sh .cloche/scripts/u.sh arg", project, user); got != want {
			t.Errorf("%q: got %q, want %q", dir, got, want)
		}
	}
	if got := shellQuote("a'b"); got != `'a'\''b'` {
		t.Errorf("shellQuote: %s", got)
	}
}
