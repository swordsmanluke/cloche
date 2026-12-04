package grpc

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/images"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// containerPoolKey builds the container pool key for one (container id,
// image) pair of an attempt: "<attempt>:<container id>:<image name>". Both
// DaemonExecutor and the resume pre-start in server.go build keys here, so
// the engine reuses a pre-started session instead of starting a second
// container. imageName comes from poolImageName.
func containerPoolKey(attemptID, containerID, imageName string) string {
	return attemptID + ":" + containerID + ":" + imageName
}

// splitPoolKey is the inverse of containerPoolKey. The image name is last
// because a raw Docker reference may itself contain ':' ("alpine:3.20").
func splitPoolKey(key string) (attemptID, containerID, imageName string) {
	parts := strings.SplitN(key, ":", 3)
	for len(parts) < 3 {
		parts = append(parts, "")
	}
	return parts[0], parts[1], parts[2]
}

// stepImageRef returns the `container { image }` value in effect for step:
// the step's own container.image when set, else workflowImageRef. "" means
// the project's default image. step may be nil (workflow level only).
func stepImageRef(wf *domain.Workflow, step *domain.Step, allWFs map[string]*domain.Workflow) string {
	if step != nil {
		if ref := step.Config["container.image"]; ref != "" {
			return ref
		}
	}
	return workflowImageRef(wf, allWFs)
}

// resolveImageTemplate substitutes every `{{ $key }}` in a container
// { image } value (ref) with the run KV value kv reports for key. A ref
// without a template is returned unchanged (kv is not consulted). The first
// key kv reports unset fails the whole ref, so the step fails before any
// container starts:
//
//	image "{{ $image }}": KV key "image" is not set
//
// A nil kv reports every key unset. A KV read error fails the ref too.
func resolveImageTemplate(ctx context.Context, ref string, kv ports.KVReader) (string, error) {
	var unset string
	var readErr error
	out := images.TemplatePattern.ReplaceAllStringFunc(ref, func(m string) string {
		if unset != "" || readErr != nil {
			return m
		}
		key := images.TemplatePattern.FindStringSubmatch(m)[1]
		if kv == nil {
			unset = key
			return m
		}
		v, ok, err := kv.Get(ctx, key)
		switch {
		case err != nil:
			readErr = fmt.Errorf("image %q: reading KV key %q: %w", ref, key, err)
		case !ok:
			unset = key
		}
		return v
	})
	if readErr != nil {
		return "", readErr
	}
	if unset != "" {
		return "", fmt.Errorf("image %q: KV key %q is not set", ref, unset)
	}
	return out, nil
}

// workflowImageRef returns wf's container.image. A workflow that declares
// no image but shares its container id with workflows that all declare the
// same one (cross-workflow validation case (b)) uses theirs, so it keeps
// sharing their container as it did before pool keys named the image.
func workflowImageRef(wf *domain.Workflow, allWFs map[string]*domain.Workflow) string {
	if ref := wf.Config["container.image"]; ref != "" {
		return ref
	}
	inherited := ""
	for _, other := range allWFs {
		if other == nil || other.Location != domain.LocationContainer || other.ContainerID() != wf.ContainerID() {
			continue
		}
		ref := other.Config["container.image"]
		if ref == "" {
			continue
		}
		if inherited != "" && inherited != ref {
			return "" // siblings disagree: no single image to inherit
		}
		inherited = ref
	}
	return inherited
}

// poolImageName names a resolved image in a pool key: the declared image
// name ("default" for .cloche/Dockerfile) or, for a raw Docker reference,
// the reference itself. It does not depend on the project image tag, which
// differs between a fresh run and a resume from a committed image.
func poolImageName(spec ports.ImageSpec) string {
	if spec.Name != "" {
		return spec.Name
	}
	return spec.Tag
}

// WorkspaceSyncer copies /workspace from the container that ran the previous
// step of a container id (the owner) into the container about to run the
// next one, when the two differ because the steps use different images.
// DaemonExecutor calls Sync before such a step and makes the target the
// owner only when Sync succeeds.
type WorkspaceSyncer interface {
	Sync(ctx context.Context, ownerContainerID, targetContainerID string) error
}

// workspaceDir is the directory a sync copies between containers.
const workspaceDir = "/workspace"

// poolWorkspaceSyncer is the production WorkspaceSyncer. A sync is a plain
// full copy (CLOCHE-A203, no size cap):
//
//  1. stream the owner's /workspace into a host temp file (CopyTarFrom);
//  2. empty the target's /workspace, so deletions carry over;
//  3. stream the archive in (CopyTarTo), rebased so its entries land
//     inside /workspace rather than replacing the directory itself;
//  4. give the copied files /workspace's owner (docker cp writes as root).
//
// The owner is only read, so a failure at any point leaves it intact. The
// temp file means the target is emptied only once the whole archive exists.
// Nothing from the archive is written to the host filesystem: the temp file
// is an opaque tar stream that only ever goes back into a container.
type poolWorkspaceSyncer struct {
	pool *docker.ContainerPool
}

// NewWorkspaceSyncer returns the production WorkspaceSyncer, which copies
// /workspace between containers through pool's runtime.
func NewWorkspaceSyncer(pool *docker.ContainerPool) WorkspaceSyncer {
	return poolWorkspaceSyncer{pool: pool}
}

func (s poolWorkspaceSyncer) Sync(ctx context.Context, ownerContainerID, targetContainerID string) error {
	if s.pool == nil {
		return fmt.Errorf("workspace sync: no container pool")
	}
	tmp, err := os.CreateTemp("", "cloche-workspace-sync-*.tar")
	if err != nil {
		return fmt.Errorf("workspace sync: creating temp file: %w", err)
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()

	if err := s.pool.CopyTarFrom(ctx, ownerContainerID, workspaceDir, tmp); err != nil {
		return fmt.Errorf("workspace sync: CopyTarFrom %s: %w", ownerContainerID, err)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("workspace sync: rewinding archive: %w", err)
	}
	if err := s.pool.EmptyDir(ctx, targetContainerID, workspaceDir); err != nil {
		return fmt.Errorf("workspace sync: emptying %s:%s: %w", targetContainerID, workspaceDir, err)
	}

	pr, pw := io.Pipe()
	rebased := make(chan error, 1)
	go func() {
		err := rebaseTar(tmp, pw, workspaceDir)
		pw.CloseWithError(err)
		rebased <- err
	}()
	copyErr := s.pool.CopyTarTo(ctx, targetContainerID, pr, workspaceDir)
	pr.CloseWithError(errors.New("workspace sync: copy-in ended")) // unblock the writer if CopyTarTo stopped early
	rebaseErr := <-rebased
	if copyErr != nil {
		return fmt.Errorf("workspace sync: CopyTarTo %s: %w", targetContainerID, copyErr)
	}
	if rebaseErr != nil {
		return fmt.Errorf("workspace sync: reading archive from %s: %w", ownerContainerID, rebaseErr)
	}
	if err := s.pool.MatchDirOwner(ctx, targetContainerID, workspaceDir); err != nil {
		return fmt.Errorf("workspace sync: fixing file owners in %s: %w", targetContainerID, err)
	}
	return nil
}

// rebaseTar copies the tar archive in r, taken of dir with `docker cp`, to
// w with the leading base(dir)/ component stripped from every entry, and
// drops the entry for dir itself. `docker cp <id>:/workspace -` names
// entries "workspace/..."; rebased, they extract into dir instead of over
// it. Hard-link targets are rebased too. An entry outside base(dir)/ is an
// error.
//
// A relative symlink whose target lies outside dir is made absolute
// (/workspace/a/l -> ../../etc/x becomes /etc/x): docker cp refuses to
// extract a symlink that resolves outside the extraction directory
// ("invalid symlink"), which would fail the whole sync. dir has the same
// path in every container, so the link still points at the same place.
func rebaseTar(r io.Reader, w io.Writer, dir string) error {
	top := path.Base(dir)
	tr := tar.NewReader(r)
	tw := tar.NewWriter(w)
	rebase := func(name string) (string, bool) {
		name = strings.TrimPrefix(name, "./")
		if name == top || name == top+"/" {
			return "", true
		}
		rest, ok := strings.CutPrefix(name, top+"/")
		return rest, ok
	}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name, ok := rebase(hdr.Name)
		if !ok {
			return fmt.Errorf("archive entry %q is outside %s/", hdr.Name, top)
		}
		if name == "" {
			continue // the directory itself
		}
		hdr.Name = name
		if hdr.Typeflag == tar.TypeLink {
			link, ok := rebase(hdr.Linkname)
			if !ok || link == "" {
				return fmt.Errorf("archive hard link %q -> %q is outside %s/", hdr.Name, hdr.Linkname, top)
			}
			hdr.Linkname = link
		}
		if hdr.Typeflag == tar.TypeSymlink && !path.IsAbs(hdr.Linkname) {
			target := path.Join(dir, path.Dir(name), hdr.Linkname)
			if target != dir && !strings.HasPrefix(target, dir+"/") {
				hdr.Linkname = target
			}
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if _, err := io.Copy(tw, tr); err != nil {
			return err
		}
	}
	return tw.Close()
}
