package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func gitHistoryWF(modes map[string]string) *Workflow {
	w := &Workflow{Name: "w", Steps: map[string]*Step{}}
	for name, m := range modes {
		cfg := map[string]string{}
		if m != "" {
			cfg["git_history"] = m
		}
		w.Steps[name] = &Step{Name: name, Config: cfg}
	}
	return w
}

func TestResolveGitHistory(t *testing.T) {
	cases := []struct {
		name  string
		steps map[string]string
		want  string
	}{
		{"no key", map[string]string{"a": "", "b": ""}, GitHistoryShallow},
		{"explicit shallow", map[string]string{"a": "shallow"}, GitHistoryShallow},
		{"one full", map[string]string{"a": "shallow", "b": "full", "c": ""}, GitHistoryFull},
		{"no steps", nil, GitHistoryShallow},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, gitHistoryWF(c.steps).ResolveGitHistory())
		})
	}
}

func TestValidateGitHistory(t *testing.T) {
	assert.Empty(t, gitHistoryWF(map[string]string{"a": "full", "b": "shallow", "c": ""}).ValidateGitHistory())
	errs := gitHistoryWF(map[string]string{"build": "bogus"}).ValidateGitHistory()
	require.Len(t, errs, 1)
	assert.Contains(t, errs[0], `step "build"`)
	assert.Contains(t, errs[0], `"shallow"`)
	assert.Contains(t, errs[0], `"full"`)
	assert.Contains(t, errs[0], `"bogus"`)
}

func TestValidateConfig_GitHistoryKnownKey(t *testing.T) {
	assert.Empty(t, gitHistoryWF(map[string]string{"a": "full"}).ValidateConfig())
}
