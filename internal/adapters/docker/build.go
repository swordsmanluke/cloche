package docker

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

const dockerfileHashLabel = "cloche.dockerfile.hash"
const baseImageDigestLabel = "cloche.baseimage.digest"
const sourceDirLabel = "cloche.source.dir"

// EnsureImage makes spec's image available: a build spec is rebuilt when
// the image is missing or its Dockerfile, build args, source dir or base
// image changed since it was built; a raw reference is pulled if missing.
func (r *Runtime) EnsureImage(ctx context.Context, projectDir string, spec ports.ImageSpec) error {
	_, err := r.EnsureImageWithOutput(ctx, projectDir, spec, nil)
	return err
}

// EnsureImageWithOutput behaves like EnsureImage but additionally streams the
// combined stdout/stderr of `docker build` (or `docker pull`), one line at a
// time, through onLine (which may be nil). built reports whether a build
// actually ran.
func (r *Runtime) EnsureImageWithOutput(ctx context.Context, projectDir string, spec ports.ImageSpec, onLine func(string)) (built bool, err error) {
	image := spec.Tag
	if !spec.Built() {
		// A raw Docker reference: never built, pulled only when missing.
		if imageExists(ctx, image) {
			return false, nil
		}
		log.Printf("image %s not present locally; pulling", image)
		if err := runDockerStreaming(ctx, []string{"pull", image}, onLine); err != nil {
			return false, fmt.Errorf("pulling image %s: %w", image, err)
		}
		return false, nil
	}

	content, err := os.ReadFile(spec.Dockerfile)
	if err != nil {
		if os.IsNotExist(err) && spec.Name == domain.DefaultImageName {
			// No project Dockerfile — nothing to validate.
			return false, nil
		}
		return false, fmt.Errorf("image %q: reading Dockerfile: %w", spec.Name, err)
	}

	currentHash := buildHash(content, spec.Args)

	// One inspect of the base image replaces the four label/ID inspects when
	// this exact Dockerfile + base image was already found fresh on this daemon.
	key, cacheable := freshnessKeyFor(ctx, projectDir, spec, currentHash, content)
	if cacheable && imageFreshness.has(key) {
		log.Printf("image %s is up-to-date (cached freshness, dockerfile hash %s)", image, shortHash(currentHash))
		return false, nil
	}

	built, err = r.ensureBuiltImageFresh(ctx, projectDir, spec, content, currentHash, onLine)
	if err == nil && cacheable {
		imageFreshness.add(key)
	}
	return built, err
}

// ensureBuiltImageFresh runs the full label/base-image inspect checks and
// rebuilds when any says the image is stale.
func (r *Runtime) ensureBuiltImageFresh(ctx context.Context, projectDir string, spec ports.ImageSpec, content []byte, currentHash string, onLine func(string)) (built bool, err error) {
	image := spec.Tag
	storedHash, err := imageLabel(ctx, image, dockerfileHashLabel)
	if err != nil {
		log.Printf("image %s not found or cannot inspect; building", image)
		return true, buildImage(ctx, projectDir, spec, currentHash, content, onLine)
	}

	if storedHash != currentHash {
		log.Printf("image %s is stale (have %s, want %s); rebuilding", image, shortHash(storedHash), shortHash(currentHash))
		return true, buildImage(ctx, projectDir, spec, currentHash, content, onLine)
	}

	// Dockerfile hash matches — check if it was built from the same source dir.
	if storedDir, err := imageLabel(ctx, image, sourceDirLabel); err == nil && storedDir != projectDir {
		log.Printf("image %s was built from different source dir (%s); rebuilding", image, storedDir)
		return true, buildImage(ctx, projectDir, spec, currentHash, content, onLine)
	}

	// Dockerfile hash matches — check if the base image has changed locally.
	if baseStale, reason := isBaseImageStale(ctx, image, content); baseStale {
		log.Printf("image %s base image is stale (%s); rebuilding", image, reason)
		return true, buildImage(ctx, projectDir, spec, currentHash, content, onLine)
	}

	log.Printf("image %s is up-to-date (dockerfile hash %s)", image, shortHash(currentHash))
	return false, nil
}

// buildHash is the cloche.dockerfile.hash cache key: the SHA-256 of the
// Dockerfile contents plus the build args sorted by name. With no args it is
// the hash of the Dockerfile alone, the format used before build args
// existed, so an existing default image is not rebuilt on upgrade.
func buildHash(dockerfile []byte, args map[string]string) string {
	if len(args) == 0 {
		return hashBytes(dockerfile)
	}
	// The args go in as a JSON array of sorted [name, value] pairs after a
	// NUL: JSON never contains a raw NUL, so the last NUL splits the input
	// unambiguously and no value can shift into the next arg.
	pairs := make([][2]string, 0, len(args))
	for _, k := range sortedKeys(args) {
		pairs = append(pairs, [2]string{k, args[k]})
	}
	enc, _ := json.Marshal(pairs) // [][2]string always marshals
	b := append(append(append([]byte{}, dockerfile...), 0), enc...)
	return hashBytes(b)
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// shortHash returns the first 12 characters of a hash label for logging,
// or the whole value when it is shorter (a hand-set label).
func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

// parseBaseImage extracts the base image reference from the final FROM directive
// in a Dockerfile. It handles "FROM image:tag" and "FROM image:tag AS stage".
// Returns an empty string if no FROM directive is found.
func parseBaseImage(dockerfileContent []byte) string {
	var lastFrom string
	continued := false // the previous line ended in a backslash
	heredocEnd := ""   // inside a heredoc body until this terminator
	for _, raw := range strings.Split(string(dockerfileContent), "\n") {
		line := strings.TrimSpace(raw)
		if heredocEnd != "" {
			if line == heredocEnd {
				heredocEnd = ""
			}
			continue
		}
		// Only an instruction's first line can be FROM: a continuation line
		// (shell or Python inside a RUN, e.g. "from x import y; \") is not.
		instruction := !continued
		continued = strings.HasSuffix(line, "\\")
		if !instruction || line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if m := heredocRe.FindStringSubmatch(line); m != nil {
			heredocEnd = m[1]
		}
		if !strings.HasPrefix(strings.ToUpper(line), "FROM ") {
			continue
		}
		// Extract the image reference. Skip any --flag=value options
		// (e.g. --platform=linux/amd64) that appear before the image.
		fields := strings.Fields(line)
		for _, f := range fields[1:] {
			if !strings.HasPrefix(f, "--") {
				lastFrom = f
				break
			}
		}
	}
	return lastFrom
}

// heredocRe matches a heredoc opener (<<EOF, <<-EOF, <<'EOF', <<"EOF") and
// captures its terminator.
var heredocRe = regexp.MustCompile(`<<-?["']?([A-Za-z_][A-Za-z0-9_]*)["']?`)

// baseImageID returns the image ID of a locally available Docker image.
// Returns an error if the image is not available locally.
func baseImageID(ctx context.Context, image string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", "inspect", "--format", "{{.Id}}", image)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("inspecting base image %s: %s: %w", image, strings.TrimSpace(stderr.String()), err)
	}
	id := strings.TrimSpace(stdout.String())
	if id == "" {
		return "", fmt.Errorf("empty image ID for %s", image)
	}
	return id, nil
}

// isBaseImageStale checks whether the base image used to build the project
// image has changed locally since build time. It compares the stored base
// image digest label to the current local image ID of the base image.
// Returns (true, reason) if stale, (false, "") if up-to-date or if the
// check cannot be performed (e.g. base image not available locally).
func isBaseImageStale(ctx context.Context, image string, dockerfileContent []byte) (bool, string) {
	baseRef := parseBaseImage(dockerfileContent)
	if baseRef == "" || strings.ToLower(baseRef) == "scratch" {
		return false, ""
	}

	currentID, err := baseImageID(ctx, baseRef)
	if err != nil {
		// Base image not available locally — can't compare.
		return false, ""
	}

	storedDigest, err := imageLabel(ctx, image, baseImageDigestLabel)
	if err != nil {
		if imageExists(ctx, image) {
			// Built without the label (an older build, or the base lookup
			// failed then): what it was built from is unknown, so rebuild
			// once and record it. Treating it as fresh kept a project image
			// on an old cloche-agent indefinitely.
			return true, fmt.Sprintf("no %s label recorded for base %s", baseImageDigestLabel, baseRef)
		}
		return false, ""
	}

	if currentID != storedDigest {
		return true, fmt.Sprintf("base %s changed from %s to %s", baseRef, storedDigest[:12], currentID[:12])
	}
	return false, ""
}

// hashBytes returns the hex-encoded SHA-256 digest of data.
func hashBytes(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// imageExists reports whether the image can be inspected locally.
func imageExists(ctx context.Context, image string) bool {
	return exec.CommandContext(ctx, "docker", "image", "inspect", image).Run() == nil
}

// imageLabel retrieves a label value from a Docker image.
// Returns an error if the image does not exist or cannot be inspected.
func imageLabel(ctx context.Context, image, label string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", "inspect",
		"--format", fmt.Sprintf("{{index .Config.Labels %q}}", label),
		image)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("inspecting image %s: %s: %w", image, strings.TrimSpace(stderr.String()), err)
	}
	val := strings.TrimSpace(stdout.String())
	if val == "" || val == "<no value>" {
		return "", fmt.Errorf("label %s not set on image %s", label, image)
	}
	return val, nil
}

// buildImage runs docker build for spec, tagging the result spec.Tag and
// embedding the build hash, source dir and base image digest as labels.
// Build args are passed as --build-arg, sorted by name. Combined
// stdout/stderr is streamed line by line to onLine (if non-nil) as well as
// mirrored to the daemon's own stderr.
func buildImage(ctx context.Context, projectDir string, spec ports.ImageSpec, hash string, dockerfileContent []byte, onLine func(string)) error {
	image := spec.Tag
	log.Printf("building image %s from %s", image, spec.Dockerfile)

	args := []string{
		"build",
		"-t", image,
		"-f", spec.Dockerfile,
		"--label", fmt.Sprintf("%s=%s", dockerfileHashLabel, hash),
		"--label", fmt.Sprintf("%s=%s", sourceDirLabel, projectDir),
	}
	for _, k := range sortedKeys(spec.Args) {
		args = append(args, "--build-arg", k+"="+spec.Args[k])
	}

	// Record the base image digest so we can detect upstream changes later.
	if baseRef := parseBaseImage(dockerfileContent); baseRef != "" && strings.ToLower(baseRef) != "scratch" {
		if id, err := baseImageID(ctx, baseRef); err == nil {
			args = append(args, "--label", fmt.Sprintf("%s=%s", baseImageDigestLabel, id))
		}
	}

	args = append(args, spec.Context)

	if runErr := runDockerStreaming(ctx, args, onLine); runErr != nil {
		// Remove the tag so the bad image doesn't persist for future runs.
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanCancel()
		if rmiErr := exec.CommandContext(cleanCtx, "docker", "rmi", image).Run(); rmiErr != nil {
			log.Printf("warning: could not remove stale image %s after build failure: %v", image, rmiErr)
		}
		return fmt.Errorf("building image %s: %w", image, runErr)
	}

	log.Printf("image %s built successfully", image)
	return nil
}

// runDockerStreaming runs `docker args...`, streaming its combined
// stdout/stderr line by line to onLine (if non-nil) while still mirroring it
// to the daemon's own stderr, so a caller building a live run log doesn't
// lose the "tail -f cloched.log" fallback.
func runDockerStreaming(ctx context.Context, args []string, onLine func(string)) error {
	cmd := exec.CommandContext(ctx, "docker", args...)
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw

	streamDone := make(chan struct{})
	go func() {
		defer close(streamDone)
		scanner := bufio.NewScanner(pr)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := scanner.Text()
			fmt.Fprintln(os.Stderr, line)
			if onLine != nil {
				onLine(line)
			}
		}
	}()

	runErr := cmd.Run()
	pw.Close()
	<-streamDone
	return runErr
}

// ensureImage builds image via ensurer if needed, preferring the
// output-capturing variant when available so a build failure's error carries
// the last lines of `docker build` output instead of a bare exit status.
// onLine, if non-nil, additionally receives each line of output as it's
// produced.
func ensureImage(ctx context.Context, ensurer ports.ImageEnsurer, projectDir string, spec ports.ImageSpec, onLine func(string)) error {
	image := spec.Tag
	var lines []string
	capture := func(line string) {
		lines = append(lines, line)
		if onLine != nil {
			onLine(line)
		}
	}

	var err error
	if eo, ok := ensurer.(ports.ImageEnsurerWithOutput); ok {
		_, err = eo.EnsureImageWithOutput(ctx, projectDir, spec, capture)
	} else {
		err = ensurer.EnsureImage(ctx, projectDir, spec)
	}
	if err == nil {
		return nil
	}
	if len(lines) == 0 {
		return fmt.Errorf("building image %s: %w", image, err)
	}
	return fmt.Errorf("building image %s: %w\n%s", image, err, strings.Join(lastLines(lines, 20), "\n"))
}

// lastLines returns the last n elements of lines, or all of them if there
// are fewer than n.
func lastLines(lines []string, n int) []string {
	if len(lines) <= n {
		return lines
	}
	return lines[len(lines)-n:]
}

// ImageSourceDir returns the source directory label stored on the given image.
// Returns an error if the image does not exist or the label is absent (e.g. built
// before this label was introduced).
func (r *Runtime) ImageSourceDir(ctx context.Context, image string) (string, error) {
	return imageLabel(ctx, image, sourceDirLabel)
}

// ClocheBuiltTags returns the repository:tag of every local image Cloche
// built: those carrying the cloche.dockerfile.hash label. Untagged images
// are skipped. It needs a reachable Docker daemon and returns its error
// otherwise.
func ClocheBuiltTags(ctx context.Context) ([]string, error) {
	cmd := exec.CommandContext(ctx, "docker", "images",
		"--filter", "label="+dockerfileHashLabel,
		"--format", "{{.Repository}}:{{.Tag}}")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("listing Cloche-built images: %s: %w", strings.TrimSpace(stderr.String()), err)
	}
	var tags []string
	for _, line := range strings.Split(stdout.String(), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.Contains(line, "<none>") {
			continue
		}
		tags = append(tags, line)
	}
	return tags, nil
}
