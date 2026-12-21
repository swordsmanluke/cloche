package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// SidecarConfig is the daemon's own customisation of the network sidecar. It
// is read only from the daemon's config file, ~/.config/cloche/config.
//
// It is deliberately not a field of Config, which the per-project
// .cloche/config.toml is also decoded into: a project, a workflow, an
// environment variable of a run or a step-written file has no way to set it,
// because no parser of theirs has a place to put it.
type SidecarConfig struct {
	// CAPath is a directory of PEM CA certificates, or one PEM bundle, that
	// the sidecar gets mounted read-only. Empty means none.
	CAPath string
	// Source is the config file CAPath came from, shown wherever the
	// customisation is disclosed.
	Source string
}

type sidecarFile struct {
	Sidecar struct {
		CAPath string `toml:"ca_path"`
	} `toml:"sidecar"`
}

// DaemonConfigPath is the daemon's own config file.
func DaemonConfigPath() string { return filepath.Join(StateDir(), "config") }

// LoadSidecarConfig reads the sidecar customisation from the daemon's config.
func LoadSidecarConfig() (SidecarConfig, error) {
	return LoadSidecarConfigFrom(DaemonConfigPath())
}

// LoadSidecarConfigFrom is LoadSidecarConfig for one file. A missing file means
// no customisation.
func LoadSidecarConfigFrom(path string) (SidecarConfig, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return SidecarConfig{}, nil
	}
	if err != nil {
		return SidecarConfig{}, err
	}
	var f sidecarFile
	if _, err := toml.Decode(string(data), &f); err != nil {
		return SidecarConfig{}, err
	}
	p := strings.TrimSpace(f.Sidecar.CAPath)
	if p == "" {
		return SidecarConfig{}, nil
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, p[2:])
		}
	}
	if !filepath.IsAbs(p) {
		return SidecarConfig{}, fmt.Errorf("%s: [sidecar] ca_path %q must be an absolute path", path, p)
	}
	if _, err := os.Stat(p); err != nil {
		return SidecarConfig{}, fmt.Errorf("%s: [sidecar] ca_path: %w", path, err)
	}
	return SidecarConfig{CAPath: filepath.Clean(p), Source: path}, nil
}
