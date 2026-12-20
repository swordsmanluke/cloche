package config

import (
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
)

// RepositoryName names the repository checked out in dir: the last element
// of its origin URL, so checkouts of one repository agree, or the directory's
// base name when there is no origin.
func RepositoryName(dir string) string {
	if out, err := exec.Command("git", "-C", dir, "remote", "get-url", "origin").Output(); err == nil {
		if n := RepoNameFromURL(strings.TrimSpace(string(out))); n != "" {
			return n
		}
	}
	return filepath.Base(dir)
}

// RepoNameFromURL returns the repository name at the end of a git URL.
func RepoNameFromURL(raw string) string {
	raw = strings.TrimRight(raw, "/")
	if u, err := url.Parse(raw); err == nil && u.Path != "" {
		raw = u.Path
	}
	if i := strings.LastIndexAny(raw, "/:"); i >= 0 {
		raw = raw[i+1:]
	}
	return strings.TrimSuffix(raw, ".git")
}

// ProjectMailboxName is the project's mailbox: the name set under [mail], or
// the repository's name.
func ProjectMailboxName(projectDir string, cfg *Config) string {
	if cfg != nil && cfg.Mail.Name != "" {
		return cfg.Mail.Name
	}
	return RepositoryName(projectDir)
}

// ProjectMailbox loads dir's config and returns its mailbox name.
func ProjectMailbox(dir string) string {
	cfg, err := Load(dir)
	if err != nil {
		cfg = nil
	}
	return ProjectMailboxName(dir, cfg)
}
