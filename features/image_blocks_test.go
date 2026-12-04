package features_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/adapters/docker/fakedocker"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/dsl"
	"github.com/swordsmanluke/cloche/internal/host"
	"github.com/swordsmanluke/cloche/internal/images"
)

// Step definitions for features/image_blocks.feature (bead wrapped_cloche-2yr).
//
// L1 (wrapped_cloche-2yr.1) steps run the real `cloche validate` binary against
// a temp project. L2 (wrapped_cloche-2yr.2) steps cover per-image builds, tags
// and container-image resolution, plus the validate warning backed by a real
// lookup of local Cloche-built tags, against the fakedocker command.

func init() { registerScenarios(initImageBlocksScenarios) }

func initImageBlocksScenarios(ctx *godog.ScenarioContext) {
	imgHooks(ctx)

	// ── L1: project setup, parsing and validate ──────────────────────────
	ctx.Step(`^an image project whose project\.cloche declares:$`, imgProjectDeclares)
	ctx.Step(`^the image project file "([^"]*)" declares:$`, imgProjectFileDeclares)
	ctx.Step(`^an image project with only a \.cloche/Dockerfile and no image blocks$`, imgDefaultOnlyProject)
	ctx.Step(`^the image user runs "cloche validate"$`, imgRunValidate)
	ctx.Step(`^the image validation succeeds$`, imgValidationSucceeds)
	ctx.Step(`^the project declares images "([^"]*)"$`, imgProjectDeclaresImages)
	ctx.Step(`^the image validate output says nothing about image blocks$`, imgValidateSilentAboutImages)
	ctx.Step(`^the image validation fails with an error naming "([^"]*)" and image "([^"]*)"$`, imgValidationFailsNaming)
	ctx.Step(`^the image error says "([^"]*)" is reserved for \.cloche/Dockerfile$`, imgErrorReserved)
	ctx.Step(`^the image error mentions "([^"]*)"$`, imgErrorMentions)
	ctx.Step(`^the image validate output notes that prewarm has no effect yet$`, imgPrewarmNoted)

	// ── L2: builds, tags, resolution, real local-tag lookup ──────────────
	ctx.Step(`^an image project with Docker available and images "([^"]*)" and "([^"]*)" declared$`, imgDockerProjectWithImages)
	ctx.Step(`^an image project with Docker available and only a \.cloche/Dockerfile$`, imgDockerDefaultOnlyProject)
	ctx.Step(`^an image workflow "([^"]*)" using container image "([^"]*)"$`, imgWorkflowUsingImage)
	ctx.Step(`^the image user runs workflows "([^"]*)" and "([^"]*)"$`, imgRunWorkflows)
	ctx.Step(`^the image user runs workflows "([^"]*)" and "([^"]*)" again$`, imgRunWorkflowsAgain)
	ctx.Step(`^image "([^"]*)" is built and tagged "([^"]*)"$`, imgBuiltAndTagged)
	ctx.Step(`^neither image is rebuilt$`, imgNeitherRebuilt)
	ctx.Step(`^both declared images have already been built$`, imgBothAlreadyBuilt)
	ctx.Step(`^the image user changes build arg "([^"]*)" of image "([^"]*)" to "([^"]*)"$`, imgChangeBuildArg)
	ctx.Step(`^the image user runs workflows that use images "([^"]*)" and "([^"]*)"$`, imgRunWorkflowsUsingImages)
	ctx.Step(`^image "([^"]*)" is rebuilt with build arg "([^"]*)"$`, imgRebuiltWithArg)
	ctx.Step(`^image "([^"]*)" is not rebuilt$`, imgNotRebuilt)
	ctx.Step(`^"([^"]*)" is not present locally$`, imgNotPresentLocally)
	ctx.Step(`^the image user runs workflow "([^"]*)"$`, imgRunWorkflow)
	ctx.Step(`^"([^"]*)" is pulled$`, imgIsPulled)
	ctx.Step(`^no image is built from \.cloche/Dockerfile for "([^"]*)"$`, imgNotBuiltFromDefault)
	ctx.Step(`^workflow "([^"]*)" runs in "([^"]*)"$`, imgWorkflowRunsIn)
	ctx.Step(`^the default image was built and tagged "([^"]*)" before the upgrade$`, imgDefaultBuiltBefore)
	ctx.Step(`^the image user runs a workflow with no container image set$`, imgRunDefaultWorkflow)
	ctx.Step(`^the run uses the image tagged "([^"]*)"$`, imgRunUsesTag)
	ctx.Step(`^the default image is not rebuilt$`, imgDefaultNotRebuilt)
	ctx.Step(`^Docker has a local Cloche-built image tagged "([^"]*)"$`, imgLocalClocheTag)
	ctx.Step(`^the image validate output warns that "([^"]*)" should be declared as an image block$`, imgWarnDeclare)
}

// ── L1: project setup, parsing and validate ─────────────────────────────

// imgState is the per-scenario image project and the result of the last
// `cloche validate` run against it.
type imgState struct {
	dir            string // project root; .cloche/ lives under it
	stdout, stderr string
	exitCode       int
	errLine        string // the stderr line matched by imgValidationFailsNaming

	// L2: the fake docker on PATH and the image each workflow ran in.
	docker  *fakedocker.Fake
	oldPath string
	pathSet bool
	ranIn   map[string]string // workflow name -> image tag
}

var imgs *imgState

func imgHooks(ctx *godog.ScenarioContext) {
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		imgs = &imgState{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if imgs != nil && imgs.pathSet {
			os.Setenv("PATH", imgs.oldPath)
		}
		if imgs != nil && imgs.dir != "" {
			os.RemoveAll(imgs.dir)
		}
		return c, nil
	})
}

// writeCloche writes rel under the project's .cloche/ directory, creating the
// project (with the implicit default image's .cloche/Dockerfile) on first use.
func (s *imgState) writeCloche(rel, content string) error {
	if s.dir == "" {
		dir, err := os.MkdirTemp("", "cloche-img-")
		if err != nil {
			return err
		}
		s.dir = dir
		if err := os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, ".cloche", "Dockerfile"), []byte(imgDefaultDockerfile), 0o644); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(s.dir, ".cloche", rel), []byte(content), 0o644)
}

func imgProjectDeclares(doc *godog.DocString) error {
	return imgs.writeCloche("project.cloche", doc.Content+"\n")
}

func imgProjectFileDeclares(name string, doc *godog.DocString) error {
	return imgs.writeCloche(name, doc.Content+"\n")
}

func imgDefaultOnlyProject() error {
	return imgs.writeCloche("develop.cloche", `workflow develop {
  step build {
    run = "true"
    results = [success, fail]
  }
  build:success -> done
  build:fail -> abort
}
`)
}

func imgRunValidate() error {
	if imgs.dir == "" {
		return fmt.Errorf("no image project set up")
	}
	bin, err := questionsBinary()
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, "validate", "--project", imgs.dir)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	imgs.stdout, imgs.stderr, imgs.exitCode = stdout.String(), stderr.String(), 0
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return fmt.Errorf("run cloche validate: %w", err)
		}
		imgs.exitCode = exitErr.ExitCode()
	}
	return nil
}

func (s *imgState) output() string { return s.stdout + s.stderr }

func imgValidationSucceeds() error {
	if imgs.exitCode != 0 || !strings.Contains(imgs.stdout, "All configuration valid.") {
		return fmt.Errorf("expected validate to succeed, exit %d:\n%s", imgs.exitCode, imgs.output())
	}
	return nil
}

func imgProjectDeclaresImages(names string) error {
	data, err := os.ReadFile(filepath.Join(imgs.dir, ".cloche", "project.cloche"))
	if err != nil {
		return err
	}
	f, err := dsl.ParseFile(string(data), dsl.WithAllowEmpty())
	if err != nil {
		return err
	}
	var got []string
	for _, img := range f.Images {
		got = append(got, img.Name)
	}
	if want := gbSplit(names); strings.Join(got, ",") != strings.Join(want, ",") {
		return fmt.Errorf("project.cloche declares images %v, want %v", got, want)
	}
	return nil
}

func imgValidateSilentAboutImages() error {
	if strings.Contains(strings.ToLower(imgs.output()), "image") {
		return fmt.Errorf("validate output mentions images:\n%s", imgs.output())
	}
	return nil
}

func imgValidationFailsNaming(file, image string) error {
	if imgs.exitCode == 0 {
		return fmt.Errorf("expected validate to fail, it succeeded:\n%s", imgs.output())
	}
	want := fmt.Sprintf("image %q", image)
	for _, line := range strings.Split(imgs.stderr, "\n") {
		if strings.Contains(line, file) && strings.Contains(line, want) {
			imgs.errLine = line
			return nil
		}
	}
	return fmt.Errorf("no error line names both %q and %s:\n%s", file, want, imgs.stderr)
}

func imgErrorReserved(name string) error {
	return imgErrorMentions(fmt.Sprintf("%q is reserved for .cloche/Dockerfile", name))
}

func imgErrorMentions(text string) error {
	if !strings.Contains(imgs.errLine, text) {
		return fmt.Errorf("error %q does not mention %q", imgs.errLine, text)
	}
	return nil
}

func imgPrewarmNoted() error {
	for _, line := range strings.Split(imgs.output(), "\n") {
		if strings.Contains(line, "prewarm") && strings.Contains(line, "no effect yet") {
			return nil
		}
	}
	return fmt.Errorf("validate output has no note that prewarm has no effect yet:\n%s", imgs.output())
}

// ── L2: builds, tags, resolution, real local-tag lookup ─────────────────
//
// These steps put fakedocker's `docker` first on PATH and "run" a workflow
// the way the daemon prepares its container: images.ResolveProject on the
// workflow's container { image } against the project image, then the real
// docker.Runtime.EnsureImageWithOutput. The fake records every build and
// pull, so the steps check tags, Dockerfiles and build args without a Docker
// daemon. Starting the container itself is out of scope here.

// imgProjectImage is the test project's default image tag ([daemon] image in
// .cloche/config.toml). It has no ":tag" so the feature's "<project-image>"
// placeholder substitutes literally.
const imgProjectImage = "imgproj-cloche-agent"

// imgDefaultDockerfile is the .cloche/Dockerfile writeCloche creates.
const imgDefaultDockerfile = "FROM alpine:3.20\n"

func imgExpand(tmpl string) string {
	return strings.ReplaceAll(tmpl, "<project-image>", imgProjectImage)
}

// withDocker installs the fake docker command on PATH (restored by the
// After hook) and writes the project's config.toml naming imgProjectImage.
func (s *imgState) withDocker() error {
	if err := s.writeCloche("config.toml", fmt.Sprintf("[daemon]\nimage = %q\n", imgProjectImage)); err != nil {
		return err
	}
	fake, err := fakedocker.Install(filepath.Join(s.dir, "fake-docker"))
	if err != nil {
		return err
	}
	s.docker = fake
	s.oldPath, s.pathSet = os.Getenv("PATH"), true
	return os.Setenv("PATH", fake.BinDir()+string(os.PathListSeparator)+s.oldPath)
}

func (s *imgState) writeFile(rel, content string) error {
	path := filepath.Join(s.dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o644)
}

func imgContainerWorkflow(name, image string) string {
	return fmt.Sprintf(`workflow %s {
  container { image = %q }
  step a {
    run = "true"
    results = [success]
  }
  a:success -> done
}
`, name, image)
}

// imgDockerProjectWithImages declares a (own context, build arg
// PYTHON_VERSION) and b (a Dockerfile under .cloche/, project-root context).
func imgDockerProjectWithImages(a, b string) error {
	if err := imgs.writeCloche("project.cloche", fmt.Sprintf(`image %[1]s {
  dockerfile = "services/%[1]s/Dockerfile"
  context    = "services/%[1]s"
  args.PYTHON_VERSION = "3.12"
  args.DEBUG = "0"
}

image %[2]s {
  dockerfile = ".cloche/%[2]s.Dockerfile"
}
`, a, b)); err != nil {
		return err
	}
	if err := imgs.writeFile(filepath.Join("services", a, "Dockerfile"), "FROM python:3\nARG PYTHON_VERSION\n"); err != nil {
		return err
	}
	if err := imgs.writeFile(filepath.Join(".cloche", b+".Dockerfile"), "FROM alpine:3.20\nRUN echo "+b+"\n"); err != nil {
		return err
	}
	return imgs.withDocker()
}

func imgDockerDefaultOnlyProject() error {
	if err := imgDefaultOnlyProject(); err != nil {
		return err
	}
	return imgs.withDocker()
}

func imgWorkflowUsingImage(name, image string) error {
	return imgs.writeCloche(name+".cloche", imgContainerWorkflow(name, image))
}

// run prepares workflow name's image as the daemon does and records the tag
// the run would start.
func (s *imgState) run(name string) error {
	wfs, err := host.FindAllWorkflows(s.dir)
	if err != nil {
		return err
	}
	wf, ok := wfs[name]
	if !ok {
		return fmt.Errorf("workflow %q not found", name)
	}
	projectImage := "cloche-agent:latest"
	if cfg, err := config.Load(s.dir); err == nil && cfg.Daemon.Image != "" {
		projectImage = cfg.Daemon.Image
	}
	spec := images.ResolveProject(s.dir, projectImage, wf.Config["container.image"])
	if _, err := (&docker.Runtime{}).EnsureImageWithOutput(context.Background(), s.dir, spec, nil); err != nil {
		return fmt.Errorf("workflow %q: %w", name, err)
	}
	if s.ranIn == nil {
		s.ranIn = map[string]string{}
	}
	s.ranIn[name] = spec.Tag
	return nil
}

// runFresh forgets earlier docker calls, then runs each workflow.
func (s *imgState) runFresh(names ...string) error {
	if err := s.docker.ResetCalls(); err != nil {
		return err
	}
	for _, n := range names {
		if err := s.run(n); err != nil {
			return err
		}
	}
	return nil
}

func imgRunWorkflows(a, b string) error      { return imgs.runFresh(a, b) }
func imgRunWorkflowsAgain(a, b string) error { return imgs.runFresh(a, b) }
func imgRunWorkflow(name string) error       { return imgs.runFresh(name) }

// useWorkflows writes a workflow "use-<image>" per image, returning the names.
func (s *imgState) useWorkflows(imageNames ...string) ([]string, error) {
	var names []string
	for _, img := range imageNames {
		name := "use-" + img
		if err := imgWorkflowUsingImage(name, img); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, nil
}

func imgBothAlreadyBuilt() error {
	names, err := imgs.useWorkflows(imgDeclared()...)
	if err != nil {
		return err
	}
	if err := imgs.runFresh(names...); err != nil {
		return err
	}
	builds, err := imgs.docker.Builds()
	if err != nil {
		return err
	}
	if len(builds) != len(names) {
		return fmt.Errorf("setup: expected %d builds, got %+v", len(names), builds)
	}
	return nil
}

// imgDeclared returns the image names project.cloche declares.
func imgDeclared() []string {
	var names []string
	for _, img := range images.Load(imgs.dir) {
		names = append(names, img.Name)
	}
	return names
}

func imgRunWorkflowsUsingImages(a, b string) error {
	names, err := imgs.useWorkflows(a, b)
	if err != nil {
		return err
	}
	return imgs.runFresh(names...)
}

func imgChangeBuildArg(arg, image, value string) error {
	path := filepath.Join(imgs.dir, ".cloche", "project.cloche")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	// Only the first declared image carries build args in these projects.
	if decl := imgDeclared(); len(decl) == 0 || decl[0] != image {
		return fmt.Errorf("image %q has no build args in this project (declared: %v)", image, decl)
	}
	re := regexp.MustCompile(`args\.` + regexp.QuoteMeta(arg) + `\s*=\s*"[^"]*"`)
	if !re.Match(data) {
		return fmt.Errorf("project.cloche has no build arg %s", arg)
	}
	out := re.ReplaceAll(data, []byte(fmt.Sprintf("args.%s = %q", arg, value)))
	return os.WriteFile(path, out, 0o644)
}

// buildsTagged returns the recorded builds of tag.
func (s *imgState) buildsTagged(tag string) ([]fakedocker.Build, error) {
	builds, err := s.docker.Builds()
	if err != nil {
		return nil, err
	}
	var out []fakedocker.Build
	for _, b := range builds {
		if b.Tag == tag {
			out = append(out, b)
		}
	}
	return out, nil
}

func imgBuiltAndTagged(image, tagTmpl string) error {
	tag := imgExpand(tagTmpl)
	builds, err := imgs.buildsTagged(tag)
	if err != nil {
		return err
	}
	if len(builds) != 1 {
		all, _ := imgs.docker.Builds()
		return fmt.Errorf("image %q: want one build tagged %s, got %d (all builds: %+v)", image, tag, len(builds), all)
	}
	var want string
	for _, img := range images.Load(imgs.dir) {
		if img.Name == image {
			want = filepath.Join(imgs.dir, img.Dockerfile)
		}
	}
	if builds[0].Dockerfile != want {
		return fmt.Errorf("image %q built from %s, want %s", image, builds[0].Dockerfile, want)
	}
	for wf, ranTag := range imgs.ranIn {
		if strings.HasSuffix(wf, image) && ranTag != tag {
			return fmt.Errorf("workflow %s runs in %s, want %s", wf, ranTag, tag)
		}
	}
	return nil
}

func imgNeitherRebuilt() error {
	builds, err := imgs.docker.Builds()
	if err != nil {
		return err
	}
	if len(builds) != 0 {
		return fmt.Errorf("expected no builds, got %+v", builds)
	}
	return nil
}

func imgRebuiltWithArg(image, kv string) error {
	tag := images.Tag(imgProjectImage, image)
	builds, err := imgs.buildsTagged(tag)
	if err != nil {
		return err
	}
	if len(builds) != 1 {
		return fmt.Errorf("image %q: want one rebuild tagged %s, got %+v", image, tag, builds)
	}
	for _, a := range builds[0].BuildArgs {
		if a == kv {
			return nil
		}
	}
	return fmt.Errorf("image %q rebuilt with build args %v, want --build-arg %s", image, builds[0].BuildArgs, kv)
}

func imgNotRebuilt(image string) error {
	tag := images.Tag(imgProjectImage, image)
	builds, err := imgs.buildsTagged(tag)
	if err != nil {
		return err
	}
	if len(builds) != 0 {
		return fmt.Errorf("image %q was rebuilt: %+v", image, builds)
	}
	return nil
}

func imgNotPresentLocally(ref string) error {
	if imgs.docker.HasImage(ref) {
		return fmt.Errorf("%s is already present", ref)
	}
	return nil
}

func imgIsPulled(ref string) error {
	pulls, err := imgs.docker.Pulls()
	if err != nil {
		return err
	}
	for _, p := range pulls {
		if p == ref {
			return nil
		}
	}
	return fmt.Errorf("%s was not pulled (pulls: %v)", ref, pulls)
}

func imgNotBuiltFromDefault(ref string) error {
	builds, err := imgs.docker.Builds()
	if err != nil {
		return err
	}
	defaultDF := filepath.Join(imgs.dir, ".cloche", "Dockerfile")
	for _, b := range builds {
		if b.Tag == ref || b.Dockerfile == defaultDF {
			return fmt.Errorf("unexpected build for %s: %+v", ref, b)
		}
	}
	return nil
}

func imgWorkflowRunsIn(name, ref string) error {
	if got := imgs.ranIn[name]; got != ref {
		return fmt.Errorf("workflow %s runs in %q, want %q", name, got, ref)
	}
	if !imgs.docker.HasImage(ref) {
		return fmt.Errorf("%s is not present locally after the run", ref)
	}
	return nil
}

// imgDefaultBuiltBefore stores the default image as a pre-upgrade Cloche
// built it: the cloche.dockerfile.hash label is the SHA-256 of the
// Dockerfile alone.
func imgDefaultBuiltBefore(tagTmpl string) error {
	sum := sha256.Sum256([]byte(imgDefaultDockerfile))
	return imgs.docker.AddImage(imgExpand(tagTmpl), map[string]string{
		"cloche.dockerfile.hash": hex.EncodeToString(sum[:]),
		"cloche.source.dir":      imgs.dir,
	})
}

func imgRunDefaultWorkflow() error { return imgs.runFresh("develop") }

func imgRunUsesTag(tagTmpl string) error {
	if got, want := imgs.ranIn["develop"], imgExpand(tagTmpl); got != want {
		return fmt.Errorf("run uses %q, want %q", got, want)
	}
	return nil
}

func imgDefaultNotRebuilt() error { return imgNeitherRebuilt() }

func imgLocalClocheTag(tag string) error {
	ref := tag
	if !strings.Contains(ref, ":") {
		ref += ":latest"
	}
	return imgs.docker.AddImage(ref, map[string]string{"cloche.dockerfile.hash": "0123456789abcdef"})
}

func imgWarnDeclare(name string) error {
	for _, line := range strings.Split(imgs.output(), "\n") {
		if strings.Contains(line, fmt.Sprintf("%q", name)) && strings.Contains(line, "image "+name+" {") {
			return nil
		}
	}
	return fmt.Errorf("validate output does not warn to declare %q as an image block:\n%s", name, imgs.output())
}
