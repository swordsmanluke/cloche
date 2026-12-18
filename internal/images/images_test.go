package images_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/config"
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

func userDirFor(t *testing.T, project string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	u := filepath.Join(home, ".config", "cloche", config.UserDirName(project))
	require.NoError(t, os.MkdirAll(u, 0o755))
	return u
}

func TestResolveProject_ReadsImageBlocksFromUserDir(t *testing.T) {
	dir := t.TempDir()
	u := userDirFor(t, dir)
	require.NoError(t, os.WriteFile(filepath.Join(u, "web.cloche"), []byte("image web {\n  dockerfile = \"web/Dockerfile\"\n}\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(u, "project.cloche"), []byte("image api {\n  dockerfile = \"api/Dockerfile\"\n}\n"), 0o644))

	assert.Equal(t, "p-web:latest", images.ResolveProject(dir, "p:latest", "web").Tag)
	assert.Equal(t, filepath.Join(dir, "api", "Dockerfile"), images.ResolveProject(dir, "p:latest", "api").Dockerfile)
}

func TestLoad_ProjectImagesComeBeforeUserImages(t *testing.T) {
	dir := t.TempDir()
	u := userDirFor(t, dir)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "z.cloche"), []byte("image proj {\n  dockerfile = \"p/Dockerfile\"\n}\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(u, "a.cloche"), []byte("image usr {\n  dockerfile = \"u/Dockerfile\"\n}\n"), 0o644))

	var names []string
	for _, img := range images.Load(dir) {
		names = append(names, img.Name)
	}
	assert.Equal(t, []string{"proj", "usr"}, names)
}

func writeImage(t *testing.T, dir, file, name, dockerfile string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, file), []byte("image "+name+" {\n  dockerfile = \""+dockerfile+"\"\n}\n"), 0o644))
}

func TestLoad_UserFileReplacesProjectFileOfSameName(t *testing.T) {
	dir := t.TempDir()
	u := userDirFor(t, dir)
	writeImage(t, filepath.Join(dir, ".cloche"), "x.cloche", "web", "proj/Dockerfile")
	writeImage(t, u, "x.cloche", "web", "user/Dockerfile")

	got := images.Load(dir)
	require.Len(t, got, 1)
	assert.Equal(t, "user/Dockerfile", got[0].Dockerfile)
}

func TestResolveProject_UserOverrideWinsOverProjectImage(t *testing.T) {
	dir := t.TempDir()
	u := userDirFor(t, dir)
	writeImage(t, filepath.Join(dir, ".cloche"), "x.cloche", "web", "proj/Dockerfile")
	writeImage(t, u, "x.cloche", "web", "user/Dockerfile")

	got := images.ResolveProject(dir, "p:latest", "web")
	assert.Equal(t, filepath.Join(dir, "user", "Dockerfile"), got.Dockerfile)
}

func TestResolveProject_UserFileOfOtherNameWinsOverProjectImage(t *testing.T) {
	dir := t.TempDir()
	u := userDirFor(t, dir)
	writeImage(t, filepath.Join(dir, ".cloche"), "a.cloche", "web", "proj/Dockerfile")
	writeImage(t, u, "b.cloche", "web", "user/Dockerfile")

	got := images.ResolveProject(dir, "p:latest", "web")
	assert.Equal(t, filepath.Join(dir, "user", "Dockerfile"), got.Dockerfile)
}

func TestResolve_LaterDeclarationWins(t *testing.T) {
	declared := []domain.Image{
		{Name: "web", Dockerfile: "first/Dockerfile"},
		{Name: "web", Dockerfile: "second/Dockerfile"},
	}
	got := images.Resolve("/p", "p:latest", "web", declared)
	assert.Equal(t, filepath.Join("/p", "second", "Dockerfile"), got.Dockerfile)
}

func TestLoad_ImageOnlyInReplacedProjectFileIsGone(t *testing.T) {
	dir := t.TempDir()
	u := userDirFor(t, dir)
	writeImage(t, filepath.Join(dir, ".cloche"), "x.cloche", "old", "proj/Dockerfile")
	writeImage(t, u, "x.cloche", "new", "user/Dockerfile")

	var names []string
	for _, img := range images.Load(dir) {
		names = append(names, img.Name)
	}
	assert.Equal(t, []string{"new"}, names)
	assert.Equal(t, "old", images.ResolveProject(dir, "p:latest", "old").Tag)
}
