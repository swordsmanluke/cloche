package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeSC(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func TestLoadSidecarConfig_FromDaemonConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ca := filepath.Join(t.TempDir(), "cas")
	require.NoError(t, os.MkdirAll(ca, 0o755))
	writeSC(t, filepath.Join(home, ".config", "cloche", "config"), "[sidecar]\nca_path = \""+ca+"\"\n")
	sc, err := LoadSidecarConfig()
	require.NoError(t, err)
	assert.Equal(t, ca, sc.CAPath)
	assert.Equal(t, filepath.Join(home, ".config", "cloche", "config"), sc.Source)
}

func TestLoadSidecarConfig_NoneByDefaultAndRelativeRefused(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	sc, err := LoadSidecarConfig()
	require.NoError(t, err)
	assert.Equal(t, SidecarConfig{}, sc)

	writeSC(t, filepath.Join(home, ".config", "cloche", "config"), "[sidecar]\nca_path = \"certs\"\n")
	_, err = LoadSidecarConfig()
	assert.Error(t, err)
}

// A CA can be set only in the daemon's own config: none of a project's config,
// a run's environment, or a file a step writes reaches it, and no parser of a
// project's config has a place to put it.
func TestSidecarCA_CannotBeSetFromAProjectOrAnEnvironment(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ca := t.TempDir()
	proj := t.TempDir()
	body := "[sidecar]\nca_path = \"" + ca + "\"\n"
	writeSC(t, filepath.Join(proj, ".cloche", "config.toml"), body)
	writeSC(t, filepath.Join(proj, ".cloche", "workflow.cloche"), "workflow \"x\" {\n config { sidecar.ca_path = \""+ca+"\" }\n}\n")
	writeSC(t, filepath.Join(proj, ".cloche", "runs", "r1", "config"), body) // a step-written file
	for _, k := range []string{"CLOCHE_CA_PATH", "CLOCHE_SIDECAR_CA_PATH", "SSL_CERT_DIR", "SSL_CERT_FILE", "CLOCHE_SIDECAR_CA"} {
		t.Setenv(k, ca)
	}

	sc, err := LoadSidecarConfig()
	require.NoError(t, err)
	assert.Empty(t, sc.CAPath)

	// The project's own parsers have no field for it ...
	cfg, err := LoadMerged(proj)
	require.NoError(t, err)
	var walk func(reflect.Type)
	walk = func(ty reflect.Type) {
		for i := 0; i < ty.NumField(); i++ {
			f := ty.Field(i)
			assert.False(t, strings.Contains(strings.ToLower(f.Name), "ca") && strings.Contains(strings.ToLower(f.Name), "path"), "field %s", f.Name)
			if f.Type.Kind() == reflect.Struct {
				walk(f.Type)
			}
		}
	}
	walk(reflect.TypeOf(*cfg))
	// ... and it is reported as an unknown key that is ignored.
	assert.Contains(t, UndecodedKeys(proj), "sidecar.ca_path")
}
