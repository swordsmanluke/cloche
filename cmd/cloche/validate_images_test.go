package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/swordsmanluke/cloche/internal/config"
)

// writeCloche writes .cloche/<name> under a project made by setupValidProject.
func writeCloche(t *testing.T, dir, name, src string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, ".cloche", name), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
}

// onlyError asserts errs has exactly one entry and that it contains every want.
func onlyError(t *testing.T, errs []string, wants ...string) {
	t.Helper()
	if len(errs) != 1 {
		t.Fatalf("expected exactly one error, got %d: %v", len(errs), errs)
	}
	for _, w := range wants {
		if !strings.Contains(errs[0], w) {
			t.Errorf("error %q does not contain %q", errs[0], w)
		}
	}
}

func TestValidateProject_ImageBlocksValid(t *testing.T) {
	dir := setupValidProject(t)
	writeCloche(t, dir, "project.cloche", `
image web {
  dockerfile = "services/web/Dockerfile"
  context    = "services/web"
  args.PYTHON_VERSION = "3.12"
}
image cli {
  dockerfile = ".cloche/cli.Dockerfile"
}
`)
	if errs := validateProject(dir, ""); len(errs) > 0 {
		t.Errorf("expected no errors, got: %v", errs)
	}
	if notes := validateProjectNotes(dir); len(notes) > 0 {
		t.Errorf("expected no notes, got: %v", notes)
	}
}

// An image-only file other than project.cloche is accepted.
func TestValidateProject_ImageOnlyFile(t *testing.T) {
	dir := setupValidProject(t)
	writeCloche(t, dir, "images.cloche", `image web { dockerfile = "a" }`)
	if errs := validateProject(dir, ""); len(errs) > 0 {
		t.Errorf("expected no errors, got: %v", errs)
	}
}

func TestValidateProject_ImageReservedDefault(t *testing.T) {
	dir := setupValidProject(t)
	writeCloche(t, dir, "project.cloche", `image default { dockerfile = "other/Dockerfile" }`)
	onlyError(t, validateProject(dir, ""), "project.cloche", `image "default"`, `"default" is reserved for .cloche/Dockerfile`)
}

// project.cloche is read first, so the later file is the one reported.
func TestValidateProject_ImageDuplicateAcrossFiles(t *testing.T) {
	dir := setupValidProject(t)
	writeCloche(t, dir, "project.cloche", `image web { dockerfile = "services/web/Dockerfile" }`)
	writeCloche(t, dir, "extra.cloche", `image web { dockerfile = "other/Dockerfile" }`)
	onlyError(t, validateProject(dir, ""), "extra.cloche", `image "web"`, "already declared in project.cloche")
}

func TestValidateProject_ImageDuplicateInOneFile(t *testing.T) {
	dir := setupValidProject(t)
	writeCloche(t, dir, "a.cloche", `image web { dockerfile = "x" }`+"\n"+`image web { dockerfile = "y" }`)
	onlyError(t, validateProject(dir, ""), "a.cloche", `image "web"`, "already declared in a.cloche")
}

func TestValidateProject_ImageMissingDockerfile(t *testing.T) {
	dir := setupValidProject(t)
	writeCloche(t, dir, "project.cloche", `image web { context = "services/web" }`)
	onlyError(t, validateProject(dir, ""), "project.cloche", `image "web"`, "dockerfile is required")
}

func TestValidateProject_ImageNegativePrewarm(t *testing.T) {
	dir := setupValidProject(t)
	writeCloche(t, dir, "project.cloche", `image web { dockerfile = "a" prewarm = -1 }`)
	onlyError(t, validateProject(dir, ""), "project.cloche", `image "web"`, "prewarm must be a non-negative integer")
}

// A non-integer prewarm is a parse error; validate still names the file and image.
func TestValidateProject_ImageNonIntegerPrewarm(t *testing.T) {
	dir := setupValidProject(t)
	writeCloche(t, dir, "images.cloche", `image web { dockerfile = "a" prewarm = "two" }`)
	onlyError(t, validateProject(dir, ""), "images.cloche", `image "web"`, "prewarm must be a non-negative integer")
}

// Image errors are project-wide, so --workflow does not hide them.
func TestValidateProject_ImageErrorsWithWorkflowFilter(t *testing.T) {
	dir := setupValidProject(t)
	writeCloche(t, dir, "project.cloche", `image default { dockerfile = "a" }`)
	onlyError(t, validateProject(dir, "develop"), `image "default"`)
}

func TestValidateProjectNotes_PrewarmHasNoEffectYet(t *testing.T) {
	dir := setupValidProject(t)
	writeCloche(t, dir, "project.cloche", `image web { dockerfile = "a" prewarm = 2 }`)
	if errs := validateProject(dir, ""); len(errs) > 0 {
		t.Fatalf("expected no errors, got: %v", errs)
	}
	notes := validateProjectNotes(dir)
	if len(notes) != 1 || !strings.Contains(notes[0], `image "web"`) || !strings.Contains(notes[0], "parsed but has no effect yet") {
		t.Errorf("expected a prewarm note, got: %v", notes)
	}
}

func TestValidateProjectNotes_ZeroPrewarmIsSilent(t *testing.T) {
	dir := setupValidProject(t)
	writeCloche(t, dir, "project.cloche", `image web { dockerfile = "a" prewarm = 0 }`)
	if notes := validateProjectNotes(dir); len(notes) > 0 {
		t.Errorf("expected no notes, got: %v", notes)
	}
}

// fakeLocalImageTags swaps the localImageTags mock for the test's duration.
func fakeLocalImageTags(t *testing.T, tags ...string) {
	t.Helper()
	prev := localImageTags
	localImageTags = func(string) []string { return tags }
	t.Cleanup(func() { localImageTags = prev })
}

const imgWorkflowTmpl = `workflow %s {
  container { image = "%s" }
  step a {
    run = "true"
    results = [success]
  }
  a:success -> done
}`

func imageWarnings(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	for _, w := range validateProjectWarnings(dir, "") {
		if strings.Contains(w, "container image") {
			out = append(out, w)
		}
	}
	return out
}

func TestValidateProjectWarnings_UndeclaredImageMatchesLocalTag(t *testing.T) {
	dir := setupValidProject(t)
	writeCloche(t, dir, "old.cloche", fmt.Sprintf(imgWorkflowTmpl, "old", "legacy-tools"))
	fakeLocalImageTags(t, "legacy-tools:latest")

	warns := imageWarnings(t, dir)
	if len(warns) != 1 {
		t.Fatalf("expected one warning, got: %v", warns)
	}
	for _, want := range []string{"old.cloche", `workflow "old"`, `"legacy-tools"`, "image legacy-tools"} {
		if !strings.Contains(warns[0], want) {
			t.Errorf("warning %q does not contain %q", warns[0], want)
		}
	}
	if errs := validateProject(dir, ""); len(errs) > 0 {
		t.Errorf("a warning must not fail validate, got errors: %v", errs)
	}
}

func TestValidateProjectWarnings_NoImageWarning(t *testing.T) {
	for name, tc := range map[string]struct {
		ref, images string
		tags        []string
	}{
		"declared image":       {ref: "web", images: `image web { dockerfile = "a" }`, tags: []string{"web"}},
		"default image":        {ref: "default", tags: []string{"default"}},
		"no matching tag":      {ref: "alpine:3.20", tags: []string{"legacy-tools"}},
		"no local tags (mock)": {ref: "legacy-tools"},
		// A templated value is skipped outright, even if a tag matched it.
		"templated image": {ref: "{{ $image }}", tags: []string{"{{ $image }}", "{{ $image }}:latest"}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := setupValidProject(t)
			writeCloche(t, dir, "w.cloche", fmt.Sprintf(imgWorkflowTmpl, "w", tc.ref))
			if tc.images != "" {
				writeCloche(t, dir, "project.cloche", tc.images)
			}
			fakeLocalImageTags(t, tc.tags...)
			if warns := imageWarnings(t, dir); len(warns) > 0 {
				t.Errorf("expected no image warning, got: %v", warns)
			}
		})
	}
}

// The cross-workflow group check compares templated image values as opaque
// strings: the same template text is one group, a different value another.
func TestValidateProject_ContainerID_TemplatedImageIsOpaque(t *testing.T) {
	wf := func(name, image, agent string) string {
		return fmt.Sprintf(`workflow %s {
  container {
    id = "shared"
    image = "%s"
    agent_command = "%s"
  }
  step a {
    run = "true"
    results = [success]
  }
  a:success -> done
}`, name, image, agent)
	}

	dir := setupValidProject(t)
	writeCloche(t, dir, "a.cloche", wf("a", "{{ $image }}", "claude"))
	writeCloche(t, dir, "b.cloche", wf("b", "web", "codex"))
	if errs := validateProject(dir, ""); len(errs) > 0 {
		t.Errorf("a templated and a plain image are different groups, got: %v", errs)
	}

	writeCloche(t, dir, "b.cloche", wf("b", "{{ $image }}", "codex"))
	errs := validateProject(dir, "")
	if len(errs) == 0 || !strings.Contains(strings.Join(errs, "\n"), "conflicts") {
		t.Errorf("the same template text is one group and must conflict, got: %v", errs)
	}
}

func TestValidateImages_UserOverrideKeepingImageNameIsNotDuplicate(t *testing.T) {
	dir := setupValidProject(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	u := filepath.Join(home, ".config", "cloche", config.UserDirName(dir))
	if err := os.MkdirAll(u, 0o755); err != nil {
		t.Fatal(err)
	}
	writeCloche(t, dir, "x.cloche", `image web { dockerfile = "services/web/Dockerfile" }`)
	if err := os.WriteFile(filepath.Join(u, "x.cloche"), []byte(`image web { dockerfile = "mine/Dockerfile" }`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, e := range validateImages(loadProjectImages(filepath.Join(dir, ".cloche"))) {
		if strings.Contains(e, "already declared") {
			t.Errorf("unexpected duplicate error: %s", e)
		}
	}
}
