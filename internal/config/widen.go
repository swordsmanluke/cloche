package config

import (
	"path"
	"slices"
	"sort"
	"strings"
)

// pathWithin reports whether p is dir or lies below it.
func pathWithin(dir, p string) bool {
	dir = strings.Trim(path.Clean(dir), "/")
	return dir == "." || p == dir || strings.HasPrefix(p, dir+"/")
}

// InPathSet reports whether the repo-relative path p is in set. An empty set
// is a repository delivered whole.
func InPathSet(set []string, p string) bool {
	if len(set) == 0 {
		return true
	}
	return slices.ContainsFunc(set, func(e string) bool { return pathWithin(e, p) })
}

// WideningUnits picks the units that bring the changed paths of repo into a
// parent whose path set is parentSet (CLOCHE-A202): for each changed path
// outside the set, the paths of the component that contains it, else the
// repository's shared path that contains it, else its top-level directory, or
// the file itself for a root-level file. A component's depends_on is not
// followed. Paths are repo-relative and slash separated; the result is sorted,
// without repeats and without units the set already holds.
func (c *Config) WideningUnits(repo string, parentSet, changed []string) []string {
	var shared []string
	if c != nil {
		for _, r := range c.Repositories {
			if r.Name == repo {
				shared = r.Shared
			}
		}
	}
	units := map[string]bool{}
	for _, p := range changed {
		p = strings.Trim(path.Clean(p), "/")
		if InPathSet(parentSet, p) {
			continue
		}
		for _, u := range c.unitFor(repo, shared, p) {
			units[u] = true
		}
	}
	var out []string
	for u := range units {
		if !InPathSet(parentSet, u) {
			out = append(out, u)
		}
	}
	sort.Strings(out)
	return out
}

func (c *Config) unitFor(repo string, shared []string, p string) []string {
	if c != nil {
		for _, comp := range c.Components {
			if comp.Repo != repo {
				continue
			}
			for _, cp := range comp.Paths {
				if pathWithin(cp, p) {
					return comp.Paths
				}
			}
		}
	}
	for _, s := range shared {
		if pathWithin(s, p) {
			return []string{strings.Trim(path.Clean(s), "/")}
		}
	}
	if top, _, nested := strings.Cut(p, "/"); nested {
		return []string{top}
	}
	return []string{p}
}

// Widened returns a copy of s whose path set also holds add: the units a
// container was widened by. A repository s delivers whole is left whole.
func (s *RepoSelection) Widened(add PathSet) *RepoSelection {
	out := *s
	out.PathSet = PathSet{}
	for name, paths := range s.PathSet {
		out.PathSet[name] = slices.Clone(paths)
	}
	for name, paths := range add {
		if _, narrowed := out.PathSet[name]; !narrowed {
			continue
		}
		for _, p := range paths {
			if !slices.Contains(out.PathSet[name], p) {
				out.PathSet[name] = append(out.PathSet[name], p)
			}
		}
	}
	return &out
}
