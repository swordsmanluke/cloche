package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func monoConfig() *Config {
	return &Config{
		Repositories: []RepositoryConfig{
			{Name: "mono", Path: "./repos/mono", Shared: []string{"go.mod"}},
			{Name: "tool", Path: "./tool"},
		},
		Components: []ComponentConfig{
			{Name: "billing", Repo: "mono", Paths: []string{"services/billing"}, DependsOn: []string{"money-lib"}},
			{Name: "money-lib", Repo: "mono", Paths: []string{"libs/money"}, DependsOn: []string{"proto"}},
			{Name: "proto", Repo: "mono", Paths: []string{"proto"}},
			{Name: "ledger", Repo: "mono", Paths: []string{"services/ledger"}},
		},
	}
}

func TestSelectRepositories_ComponentYieldsPathSetWithTransitiveDepsAndShared(t *testing.T) {
	sel, err := monoConfig().SelectRepositories("/p", []string{"billing"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"services/billing", "libs/money", "proto", "go.mod"}
	if got := sel.PathSet["mono"]; !slices.Equal(got, want) {
		t.Fatalf("path set = %v, want %v", got, want)
	}
	if len(sel.Extract) != 1 || sel.Extract[0].Name != "mono" {
		t.Fatalf("extract = %v, want mono", sel.Extract)
	}
}

func TestSelectRepositories_TwoComponentsUnionTheirPaths(t *testing.T) {
	sel, err := monoConfig().SelectRepositories("/p", []string{"ledger", "money-lib"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"services/ledger", "libs/money", "proto", "go.mod"}
	if got := sel.PathSet["mono"]; !slices.Equal(got, want) {
		t.Fatalf("path set = %v, want %v", got, want)
	}
}

func TestSelectRepositories_RepoOrRepoPlusComponentIsWholeTree(t *testing.T) {
	for _, names := range [][]string{{"mono"}, {"mono", "billing"}, {"billing", "mono"}} {
		sel, err := monoConfig().SelectRepositories("/p", names)
		if err != nil {
			t.Fatal(err)
		}
		if sel.PathSet != nil {
			t.Fatalf("repos %v: path set = %v, want none", names, sel.PathSet)
		}
	}
}

func TestSelectRepositories_ComponentWithAnotherRepoLimitsOnlyTheComponentsRepo(t *testing.T) {
	sel, err := monoConfig().SelectRepositories("/p", []string{"billing", "tool"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := sel.PathSet["tool"]; ok || len(sel.PathSet["mono"]) == 0 || len(sel.Extract) != 2 {
		t.Fatalf("path set = %v, extract = %v", sel.PathSet, sel.Extract)
	}
}

func TestSelectRepositories_UnknownNameListsComponents(t *testing.T) {
	_, err := monoConfig().SelectRepositories("/p", []string{"billng"})
	if err == nil || !strings.Contains(err.Error(), `unknown repo "billng"`) || !strings.Contains(err.Error(), "billing") {
		t.Fatalf("err = %v", err)
	}
}

func TestSelectRepositories_BrokenComponentsFailTheSelection(t *testing.T) {
	cfg := monoConfig()
	cfg.Components[2].DependsOn = []string{"billing"} // cycle
	if _, err := cfg.SelectRepositories("/p", []string{"ledger"}); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("err = %v, want a cycle", err)
	}
}

func TestValidateComponents(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{"unknown repo", func(c *Config) { c.Components[0].Repo = "nope" }, "unknown repository"},
		{"name clash", func(c *Config) { c.Components[0].Name = "mono" }, "name clash"},
		{"duplicate component", func(c *Config) { c.Components[1].Name = "billing" }, "name clash"},
		{"dotdot path", func(c *Config) { c.Components[0].Paths = []string{"../x"} }, "outside the repository"},
		{"nested dotdot path", func(c *Config) { c.Components[0].Paths = []string{"a/../../x"} }, "outside the repository"},
		{"absolute path", func(c *Config) { c.Components[0].Paths = []string{"/etc"} }, "outside the repository"},
		{"no paths", func(c *Config) { c.Components[0].Paths = nil }, "no paths"},
		{"bad shared", func(c *Config) { c.Repositories[0].Shared = []string{"../go.mod"} }, "shared path"},
		{"unknown depends_on", func(c *Config) { c.Components[0].DependsOn = []string{"zzz"} }, "unknown component"},
		{"cross-repo depends_on", func(c *Config) {
			c.Components = append(c.Components, ComponentConfig{Name: "t", Repo: "tool", Paths: []string{"x"}})
			c.Components[0].DependsOn = []string{"t"}
		}, "own repository"},
		{"cycle", func(c *Config) { c.Components[2].DependsOn = []string{"billing"} }, "cycle"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := monoConfig()
			tt.mutate(cfg)
			errs := cfg.ValidateComponents()
			for _, e := range errs {
				if strings.Contains(e.Error(), tt.want) {
					return
				}
			}
			t.Fatalf("errors %v do not mention %q", errs, tt.want)
		})
	}
	if errs := monoConfig().ValidateComponents(); len(errs) != 0 {
		t.Fatalf("valid config rejected: %v", errs)
	}
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestValidateComponentsOnDiskAndCheckouts(t *testing.T) {
	project := t.TempDir()
	mono := filepath.Join(project, "repos", "mono")
	if err := os.MkdirAll(filepath.Join(mono, "services", "billing"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mono, "services", "billing", "a.go"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, mono, "init", "-q")
	gitIn(t, mono, "add", "-A")
	gitIn(t, mono, "commit", "-q", "-m", "init")

	cfg := &Config{
		Repositories: []RepositoryConfig{
			{Name: "mono", Path: "./repos/mono"},
			{Name: "sub", Path: "./repos/mono/services"},
			{Name: "away", Path: "../away"},
		},
		Components: []ComponentConfig{
			{Name: "billing", Repo: "mono", Paths: []string{"services/billing"}},
			{Name: "gone", Repo: "mono", Paths: []string{"services/gone"}},
			{Name: "far", Repo: "away", Paths: []string{"x"}},
		},
	}
	var disk []string
	for _, e := range cfg.ValidateComponentsOnDisk(project) {
		disk = append(disk, e.Error())
	}
	joined := strings.Join(disk, "\n")
	if !strings.Contains(joined, `"services/gone" does not exist at HEAD`) || strings.Contains(joined, `"services/billing"`) {
		t.Fatalf("missing-path errors: %v", disk)
	}
	if !strings.Contains(joined, "outside the project root") {
		t.Fatalf("no outside-root error: %v", disk)
	}

	var checkouts []string
	for _, e := range cfg.ValidateRepositoryCheckouts(project) {
		checkouts = append(checkouts, e.Error())
	}
	if len(checkouts) != 1 || !strings.Contains(checkouts[0], `"sub"`) || !strings.Contains(checkouts[0], "[[components]]") {
		t.Fatalf("checkout errors: %v", checkouts)
	}
}

func TestPathSetForRecordsComponentSelectionOnly(t *testing.T) {
	project := t.TempDir()
	if err := os.MkdirAll(filepath.Join(project, ".cloche"), 0o755); err != nil {
		t.Fatal(err)
	}
	toml := "[[repositories]]\nname = \"mono\"\npath = \"./mono\"\nshared = [\"go.mod\"]\n\n[[components]]\nname = \"a\"\nrepo = \"mono\"\npaths = [\"a\"]\n"
	if err := os.WriteFile(filepath.Join(project, ".cloche", "config.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := PathSetFor(project, []string{"a"})["mono"]; !slices.Equal(got, []string{"a", "go.mod"}) {
		t.Fatalf("path set = %v", got)
	}
	if got := PathSetFor(project, []string{"mono", "a"}); got != nil {
		t.Fatalf("whole tree recorded %v", got)
	}
	if got := PathSetFor(project, nil); got != nil {
		t.Fatalf("no repos recorded %v", got)
	}
}

func TestRepoSelection_SubsetNoticeInputs(t *testing.T) {
	cfg := monoConfig()
	sel, err := cfg.SelectRepositories("/p", []string{"billing"})
	if err != nil {
		t.Fatal(err)
	}
	if got := sel.EnvNames(); !slices.Equal(got, []string{"billing"}) {
		t.Fatalf("EnvNames = %v, want the component name, not its repository", got)
	}
	if got, want := sel.SubsetPaths(), []string{"services/billing", "libs/money", "proto", "go.mod"}; !slices.Equal(got, want) {
		t.Fatalf("SubsetPaths = %v, want %v", got, want)
	}
	if len(sel.SubsetScopes()) != 1 {
		t.Fatalf("SubsetScopes = %v, want one entry", sel.SubsetScopes())
	}

	whole, err := cfg.SelectRepositories("/p", []string{"mono", "billing"})
	if err != nil {
		t.Fatal(err)
	}
	if got := whole.EnvNames(); !slices.Equal(got, []string{"mono"}) {
		t.Fatalf("EnvNames = %v, want mono", got)
	}
	if len(whole.SubsetPaths()) != 0 || whole.SubsetScopes() != nil {
		t.Fatalf("whole-repo selection must have no subset: %v %v", whole.SubsetPaths(), whole.SubsetScopes())
	}
}

func TestRepositoryNamesForMapsComponentsToTheirRepository(t *testing.T) {
	project := t.TempDir()
	if err := os.MkdirAll(filepath.Join(project, ".cloche"), 0o755); err != nil {
		t.Fatal(err)
	}
	toml := "[[repositories]]\nname = \"mono\"\npath = \".\"\n[[repositories]]\nname = \"tool\"\npath = \"./tool\"\n" +
		"[[components]]\nname = \"a\"\nrepo = \"mono\"\npaths = [\"a\"]\n[[components]]\nname = \"b\"\nrepo = \"mono\"\npaths = [\"b\"]\n"
	if err := os.WriteFile(filepath.Join(project, ".cloche", "config.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	got := RepositoryNamesFor(project, []string{"a", "tool", "b", "mono"})
	if want := []string{"mono", "tool"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
