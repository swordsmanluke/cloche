package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/swordsmanluke/cloche/internal/ports"
)

// startArchiveInput is everything a container receives before it starts.
type startArchiveInput struct {
	ProjectDir string // "" = no project (resume from committed image)
	Patterns   []ignorePattern
	StageDir   string // staged .cloche/overrides (already merged)
	Manifest   overridesManifest
	ExtraDirs  []ports.ExtraDir
	TaskID     string
	Prompt     string
	// AuthFiles maps a file name under /home/agent/.claude/ to its content.
	AuthFiles map[string][]byte
	// ClaudeJSON, when non-nil, is written to /home/agent/.claude.json.
	ClaudeJSON []byte
}

// buildStartArchive writes ONE tar stream, rooted at "/", holding everything
// the container needs: project, overrides, overrides manifest, external module
// dirs, prompt and auth. Later entries overwrite earlier ones on extraction,
// so the order (project, overrides, extra dirs, prompt, manifest, auth)
// reproduces what the former separate copies produced. Entries for /workspace
// and /home/agent/.claude themselves are never emitted, so their owner and
// mode (set by the image and the start wrapper) are untouched.
func buildStartArchive(w io.Writer, in startArchiveInput) error {
	tw := tar.NewWriter(w)
	if in.ProjectDir != "" {
		err := copyTarPrefixed(tw, "workspace", func(pw *tar.Writer) error {
			return writeTarFromProject(pw, in.ProjectDir, in.Patterns)
		})
		if err != nil {
			return fmt.Errorf("project: %w", err)
		}
		if in.StageDir != "" {
			if err := copyTarPrefixed(tw, "workspace", func(pw *tar.Writer) error {
				return writeTarFromProject(pw, in.StageDir, nil)
			}); err != nil {
				return fmt.Errorf("overrides: %w", err)
			}
		}
	}
	for _, ed := range in.ExtraDirs {
		dst := path.Join("workspace", strings.TrimPrefix(ed.Dst, "/"))
		err := copyTarPrefixed(tw, dst, func(pw *tar.Writer) error {
			return writeTarFromProject(pw, ed.Src, nil)
		})
		if err != nil {
			// Same leniency as the former per-dir copy: a bad module dir is
			// logged, not fatal.
			log.Printf("runtime.Start: archiving %s into %s: %v", ed.Src, dst, err)
		}
	}
	if in.Prompt != "" && in.TaskID != "" {
		p := path.Join("workspace/.cloche/runs", in.TaskID, "prompt.txt")
		if err := writeTarFile(tw, p, []byte(in.Prompt), os.Getuid(), os.Getgid()); err != nil {
			return err
		}
	}
	if in.ProjectDir != "" {
		data, err := json.MarshalIndent(in.Manifest, "", "  ")
		if err != nil {
			return err
		}
		// Root-owned: a file with the host uid often equals the container's
		// agent uid and would let the agent rewrite the manifest.
		dir := strings.TrimPrefix(overridesManifestDir, "/")
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: dir + "/", Mode: 0755}); err != nil {
			return err
		}
		if err := writeTarFile(tw, path.Join(dir, path.Base(overridesManifestPath)), append(data, '\n'), 0, 0); err != nil {
			return err
		}
	}
	names := make([]string, 0, len(in.AuthFiles))
	for n := range in.AuthFiles {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := writeTarFile(tw, "home/agent/.claude/"+name, in.AuthFiles[name], os.Getuid(), os.Getgid()); err != nil {
			return err
		}
	}
	if in.ClaudeJSON != nil {
		if err := writeTarFile(tw, "home/agent/.claude.json", in.ClaudeJSON, os.Getuid(), os.Getgid()); err != nil {
			return err
		}
	}
	return tw.Close()
}

func writeTarFile(tw *tar.Writer, name string, data []byte, uid, gid int) error {
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0644, Uid: uid, Gid: gid, Size: int64(len(data))}); err != nil {
		return err
	}
	_, err := tw.Write(data)
	return err
}

// copyTarPrefixed runs fill against a scratch tar stream and re-emits its
// entries into tw under prefix.
func copyTarPrefixed(tw *tar.Writer, prefix string, fill func(*tar.Writer) error) error {
	pr, pw := io.Pipe()
	go func() {
		inner := tar.NewWriter(pw)
		err := fill(inner)
		if err == nil {
			err = inner.Close()
		}
		pw.CloseWithError(err)
	}()
	tr := tar.NewReader(pr)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			pr.CloseWithError(err)
			return err
		}
		h.Name = path.Join(prefix, h.Name)
		if h.Typeflag == tar.TypeDir {
			h.Name += "/"
		}
		if err := tw.WriteHeader(h); err != nil {
			pr.CloseWithError(err)
			return err
		}
		if _, err := io.Copy(tw, tr); err != nil {
			pr.CloseWithError(err)
			return err
		}
	}
}

// dockerCopyArchive is the single docker copy of a container start. Package
// variable so tests can count calls and capture the stream without Docker.
var dockerCopyArchive = func(ctx context.Context, containerID string, archive io.Reader) error {
	cmd := exec.CommandContext(ctx, "docker", "cp", "-", containerID+":/")
	cmd.Stdin = archive
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("copying start-up archive to container: %s: %w", strings.TrimSpace(stderr.String()), err)
	}
	// docker cp can skip entries (tarslip protection, ENOSPC) and still exit 0.
	if s := strings.TrimSpace(stderr.String()); s != "" {
		return fmt.Errorf("copying start-up archive to container: %s", s)
	}
	return nil
}

// sendStartArchive builds the archive and issues exactly one copy. A build
// error closes the pipe with that error, so docker cp sees a broken stream
// and fails rather than accepting a truncated archive.
func sendStartArchive(ctx context.Context, containerID string, in startArchiveInput) error {
	return SendStartArchiveVia(ctx, containerID, in, dockerCopyArchive)
}

// StartArchiveInput and SendStartArchiveVia are the seam the BDD features use
// to exercise the single-archive start without a Docker daemon: cp stands in
// for the one docker copy.
type StartArchiveInput = startArchiveInput

// RequireRegularFile fails unless p is a regular file and not a symlink; the
// host calls it on files a container wrote before reading or publishing them.
func RequireRegularFile(p string) error { return requireRegularFile(p) }

func SendStartArchiveVia(ctx context.Context, containerID string, in StartArchiveInput, cp func(ctx context.Context, containerID string, archive io.Reader) error) error {
	pr, pw := io.Pipe()
	buildErr := make(chan error, 1)
	go func() {
		err := buildStartArchive(pw, in)
		pw.CloseWithError(err)
		buildErr <- err
	}()
	cpErr := cp(ctx, containerID, pr)
	pr.Close()
	if err := <-buildErr; err != nil {
		return fmt.Errorf("building start-up archive: %w", err)
	}
	return cpErr
}

// collectAuthFiles returns the auth files for the container. Autonomous runs
// get credentials plus the auth keys of settings.json only; consoles get all
// three files unchanged.
func collectAuthFiles(claudeDir string, interactive bool, containerID string) map[string][]byte {
	files := map[string][]byte{}
	for _, name := range []string{".credentials.json", "settings.json", "settings.local.json"} {
		data, err := os.ReadFile(filepath.Join(claudeDir, name))
		if err != nil {
			continue
		}
		if !interactive {
			if name == "settings.local.json" {
				continue
			}
			if name == "settings.json" {
				var kept []string
				data, kept = filterAgentSettings(data)
				log.Printf("runtime.Start: settings.json for %s reduced to auth keys %v (autonomous run)", containerID, kept)
			}
		}
		files[name] = data
	}
	return files
}
