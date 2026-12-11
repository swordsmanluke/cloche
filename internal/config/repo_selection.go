package config

import (
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// rootSubsetPaths are the project-root paths a container gets when the root
// repo isn't part of its copy: the cloche project files its workflows run from,
// and the agent instructions that apply to the project.
var rootSubsetPaths = []string{".claude", ".cloche", "AGENTS.md", "CLAUDE.md"}

// RootSubsetPaths returns the project-root paths every narrowed copy keeps. A
// subset run may change them in the root repository as any run may.
func RootSubsetPaths() []string {
	return append([]string(nil), rootSubsetPaths...)
}

// RepoSelection is what a run's containers hold and which repos its results
// are extracted to, resolved from the run's requested repo names.
type RepoSelection struct {
	// Extract lists the repos that get result branches: the requested ones,
	// or every configured repo when none were requested.
	Extract []ResolvedRepo
	// Copy lists the repos copied into the container: Extract plus the
	// transitive depends_on of each.
	Copy []ResolvedRepo
	// PathSet limits a repo in Extract to the listed repo-relative paths: the
	// selected components' paths, their transitive depends_on components' and
	// the repo's shared paths. A repo absent from it is delivered whole,
	// including one selected by name (alone or with its components). Nil when
	// no repo is narrowed.
	PathSet PathSet

	requested bool
	comps     map[string][]string // repo -> the component names selected in it
	all       []ResolvedRepo
	legacy    bool
}

// SelectRepositories resolves requested repo names against [[repositories]].
// No names selects every configured repo. An unknown name or a broken
// depends_on graph is an error, so a typo can't turn into a full copy.
func (c *Config) SelectRepositories(projectDir string, names []string) (*RepoSelection, error) {
	all := c.ResolveRepositories(projectDir)
	if c == nil || len(c.Repositories) == 0 {
		if len(names) > 0 {
			return nil, fmt.Errorf("repos %s requested, but this project has no [[repositories]] configured", strings.Join(names, ", "))
		}
		return &RepoSelection{Extract: all, Copy: all, all: all, legacy: true}, nil
	}
	if len(names) == 0 {
		return &RepoSelection{Extract: all, Copy: all, all: all}, nil
	}
	if err := c.ValidateRepositoryDeps(); err != nil {
		return nil, err
	}

	byName := make(map[string]ResolvedRepo, len(all))
	deps := make(map[string][]string, len(c.Repositories))
	for _, r := range all {
		byName[r.Name] = r
	}
	for _, r := range c.Repositories {
		deps[r.Name] = r.DependsOn
	}

	if len(c.Components) > 0 {
		if errs := c.ValidateComponents(); len(errs) > 0 {
			return nil, errs[0]
		}
	}

	sel := &RepoSelection{requested: true, all: all}
	inExtract := make(map[string]bool, len(names))
	whole := map[string]bool{}
	comps := map[string][]string{}
	var repoNames []string // repos to copy: the named repos and the components' repos
	for _, name := range names {
		repoName := name
		comp := c.component(name)
		if _, isRepo := byName[name]; !isRepo && comp != nil {
			repoName = comp.Repo
			if !slices.Contains(comps[repoName], name) {
				comps[repoName] = append(comps[repoName], name)
			}
		} else if isRepo {
			whole[name] = true
		}
		r, ok := byName[repoName]
		if !ok {
			msg := fmt.Sprintf("unknown repo %q; configured repos: %s", name, strings.Join(c.repositoryNames(), ", "))
			if len(c.Components) > 0 {
				msg += "; configured components: " + strings.Join(c.componentNames(), ", ")
			}
			return nil, fmt.Errorf("%s", msg)
		}
		if !inExtract[repoName] {
			inExtract[repoName] = true
			sel.Extract = append(sel.Extract, r)
			repoNames = append(repoNames, repoName)
		}
	}
	for _, repoName := range repoNames {
		if whole[repoName] || len(comps[repoName]) == 0 {
			continue
		}
		if sel.PathSet == nil {
			sel.PathSet = PathSet{}
		}
		sel.PathSet[repoName] = c.componentPaths(repoName, comps[repoName])
	}

	for repoName, list := range comps {
		if _, narrowed := sel.PathSet[repoName]; narrowed {
			if sel.comps == nil {
				sel.comps = map[string][]string{}
			}
			sel.comps[repoName] = list
		}
	}

	inCopy := make(map[string]bool)
	var visit func(string)
	visit = func(name string) {
		if inCopy[name] {
			return
		}
		inCopy[name] = true
		sel.Copy = append(sel.Copy, byName[name])
		for _, d := range deps[name] {
			visit(d)
		}
	}
	for _, name := range repoNames {
		visit(name)
	}
	return sel, nil
}

// ValidateRepositoryDeps reports a depends_on entry naming an unconfigured repo,
// or a dependency cycle.
func (c *Config) ValidateRepositoryDeps() error {
	if c == nil {
		return nil
	}
	deps := make(map[string][]string, len(c.Repositories))
	for _, r := range c.Repositories {
		deps[r.Name] = r.DependsOn
	}
	for _, r := range c.Repositories {
		for _, d := range r.DependsOn {
			if _, ok := deps[d]; !ok {
				return fmt.Errorf("repo %q depends_on unknown repo %q; configured repos: %s", r.Name, d, strings.Join(c.repositoryNames(), ", "))
			}
		}
	}

	const (
		visiting = 1
		done     = 2
	)
	state := make(map[string]int, len(deps))
	var walk func(name string, path []string) error
	walk = func(name string, path []string) error {
		path = append(path, name)
		switch state[name] {
		case done:
			return nil
		case visiting:
			return fmt.Errorf("repo depends_on cycle: %s", strings.Join(path, " -> "))
		}
		state[name] = visiting
		for _, d := range deps[name] {
			if err := walk(d, path); err != nil {
				return err
			}
		}
		state[name] = done
		return nil
	}
	for _, r := range c.Repositories {
		if err := walk(r.Name, nil); err != nil {
			return err
		}
	}
	return nil
}

func (c *Config) repositoryNames() []string {
	names := make([]string, 0, len(c.Repositories))
	for _, r := range c.Repositories {
		names = append(names, r.Name)
	}
	sort.Strings(names)
	return names
}

// Seeded returns the repos whose seed commit follows the run's base: Extract,
// plus the depends_on repos inside the project root (those outside it are
// never copied). CLOCHE-A328.
func (s *RepoSelection) Seeded() []ResolvedRepo {
	out := append([]ResolvedRepo(nil), s.Extract...)
	in := make(map[string]bool, len(out))
	for _, r := range out {
		in[r.Name] = true
	}
	for _, r := range s.Copy {
		if !in[r.Name] && !filepath.IsAbs(r.SubPath) && !strings.HasPrefix(r.SubPath, "..") {
			out = append(out, r)
		}
	}
	return out
}

// CopyNames returns the names of the repos in the copy, sorted, or nil when no
// repos were requested and the copy isn't narrowed by name.
func (s *RepoSelection) CopyNames() []string {
	if !s.requested {
		return nil
	}
	names := make([]string, 0, len(s.Copy))
	for _, r := range s.Copy {
		names = append(names, r.Name)
	}
	sort.Strings(names)
	return names
}

// ExcludePaths returns the project-relative checkouts of configured repos left
// out of the copy.
func (s *RepoSelection) ExcludePaths() []string {
	in := make(map[string]bool, len(s.Copy))
	for _, r := range s.Copy {
		in[r.Name] = true
	}
	var out []string
	for _, r := range s.all {
		if isNestedRepo(r) && !in[r.Name] {
			out = append(out, r.SubPath)
		}
	}
	sort.Strings(out)
	return out
}

// NestedRepoPaths returns the project-relative checkouts of every configured
// repo that sits inside the project root, selected or not, sorted. The
// .clocheinclude resolver asks git in each of them.
func (s *RepoSelection) NestedRepoPaths() []string {
	var out []string
	for _, r := range s.all {
		if isNestedRepo(r) {
			out = append(out, r.SubPath)
		}
	}
	sort.Strings(out)
	return out
}

// CopyOnly returns the project-relative paths a copy is limited to when the
// root repo isn't part of it, or nil when the whole root is copied. A project
// that doesn't list its root in [[repositories]] never gets all of it.
func (s *RepoSelection) CopyOnly() []string {
	if s.legacy {
		return nil
	}
	for _, r := range s.Copy {
		if r.SubPath == "" {
			return nil
		}
	}
	out := append([]string(nil), rootSubsetPaths...)
	for _, r := range s.Copy {
		if isNestedRepo(r) {
			out = append(out, r.SubPath)
		}
	}
	sort.Strings(out)
	return out
}

// isNestedRepo reports whether r's checkout sits inside the project root, and
// so is part of the workspace copy. Repos elsewhere are never copied.
func isNestedRepo(r ResolvedRepo) bool {
	return r.SubPath != "" && !filepath.IsAbs(r.SubPath) && !strings.HasPrefix(r.SubPath, "..")
}

// WithPathSet replaces the resolved path set with one recorded on an attempt.
// A resumed attempt keeps the set it was created with, whatever the config now
// says. It returns s.
func (s *RepoSelection) WithPathSet(set PathSet) *RepoSelection {
	s.PathSet = set
	return s
}

// EnvNames returns the names CLOCHE_REPOS lists: CopyNames, with a repository
// narrowed to a path set replaced by the selected components of it. Nil when
// CopyNames is.
func (s *RepoSelection) EnvNames() []string {
	names := s.CopyNames()
	if names == nil || len(s.PathSet) == 0 {
		return names
	}
	out := make([]string, 0, len(names))
	for _, n := range names {
		if _, narrowed := s.PathSet[n]; narrowed {
			if comps := s.comps[n]; len(comps) > 0 {
				out = append(out, comps...)
				continue
			}
		}
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// SubsetScopes maps the project-relative checkout of each narrowed repository
// ("" for the project root) to the repo-relative paths it is narrowed to. Nil
// when no repo is narrowed. A repository outside the project root is never
// copied, so it has no entry.
func (s *RepoSelection) SubsetScopes() map[string][]string {
	var out map[string][]string
	for _, r := range s.Extract {
		paths := s.PathSet[r.Name]
		if len(paths) == 0 || (r.SubPath != "" && !isNestedRepo(r)) {
			continue
		}
		if out == nil {
			out = map[string][]string{}
		}
		out[r.SubPath] = paths
		if r.SubPath == "" {
			// The cloche project files and agent instructions stay, as in a
			// root-less copy.
			out[""] = append(append([]string(nil), paths...), rootSubsetPaths...)
		}
	}
	return out
}

// SubsetPaths returns the paths a narrowed container holds, in the order of
// each repo's path set, for CLOCHE_SUBSET_PATHS. They are relative to their
// repository; when more than one repository is narrowed each is prefixed
// "<repo>:" so the entries stay unambiguous. Nil when no repo is narrowed.
func (s *RepoSelection) SubsetPaths() []string {
	var narrowed []ResolvedRepo
	for _, r := range s.Extract {
		if len(s.PathSet[r.Name]) > 0 && (r.SubPath == "" || isNestedRepo(r)) {
			narrowed = append(narrowed, r)
		}
	}
	var out []string
	for _, r := range narrowed {
		for _, p := range s.PathSet[r.Name] {
			if len(narrowed) > 1 {
				p = r.Name + ":" + p
			}
			out = append(out, p)
		}
	}
	return out
}
