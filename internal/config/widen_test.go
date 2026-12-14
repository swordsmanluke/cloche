package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func widenConfig() *Config {
	return &Config{
		Repositories: []RepositoryConfig{{Name: "mono", Path: ".", Shared: []string{"go.mod", "build/shared"}}},
		Components: []ComponentConfig{
			{Name: "billing", Repo: "mono", Paths: []string{"services/billing"}, DependsOn: []string{"money-lib"}},
			{Name: "money-lib", Repo: "mono", Paths: []string{"libs/money"}},
			{Name: "ledger", Repo: "mono", Paths: []string{"services/ledger", "services/ledger-api"}},
		},
	}
}

func TestWideningUnits(t *testing.T) {
	parent := []string{"services/billing", "libs/money", "go.mod"}
	for _, tc := range []struct {
		name    string
		set     []string
		changed []string
		want    []string
	}{
		{"paths in the set need nothing", parent, []string{"services/billing/a.go", "libs/money/m.go", "go.mod"}, nil},
		{"a component takes all its paths", parent, []string{"services/ledger/ledger.go"}, []string{"services/ledger", "services/ledger-api"}},
		{"depends_on is not followed", []string{"x"}, []string{"services/billing/b.go"}, []string{"services/billing"}},
		{"a shared path is its own unit", parent, []string{"build/shared/rules.mk"}, []string{"build/shared"}},
		{"top-level directory", parent, []string{"docs/guide/a.md"}, []string{"docs"}},
		{"root file is the file itself", parent, []string{"Makefile"}, []string{"Makefile"}},
		{"deleted paths count as changed", parent, []string{"services/ledger/old.go"}, []string{"services/ledger", "services/ledger-api"}},
		{"two paths in one unit give one unit", parent, []string{"services/ledger/a.go", "services/ledger-api/b.go", "docs/a.md", "docs/b.md"},
			[]string{"docs", "services/ledger", "services/ledger-api"}},
		{"a whole repository set needs nothing", nil, []string{"docs/a.md"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, widenConfig().WideningUnits("mono", tc.set, tc.changed))
		})
	}
}

func TestRepoSelectionWidened(t *testing.T) {
	sel := &RepoSelection{PathSet: PathSet{"mono": {"services/billing"}}}
	got := sel.Widened(PathSet{"mono": {"services/ledger", "services/billing"}, "whole": {"x"}})
	assert.Equal(t, []string{"services/billing", "services/ledger"}, got.PathSet["mono"])
	assert.NotContains(t, got.PathSet, "whole", "a repository delivered whole stays whole")
	assert.Equal(t, []string{"services/billing"}, sel.PathSet["mono"], "the original is untouched")
}
