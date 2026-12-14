package grpc

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/config"
)

var (
	rootRepo = config.ResolvedRepo{Name: "wrapper", Path: "/p"}
	appRepo  = config.ResolvedRepo{Name: "app", Path: "/p/app", SubPath: "app"}
)

func TestUnselectedRootEdits(t *testing.T) {
	appOnly := &config.RepoSelection{Extract: []config.ResolvedRepo{appRepo}}
	withRoot := &config.RepoSelection{Extract: []config.ResolvedRepo{rootRepo, appRepo}}

	tests := []struct {
		name    string
		changed []string
		sel     *config.RepoSelection
		want    []string
	}{
		{"root files are reported, sorted", []string{"README.md", ".claude/y", ".cloche/x", "app/main.go"}, appOnly,
			[]string{".claude/y", ".cloche/x", "README.md"}},
		{"selected repo edits are not", []string{"app/main.go", "app"}, appOnly, nil},
		{"a sibling with the repo's name as prefix is outside", []string{"application/x"}, appOnly, []string{"application/x"}},
		{"empty input", nil, appOnly, nil},
		{"root selected: nothing", []string{"README.md"}, withRoot, nil},
		{"duplicates collapse", []string{"a", "a"}, appOnly, []string{"a"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, unselectedRootEdits(tc.changed, tc.sel))
		})
	}
}

func checkWith(t *testing.T, sel *config.RepoSelection, changed []string, err error) error {
	t.Helper()
	d := &DaemonExecutor{changedPaths: func(context.Context, string) ([]string, error) { return changed, err }}
	ctx := withStepScope(context.Background(), &stepScope{sel: sel})
	return d.checkUnselectedRootEdits(ctx, "c1")
}

func TestCheckUnselectedRootEdits_FailsNamingEachPath(t *testing.T) {
	err := checkWith(t, &config.RepoSelection{Extract: []config.ResolvedRepo{appRepo}},
		[]string{"README.md", ".claude/y", "app/main.go"}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "README.md")
	assert.Contains(t, err.Error(), ".claude/y")
	assert.NotContains(t, err.Error(), "app/main.go")
}

func TestCheckUnselectedRootEdits_NoFalseAlarm(t *testing.T) {
	sel := &config.RepoSelection{Extract: []config.ResolvedRepo{appRepo}}
	assert.NoError(t, checkWith(t, sel, []string{"app/main.go", "app/x/y.go"}, nil))
}

func TestCheckUnselectedRootEdits_RootSelectedIsUnchanged(t *testing.T) {
	sel := &config.RepoSelection{Extract: []config.ResolvedRepo{rootRepo, appRepo}}
	assert.NoError(t, checkWith(t, sel, []string{"README.md"}, nil))
}

func TestCheckUnselectedRootEdits_ListingFailureDoesNotRefuse(t *testing.T) {
	sel := &config.RepoSelection{Extract: []config.ResolvedRepo{appRepo}}
	assert.NoError(t, checkWith(t, sel, nil, errors.New("not a git repo")))
}
