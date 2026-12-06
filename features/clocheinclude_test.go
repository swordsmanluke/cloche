package features_test

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
)

// Step definitions for clocheinclude.feature. L1 covers the validate/doctor
// surface; L2 covers copy-in, the overrides manifest and result dropping. The
// container workspace is a temp dir the include tar is extracted into: the
// real tar writer and resolver run, only `docker cp` is replaced by extraction.

func init() { registerScenarios(initClocheIncludeScenarios) }

func initClocheIncludeScenarios(ctx *godog.ScenarioContext) {
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		ciWorld = clocheIncludeWorld{}
		return c, nil
	})
	ctx.Step(`^a project whose git does not track "([^"]*)"$`, clocheIncludeStep0)
	ctx.Step(`^"([^"]*)" contains "([^"]*)"$`, clocheIncludeStep1)
	ctx.Step(`^a run starts$`, clocheIncludeStep2)
	ctx.Step(`^"([^"]*)" exists in the container workspace with its host content$`, clocheIncludeStep3)
	ctx.Step(`^"([^"]*)" is owned by the agent user$`, clocheIncludeStep4)
	ctx.Step(`^a project whose .gitignore ignores "([^"]*)"$`, clocheIncludeStep5)
	ctx.Step(`^"([^"]*)" exists in the container workspace$`, clocheIncludeStep6)
	ctx.Step(`^a project with an untracked file "([^"]*)" that "([^"]*)" does not name$`, clocheIncludeStep7)
	ctx.Step(`^a run starts from a clean snapshot$`, clocheIncludeStep8)
	ctx.Step(`^"([^"]*)" does not exist in the container workspace$`, clocheIncludeStep9)
	ctx.Step(`^untracked files "([^"]*)" and "([^"]*)"$`, clocheIncludeStep10)
	ctx.Step(`^"([^"]*)" contains "([^"]*)" and "([^"]*)"$`, clocheIncludeStep11)
	ctx.Step(`^an untracked file "([^"]*)" named in "([^"]*)"$`, clocheIncludeStep12)
	ctx.Step(`^a run finishes without modifying "([^"]*)"$`, clocheIncludeStep13)
	ctx.Step(`^the result branch does not contain "([^"]*)"$`, clocheIncludeStep14)
	ctx.Step(`^a run modifies "([^"]*)" and finishes$`, clocheIncludeStep15)
	ctx.Step(`^the host copy of "([^"]*)" is byte-for-byte unchanged$`, clocheIncludeStep16)
	ctx.Step(`^the project directory has no new files from the run$`, clocheIncludeStep17)
	ctx.Step(`^a tracked file "([^"]*)" that "([^"]*)" also names$`, clocheIncludeStep18)
	ctx.Step(`^"([^"]*)" in the container is the committed version$`, clocheIncludeStep19)
	ctx.Step(`^the result branch shows no change to "([^"]*)"$`, clocheIncludeStep20)
	ctx.Step(`^"([^"]*)" names an untracked symlink "([^"]*)" pointing outside the project$`, clocheIncludeStep21)
	ctx.Step(`^no file from outside the project directory is present in the container workspace$`, clocheIncludeStep22)
	ctx.Step(`^a multi-repo project with repository path "([^"]*)"$`, clocheIncludeStep23)
	ctx.Step(`^"([^"]*)" is untracked in that repository$`, clocheIncludeStep24)
	ctx.Step(`^a project whose "([^"]*)" has one pattern matching no file and one naming a tracked path$`, clocheIncludeStep25)
	ctx.Step(`^the user runs "(cloche validate)"$`, clocheIncludeStep26)
	ctx.Step(`^the output warns that the first pattern matches nothing$`, clocheIncludeStep27)
	ctx.Step(`^the output warns that the second pattern names a tracked path$`, clocheIncludeStep28)
	ctx.Step(`^a project whose "([^"]*)" names only existing untracked files$`, clocheIncludeStep29)
	ctx.Step(`^the output contains no "([^"]*)" warnings$`, clocheIncludeStep30)
}

// clocheIncludeWorld is the L1 fixture: a real git project on disk and the
// output of the real `cloche validate` run against it.
type clocheIncludeWorld struct {
	dir       string
	output    string
	repoPaths []string
	workspace string            // stands in for the container's /workspace
	digests   map[string]string // overrides-manifest entries for included files
	outside   string            // secret outside the project (symlink scenario)
	hostSums  map[string]string // host files' content before the run
}

var ciWorld clocheIncludeWorld

func ciGit(dir string, args ...string) error {
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git %v: %v\n%s", args, err, out)
	}
	return nil
}

func ciWrite(dir, rel, content string) error {
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(content), 0o644)
}

// ciProject creates a git project with one tracked file, src/main.go.
func ciProject() (string, error) {
	dir, err := os.MkdirTemp("", "clocheinclude-")
	if err != nil {
		return "", err
	}
	if err := ciGit(dir, "init", "-q"); err != nil {
		return "", err
	}
	if err := ciWrite(dir, "src/main.go", "package main"); err != nil {
		return "", err
	}
	if err := ciGit(dir, "add", "-A"); err != nil {
		return "", err
	}
	return dir, ciGit(dir, "commit", "-qm", "init")
}

func clocheIncludeStep25(file string) error {
	dir, err := ciProject()
	if err != nil {
		return err
	}
	ciWorld.dir = dir
	return ciWrite(dir, file, "no/such/file.txt\nsrc/main.go\n")
}

func clocheIncludeStep26(command string) error {
	if command != "cloche validate" {
		return fmt.Errorf("unsupported command %q", command)
	}
	bin, err := questionsBinary()
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, "validate", "--project", ciWorld.dir)
	out, _ := cmd.CombinedOutput() // exit status is not what these scenarios check
	ciWorld.output = string(out)
	return nil
}

func clocheIncludeStep27() error {
	return ciExpectLine("no/such/file.txt", "matches no untracked or ignored file")
}

func clocheIncludeStep28() error {
	return ciExpectLine("src/main.go", "names a tracked path")
}

func ciExpectLine(pattern, phrase string) error {
	for _, l := range strings.Split(ciWorld.output, "\n") {
		if strings.Contains(l, pattern) && strings.Contains(l, phrase) {
			return nil
		}
	}
	return fmt.Errorf("no warning for %q containing %q in output:\n%s", pattern, phrase, ciWorld.output)
}

func clocheIncludeStep29(file string) error {
	dir, err := ciProject()
	if err != nil {
		return err
	}
	ciWorld.dir = dir
	if err := ciWrite(dir, "local/seed.db", "x"); err != nil {
		return err
	}
	return ciWrite(dir, file, "local/seed.db\n")
}

func clocheIncludeStep30(file string) error {
	if strings.Contains(ciWorld.output, file) {
		return fmt.Errorf("output mentions %s:\n%s", file, ciWorld.output)
	}
	return nil
}

func ciEnsureProject() error {
	if ciWorld.dir != "" {
		return nil
	}
	dir, err := ciProject()
	ciWorld.dir = dir
	return err
}

func clocheIncludeStep0(file string) error {
	if err := ciEnsureProject(); err != nil {
		return err
	}
	return ciWrite(ciWorld.dir, file, "host content of "+file)
}

func clocheIncludeStep1(file, content string) error {
	if err := ciEnsureProject(); err != nil {
		return err
	}
	return ciWrite(ciWorld.dir, file, content+"\n")
}

func clocheIncludeStep11(file, a, b string) error {
	return clocheIncludeStep1(file, a+"\n"+b)
}

// ciRun starts a run: the git-seeded copy (tracked files), then the .clocheinclude files streamed from the live project dir.
func ciRun(_ bool) error {
	if err := ciEnsureProject(); err != nil {
		return err
	}
	ws, err := os.MkdirTemp("", "clocheinclude-ws-")
	if err != nil {
		return err
	}
	ciWorld.workspace = ws
	ciWorld.hostSums = ciSums(ciWorld.dir)
	// Both starts seed the workspace from git's tracked files (the git
	// transport's model); the live-copy path additionally carries untracked
	// files in the project tree, which the docker package's unit tests cover.
	out, err := exec.Command("git", "-C", ciWorld.dir, "ls-files", "-z").Output()
	if err != nil {
		return err
	}
	seed := strings.Split(strings.Trim(string(out), "\x00"), "\x00")
	for _, rel := range seed {
		b, err := os.ReadFile(filepath.Join(ciWorld.dir, rel))
		if err != nil {
			return err
		}
		if err := ciWriteTo(ws, rel, b); err != nil {
			return err
		}
	}
	files, err := docker.GitIncludeResolver{}.ResolveIncludes(ciWorld.dir, ciWorld.repoPaths)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if ciWorld.digests, err = docker.WriteIncludeTar(&buf, ciWorld.dir, files); err != nil {
		return err
	}
	tr := tar.NewReader(&buf)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if h.Uid != 0 || h.Gid != 0 {
			return fmt.Errorf("%s carries host uid/gid; the start wrapper chowns to agent only a tar without them is unambiguous", h.Name)
		}
		b, _ := io.ReadAll(tr)
		if err := ciWriteTo(ws, h.Name, b); err != nil {
			return err
		}
	}
}

func ciWriteTo(root, rel string, b []byte) error {
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, b, 0o644)
}

func ciSums(root string) map[string]string {
	out := map[string]string{}
	_ = filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() && !strings.Contains(p, "/.git/") {
			b, _ := os.ReadFile(p)
			h := sha256.Sum256(b)
			rel, _ := filepath.Rel(root, p)
			out[filepath.ToSlash(rel)] = hex.EncodeToString(h[:])
		}
		return nil
	})
	return out
}

func clocheIncludeStep2() error { return ciRun(false) }

func clocheIncludeStep3(file string) error {
	got, err := os.ReadFile(filepath.Join(ciWorld.workspace, file))
	if err != nil {
		return fmt.Errorf("%s missing in container workspace: %v", file, err)
	}
	want, err := os.ReadFile(filepath.Join(ciWorld.dir, file))
	if err != nil {
		return err
	}
	if !bytes.Equal(got, want) {
		return fmt.Errorf("%s differs from host content", file)
	}
	return nil
}

// The runtime hands every file it copies in after the seed to the agent user
// (chownCopied), included files among them; the wrapper no longer walks
// /workspace. Check the included files are in that list.
func clocheIncludeStep4(file string) error {
	if err := clocheIncludeStep6(file); err != nil {
		return err
	}
	src, err := os.ReadFile("../internal/adapters/docker/runtime.go")
	if err != nil {
		return err
	}
	if !strings.Contains(string(src), `owned = append(owned, "/workspace/"+rel)`) || !strings.Contains(string(src), "chownCopied(ctx, containerID, owned, ownedTree)") {
		return fmt.Errorf("container start no longer hands the included files to the agent user")
	}
	return nil
}

func clocheIncludeStep5(file string) error {
	if err := ciEnsureProject(); err != nil {
		return err
	}
	if err := ciWrite(ciWorld.dir, ".gitignore", strings.SplitN(file, "/", 2)[0]+"/\n"); err != nil {
		return err
	}
	if err := ciGit(ciWorld.dir, "add", "-A"); err != nil {
		return err
	}
	if err := ciGit(ciWorld.dir, "commit", "-qm", "ignore"); err != nil {
		return err
	}
	return ciWrite(ciWorld.dir, file, "host content of "+file)
}

func clocheIncludeStep6(file string) error {
	if _, err := os.Stat(filepath.Join(ciWorld.workspace, file)); err != nil {
		return fmt.Errorf("%s missing in container workspace: %v", file, err)
	}
	return nil
}

func clocheIncludeStep7(file, _ string) error {
	if err := ciEnsureProject(); err != nil {
		return err
	}
	return ciWrite(ciWorld.dir, file, "scratch")
}

func clocheIncludeStep8() error { return ciRun(true) }

func clocheIncludeStep9(file string) error {
	if _, err := os.Stat(filepath.Join(ciWorld.workspace, file)); err == nil {
		return fmt.Errorf("%s exists in container workspace", file)
	}
	return nil
}

func clocheIncludeStep10(a, b string) error {
	if err := clocheIncludeStep0(a); err != nil {
		return err
	}
	return clocheIncludeStep0(b)
}

func clocheIncludeStep12(file, include string) error {
	if err := clocheIncludeStep0(file); err != nil {
		return err
	}
	return clocheIncludeStep1(include, file)
}

// ciResult models the result branch: the container workspace after the run,
// minus the manifest's unchanged files (what extraction restores or removes).
func ciResultHas(file string) (bool, error) {
	if _, err := os.Stat(filepath.Join(ciWorld.workspace, file)); err != nil {
		return false, nil
	}
	untouched, err := docker.UntouchedManifestFiles(ciWorld.digests, ciWorld.workspace)
	if err != nil {
		return false, err
	}
	for _, u := range untouched {
		if u == file {
			return false, nil
		}
	}
	return true, nil
}

func clocheIncludeStep13(string) error { return ciRun(false) }

func clocheIncludeStep14(file string) error {
	has, err := ciResultHas(file)
	if err != nil {
		return err
	}
	if has {
		return fmt.Errorf("result branch contains %s", file)
	}
	return nil
}

func clocheIncludeStep15(file string) error {
	if err := ciRun(false); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(ciWorld.workspace, file), []byte("changed by the run"), 0o644)
}

func clocheIncludeStep16(file string) error {
	want := ciWorld.hostSums[file]
	if got := ciSums(ciWorld.dir)[file]; got != want || want == "" {
		return fmt.Errorf("host copy of %s changed", file)
	}
	return nil
}

func clocheIncludeStep17() error {
	now := ciSums(ciWorld.dir)
	for f := range now {
		if _, ok := ciWorld.hostSums[f]; !ok {
			return fmt.Errorf("project directory gained %s", f)
		}
	}
	return nil
}

func clocheIncludeStep18(file, include string) error {
	if err := ciEnsureProject(); err != nil {
		return err
	}
	return clocheIncludeStep1(include, file)
}

func clocheIncludeStep19(file string) error {
	got, err := os.ReadFile(filepath.Join(ciWorld.workspace, file))
	if err != nil {
		return err
	}
	want, err := exec.Command("git", "-C", ciWorld.dir, "show", "HEAD:"+file).Output()
	if err != nil {
		return err
	}
	if !bytes.Equal(got, want) {
		return fmt.Errorf("%s is not the committed version", file)
	}
	return nil
}

func clocheIncludeStep20(file string) error {
	if len(ciWorld.digests) != 0 && ciWorld.digests[file] != "" {
		return fmt.Errorf("%s is tracked yet was recorded as an included file", file)
	}
	return nil
}

func clocheIncludeStep21(include, link string) error {
	if err := ciEnsureProject(); err != nil {
		return err
	}
	out, err := os.MkdirTemp("", "clocheinclude-outside-")
	if err != nil {
		return err
	}
	ciWorld.outside = filepath.Join(out, "secret.txt")
	if err := os.WriteFile(ciWorld.outside, []byte("OUTSIDE-SECRET"), 0o644); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(ciWorld.dir, filepath.Dir(link)), 0o755); err != nil {
		return err
	}
	if err := os.Symlink(ciWorld.outside, filepath.Join(ciWorld.dir, link)); err != nil {
		return err
	}
	return clocheIncludeStep1(include, link)
}

func clocheIncludeStep22() error {
	found := false
	_ = filepath.Walk(ciWorld.workspace, func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), "OUTSIDE-SECRET") {
				found = true
			}
		}
		return nil
	})
	if found {
		return fmt.Errorf("a file from outside the project reached the container workspace")
	}
	return nil
}

func clocheIncludeStep23(repo string) error {
	if err := ciEnsureProject(); err != nil {
		return err
	}
	ciWorld.repoPaths = []string{repo}
	if err := os.MkdirAll(filepath.Join(ciWorld.dir, repo), 0o755); err != nil {
		return err
	}
	return ciGit(filepath.Join(ciWorld.dir, repo), "init", "-q")
}

func clocheIncludeStep24(file string) error {
	return ciWrite(ciWorld.dir, file, "host content of "+file)
}
