package docker

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/adapters/docker/fakedocker"
	"github.com/swordsmanluke/cloche/internal/ports"
)

func writeCred(t *testing.T, dir, name, body string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600))
}

func TestLoadCredentialEnv_ReadsOnlyEnvFilesDirectlyUnderDir(t *testing.T) {
	dir := t.TempDir()
	writeCred(t, dir, "a.env", "# comment\n\nA_KEY=1\n")
	writeCred(t, dir, "b.env", "export B_KEY=\"two words\"\n")
	writeCred(t, dir, "notes.txt", "NOTES=x\n")
	writeCred(t, filepath.Join(dir, "sub"), "c.env", "C_KEY=3\n")
	got, err := loadCredentialEnv(dir)
	require.NoError(t, err)
	assert.Equal(t, []string{"A_KEY=1", "B_KEY=two words"}, got)
}

func TestLoadCredentialEnv_MissingDirIsEmpty(t *testing.T) {
	got, err := loadCredentialEnv(filepath.Join(t.TempDir(), "nope"))
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestLoadCredentialEnv_NoCacheAndNoSpecialCaseForClaude(t *testing.T) {
	dir := t.TempDir()
	writeCred(t, dir, "claude.env", "CLAUDE_CODE_OAUTH_TOKEN=old\n")
	got, _ := loadCredentialEnv(dir)
	assert.Equal(t, []string{"CLAUDE_CODE_OAUTH_TOKEN=old"}, got)
	writeCred(t, dir, "claude.env", "CLAUDE_CODE_OAUTH_TOKEN=new\n")
	got, _ = loadCredentialEnv(dir)
	assert.Equal(t, []string{"CLAUDE_CODE_OAUTH_TOKEN=new"}, got)
}

func TestLoadCredentialEnv_LaterFileWins(t *testing.T) {
	dir := t.TempDir()
	writeCred(t, dir, "a.env", "K=first\nONLY_A=1\n")
	writeCred(t, dir, "b.env", "K=second\n")
	got, err := loadCredentialEnv(dir)
	require.NoError(t, err)
	assert.Equal(t, []string{"K=second", "ONLY_A=1"}, got)
}

func TestLoadCredentialEnv_MalformedLineNamesFileAndLineNotValue(t *testing.T) {
	for _, bad := range []string{"NOVALUE-SECRET", "=SECRET", "1BAD=SECRET"} {
		dir := t.TempDir()
		writeCred(t, dir, "bad.env", "# c\nOK=1\n"+bad+"\n")
		_, err := loadCredentialEnv(dir)
		require.Error(t, err, bad)
		assert.Contains(t, err.Error(), "bad.env")
		assert.Contains(t, err.Error(), "line 3")
		assert.NotContains(t, err.Error(), "SECRET")
	}
}

func TestCredentialEnvFile_PrivateAndRemovable_NetworkAllowAndInteractiveToo(t *testing.T) {
	proj := t.TempDir()
	writeCred(t, filepath.Join(proj, ".cloche", "credentials"), "foo.env", "FOO_KEY=bar\n")
	for name, cfg := range map[string]ports.ContainerConfig{
		"plain":         {HostProjectDir: proj},
		"fallback":      {ProjectDir: proj},
		"network_allow": {HostProjectDir: proj, Egress: &ports.EgressConfig{}},
		"interactive":   {HostProjectDir: proj, Interactive: true},
	} {
		t.Run(name, func(t *testing.T) {
			path, cleanup, err := credentialEnvFile(cfg)
			require.NoError(t, err)
			require.NotEmpty(t, path)
			body, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, "FOO_KEY=bar\n", string(body))
			st, _ := os.Stat(path)
			assert.Equal(t, os.FileMode(0o600), st.Mode().Perm())
			cleanup()
			_, err = os.Stat(path)
			assert.True(t, os.IsNotExist(err))
		})
	}
}

func TestCredentialEnvFile_NothingToPass(t *testing.T) {
	path, cleanup, err := credentialEnvFile(ports.ContainerConfig{HostProjectDir: t.TempDir()})
	require.NoError(t, err)
	assert.Empty(t, path)
	cleanup()
}

func TestStart_MalformedCredentialsFileFailsBeforeDocker(t *testing.T) {
	proj := t.TempDir()
	writeCred(t, filepath.Join(proj, ".cloche", "credentials"), "bad.env", "OK=1\nNOVALUE-SECRET\n")
	t.Setenv("PATH", t.TempDir()) // any docker call would fail differently
	_, err := (&Runtime{}).Start(context.Background(), ports.ContainerConfig{
		Image: "img", ProjectDir: proj, HostProjectDir: proj, Cmd: []string{"cloche-agent"}, SeedPush: &ports.PushSeed{},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bad.env")
	assert.Contains(t, err.Error(), "line 2")
	assert.False(t, strings.Contains(err.Error(), "SECRET"))
}

func TestRuntimeStart_PassesCredentialsByEnvFileNotValues(t *testing.T) {
	repo, tip := seedRepo(t)
	writeCred(t, filepath.Join(repo, ".cloche", "credentials"), "foo.env", "FOO_KEY=bar-secret\n")
	t.Setenv("CLOCHE_EXTRA_ENV", "EXTRA_VAR=1")
	useFakeSidecar(t)

	cases := map[string]struct {
		mutate    func(*ports.ContainerConfig, *fakedocker.Fake)
		wantExtra bool
	}{
		"plain": {mutate: func(c *ports.ContainerConfig, _ *fakedocker.Fake) {
			c.Env = []string{"OWN=1"}
		}, wantExtra: true},
		"network_allow": {mutate: func(c *ports.ContainerConfig, _ *fakedocker.Fake) {
			c.Egress = &ports.EgressConfig{}
		}, wantExtra: true},
		"interactive": {mutate: func(c *ports.ContainerConfig, _ *fakedocker.Fake) {
			c.Interactive = true
		}, wantExtra: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, calls, _, err := seededStart(t, repo, tip, tc.mutate)
			require.NoError(t, err)
			var create []string
			for _, c := range calls {
				if len(c) > 0 && c[0] == "create" && strings.Contains(" "+strings.Join(c, " ")+" ", " --name att1-develop ") {
					create = c
					break
				}
			}
			require.NotNil(t, create, "no docker create in %v", calls)
			envFile := -1
			for i, a := range create {
				assert.NotContains(t, a, "bar-secret", "values must not be on the command line")
				if a == "--env-file" {
					envFile = i
				}
			}
			require.GreaterOrEqual(t, envFile, 0, "--env-file missing: %v", create)
			assert.NoFileExists(t, create[envFile+1], "temp env file is removed once create returns")
			// Env-file is the lowest layer: every -e comes after it.
			for i, a := range create {
				if a == "-e" {
					assert.Greater(t, i, envFile)
				}
			}
			joined := strings.Join(create, " ")
			assert.Equal(t, tc.wantExtra, strings.Contains(joined, "EXTRA_VAR=1"), "CLOCHE_EXTRA_ENV is passed to every container")
		})
	}
}
