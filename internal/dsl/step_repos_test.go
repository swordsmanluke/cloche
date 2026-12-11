package dsl_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/dsl"
)

func stepReposSource(body string) string {
	return "workflow main {\n  host {}\n  step s {\n    " + body + "\n    results = [success]\n  }\n  s:success -> done\n}\n"
}

func TestParser_StepRepos(t *testing.T) {
	wf, err := dsl.Parse(stepReposSource("workflow_name = \"check\"\n    repos = [\"billing\", \"ledger\"]"))
	require.NoError(t, err)
	assert.Equal(t, []string{"billing", "ledger"}, wf.Steps["s"].Repos)
	assert.Empty(t, wf.ValidateConfig())

	wf, err = dsl.Parse(stepReposSource(`workflow_name = "check"`))
	require.NoError(t, err)
	assert.Nil(t, wf.Steps["s"].Repos, "no list means inherit")
}

// An empty list must not reach SelectRepositories, where it means every repo.
func TestParser_StepReposMustBeANonEmptyList(t *testing.T) {
	for _, repos := range []string{`repos = []`, `repos = "billing"`} {
		_, err := dsl.Parse(stepReposSource("workflow_name = \"check\"\n    " + repos))
		assert.ErrorContains(t, err, "non-empty list", repos)
	}
}

func TestParser_ReposOnOtherStepTypesStaysUnrecognized(t *testing.T) {
	wf, err := dsl.Parse(stepReposSource("run = \"true\"\n    repos = [\"billing\"]"))
	require.NoError(t, err)
	assert.Nil(t, wf.Steps["s"].Repos)
	require.Len(t, wf.ValidateConfig(), 1)
	assert.Contains(t, wf.ValidateConfig()[0], `"repos"`)
}
