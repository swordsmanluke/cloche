package ports

import (
	"context"
	"errors"
	"io"
	"path"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
)

type ContainerStatus struct {
	Running    bool
	ExitCode   int
	FinishedAt time.Time
}

// PushSeed names the base commit a container's /workspace is seeded with by
// git push (see docker.SeedWorkspace), instead of a host copy of the project.
type PushSeed struct {
	RepoDir string // live repository the commit's objects are read from
	BaseSHA string // the run's committed base
	Branch  string // branch to check out in the container; "" = a default name
	// Nested are the selected nested [[repositories]] checkouts, each pushed
	// into its own repository at /workspace/<Path>. The outer repository cannot
	// see them: their paths are untracked or ignored there.
	Nested []PushSeedRepo
	// Hidden reports whether a project-relative tracked path is withheld from
	// the container (the run's exclude/copy-only filter). A later deepen sends
	// the history through the same filter. Nil = nothing hidden. Host-side
	// only; never serialised.
	Hidden func(rel string) bool
}

// CommitFor returns the base commit of the repository at the project-relative
// subPath ("" or "." = the project root), or "" when the seed does not carry
// that repository. Safe on a nil seed.
func (s *PushSeed) CommitFor(subPath string) string {
	if s == nil {
		return ""
	}
	want := path.Clean(subPath) // "" cleans to "."
	if want == "." {
		return s.BaseSHA
	}
	for _, n := range s.Nested {
		if path.Clean(n.Path) == want {
			return n.BaseSHA
		}
	}
	return ""
}

// Deepener turns a shallow /workspace into a full-history one in place: it
// brings the base commit's real history into the container and removes the
// shallow marker, leaving the working tree, index and commits made in the
// container untouched. Called at most once per workspace, before the first
// step of a workflow with git_history = "full" (see grpc.DeepenGate).
type Deepener interface {
	Deepen(ctx context.Context, containerID string, seed *PushSeed) error
}

// PushSeedRepo is one nested repository of a PushSeed.
type PushSeedRepo struct {
	Path    string // project-relative checkout path, slash separated
	RepoDir string // live nested repository the commit's objects are read from
	BaseSHA string
	Branch  string
}

type ContainerConfig struct {
	Image        string
	WorkflowName string
	ProjectDir   string
	// HostProjectDir is the live project root on the host, used as the source
	// for the .cloche/runs/<run-id> bind mount, which carries untracked runtime
	// state (task_prompt.md etc.). Required for a resume from a committed
	// image, which has no ProjectDir. Falls back to ProjectDir when empty.
	HostProjectDir string
	// SeedPush, when set, seeds /workspace by pushing BaseSHA into the started
	// container; ProjectDir is then the live project root, read only for
	// overrides and .clocheinclude files. Tracked paths hidden
	// by ExcludePaths or CopyOnly are left out of the pushed
	// tree (a filtered pack of the base commit, sparse-checked out). Required whenever ProjectDir is set: the runtime
	// fails such a start without it rather than copy the live tree. Resumed
	// containers (no ProjectDir) already hold their workspace.
	SeedPush     *PushSeed
	NetworkAllow []string
	RunID        string
	TaskID       string   // task ID for runtime state paths (.cloche/runs/<task-id>/)
	AttemptID    string   // attempt ID for unique container naming
	Cmd          []string // override container command; defaults to ["cloche-agent", WorkflowName]
	Prompt       string   // prompt text to write into .cloche/runs/<task-id>/prompt.txt in container
	Env          []string // extra KEY=VALUE environment for the container
	// ExtraDirs are host directories copied into the container after the
	// project files and overrides (e.g. local-path modules outside the
	// project root).
	ExtraDirs []ExtraDir
	// ExcludePaths are project-relative directories left out of the
	// workspace copy: the [[repositories]]
	// checkouts the run didn't select.
	ExcludePaths []string
	// CopyOnly, when set, limits the workspace copy to these project-relative
	// paths: the run's repos and the project's cloche files, for a run that
	// doesn't include the root repo.
	CopyOnly []string
	// SubsetScopes narrows a repository to a path set: the key is the repo's
	// project-relative checkout ("" = the project root), the value the
	// repo-relative paths it keeps. Other tracked paths of it, apart from files
	// at its root, are left out of the pushed tree like ExcludePaths.
	SubsetScopes map[string][]string
	// RepoPaths are the project-relative nested [[repositories]] checkouts,
	// where .clocheinclude looks for untracked and ignored files in addition
	// to the project root repo.
	RepoPaths   []string
	Interactive bool // allocate TTY and keep stdin open (-it flags)
	// Locked, when set, runs the container in the locked-down profile used
	// by DRAs: read-only project, narrow enforced network.
	Locked *LockedConfig
	// DRA, when set, names the DRA this container is a wake-up of. The runtime
	// then gives the container a credential for the daemon's DRA API (see
	// internal/draauth), tied to this run, the project and the DRA's name.
	DRA string
	// Volumes are extra "source:/container/path" mounts the daemon itself
	// chose (e.g. a DRA's named session volume). Unlike CLOCHE_EXTRA_MOUNTS
	// they apply to locked containers too.
	Volumes []string
	// ImageSpec, when set, tells the container pool how to obtain Image
	// (build a declared image or pull a raw reference) before starting the
	// container. Nil means Image is used as-is.
	ImageSpec *ImageSpec
	// Services are the support containers (the workflow's service blocks)
	// the pool starts once per attempt, before the attempt's first
	// container. Empty for workflows without services.
	Services []domain.Service
	// Network is the per-attempt Docker network ("cloche-<attempt>") the
	// services and every agent container of the attempt join. Set only when
	// Services is non-empty.
	Network string
	// ServiceImages holds the resolved image of each service, by service
	// name: a declared image (built when stale) or a raw reference (pulled
	// when missing). A service without an entry runs its Image as written.
	ServiceImages map[string]ImageSpec
	// KeepContainer is the run's --keep-container flag. Services started
	// for such a run are labelled cloche.keep=true so a daemon-restart sweep
	// leaves them alone.
	KeepContainer bool
	// RunLogDir is the attempt's log directory (.cloche/logs/<task>/<attempt>).
	// Daemon-side lines about the attempt's services are appended to its
	// full.log. Empty means they go to the daemon log only.
	RunLogDir string
	// GitHistory is the workflow's resolved clone depth ("shallow" or
	// "full"; empty means shallow). It selects the clone depth of the
	// snapshot the container is seeded from.
	GitHistory string
}

// LockedConfig is the locked-down container profile (autonomous-loop design,
// Part 5; CLOCHE-A118).
type LockedConfig struct {
	// WritablePaths are the only project-relative paths the agent user can
	// write (a DRA's own notes.md). Everything else under /workspace is
	// root-owned and not writable. Created empty if absent.
	WritablePaths []string
	// AllowHosts are "host[:port]" (port defaults to 443) destinations
	// reachable through the egress proxy, e.g. the model API.
	AllowHosts []string
	// ForwardAddrs are "host:port" TCP endpoints on the Docker host
	// (the daemon's gRPC port, Saga's port) relayed through the egress
	// sidecar on the same port number.
	ForwardAddrs []string
}

// ExtraDir copies the host directory Src to Dst (relative to /workspace).
type ExtraDir struct {
	Src string
	Dst string
}

type ContainerRuntime interface {
	Start(ctx context.Context, cfg ContainerConfig) (containerID string, err error)
	Stop(ctx context.Context, containerID string) error
	AttachOutput(ctx context.Context, containerID string) (io.ReadCloser, error)
	Wait(ctx context.Context, containerID string) (exitCode int, err error)
	CopyFrom(ctx context.Context, containerID string, srcPath, dstPath string) error
	Logs(ctx context.Context, containerID string) (string, error)
	Remove(ctx context.Context, containerID string) error
	Inspect(ctx context.Context, containerID string) (*ContainerStatus, error)
	// Attach connects to a running container's stdin/stdout/stderr for
	// bidirectional I/O. Requires the container to have been started with
	// Interactive=true in its ContainerConfig.
	Attach(ctx context.Context, containerID string) (io.ReadWriteCloser, error)
}

// ImageSpec says how to obtain a container image. A spec with a Name (a
// declared `image` block, or "default" for .cloche/Dockerfile) is built from
// Dockerfile, Context and Args when stale and tagged Tag. A spec without a
// Name is a raw Docker reference in Tag: pulled if missing, never built.
// Build specs come from internal/images.Resolve.
type ImageSpec struct {
	Tag        string
	Name       string
	Dockerfile string            // absolute path; build specs only
	Context    string            // absolute build context dir; build specs only
	Args       map[string]string // --build-arg NAME=value; build specs only
}

// Built reports whether Cloche builds this image (as opposed to pulling a
// raw Docker reference).
func (s ImageSpec) Built() bool { return s.Name != "" }

// ImageEnsurer is an optional interface that a ContainerRuntime may implement
// to make spec's image available: build it when its Dockerfile or build args
// changed since the last build, or pull a raw reference that is missing.
type ImageEnsurer interface {
	EnsureImage(ctx context.Context, projectDir string, spec ImageSpec) error
}

// ImageEnsurerWithOutput is an optional extension of ImageEnsurer for runtimes
// that can stream the underlying `docker build` (or `docker pull`) output.
// onLine is called once per line of combined stdout/stderr as it runs; it may
// be nil, in which case output is only mirrored to the daemon's own stderr.
// built reports whether a build actually ran, as opposed to the image already
// being up-to-date (a pull is not a build).
type ImageEnsurerWithOutput interface {
	ImageEnsurer
	EnsureImageWithOutput(ctx context.Context, projectDir string, spec ImageSpec, onLine func(line string)) (built bool, err error)
}

// ContainerCommitter is an optional interface for creating an image from a
// stopped container's filesystem state. Used for resume: the committed image
// preserves all step outputs and workspace changes from the failed run.
type ContainerCommitter interface {
	Commit(ctx context.Context, containerID string) (imageID string, err error)
}

// ContainerCopier is an optional interface for copying files into a container.
// Used to inject updated scripts before resuming a run.
type ContainerCopier interface {
	CopyTo(ctx context.Context, containerID string, srcPath, dstPath string) error
}

// TerminalResizer is an optional interface for resizing the pseudo-TTY of an
// interactive container. Used to forward SIGWINCH events from the CLI.
type TerminalResizer interface {
	ResizeTerminal(ctx context.Context, containerID string, rows, cols int) error
}

// ErrContainerNotFound is wrapped by Inspect and ContainerSize errors when the
// container no longer exists, as opposed to the runtime failing to answer.
var ErrContainerNotFound = errors.New("container not found")

// ContainerSizer is an optional interface for querying the disk a container
// takes up: its writable layer, which is what removing it frees. The image
// underneath is shared and not counted.
type ContainerSizer interface {
	ContainerSize(ctx context.Context, containerID string) (sizeBytes int64, err error)
}

// StartTimingsRecorder persists the phase timings of one container start,
// keyed by the run it belongs to.
type StartTimingsRecorder interface {
	SaveStartTimings(ctx context.Context, runID string, t domain.StartTimings) error
}
