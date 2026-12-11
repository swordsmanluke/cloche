package config

import (
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// PathSet maps a repository name to the repo-relative paths a task's container
// is limited to. A repository absent from the map is delivered whole.
type PathSet map[string][]string

// HasComponent reports whether name is a configured [[components]] entry.
func (c *Config) HasComponent(name string) bool {
	return c.component(name) != nil
}

func (c *Config) component(name string) *ComponentConfig {
	if c == nil {
		return nil
	}
	for i := range c.Components {
		if c.Components[i].Name == name {
			return &c.Components[i]
		}
	}
	return nil
}

func (c *Config) componentNames() []string {
	names := make([]string, 0, len(c.Components))
	for _, comp := range c.Components {
		names = append(names, comp.Name)
	}
	sort.Strings(names)
	return names
}

// validRelPath reports whether p is a clean repo-relative path without "..".
func validRelPath(p string) bool {
	if p == "" || filepath.IsAbs(p) || strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) {
		return false
	}
	for _, part := range strings.Split(filepath.ToSlash(p), "/") {
		if part == ".." {
			return false
		}
	}
	return true
}

// ValidateComponents reports every static problem in [[components]] and the
// repositories' shared lists: an unknown repo, a name clash with a repository
// or another component, an absolute or ".." path, and unknown, cyclic or
// cross-repository depends_on. It does not look at the filesystem.
func (c *Config) ValidateComponents() []error {
	if c == nil {
		return nil
	}
	var errs []error
	for _, r := range c.Repositories {
		for _, p := range r.Shared {
			if !validRelPath(p) {
				errs = append(errs, fmt.Errorf("repo %q shared path %q is outside the repository: use a relative path without ..", r.Name, p))
			}
		}
	}
	if len(c.Components) == 0 {
		return errs
	}
	repoByName := map[string]bool{}
	for _, r := range c.Repositories {
		repoByName[r.Name] = true
	}
	seen := map[string]bool{}
	byName := map[string]ComponentConfig{}
	for _, comp := range c.Components {
		switch {
		case comp.Name == "":
			errs = append(errs, fmt.Errorf("component with repo %q has no name", comp.Repo))
		case repoByName[comp.Name]:
			errs = append(errs, fmt.Errorf("component %q: name clash with the repository of the same name; component and repository names share one namespace", comp.Name))
		case seen[comp.Name]:
			errs = append(errs, fmt.Errorf("component %q: name clash with another component of the same name", comp.Name))
		}
		seen[comp.Name] = true
		byName[comp.Name] = comp
		if !repoByName[comp.Repo] {
			errs = append(errs, fmt.Errorf("component %q: unknown repository %q; configured repos: %s", comp.Name, comp.Repo, strings.Join(c.repositoryNames(), ", ")))
		}
		if len(comp.Paths) == 0 {
			errs = append(errs, fmt.Errorf("component %q has no paths", comp.Name))
		}
		for _, p := range comp.Paths {
			if !validRelPath(p) {
				errs = append(errs, fmt.Errorf("component %q path %q is outside the repository: use a relative path without ..", comp.Name, p))
			}
		}
	}
	for _, comp := range c.Components {
		for _, d := range comp.DependsOn {
			dep, ok := byName[d]
			switch {
			case !ok:
				errs = append(errs, fmt.Errorf("component %q depends_on unknown component %q; configured components: %s", comp.Name, d, strings.Join(c.componentNames(), ", ")))
			case dep.Repo != comp.Repo:
				errs = append(errs, fmt.Errorf("component %q depends_on %q of repository %q, but is in %q: components depend only on components of their own repository (use repository depends_on across repositories)", comp.Name, d, dep.Repo, comp.Repo))
			}
		}
	}
	const (
		visiting = 1
		done     = 2
	)
	state := map[string]int{}
	var walk func(name string, trail []string) error
	walk = func(name string, trail []string) error {
		trail = append(trail, name)
		switch state[name] {
		case done:
			return nil
		case visiting:
			return fmt.Errorf("component depends_on cycle: %s", strings.Join(trail, " -> "))
		}
		state[name] = visiting
		for _, d := range byName[name].DependsOn {
			if _, ok := byName[d]; !ok {
				continue
			}
			if err := walk(d, trail); err != nil {
				return err
			}
		}
		state[name] = done
		return nil
	}
	for _, comp := range c.Components {
		if err := walk(comp.Name, nil); err != nil {
			errs = append(errs, err)
			break
		}
	}
	return errs
}

// componentPaths returns the paths a set of selected components of one repo
// gets: each component's paths, then its transitive depends_on components'
// paths, then the repo's shared paths, without duplicates. Call only on a
// config that passed ValidateComponents.
func (c *Config) componentPaths(repo string, selected []string) []string {
	var out []string
	have := map[string]bool{}
	add := func(paths []string) {
		for _, p := range paths {
			p = path.Clean(filepath.ToSlash(p))
			if !have[p] {
				have[p] = true
				out = append(out, p)
			}
		}
	}
	visited := map[string]bool{}
	var visit func(string)
	visit = func(name string) {
		if visited[name] {
			return
		}
		visited[name] = true
		comp := c.component(name)
		add(comp.Paths)
		for _, d := range comp.DependsOn {
			visit(d)
		}
	}
	for _, name := range selected {
		visit(name)
	}
	for _, r := range c.Repositories {
		if r.Name == repo {
			add(r.Shared)
		}
	}
	return out
}

// ValidateComponentsOnDisk checks what ValidateComponents cannot: a component
// whose repository sits outside the project root is never copied, and each
// component path must exist at the repository's HEAD. A repository whose
// checkout is missing is skipped (not cloned yet).
func (c *Config) ValidateComponentsOnDisk(projectDir string) []error {
	if c == nil || len(c.Components) == 0 {
		return nil
	}
	repos := map[string]ResolvedRepo{}
	for _, r := range c.ResolveRepositories(projectDir) {
		repos[r.Name] = r
	}
	var errs []error
	for _, comp := range c.Components {
		r, ok := repos[comp.Repo]
		if !ok {
			continue // reported by ValidateComponents
		}
		if r.SubPath != "" && !isNestedRepo(r) {
			errs = append(errs, fmt.Errorf("component %q: repository %q (%s) is outside the project root and is never copied into a container", comp.Name, comp.Repo, r.Path))
			continue
		}
		if r.SubPath != "" && !dirHasGit(r.Path) {
			continue
		}
		if _, err := os.Stat(r.Path); err != nil {
			continue
		}
		for _, p := range comp.Paths {
			if !validRelPath(p) {
				continue
			}
			if !PathExistsAt(r.Path, "HEAD", p) {
				errs = append(errs, fmt.Errorf("component %q path %q does not exist at HEAD of repository %q", comp.Name, p, comp.Repo))
			}
		}
	}
	return errs
}

// ValidateRepositoryCheckouts reports a [[repositories]] entry whose path is a
// plain subdirectory of another git repository: it has no .git of its own, so
// it cannot be seeded as a repository. The fix is a component.
func (c *Config) ValidateRepositoryCheckouts(projectDir string) []error {
	if c == nil {
		return nil
	}
	var errs []error
	for _, r := range c.ResolveRepositories(projectDir) {
		if r.SubPath == "" || r.Name == "" || dirHasGit(r.Path) {
			continue
		}
		if fi, err := os.Stat(r.Path); err != nil || !fi.IsDir() {
			continue
		}
		out, err := exec.Command("git", "-C", r.Path, "rev-parse", "--show-toplevel").Output()
		if err != nil {
			continue
		}
		top := strings.TrimSpace(string(out))
		if resolvedEq(top, r.Path) {
			continue
		}
		errs = append(errs, fmt.Errorf("repository %q: path %s is a plain subdirectory of the git repository at %s, not a repository of its own; declare the repository once and select the subdirectory with [[components]] (name, repo, paths)", r.Name, r.SubPath, top))
	}
	return errs
}

func resolvedEq(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	if err1 != nil || err2 != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return ra == rb
}

func dirHasGit(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

// PathExistsAt reports whether p exists in the tree of rev in the git
// repository at repoDir.
func PathExistsAt(repoDir, rev, p string) bool {
	return exec.Command("git", "-C", repoDir, "cat-file", "-e", rev+":"+p).Run() == nil
}

// MissingPathsAt returns the paths of set for repo that do not exist at commit
// sha in the git repository at repoDir.
func MissingPathsAt(repoDir, sha string, paths []string) []string {
	var missing []string
	for _, p := range paths {
		if !PathExistsAt(repoDir, sha, p) {
			missing = append(missing, p)
		}
	}
	return missing
}

// PathSetFor resolves the path set a task selecting repos gets, to record on
// its attempt. An unreadable config or an invalid selection yields nil: the
// selection is validated before an attempt is created.
func PathSetFor(projectDir string, repos []string) PathSet {
	if len(repos) == 0 {
		return nil
	}
	cfg, err := Load(projectDir)
	if err != nil {
		return nil
	}
	sel, err := cfg.SelectRepositories(projectDir, repos)
	if err != nil {
		return nil
	}
	return sel.PathSet
}

// RepositoryNamesFor maps the names a task selected to the [[repositories]]
// they belong to, in order and without repeats: a component name becomes its
// repository. It is what a run is attributed to, so components never appear as
// repositories of their own. Other names, and all of them when the config
// cannot be read, are returned as they are.
func RepositoryNamesFor(projectDir string, names []string) []string {
	cfg, err := Load(projectDir)
	if err != nil || len(cfg.Components) == 0 {
		return names
	}
	var out []string
	for _, name := range names {
		if comp := cfg.component(name); comp != nil && !slices.Contains(cfg.repositoryNames(), name) {
			name = comp.Repo
		}
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}
