package prompt

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func assembleForRepoScope(t *testing.T) string {
	t.Helper()
	a := &Adapter{}
	step := &domain.Step{Name: "implement", Config: map[string]string{"prompt": "Do the work. repos={{ $repos }}"}}
	got, err := a.assemblePrompt(context.Background(), step, t.TempDir(), "nonce")
	require.NoError(t, err)
	return got
}

func TestAssemblePrompt_NamesTheContainersReposWhenNarrowed(t *testing.T) {
	t.Setenv(domain.ReposEnvVar, "pickup,golem-forge")

	got := assembleForRepoScope(t)

	assert.Contains(t, got, "## Repositories in this container")
	assert.Contains(t, got, "only these repositories: pickup, golem-forge")
	assert.Contains(t, got, "report failure and name the repository you need")
	assert.Contains(t, got, "repos=pickup,golem-forge")
}

func TestAssemblePrompt_NoNoticeWithoutASelection(t *testing.T) {
	t.Setenv(domain.ReposEnvVar, "")

	assert.NotContains(t, assembleForRepoScope(t), "## Repositories in this container")
}

func assembleForSubset(t *testing.T) string {
	t.Helper()
	a := &Adapter{}
	step := &domain.Step{Name: "implement", Config: map[string]string{"prompt": "paths={{ $subset_paths }}"}}
	got, err := a.assemblePrompt(context.Background(), step, t.TempDir(), "nonce")
	require.NoError(t, err)
	return got
}

func TestAssemblePrompt_SubsetPreambleAndVariable(t *testing.T) {
	t.Setenv(domain.SubsetPathsEnvVar, "services/billing,libs/money,go.mod")

	got := assembleForSubset(t)

	assert.Contains(t, got, "paths=services/billing,libs/money,go.mod")
	assert.Contains(t, got, "## Paths in this container")
	assert.Contains(t, got, "services/billing, libs/money, go.mod")
	assert.Contains(t, got, "end the step with the fail result and name the path or component you need")
	assert.Contains(t, got, "Never recreate, stub or vendor files")
	assert.Contains(t, got, "git sparse-checkout add")
}

func TestAssemblePrompt_NoSubsetPreambleForWholeRepoRuns(t *testing.T) {
	t.Setenv(domain.SubsetPathsEnvVar, "")

	got := assembleForSubset(t)

	assert.NotContains(t, got, "## Paths in this container")
	assert.NotContains(t, got, "sparse-checkout")
}

// A step the daemon widened the container for gets the widened list, not the
// one the container started with.
func TestAssemblePrompt_WidenedSubsetFromStepConfig(t *testing.T) {
	t.Setenv(domain.SubsetPathsEnvVar, "services/billing")
	a := &Adapter{}
	step := &domain.Step{Name: "finish", Config: map[string]string{
		"prompt": "paths={{ $subset_paths }}", "env." + domain.SubsetPathsEnvVar: "services/billing,services/ledger",
	}}

	got, err := a.assemblePrompt(context.Background(), step, t.TempDir(), "nonce")

	require.NoError(t, err)
	assert.Contains(t, got, "paths=services/billing,services/ledger")
	assert.Contains(t, got, "services/billing, services/ledger")
}
