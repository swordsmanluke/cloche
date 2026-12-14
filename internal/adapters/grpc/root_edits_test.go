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
		{"daemon-generated paths are not edits", []string{".cloche/output/x", ".cloche/runs/abc/y", ".cloche/output", ".cloche/runs"}, appOnly, nil},
		{"look-alikes of daemon paths still count", []string{".cloche/outputs/z", ".cloche/runs-old/z", ".cloche/x"}, appOnly,
			[]string{".cloche/outputs/z", ".cloche/runs-old/z", ".cloche/x"}},
		{"mixed input reports only the stray", []string{".cloche/output/a", "README.md", "app/x"}, appOnly, []string{"README.md"}},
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
	assert.Contains(t, err.Error(), "outside the selected repos")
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

func TestCheckUnselectedRootEdits_IgnoresDaemonGeneratedFiles(t *testing.T) {
	err := checkWith(t, &config.RepoSelection{Extract: []config.ResolvedRepo{appRepo}},
		[]string{".cloche/output/log", ".cloche/runs/r1/p", "app/main.go"}, nil)
	assert.NoError(t, err)
}

func TestParsePorcelainZ(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []string
	}{
		{"empty", "", nil},
		{"untracked", "?? a\x00", []string{"a"}},
		{"modified", " M a\x00", []string{"a"}},
		{"added", "A  a\x00", []string{"a"}},
		{"rename consumes source", "R  new\x00old\x00", []string{"new"}},
		{"copy consumes source", "C  new\x00old\x00", []string{"new"}},
		{"rename then next entry", "R  new\x00old\x00?? b\x00", []string{"new", "b"}},
		{"rename modified in worktree", "RM new\x00old\x00", []string{"new"}},
		{"spaces and newline", "?? a b\x00?? c\nd\x00", []string{"a b", "c\nd"}},
		{"short and garbage fields skipped", "??\x00x\x00?? ok\x00", []string{"ok"}},
		{"no trailing NUL", "?? a\x00?? b", []string{"a", "b"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, parsePorcelainZ(tc.in))
		})
	}
}
