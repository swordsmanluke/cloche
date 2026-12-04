package grpc

import (
	"context"
	"log"
	"strings"

	"github.com/swordsmanluke/cloche/internal/domain"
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

// loggingWorkspaceSyncer is the production WorkspaceSyncer for now: it only
// logs the switch, so a step in a new image container sees that container's
// own start-up copy of the project, not the previous step's edits.
//
// TODO(wrapped_cloche-xoc.2): replace with the real sync — CopyTarFrom the
// owner's /workspace, empty the target's /workspace, CopyTarTo the target.
type loggingWorkspaceSyncer struct{}

func (loggingWorkspaceSyncer) Sync(_ context.Context, ownerContainerID, targetContainerID string) error {
	log.Printf("daemon executor: workspace sync %s -> %s (not implemented yet; target keeps its own workspace)", ownerContainerID, targetContainerID)
	return nil
}
