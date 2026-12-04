package dsl_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dsl"
)

const imgTestWorkflow = "\nworkflow w { host {} step a { run = \"true\" results = [success] } a:success -> done }"

func TestParseImage_FullBlock(t *testing.T) {
	f, err := dsl.ParseFile(`
image web {
  dockerfile = "services/web/Dockerfile"   // relative to the project root
  context    = "services/web"
  args.PYTHON_VERSION = "3.12"
  args.EXTRAS = "dev"
  prewarm    = 2
}`+imgTestWorkflow, dsl.WithSourceFile("/p/.cloche/w.cloche"))
	require.NoError(t, err)
	require.Len(t, f.Images, 1)
	assert.Equal(t, domain.Image{
		Name:       "web",
		Dockerfile: "services/web/Dockerfile",
		Context:    "services/web",
		Args:       map[string]string{"PYTHON_VERSION": "3.12", "EXTRAS": "dev"},
		Prewarm:    2,
		SourceFile: "/p/.cloche/w.cloche",
	}, f.Images[0])
	assert.Contains(t, f.Workflows, "w")
}

func TestParseImage_Defaults(t *testing.T) {
	f, err := dsl.ParseFile(`image cli { dockerfile = ".cloche/cli.Dockerfile" }` + imgTestWorkflow)
	require.NoError(t, err)
	require.Len(t, f.Images, 1)
	img := f.Images[0]
	assert.Equal(t, ".", img.Context, "context defaults to the project root")
	assert.Nil(t, img.Args)
	assert.Zero(t, img.Prewarm)
}

func TestParseImage_KeepsDeclarationOrderAndMixesWithBinds(t *testing.T) {
	f, err := dsl.ParseFile(`
image web { dockerfile = "a" }
bind ask = other
image cli { dockerfile = "b" }` + imgTestWorkflow)
	require.NoError(t, err)
	require.Len(t, f.Images, 2)
	assert.Equal(t, "web", f.Images[0].Name)
	assert.Equal(t, "cli", f.Images[1].Name)
	assert.Len(t, f.Binds, 1)
}

// Image-only files are valid in any .cloche file, not only with WithAllowEmpty.
func TestParseImage_ImageOnlyFile(t *testing.T) {
	f, err := dsl.ParseFile(`image web { dockerfile = "a" }`)
	require.NoError(t, err)
	assert.Len(t, f.Images, 1)
	assert.Empty(t, f.Workflows)
}

// The parser accepts the reserved name, a missing dockerfile and a negative
// prewarm: cloche validate rejects them, naming the file.
func TestParseImage_LeavesSemanticChecksToValidate(t *testing.T) {
	f, err := dsl.ParseFile(`
image default { dockerfile = "x" }
image web { context = "services/web" }
image cli { dockerfile = "y" prewarm = -1 }`)
	require.NoError(t, err)
	require.Len(t, f.Images, 3)
	assert.Equal(t, "default", f.Images[0].Name)
	assert.Empty(t, f.Images[1].Dockerfile)
	assert.Equal(t, -1, f.Images[2].Prewarm)
}

func TestParseImage_SyntaxErrors(t *testing.T) {
	for name, tc := range map[string]struct{ src, want string }{
		"no name":            {`image { dockerfile = "a" }`, "expected image name"},
		"no brace":           {`image web dockerfile = "a"`, `image "web"`},
		"unterminated":       {`image web { dockerfile = "a"`, `image "web"`},
		"unknown key":        {`image web { tag = "x" }`, `unknown key "tag"`},
		"unquoted value":     {`image web { dockerfile = Dockerfile }`, "dockerfile must be a quoted string"},
		"args without name":  {`image web { args = "x" }`, `expected "." after args`},
		"args bad name":      {`image web { args."X" = "x" }`, "build arg name"},
		"string prewarm":     {`image web { prewarm = "2" }`, "prewarm must be a non-negative integer"},
		"word prewarm":       {`image web { prewarm = two }`, "prewarm must be a non-negative integer"},
		"fractional prewarm": {`image web { prewarm = 1.5 }`, "prewarm must be a non-negative integer"},
		"repeated key":       {`image web { dockerfile = "a" dockerfile = "b" }`, "sets dockerfile more than once"},
		"repeated arg":       {`image web { args.X = "a" args.X = "b" }`, "sets args.X more than once"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := dsl.ParseFile(tc.src + imgTestWorkflow)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}
