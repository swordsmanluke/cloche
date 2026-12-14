package docker

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/swordsmanluke/cloche/internal/ports"
)

// Push-seeded workspace (git transport 4, CLOCHE-A236).
//
// A container's /workspace is seeded by pushing the run's base commit from the
// host into a repository initialised inside the container, instead of copying a
// host checkout. Only the tip's commit, trees and blobs cross; the container
// holds no older history and none of another run's objects (G8). If the push
// fails, the run fails: there is no fallback to copying the live tree.
//
// Tracked paths hidden by ExcludePaths or CopyOnly cannot be filtered out of a
// push, so a repository that has any is delivered as a filtered pack instead
// (seedFiltered): the real base commit, all of its trees, and only the blobs
// inside the kept cone, indexed into a partial clone with cone-mode sparse
// checkout. HEAD in the container is the host's base commit and the hidden
// paths' blobs never cross. A repository with nothing hidden is pushed whole.

// workspaceDir is where the project lives in the container.
const workspaceDir = "/workspace"

// SeedTransport is how the host reaches a started container to seed it. The
// production implementation is docker exec; tests substitute a local directory
// (a real git repository) or a transport whose push fails.
type SeedTransport interface {
	// Exec runs argv inside the container as user ("" = the image default)
	// and returns its combined output.
	Exec(ctx context.Context, user string, argv ...string) ([]byte, error)
	// ExecStdin is Exec with stdin streamed to the command. The filtered
	// seed pipes a pack into git index-pack with it.
	ExecStdin(ctx context.Context, user string, stdin io.Reader, argv ...string) ([]byte, error)
	// PushURL is the git remote that receives a push into the repository at
	// dir inside the container, as an ext:: URL. %s stands for the git
	// service name (receive-pack), filled in by git.
	PushURL(dir string) string
}

// dockerSeedTransport reaches a container through docker exec stdio: no new
// port, no auth, no change to the cloche-agent binary baked into images.
type dockerSeedTransport struct{ containerID string }

func (t dockerSeedTransport) Exec(ctx context.Context, user string, argv ...string) ([]byte, error) {
	return t.ExecStdin(ctx, user, nil, argv...)
}

func (t dockerSeedTransport) ExecStdin(ctx context.Context, user string, stdin io.Reader, argv ...string) ([]byte, error) {
	args := []string{"exec"}
	if stdin != nil {
		args = append(args, "-i")
	}
	if user != "" {
		args = append(args, "-u", user)
	}
	args = append(args, t.containerID)
	args = append(args, argv...)
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdin = stdin
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.Bytes(), err
}

func (t dockerSeedTransport) PushURL(dir string) string {
	return seedPushURL(fmt.Sprintf("docker exec -i -u agent %s git", t.containerID), dir)
}

// seedPushURL builds the ext:: remote that runs "<gitCmd> [-c ...] %s <dir>" on
// the receiving side. The receiver accepts a push into its checked-out (still
// unborn) branch and the shallow boundary the pushed tip carries.
func seedPushURL(gitCmd, dir string) string {
	return fmt.Sprintf("ext::%s -c safe.directory=* -c receive.denyCurrentBranch=ignore -c receive.shallowUpdate=true %%s %s", gitCmd, dir)
}

// PathFilter reports whether a project-relative slash path (a tracked file) is
// kept out of the container's workspace.
type PathFilter func(rel string) bool

// SeedFilter builds the run's tracked-path filter from the repos the attempt
// left out (ExcludePaths) and the copy-only limit (CopyOnly).
func SeedFilter(cfg ports.ContainerConfig) PathFilter {
	patterns := excludePatterns(cfg.ExcludePaths)
	keep := make([]string, 0, len(cfg.CopyOnly))
	for _, k := range cfg.CopyOnly {
		if k = strings.Trim(path.Clean(filepath.ToSlash(k)), "/"); k != "" && k != "." {
			keep = append(keep, k)
		}
	}
	limited := len(cfg.CopyOnly) > 0
	return func(rel string) bool {
		if excludedFromCopy(patterns, rel) {
			return true
		}
		if outsideSubset(cfg.SubsetScopes, cfg.RepoPaths, rel) {
			return true
		}
		if !limited {
			return false
		}
		for _, k := range keep {
			if rel == k || strings.HasPrefix(rel, k+"/") {
				return false
			}
		}
		return true
	}
}

// outsideSubset reports whether rel lies in a repository narrowed to a path set
// and outside it. The repository owning rel is the one with the longest
// checkout prefix among the scopes and the nested checkouts (repoPaths), so a
// narrowed root does not hide another repository's files. Files at the
// repository's root are never outside: cone-mode checkout always holds them.
func outsideSubset(scopes map[string][]string, repoPaths []string, rel string) bool {
	if len(scopes) == 0 {
		return false
	}
	owner, found := "", false
	for _, p := range append(append([]string(nil), repoPaths...), "") {
		p = strings.Trim(path.Clean(filepath.ToSlash(p)), "/")
		if p == "." {
			p = ""
		}
		if (p == "" || strings.HasPrefix(rel, p+"/")) && (!found || len(p) > len(owner)) {
			owner, found = p, true
		}
	}
	for p := range scopes {
		if p != "" && strings.HasPrefix(rel, p+"/") && len(p) > len(owner) {
			owner = p
		}
	}
	paths, ok := scopes[owner]
	if !ok {
		return false
	}
	inner := rel
	if owner != "" {
		inner = strings.TrimPrefix(rel, owner+"/")
	}
	if !strings.Contains(inner, "/") {
		return false
	}
	for _, p := range paths {
		p = strings.Trim(path.Clean(filepath.ToSlash(p)), "/")
		if inner == p || strings.HasPrefix(inner, p+"/") {
			return false
		}
	}
	return true
}

// SeedWorkspace seeds /workspace in a started container from seed: init as the
// agent user, push the base commit from a throwaway scoped repo (alternates to the live
// object store, a shallow file naming the pushed tip), or, when filter hides
// tracked paths, send a filtered pack of it (seedFiltered), and check it out. Each nested repository
// gets the same in its own directory. Any failure is returned; the caller
// fails the run (CLOCHE-A236).
func SeedWorkspace(ctx context.Context, t SeedTransport, seed ports.PushSeed, filter PathFilter) error {
	if seed.RepoDir == "" || seed.BaseSHA == "" {
		return fmt.Errorf("seeding workspace: no base commit to push (CLOCHE-A236: a run requires a committed base)")
	}
	// docker creates the parents of the .cloche/runs/<run> bind mount as root,
	// and an image's /workspace need not be the agent's: hand just those
	// directories over (not recursively, except the mount's own tree) so git
	// can run as the agent user.
	prep := WorkspacePrepScript
	if out, err := t.Exec(ctx, "root", "sh", "-c", prep); err != nil {
		return seedErr("preparing /workspace", out, err)
	}
	repos := []ports.PushSeedRepo{{RepoDir: seed.RepoDir, BaseSHA: seed.BaseSHA, Branch: seed.Branch}}
	repos = append(repos, seed.Nested...)
	for _, r := range repos {
		if r.RepoDir == "" || r.BaseSHA == "" {
			return fmt.Errorf("seeding workspace: nested repository %q has no base commit to push (CLOCHE-A236)", r.Path)
		}
		if err := seedOneRepo(ctx, t, r, filter); err != nil {
			return err
		}
	}
	// The wrapper no longer sweeps /workspace for this cache at start (it ran
	// before the checkout); drop one the checkout brought in.
	if out, err := t.Exec(ctx, "root", "rm", "-rf", "/workspace/.serena"); err != nil {
		return seedErr("removing .serena", out, err)
	}
	return nil
}

// WorkspacePrepScript hands the directories docker creates as root (and an
// image's own /workspace) to the agent user, without walking the checkout. The
// only recursive part is the run directory's bind mount.
const WorkspacePrepScript = `chown agent:agent /workspace` +
	` && { [ ! -d /workspace/.cloche ] || chown agent:agent /workspace/.cloche; }` +
	` && { [ ! -d /workspace/.cloche/runs ] || chown -R agent:agent /workspace/.cloche/runs; }`

// seedOneRepo seeds one repository: r.Path ("" = the project root) under /workspace.
func seedOneRepo(ctx context.Context, t SeedTransport, r ports.PushSeedRepo, filter PathFilter) error {
	dir := workspaceDir
	prefix := ""
	if p := strings.Trim(path.Clean(r.Path), "/"); p != "" && p != "." {
		dir, prefix = workspaceDir+"/"+p, p+"/"
	}
	branch := r.Branch
	if branch == "" {
		branch = "cloche-base"
	}
	what := "seed push of " + shortSHA(r.BaseSHA)
	if prefix != "" {
		what = "seed push of " + strings.TrimSuffix(prefix, "/") + " at " + shortSHA(r.BaseSHA)
	}

	if out, err := t.Exec(ctx, "agent", "git", "init", "-q", dir); err != nil {
		return seedErr("git init", out, err)
	}
	scoped, err := os.MkdirTemp("", "cloche-seed-")
	if err != nil {
		return fmt.Errorf("seeding workspace: %w", err)
	}
	defer os.RemoveAll(scoped)
	env := hostGitEnv("cloche", "cloche@localhost")
	if err := initScopedRepo(ctx, r.RepoDir, scoped, r.BaseSHA, env); err != nil {
		return fmt.Errorf("seeding workspace: %w", err)
	}
	keep, hidden, err := seedCone(ctx, r.RepoDir, r.BaseSHA, prefix, filter)
	if err != nil {
		return fmt.Errorf("seeding workspace: %w", err)
	}
	if hidden {
		if err := seedFiltered(ctx, t, r, scoped, dir, branch, keep, env); err != nil {
			return fmt.Errorf("seeding workspace: %s into the container failed (CLOCHE-A236; the live tree is never copied instead): %w", what, err)
		}
	} else if err := seedPush(ctx, t, r.BaseSHA, scoped, dir, branch, env); err != nil {
		return fmt.Errorf("seeding workspace: %s into the container failed (CLOCHE-A236; the live tree is never copied instead): %w", what, err)
	}
	// -f: HEAD may already be the pushed branch (unborn until now), in which
	// case a plain checkout would leave the tree empty.
	if out, err := t.Exec(ctx, "agent", "git", "-C", dir, "checkout", "-q", "-f", branch); err != nil {
		return seedErr("git checkout", out, err)
	}
	return nil
}

// seedCone lists the tracked files at baseSHA and asks filter about each (paths
// relative to the project; prefix is the repository's directory in it). hidden
// reports whether any is hidden; keep is then the cone: the directories to
// check out, each wholly kept, as slash paths relative to the repository.
func seedCone(ctx context.Context, repoDir, baseSHA, prefix string, filter PathFilter) (keep []string, hidden bool, err error) {
	if filter == nil {
		return nil, false, nil
	}
	cmd := exec.CommandContext(ctx, "git", "-C", repoDir, "ls-tree", "-r", "-z", "--name-only", baseSHA)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, false, fmt.Errorf("listing tracked files at %s: %s: %w", shortSHA(baseSHA), strings.TrimSpace(stderr.String()), err)
	}
	// Per directory: how many files below are kept and how many hidden.
	type count struct{ kept, hid int }
	dirs := map[string]*count{"": {}}
	for _, p := range strings.Split(string(out), "\x00") {
		if p == "" {
			continue
		}
		h := filter(prefix + p)
		hidden = hidden || h
		for d := path.Dir(p); ; d = path.Dir(d) {
			if d == "." {
				d = ""
			}
			c := dirs[d]
			if c == nil {
				c = &count{}
				dirs[d] = c
			}
			if h {
				c.hid++
			} else {
				c.kept++
			}
			if d == "" {
				break
			}
		}
	}
	if !hidden {
		return nil, false, nil
	}
	// The cone is the set of topmost directories with nothing hidden below and
	// something kept. A directory that mixes both is descended into. Cone mode
	// also checks out the files directly inside the root and inside each cone
	// directory's ancestors (git's rule; the design accepts it).
	for d, c := range dirs {
		if d == "" || c.kept == 0 || c.hid != 0 {
			continue
		}
		covered := false
		for a := path.Dir(d); a != "."; a = path.Dir(a) {
			if ac := dirs[a]; ac != nil && ac.hid == 0 {
				covered = true
				break
			}
		}
		if !covered {
			keep = append(keep, d)
		}
	}
	sort.Strings(keep)
	return keep, true, nil
}

// conePatterns renders the sparse-checkout patterns git's cone mode writes for
// the directories in keep: the root's files, every ancestor's files, and each
// directory with everything below it. As a blob it is the oid of a
// --filter=sparse:oid pack.
func conePatterns(keep []string) string {
	var b strings.Builder
	b.WriteString("/*\n!/*/\n")
	done := map[string]bool{}
	for _, k := range keep {
		parts := strings.Split(k, "/")
		for i := 1; i < len(parts); i++ {
			anc := strings.Join(parts[:i], "/")
			if !done[anc] {
				done[anc] = true
				fmt.Fprintf(&b, "/%s/*\n!/%s/*/\n", anc, anc)
			}
		}
		fmt.Fprintf(&b, "/%s/\n", k)
	}
	return b.String()
}

// sendFilteredPack sends tip, all its trees and the blobs inside the cone keep,
// from the scoped repo (no parents), through the transport's stdin into git
// index-pack of the repository at dir. It returns the oid of the sparse
// patterns the pack was filtered by.
func sendFilteredPack(ctx context.Context, t SeedTransport, tip, scoped, dir string, keep []string, env []string) (string, error) {
	tip = strings.TrimSpace(tip)
	blob, err := gitRunStdin(ctx, scoped, env, conePatterns(keep), "hash-object", "-w", "--stdin")
	if err != nil {
		return "", err
	}
	// The shallow file stops the traversal at the tip, so no parent is sent.
	// Excluding the parents with ^rev would also leave out every object the
	// tip shares with them, and the container has none.
	if err := os.WriteFile(filepath.Join(scoped, "shallow"), []byte(tip+"\n"), 0o644); err != nil {
		return "", fmt.Errorf("writing shallow file: %w", err)
	}
	pack := exec.CommandContext(ctx, "git", "pack-objects", "--revs", "--stdout", "--quiet", "--filter=sparse:oid="+blob)
	pack.Dir, pack.Env = scoped, env
	pack.Stdin = strings.NewReader(tip + "\n")
	var packErr bytes.Buffer
	pack.Stderr = &packErr
	pipe, err := pack.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := pack.Start(); err != nil {
		return "", fmt.Errorf("git pack-objects: %w", err)
	}
	out, indexErr := t.ExecStdin(ctx, "agent", pipe, "git", "-C", dir, "index-pack", "--stdin", "--fix-thin", "--promisor")
	if indexErr != nil {
		io.Copy(io.Discard, pipe) // let pack-objects finish
	}
	if waitErr := pack.Wait(); waitErr != nil {
		return "", fmt.Errorf("git pack-objects: %s: %w", strings.TrimSpace(packErr.String()), waitErr)
	}
	if indexErr != nil {
		return "", seedErr("git index-pack", out, indexErr)
	}
	return blob, nil
}

// seedFiltered delivers the base commit of r as a filtered pack: the commit,
// all its trees and the blobs inside the cone keep, from the scoped repo (no parents) through the transport's stdin into git index-pack. Then, as the
// agent user, the container repository is made a partial clone of the tip with
// a cone sparse checkout of keep.
func seedFiltered(ctx context.Context, t SeedTransport, r ports.PushSeedRepo, scoped, dir, branch string, keep []string, env []string) error {
	tip := r.BaseSHA
	blob, err := sendFilteredPack(ctx, t, tip, scoped, dir, keep, env)
	if err != nil {
		return err
	}

	steps := [][]string{
		{"git", "-C", dir, "update-ref", "refs/heads/" + branch, tip},
		{"git", "-C", dir, "symbolic-ref", "HEAD", "refs/heads/" + branch},
		// Partial clone: the promisor pack marks the blobs outside the cone as
		// expected to be missing. The remote names nothing reachable, so a git
		// command that needs one fails with a missing-object error instead of
		// fetching.
		{"git", "-C", dir, "config", "core.repositoryformatversion", "1"},
		{"git", "-C", dir, "config", "extensions.partialClone", "origin"},
		{"git", "-C", dir, "config", "remote.origin.url", "/nonexistent/cloche-no-promisor"},
		{"git", "-C", dir, "config", "remote.origin.promisor", "true"},
		{"git", "-C", dir, "config", "remote.origin.partialclonefilter", "sparse:oid=" + blob},
		{"sh", "-c", `printf '%s\n' "$1" > "$2"`, "sh", tip, dir + "/.git/shallow"},
		append([]string{"git", "-C", dir, "sparse-checkout", "set", "--cone"}, keep...),
	}
	for _, argv := range steps {
		if out, err := t.Exec(ctx, "agent", argv...); err != nil {
			return seedErr(strings.Join(argv[:min(len(argv), 5)], " "), out, err)
		}
	}
	return nil
}

// gitRunStdin runs git in dir with stdin and returns its trimmed stdout.
func gitRunStdin(ctx context.Context, dir string, env []string, stdin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir, cmd.Env = dir, env
	cmd.Stdin = strings.NewReader(stdin)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %s: %w", args[0], strings.TrimSpace(stderr.String()), err)
	}
	return strings.TrimSpace(string(out)), nil
}

func seedErr(what string, out []byte, err error) error {
	return fmt.Errorf("seeding workspace: %s in the container failed: %s: %w", what, strings.TrimSpace(string(out)), err)
}

func shortSHA(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

// seedPush pushes tip (and nothing older) into the container repository at dir.
func seedPush(ctx context.Context, t SeedTransport, tip, scoped, dir, branch string, env []string) error {
	// The shallow file makes the push send the tip only: no parents, so no
	// history reaches the container. A full-history workflow deepens in place
	// later (see DeepenWorkspace).
	if err := os.WriteFile(filepath.Join(scoped, "shallow"), []byte(tip+"\n"), 0o644); err != nil {
		return fmt.Errorf("writing shallow file: %w", err)
	}
	_, err := gitOutput(ctx, scoped, env,
		"-c", "protocol.ext.allow=always",
		"push", "--quiet", t.PushURL(dir), tip+":refs/heads/"+branch)
	return err
}
