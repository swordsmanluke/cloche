package dsl

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/domain"
)

func TestParseFile_ModuleBlocks(t *testing.T) {
	project := []ParseOption{WithSourceFile("/p/.cloche/project.cloche"), WithAllowEmpty()}
	f, err := ParseFile("module slack { env.A = \"#dev\" }\nmodule audit { }\n", project...)
	require.NoError(t, err)
	assert.Equal(t, []domain.ModuleBlock{
		{Name: "slack", Env: map[string]string{"A": "#dev"}},
		{Name: "audit", Env: map[string]string{}},
	}, f.Modules)

	for src, want := range map[string]string{
		"module slack { }\nmodule slack { }": `more than one module block for "slack"`,
		"module { }":                         "expected module name",
		"module slack":                       `module "slack": expected "{"`,
		"module slack { env.A = other }":     "env.A must be a quoted literal",
		"module slack { timeout = \"5m\" }":  `got "timeout"`,
		"workflow w { module slack { } }":    "only allowed at the top level",
		"workflow w { step s { module slack { }\n results = [success] } }": "only allowed at the top level",
	} {
		_, err := ParseFile(src, project...)
		assert.ErrorContains(t, err, want, src)
	}

	for _, path := range []string{"/p/.cloche/dev.cloche", "/p/.cloche/modules/m/project.cloche"} {
		_, err := ParseFile("module slack { }", WithSourceFile(path), WithAllowEmpty())
		assert.ErrorContains(t, err, "only allowed at the top level", path)
	}
}

func TestParseFile_ModuleBlockDescription(t *testing.T) {
	project := []ParseOption{WithSourceFile("/p/.cloche/project.cloche"), WithAllowEmpty()}
	f, err := ParseFile("module slack {\n  description = \"Posts to Slack.\"\n  env.A = \"#dev\"\n}\n", project...)
	require.NoError(t, err)
	require.Len(t, f.Modules, 1)
	assert.Equal(t, "Posts to Slack.", f.Modules[0].Description)
	assert.Equal(t, map[string]string{"A": "#dev"}, f.Modules[0].Env)

	for src, want := range map[string]string{
		"module m { description = 5 }":                         "description must be a quoted string",
		"module m { description = \"a\" description = \"b\" }": "duplicate description",
	} {
		_, err := ParseFile(src, project...)
		assert.ErrorContains(t, err, want, src)
	}
}
