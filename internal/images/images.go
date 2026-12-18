// Package images resolves a workflow's `container { image }` value to the
// image a run uses: a declared `image` block (or the implicit `default`,
// built from .cloche/Dockerfile) or a raw Docker reference.
package images

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dsl"
	"github.com/swordsmanluke/cloche/internal/module"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// Load returns the image blocks of every project .cloche file in
// projectDir/.cloche and of the user override directory (config.UserDir),
// project files first, in each directory project.cloche first and then the rest in name order,
// so a duplicate is reported in the later file. A user file replaces the
// project file of the same base name: that project file is not read. Files that fail to parse are
// skipped: their errors are reported by workflow discovery or validate.
func Load(projectDir string) []domain.Image {
	paths := globSorted(filepath.Join(projectDir, ".cloche"))
	if u := config.UserDir(projectDir); u != "" {
		userPaths := globSorted(u)
		replaced := make(map[string]bool, len(userPaths))
		for _, p := range userPaths {
			replaced[filepath.Base(p)] = true
		}
		kept := paths[:0]
		for _, p := range paths {
			if !replaced[filepath.Base(p)] {
				kept = append(kept, p)
			}
		}
		paths = append(kept, userPaths...)
	}
	var out []domain.Image
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		f, err := dsl.ParseFile(string(data), dsl.WithSourceFile(path), dsl.WithAllowEmpty())
		if err != nil {
			continue
		}
		out = append(out, f.Images...)
	}
	return out
}

// globSorted lists dir's .cloche files, project.cloche first, then by name.
func globSorted(dir string) []string {
	paths, _ := filepath.Glob(filepath.Join(dir, "*.cloche"))
	sort.SliceStable(paths, func(i, j int) bool {
		pi, pj := filepath.Base(paths[i]) == module.ProjectFile, filepath.Base(paths[j]) == module.ProjectFile
		if pi != pj {
			return pi
		}
		return paths[i] < paths[j]
	})
	return paths
}

// Tag returns the tag of declared image name in a project whose default
// image is projectImage: the name is appended to the repository part, so
// "myproj-cloche-agent:latest" and "web" give "myproj-cloche-agent-web:latest".
// The default image keeps projectImage.
func Tag(projectImage, name string) string {
	if name == domain.DefaultImageName {
		return projectImage
	}
	repo, tag := projectImage, ""
	if i := strings.LastIndex(projectImage, ":"); i > strings.LastIndex(projectImage, "/") {
		repo, tag = projectImage[:i], projectImage[i:]
	}
	return repo + "-" + name + tag
}

// Default returns the spec of the implicit default image: .cloche/Dockerfile
// with the project root as context, tagged projectImage.
func Default(projectDir, projectImage string) ports.ImageSpec {
	return ports.ImageSpec{
		Tag:        projectImage,
		Name:       domain.DefaultImageName,
		Dockerfile: filepath.Join(projectDir, ".cloche", "Dockerfile"),
		Context:    projectDir,
	}
}

// Resolve maps a `container { image }` value to the image to run:
//
//  1. "" (no image set), "default" or projectImage itself: the default image.
//  2. A declared image name: built from its block, tagged Tag(projectImage, name).
//  3. Anything else: a raw Docker reference, pulled if missing and never built.
func Resolve(projectDir, projectImage, ref string, declared []domain.Image) ports.ImageSpec {
	if ref == "" || ref == domain.DefaultImageName || ref == projectImage {
		return Default(projectDir, projectImage)
	}
	// The last declaration wins: Load lists user images after project ones.
	for i := len(declared) - 1; i >= 0; i-- {
		img := declared[i]
		if img.Name != ref {
			continue
		}
		context := img.Context
		if context == "" {
			context = "."
		}
		return ports.ImageSpec{
			Tag:        Tag(projectImage, img.Name),
			Name:       img.Name,
			Dockerfile: filepath.Join(projectDir, img.Dockerfile),
			Context:    filepath.Join(projectDir, context),
			Args:       img.Args,
		}
	}
	return ports.ImageSpec{Tag: ref}
}

// TemplatePattern matches one `{{ $key }}` KV reference in a container
// { image } value; submatch 1 is the key. The value is resolved from the
// run's KV store when the container is about to start (see
// resolveImageTemplate in internal/adapters/grpc).
var TemplatePattern = regexp.MustCompile(`\{\{\s*\$([A-Za-z0-9_.-]+)\s*\}\}`)

// IsTemplated reports whether ref contains a `{{ $key }}` KV reference, so
// its image name is only known at run time.
func IsTemplated(ref string) bool {
	return TemplatePattern.MatchString(ref)
}

// ResolveProject is Resolve against the images declared in projectDir.
func ResolveProject(projectDir, projectImage, ref string) ports.ImageSpec {
	return Resolve(projectDir, projectImage, ref, Load(projectDir))
}
