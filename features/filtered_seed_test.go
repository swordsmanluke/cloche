package features_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// Step definitions for filtered_seed.feature. Every step is pending until the
// layer named in its comment implements it (L1: seed delivery + doctor + docs;
// L2: filtered deepen, extraction against the real base, seed-commit removal).

func init() { registerScenarios(initFilteredSeedScenarios) }

// filteredSeedWorld is one scenario's host repository and container workspace.
// The wrapper root tracks README.md, app/ (the selected nested repo's path) and
// secrets/ (hidden); the container is a local directory standing in for
// /workspace, seeded by the production docker.SeedWorkspace.
type filteredSeedWorld struct {
	tmp, repo, ws string
	base          string
	filter        docker.PathFilter
	hidden        string
	probeOut      string
	probeErr      error
	full          bool
	branch        string
	matches       string
}

func (w *filteredSeedWorld) git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (w *filteredSeedWorld) mustGit(dir string, args ...string) (string, error) {
	out, err := w.git(dir, args...)
	if err != nil {
		return "", fmt.Errorf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out, nil
}

func (w *filteredSeedWorld) newRepo(files map[string]string) error {
	var err error
	if w.tmp, err = os.MkdirTemp("", "filtered-seed-"); err != nil {
		return err
	}
	w.repo, w.ws = filepath.Join(w.tmp, "host"), filepath.Join(w.tmp, "workspace")
	for _, d := range []string{w.repo, w.ws} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	if _, err := w.mustGit(w.repo, "init", "-q", "-b", "main"); err != nil {
		return err
	}
	for rel, content := range files {
		full := filepath.Join(w.repo, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			return err
		}
	}
	if _, err := w.mustGit(w.repo, "add", "-A"); err != nil {
		return err
	}
	if _, err := w.mustGit(w.repo, "commit", "-q", "-m", "one"); err != nil {
		return err
	}
	// A second commit so the base has a parent that must not be sent.
	if err := os.WriteFile(filepath.Join(w.repo, "README.md"), []byte("two\n"), 0o644); err != nil {
		return err
	}
	if _, err := w.mustGit(w.repo, "commit", "-q", "-am", "two"); err != nil {
		return err
	}
	w.base, err = w.mustGit(w.repo, "rev-parse", "HEAD")
	return err
}

func (w *filteredSeedWorld) seed() error {
	seed := ports.PushSeed{RepoDir: w.repo, BaseSHA: w.base, Branch: "main", Hidden: w.filter}
	tr := runBaseTransport{localSeedTransport{w.ws}}
	if err := docker.SeedWorkspace(context.Background(), tr, seed, w.filter); err != nil {
		return err
	}
	if w.full {
		return docker.DeepenWorkspace(context.Background(), tr, seed)
	}
	return nil
}

func (w *filteredSeedWorld) cleanup() { os.RemoveAll(w.tmp) }

func initFilteredSeedScenarios(ctx *godog.ScenarioContext) {
	w := &filteredSeedWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		w.cleanup()
		return c, nil
	})
	ctx.Step(`^a wrapper repository with a selected nested repo "([^"]*)" and a hidden tracked directory "([^"]*)"$`, w.wrapper)
	ctx.Step(`^a run is seeded into a container$`, w.seeded)
	ctx.Step(`^HEAD of the container workspace is the host's base commit$`, w.headIsBase)
	ctx.Step(`^the container working tree holds only the kept paths$`, w.onlyKept)
	ctx.Step(`^git status in the container workspace is clean$`, w.statusClean)
	ctx.Step(`^git ls-files in the container lists the hidden paths$`, w.listsHidden)
	ctx.Step(`^the blobs of the hidden paths are absent from the container's object store$`, w.blobsAbsent)
	ctx.Step(`^a repository whose filter hides no tracked paths$`, w.plainRepo)
	ctx.Step(`^the container holds the full working tree at the host's base commit$`, w.fullTree)
	ctx.Step(`^no sparse checkout or partial clone is configured in the container$`, w.noPartial)
	ctx.Step(`^a run seeded into a container$`, w.seeded)
	ctx.Step(`^the agent commits a change inside "([^"]*)"$`, w.commitsInApp)
	ctx.Step(`^the new commit's parent is the host's base commit$`, w.parentIsBase)
	ctx.Step(`^the new commit still contains the hidden paths unchanged$`, w.hiddenUnchanged)
	ctx.Step(`^the run sets git_history to "([^"]*)"$`, w.gitHistory)
	ctx.Step(`^the container has the parents' history$`, w.hasParents)
	ctx.Step(`^the blobs of the hidden paths in every commit are absent from the container's object store$`, w.everyBlobAbsent)
	ctx.Step(`^the agent changes a file in "([^"]*)" and the result is extracted to the host$`, w.agentChangesAndExtracts)
	ctx.Step(`^the host sees the change in "([^"]*)"$`, w.hostSeesChange)
	ctx.Step(`^no path outside the kept paths is recorded as changed or deleted$`, w.nothingOutsideChanged)
	ctx.Step(`^the agent leaves an uncommitted change in "([^"]*)" and the result is extracted to the host$`, w.agentLeavesUncommitted)
	ctx.Step(`^an agent image whose git lacks cone sparse checkout or sparse:oid filter support$`, w.oldGitImage)
	ctx.Step(`^the user runs cloche doctor$`, w.runsDoctor)
	ctx.Step(`^the doctor output reports the image's git as unsupported$`, w.reportsUnsupported)
	ctx.Step(`^the tracked source files of the repository$`, w.trackedSources)
	ctx.Step(`^they are searched for "([^"]*)"$`, w.searchedFor)
	ctx.Step(`^there are no matches$`, w.noMatches)
}

// ─── L1 steps ────────────────────────────────────────────────────────────

func (w *filteredSeedWorld) wrapper(app, secrets string) error {
	w.hidden = secrets
	if err := w.newRepo(map[string]string{
		"README.md":              "one\n",
		app + "/main.go":         "package main\n",
		secrets + "/key.pem":     "PRIVATE v1\n",
		secrets + "/more/key.pe": "PRIVATE nested\n",
	}); err != nil {
		return err
	}
	w.filter = docker.SeedFilter(ports.ContainerConfig{ProjectDir: w.repo, ExcludePaths: []string{secrets}})
	return nil
}

func (w *filteredSeedWorld) seeded() error {
	if w.repo == "" { // "a run is seeded" without a Given: nothing to seed
		return errors.New("no repository was set up")
	}
	return w.seed()
}

func (w *filteredSeedWorld) headIsBase() error {
	head, err := w.mustGit(w.ws, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if head != w.base {
		return fmt.Errorf("HEAD is %s, the host's base is %s", head, w.base)
	}
	return nil
}

func (w *filteredSeedWorld) onlyKept() error {
	var got []string
	err := filepath.WalkDir(w.ws, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(w.ws, p)
			got = append(got, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return err
	}
	sort.Strings(got)
	if want := "README.md app/main.go"; strings.Join(got, " ") != want {
		return fmt.Errorf("working tree holds %v, want %s", got, want)
	}
	return nil
}

func (w *filteredSeedWorld) statusClean() error {
	out, err := w.mustGit(w.ws, "status", "--porcelain")
	if err != nil {
		return err
	}
	if out != "" {
		return fmt.Errorf("git status is not clean:\n%s", out)
	}
	return nil
}

func (w *filteredSeedWorld) listsHidden() error {
	out, err := w.mustGit(w.ws, "ls-files")
	if err != nil {
		return err
	}
	for _, p := range []string{w.hidden + "/key.pem", w.hidden + "/more/key.pe"} {
		if !strings.Contains("\n"+out+"\n", "\n"+p+"\n") {
			return fmt.Errorf("git ls-files does not list %s:\n%s", p, out)
		}
	}
	return nil
}

func (w *filteredSeedWorld) blobsAbsent() error {
	for _, p := range []string{w.hidden + "/key.pem", w.hidden + "/more/key.pe"} {
		blob, err := w.mustGit(w.repo, "rev-parse", w.base+":"+p)
		if err != nil {
			return err
		}
		if out, err := w.git(w.ws, "cat-file", "-e", blob); err == nil {
			return fmt.Errorf("blob of %s (%s) is in the container's object store %s", p, blob, out)
		}
	}
	return nil
}

func (w *filteredSeedWorld) plainRepo() error {
	if err := w.newRepo(map[string]string{"README.md": "one\n", "app/main.go": "package main\n"}); err != nil {
		return err
	}
	w.filter = docker.SeedFilter(ports.ContainerConfig{ProjectDir: w.repo, ExcludePaths: []string{"nowhere"}})
	return nil
}

func (w *filteredSeedWorld) fullTree() error {
	if err := w.headIsBase(); err != nil {
		return err
	}
	for _, f := range []string{"README.md", "app/main.go"} {
		if _, err := os.Stat(filepath.Join(w.ws, f)); err != nil {
			return err
		}
	}
	return w.statusClean()
}

func (w *filteredSeedWorld) noPartial() error {
	for _, key := range []string{"extensions.partialClone", "core.sparseCheckout"} {
		if out, err := w.git(w.ws, "config", "--get", key); err == nil {
			return fmt.Errorf("%s is set to %q", key, out)
		}
	}
	if _, err := os.Stat(filepath.Join(w.ws, ".git", "objects", "pack")); err == nil {
		matches, _ := filepath.Glob(filepath.Join(w.ws, ".git", "objects", "pack", "*.promisor"))
		if len(matches) > 0 {
			return fmt.Errorf("promisor packs: %v", matches)
		}
	}
	return nil
}

func (w *filteredSeedWorld) commitsInApp(app string) error {
	if err := os.WriteFile(filepath.Join(w.ws, app, "main.go"), []byte("package main // edited\n"), 0o644); err != nil {
		return err
	}
	_, err := w.mustGit(w.ws, "commit", "-q", "-am", "edit app")
	return err
}

func (w *filteredSeedWorld) parentIsBase() error {
	parent, err := w.mustGit(w.ws, "rev-parse", "HEAD~1")
	if err != nil {
		return err
	}
	if parent != w.base {
		return fmt.Errorf("the new commit's parent is %s, the host's base is %s", parent, w.base)
	}
	return nil
}

func (w *filteredSeedWorld) hiddenUnchanged() error {
	want, err := w.mustGit(w.repo, "rev-parse", w.base+":"+w.hidden)
	if err != nil {
		return err
	}
	got, err := w.mustGit(w.ws, "rev-parse", "HEAD:"+w.hidden)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("tree %s is %s in the new commit, %s in the base", w.hidden, got, want)
	}
	return nil
}

// oldGitImage stands in for an image whose git predates cone sparse checkout:
// a git on PATH that rejects the sparse-checkout command, as 2.2x does.
func (w *filteredSeedWorld) oldGitImage() error {
	var err error
	if w.tmp, err = os.MkdirTemp("", "filtered-seed-"); err != nil {
		return err
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		return err
	}
	bin := filepath.Join(w.tmp, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return err
	}
	script := fmt.Sprintf("#!/bin/sh\ncase \"$1\" in sparse-checkout) echo \"git: 'sparse-checkout' is not a git command.\" >&2; exit 1;; esac\nexec %s \"$@\"\n", realGit)
	return os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755)
}

// runsDoctor runs doctor's image-git probe, the script `cloche doctor` runs in
// the project image, with the stand-in git first on PATH.
func (w *filteredSeedWorld) runsDoctor() error {
	cmd := exec.Command("sh", "-c", docker.ImageGitProbeScript)
	cmd.Env = append(os.Environ(), "PATH="+filepath.Join(w.tmp, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	w.probeOut, w.probeErr = string(out), err
	return nil
}

func (w *filteredSeedWorld) reportsUnsupported() error {
	missing := docker.ImageGitMissing(w.probeOut, w.probeErr)
	if len(missing) == 0 || !strings.Contains(strings.Join(missing, ","), "cone-mode sparse checkout") {
		return fmt.Errorf("the probe did not flag the old git (missing %v):\n%s", missing, w.probeOut)
	}
	return nil
}

// ─── L2 steps ────────────────────────────────────────────────────────────

func (w *filteredSeedWorld) gitHistory(v string) error {
	w.full = v == "full"
	return nil
}

func (w *filteredSeedWorld) hasParents() error {
	n, err := w.mustGit(w.ws, "rev-list", "--count", "HEAD")
	if err != nil {
		return err
	}
	if n != "2" {
		return fmt.Errorf("the container has %s commits, want 2", n)
	}
	return nil
}

func (w *filteredSeedWorld) everyBlobAbsent() error {
	commits, err := w.mustGit(w.repo, "rev-list", "--all")
	if err != nil {
		return err
	}
	for _, c := range strings.Fields(commits) {
		blobs, err := w.mustGit(w.repo, "ls-tree", "-r", c, "--", w.hidden)
		if err != nil {
			return err
		}
		for _, l := range strings.Split(blobs, "\n") {
			f := strings.Fields(l)
			if len(f) < 3 {
				continue
			}
			if _, err := w.git(w.ws, "cat-file", "-e", f[2]); err == nil {
				return fmt.Errorf("blob %s of %s in commit %s is in the container", f[2], l, c)
			}
		}
	}
	return nil
}

func (w *filteredSeedWorld) extract() error {
	ctx := context.Background()
	w.branch = "cloche/run1"
	opts := docker.ExtractOptions{
		ContainerID: "c1", RepoDir: w.repo, Branch: w.branch, BaseSHA: w.base,
		RunID: "run1", ScopedDir: filepath.Join(w.tmp, "scoped"), Result: "success",
	}
	if _, err := docker.PrepareExtractBranch(ctx, docker.PrepareOptions{ProjectDir: w.repo, BaseSHA: w.base, Branch: w.branch}); err != nil {
		return err
	}
	_, err := docker.ExtractFromLocalWorkspace(ctx, opts, w.ws)
	return err
}

func (w *filteredSeedWorld) agentChangesAndExtracts(app string) error {
	if err := os.WriteFile(filepath.Join(w.ws, app, "main.go"), []byte("package main // edited\n"), 0o644); err != nil {
		return err
	}
	if _, err := w.mustGit(w.ws, "commit", "-q", "-am", "edit app"); err != nil {
		return err
	}
	return w.extract()
}

func (w *filteredSeedWorld) agentLeavesUncommitted(app string) error {
	if err := os.WriteFile(filepath.Join(w.ws, app, "main.go"), []byte("package main // edited\n"), 0o644); err != nil {
		return err
	}
	return w.extract()
}

func (w *filteredSeedWorld) hostSeesChange(app string) error {
	got, err := w.mustGit(w.repo, "show", w.branch+":"+app+"/main.go")
	if err != nil {
		return err
	}
	if !strings.Contains(got, "edited") {
		return fmt.Errorf("%s/main.go on the result branch is %q", app, got)
	}
	return nil
}

func (w *filteredSeedWorld) nothingOutsideChanged() error {
	out, err := w.mustGit(w.repo, "diff", "--name-status", w.base, w.branch)
	if err != nil {
		return err
	}
	for _, l := range strings.Split(out, "\n") {
		if l != "" && !strings.Contains(l, "\tapp/") {
			return fmt.Errorf("a path outside the kept paths changed: %q", l)
		}
	}
	return nil
}

// trackedSearchScope, when set by a Given step, replaces the default pathspec
// of the shared "they are searched for" step. Reset it after the scenario.
var trackedSearchScope []string

func (w *filteredSeedWorld) trackedSources() error { return nil }

func (w *filteredSeedWorld) searchedFor(needle string) error {
	scope := []string{":/", ":(top,exclude)features"}
	if len(trackedSearchScope) > 0 {
		scope = trackedSearchScope // a Given narrowed the search to specific tracked files
	}
	cmd := exec.Command("git", append([]string{"grep", "-l", "-e", needle, "--"}, scope...)...)
	out, _ := cmd.Output() // exit 1 = no match
	w.matches = strings.TrimSpace(string(out))
	return nil
}

func (w *filteredSeedWorld) noMatches() error {
	if w.matches != "" {
		return fmt.Errorf("matches:\n%s", w.matches)
	}
	return nil
}
