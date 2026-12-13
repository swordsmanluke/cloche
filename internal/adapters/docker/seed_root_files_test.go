package docker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// A container given part of a repository still holds every tracked file in the
// repository root; the directories left out, and their blobs, stay out.
func TestSeedWorkspace_SubsetKeepsRootLevelTrackedFiles(t *testing.T) {
	cases := []struct {
		name   string
		config string
		repos  []string
		files  []string
		left   string // a tracked directory the run does not select
	}{
		{"components run", `
[[repositories]]
name = "mono"
path = "."
shared = ["go.mod"]

[[components]]
name = "billing"
repo = "mono"
paths = ["services/billing"]

[[components]]
name = "ledger"
repo = "mono"
paths = ["services/ledger"]
`, []string{"billing"},
			[]string{"README.md", ".gitignore", "go.mod", "services/billing/billing.go", "services/ledger/ledger.go"}, "services/ledger"},
		{"wrapper root not selected", `
[[repositories]]
name = "wrapper"
path = "."

[[repositories]]
name = "app"
path = "repos/app"
`, []string{"app"},
			[]string{"README.md", ".gitignore", "docs/guide.txt"}, "docs"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo := t.TempDir()
			git(t, repo, "init", "-q", "-b", "main")
			require.NoError(t, os.MkdirAll(filepath.Join(repo, ".cloche"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(repo, ".cloche", "config.toml"), []byte(c.config), 0o644))
			require.NoError(t, os.MkdirAll(filepath.Join(repo, "repos", "app"), 0o755))
			for _, f := range c.files {
				full := filepath.Join(repo, f)
				require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
				require.NoError(t, os.WriteFile(full, []byte("content of "+f+"\n"), 0o644))
			}
			git(t, repo, "add", "-A")
			git(t, repo, "commit", "-q", "-m", "base")
			tip := git(t, repo, "rev-parse", "HEAD")

			cfg, err := config.Load(repo)
			require.NoError(t, err)
			sel, err := cfg.SelectRepositories(repo, c.repos)
			require.NoError(t, err)
			filter := SeedFilter(ports.ContainerConfig{
				ProjectDir: repo, ExcludePaths: sel.ExcludePaths(), CopyOnly: sel.CopyOnly(),
				SubsetScopes: sel.SubsetScopes(), RepoPaths: sel.NestedRepoPaths(),
			})

			ws := filepath.Join(t.TempDir(), "workspace")
			require.NoError(t, os.MkdirAll(ws, 0o755))
			require.NoError(t, SeedWorkspace(context.Background(), &fakeExecTransport{root: ws},
				ports.PushSeed{RepoDir: repo, BaseSHA: tip, Branch: "main"}, filter))

			assert.FileExists(t, filepath.Join(ws, "README.md"))
			assert.FileExists(t, filepath.Join(ws, ".gitignore"))
			assert.NoDirExists(t, filepath.Join(ws, c.left))
			for _, f := range c.files {
				if filepath.Dir(f) == c.left {
					blob := git(t, repo, "rev-parse", tip+":"+f)
					assert.Error(t, exec.Command("git", "-C", ws, "-c", "core.repositoryformatversion=1", "cat-file", "-e", blob).Run(),
						"the contents of %s must not reach the container", f)
				}
			}
		})
	}
}
