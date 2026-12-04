package images_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/images"
	"github.com/swordsmanluke/cloche/internal/ports"
)

func TestTag(t *testing.T) {
	cases := []struct{ project, name, want string }{
		{"myproj-cloche-agent:latest", "web", "myproj-cloche-agent-web:latest"},
		{"myproj-cloche-agent", "web", "myproj-cloche-agent-web"},
		{"registry.local:5000/team/agent:v2", "cli", "registry.local:5000/team/agent-cli:v2"},
		{"registry.local:5000/team/agent", "cli", "registry.local:5000/team/agent-cli"},
		{"myproj-cloche-agent:latest", domain.DefaultImageName, "myproj-cloche-agent:latest"},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, images.Tag(c.project, c.name), "%s + %s", c.project, c.name)
	}
}

func TestResolve(t *testing.T) {
	const dir, proj = "/p", "p-cloche-agent:latest"
	declared := []domain.Image{
		{Name: "web", Dockerfile: "services/web/Dockerfile", Context: "services/web", Args: map[string]string{"V": "1"}},
		{Name: "cli", Dockerfile: ".cloche/cli.Dockerfile"},
	}
	def := ports.ImageSpec{Tag: proj, Name: "default", Dockerfile: "/p/.cloche/Dockerfile", Context: "/p"}

	cases := []struct {
		ref  string
		want ports.ImageSpec
	}{
		{"", def},
		{"default", def},
		{proj, def},
		{"web", ports.ImageSpec{Tag: "p-cloche-agent-web:latest", Name: "web", Dockerfile: "/p/services/web/Dockerfile", Context: "/p/services/web", Args: map[string]string{"V": "1"}}},
		{"cli", ports.ImageSpec{Tag: "p-cloche-agent-cli:latest", Name: "cli", Dockerfile: "/p/.cloche/cli.Dockerfile", Context: "/p"}},
		{"alpine:3.20", ports.ImageSpec{Tag: "alpine:3.20"}},
		{"legacy-tools", ports.ImageSpec{Tag: "legacy-tools"}},
	}
	for _, c := range cases {
		got := images.Resolve(dir, proj, c.ref, declared)
		assert.Equal(t, c.want, got, "ref %q", c.ref)
		assert.Equal(t, c.want.Name != "", got.Built(), "ref %q", c.ref)
	}
}

func TestResolveProject_ReadsImageBlocksFromAnyClocheFile(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "images.cloche"), []byte("image tools {\n  dockerfile = \"tools/Dockerfile\"\n}\n"), 0o644))

	got := images.ResolveProject(dir, "p:latest", "tools")
	assert.Equal(t, "p-tools:latest", got.Tag)
	assert.Equal(t, filepath.Join(dir, "tools", "Dockerfile"), got.Dockerfile)
}
