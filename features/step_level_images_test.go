package features_test

// Step definitions for features/step_level_images.feature (wrapped_cloche-xoc,
// Multi-image 2/5: step-level images with workspace sync).
//
// Steps parse real .cloche files (image blocks, workflow- and step-level
// container { image }) and run them through the real DaemonExecutor, engine,
// ContainerPool and workspace syncer; the resume scenario goes through the
// daemon's resume RPC. Only Docker is faked:
//   - simgRuntime: each "container" is an in-process agent with an in-memory
//     filesystem seeded from the project (the start-up project copy). It
//     answers every step with success after running the step's scripted file
//     action, records which container ran it, and implements the tar and
//     directory operations the real sync uses, with forced failures.
//   - spyWorkspaceSyncer records each sync in the same event log, so a
//     scenario can see which step each sync preceded, then runs the real one.
//   - fakeExtractResults stands in for the fetch: it commits the extracted
//     container's in-memory /workspace to the real git worktree branch.
//
// The one exception is the L3 scenario, which runs the real sync against
// real Docker containers (step_level_images_docker_test.go).

import (
	"archive/tar"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/host"
	"github.com/swordsmanluke/cloche/internal/images"
	"github.com/swordsmanluke/cloche/internal/ports"
)

func init() { registerScenarios(initStepLevelImagesScenarios) }

// simgProjectImage is the project's default image tag; declared images are
// tagged images.Tag(simgProjectImage, name).
const simgProjectImage = "simg-proj:latest"

// simgEvent is one entry of the ordered log the runtime and syncer share:
// a step dispatched to a container, or a workspace sync between two.
type simgEvent struct {
	step      string            // step name; "" for a sync
	container string            // container that ran the step
	resume    bool              // ExecuteStep asked to continue the previous session
	from, to  string            // sync: owner -> target container
	config    map[string]string // the step config the agent received
}

// simgRuntime is a fake container runtime. Start records the image and
// connects an agent that answers every step with "success".
type simgRuntime struct {
	pool *docker.ContainerPool

	mu     sync.Mutex
	n      int
	images map[string]string // container id -> image tag it started from
	order  []string          // container ids in start order
	stops  map[string]chan struct{}
	events []simgEvent

	files     map[string]map[string]string // container id -> /workspace path -> contents
	afterStep map[string]map[string]string // container id -> files after its last step
	actions   map[string]simgAction        // step name -> what the step does to /workspace
	seen      map[string][]string          // step name -> /workspace paths it observed
	removed   map[string]bool
	failOp    string // runtime operation that fails ("CopyTarFrom", "CopyTarTo")

	holds       map[string]func() // step name -> blocks before the step's result is sent
	serveOutput bool              // CopyFrom copies out /workspace/.cloche/output
}

// simgAction is what a step's agent does to its container's /workspace
// (paths relative to it); it returns what the step observed.
type simgAction func(ws map[string]string) []string

func newSimgRuntime() *simgRuntime {
	r := &simgRuntime{
		images: map[string]string{}, stops: map[string]chan struct{}{},
		files: map[string]map[string]string{}, afterStep: map[string]map[string]string{},
		actions: map[string]simgAction{}, seen: map[string][]string{}, removed: map[string]bool{},
	}
	r.pool = docker.NewContainerPool(r)
	return r
}

// projectFiles reads dir as a container start-up copy would: every file
// except git metadata, keyed by its path relative to dir.
func projectFiles(dir string) map[string]string {
	out := map[string]string{}
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == ".gitworktrees") {
			return filepath.SkipDir
		}
		if d.Type().IsRegular() {
			b, _ := os.ReadFile(p)
			rel, _ := filepath.Rel(dir, p)
			out[filepath.ToSlash(rel)] = string(b)
		}
		return nil
	})
	return out
}

func copyFiles(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func (r *simgRuntime) Start(_ context.Context, cfg ports.ContainerConfig) (string, error) {
	r.mu.Lock()
	r.n++
	id := fmt.Sprintf("simg-container-%d", r.n)
	r.images[id] = cfg.Image
	r.order = append(r.order, id)
	r.stops[id] = make(chan struct{})
	r.files[id] = projectFiles(cfg.ProjectDir)
	r.mu.Unlock()
	go r.pool.NotifyReadyWithStream(id, func(m *pb.DaemonMessage) error {
		es := m.GetExecuteStep()
		if es == nil {
			return nil
		}
		r.mu.Lock()
		r.events = append(r.events, simgEvent{step: es.StepName, container: id, resume: es.Resume, config: es.Config})
		if act := r.actions[es.StepName]; act != nil {
			r.seen[es.StepName] = act(r.files[id])
		}
		r.afterStep[id] = copyFiles(r.files[id])
		hold := r.holds[es.StepName]
		r.mu.Unlock()
		go func() {
			if hold != nil {
				hold()
			}
			r.pool.DeliverResult(id, &pb.StepResult{RequestId: es.RequestId, Result: "success"})
		}()
		return nil
	})
	return id, nil
}

func (r *simgRuntime) Stop(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ch, ok := r.stops[id]; ok {
		close(ch)
		delete(r.stops, id)
	}
	return nil
}

func (r *simgRuntime) Wait(ctx context.Context, id string) (int, error) {
	r.mu.Lock()
	ch := r.stops[id]
	r.mu.Unlock()
	if ch == nil {
		return 0, nil
	}
	select {
	case <-ch:
		return 0, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func (r *simgRuntime) AttachOutput(context.Context, string) (io.ReadCloser, error) { return nil, nil }
func (r *simgRuntime) CopyFrom(_ context.Context, id, src, dst string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.serveOutput || src != "/workspace/.cloche/output/." {
		return nil
	}
	for name, content := range r.files[id] {
		rel, ok := strings.CutPrefix(name, ".cloche/output/")
		if !ok {
			continue
		}
		path := filepath.Join(dst, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}
func (r *simgRuntime) Logs(context.Context, string) (string, error) { return "", nil }

func (r *simgRuntime) Remove(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.removed[id] = true
	return nil
}

func (r *simgRuntime) forced(op string) error {
	if r.failOp == op {
		return fmt.Errorf("simg runtime: forced %s failure", op)
	}
	return nil
}

// CopyTarFrom archives the container's /workspace with entries named
// "workspace/<rel>", as `docker cp <id>:/workspace -` does.
func (r *simgRuntime) CopyTarFrom(_ context.Context, id, src string, w io.Writer) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.forced("CopyTarFrom"); err != nil {
		return err
	}
	if src != "/workspace" {
		return fmt.Errorf("simg runtime: CopyTarFrom %s not supported", src)
	}
	tw := tar.NewWriter(w)
	if err := tw.WriteHeader(&tar.Header{Name: "workspace/", Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
		return err
	}
	for rel, body := range r.files[id] {
		if err := tw.WriteHeader(&tar.Header{Name: "workspace/" + rel, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}); err != nil {
			return err
		}
		if _, err := io.WriteString(tw, body); err != nil {
			return err
		}
	}
	return tw.Close()
}

// CopyTarTo extracts the archive under dst, as `docker cp - <id>:dst` does.
func (r *simgRuntime) CopyTarTo(_ context.Context, id string, rd io.Reader, dst string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.forced("CopyTarTo"); err != nil {
		return err
	}
	tr := tar.NewReader(rd)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			return err
		}
		rel, ok := strings.CutPrefix(path.Join(dst, hdr.Name), "/workspace/")
		if hdr.Typeflag == tar.TypeReg && ok {
			r.files[id][rel] = string(body)
		}
	}
}

func (r *simgRuntime) EmptyDir(_ context.Context, id, dir string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if dir != "/workspace" {
		return fmt.Errorf("simg runtime: EmptyDir %s not supported", dir)
	}
	r.files[id] = map[string]string{}
	return nil
}

func (r *simgRuntime) MatchDirOwner(context.Context, string, string) error { return nil }
func (r *simgRuntime) Inspect(context.Context, string) (*ports.ContainerStatus, error) {
	return &ports.ContainerStatus{}, nil
}
func (r *simgRuntime) Attach(context.Context, string) (io.ReadWriteCloser, error) { return nil, nil }

// spyWorkspaceSyncer records each sync in the runtime's event log, then runs
// the production syncer against the fake runtime.
type spyWorkspaceSyncer struct {
	rt   *simgRuntime
	next adaptgrpc.WorkspaceSyncer
}

func (s spyWorkspaceSyncer) Sync(ctx context.Context, owner, target string) error {
	s.rt.mu.Lock()
	s.rt.events = append(s.rt.events, simgEvent{from: owner, to: target})
	s.rt.mu.Unlock()
	return s.next.Sync(ctx, owner, target)
}

// simgSeed is the seed the daemon pins for a run of the project at root. An
// executor without one never publishes a result.
// The error is dropped because a failed rev-parse leaves the SHA empty, so the
// scenarios that expect a result fail.
func simgSeed(root string) adaptgrpc.RepoSeed {
	sha, _ := simgGit(root, "rev-parse", "HEAD")
	return adaptgrpc.RepoSeed{SHA: strings.TrimSpace(sha), Branch: "main"}
}

// fakeExtractResults stands in for docker.ExtractResults: it replaces the
// files of a temporary checkout of the result branch with the container's
// in-memory /workspace and commits them to the branch. The checkout is the
// fake's own device; the daemon creates none.
func (r *simgRuntime) fakeExtractResults(_ context.Context, opts docker.ExtractOptions) (docker.ExtractResult, error) {
	r.mu.Lock()
	files := copyFiles(r.files[opts.ContainerID])
	r.mu.Unlock()
	tmp, err := os.MkdirTemp("", "simg-extract-")
	if err != nil {
		return docker.ExtractResult{}, err
	}
	defer os.RemoveAll(tmp)
	wt := filepath.Join(tmp, "wt")
	if _, err := simgGit(opts.RepoDir, "worktree", "add", "--detach", wt, opts.Branch); err != nil {
		return docker.ExtractResult{}, err
	}
	defer func() { _, _ = simgGit(opts.RepoDir, "worktree", "remove", "--force", wt) }()
	entries, err := os.ReadDir(wt)
	if err != nil {
		return docker.ExtractResult{}, err
	}
	for _, e := range entries {
		if e.Name() != ".git" {
			if err := os.RemoveAll(filepath.Join(wt, e.Name())); err != nil {
				return docker.ExtractResult{}, err
			}
		}
	}
	for rel, body := range files {
		p := filepath.Join(wt, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return docker.ExtractResult{}, err
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			return docker.ExtractResult{}, err
		}
	}
	if _, err := simgGit(wt, "add", "-A"); err != nil {
		return docker.ExtractResult{}, err
	}
	if _, err := simgGit(wt, "commit", "--allow-empty", "-m", "extract "+opts.RunID); err != nil {
		return docker.ExtractResult{}, err
	}
	sha, err := simgGit(wt, "rev-parse", "HEAD")
	if err != nil {
		return docker.ExtractResult{}, err
	}
	_, err = simgGit(opts.RepoDir, "update-ref", "refs/heads/"+opts.Branch, strings.TrimSpace(sha))
	return docker.ExtractResult{Branch: opts.Branch}, err
}

func simgGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-c", "user.name=simg", "-c", "user.email=simg@example.invalid"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %v: %s: %w", args, out, err)
	}
	return string(out), nil
}

type simgWorld struct {
	root   string
	rt     *simgRuntime
	wfs    []string // workflow names to run, in order
	resume bool     // run the executor in resume mode (continue sessions)

	store      *sqlite.Store
	startsSeen int // containers started before the action under test

	steps  []simgStep                // steps of the scenario's develop workflow, built up by Givens
	exec   *adaptgrpc.DaemonExecutor // executor of the last runAll
	runErr error                     // error of the last runAll's failing workflow
}

var simg *simgWorld

func (w *simgWorld) writeCloche(name, src string) error {
	return os.WriteFile(filepath.Join(w.root, ".cloche", name), []byte(src), 0o644)
}

// imageOf maps a scenario image name ("web") to the tag its container uses.
func simgTag(name string) string { return images.Tag(simgProjectImage, name) }

// simgStep is one step of a generated workflow.
type simgStep struct {
	name, image string // image "" = no step-level container { image }
	prompt      bool
}

// simgWorkflowSrc renders a container workflow whose steps run in order.
func simgWorkflowSrc(name, containerID, image string, steps []simgStep) string {
	var b strings.Builder
	fmt.Fprintf(&b, "workflow %s {\n  container {\n", name)
	if containerID != "" {
		fmt.Fprintf(&b, "    id = %q\n", containerID)
	}
	fmt.Fprintf(&b, "    image = %q\n  }\n", image)
	for _, s := range steps {
		fmt.Fprintf(&b, "  step %s {\n", s.name)
		if s.prompt {
			fmt.Fprintf(&b, "    prompt = %q\n", "do "+s.name)
		} else {
			b.WriteString("    run = \"true\"\n")
		}
		if s.image != "" {
			fmt.Fprintf(&b, "    container {\n      image = %q\n    }\n", s.image)
		}
		b.WriteString("    results = [success]\n  }\n")
	}
	for i, s := range steps {
		next := "done"
		if i+1 < len(steps) {
			next = steps[i+1].name
		}
		fmt.Fprintf(&b, "  %s:success -> %s\n", s.name, next)
	}
	b.WriteString("}\n")
	return b.String()
}

// ── Setup ───────────────────────────────────────────────────────────────

func simgProjectDeclaringImages(a, b string) error {
	root, err := os.MkdirTemp("", "simg-*")
	if err != nil {
		return err
	}
	simg = &simgWorld{root: root, rt: newSimgRuntime()}
	if err := os.MkdirAll(filepath.Join(root, ".cloche"), 0o755); err != nil {
		return err
	}
	return simg.writeCloche("project.cloche", fmt.Sprintf(
		"image %s {\n  dockerfile = \".cloche/%s.Dockerfile\"\n}\n\nimage %s {\n  dockerfile = \".cloche/%s.Dockerfile\"\n}\n", a, a, b, b))
}

// ── Actions ─────────────────────────────────────────────────────────────

// runAll runs every scenario workflow, in order, in one attempt.
func (w *simgWorld) runAll() error {
	allWFs, err := host.FindAllWorkflows(w.root)
	if err != nil {
		return err
	}
	exec := adaptgrpc.NewDaemonExecutor(adaptgrpc.DaemonExecutorConfig{
		Pool:            w.rt.pool,
		ProjectDir:      w.root,
		AttemptID:       "simg1",
		Image:           simgProjectImage,
		AllWFs:          allWFs,
		ResumeMode:      w.resume,
		WorkspaceSyncer: spyWorkspaceSyncer{rt: w.rt, next: adaptgrpc.NewWorkspaceSyncer(w.rt.pool)},
		ExtractResults:  w.rt.fakeExtractResults,
		ContainerSeed:   simgSeed(w.root),
	})
	w.exec = exec
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	succeeded := true
	defer func() { exec.Close(succeeded) }()
	for _, name := range w.wfs {
		wf, ok := allWFs[name]
		if !ok {
			return fmt.Errorf("workflow %q not found", name)
		}
		run, err := engine.New(exec).Run(ctx, wf)
		if err != nil {
			succeeded = false
			return fmt.Errorf("running %s: %w", name, err)
		}
		if run.State != domain.RunStateSucceeded {
			succeeded = false
			return fmt.Errorf("workflow %s ended %s", name, run.State)
		}
	}
	return nil
}

// ── Checks ──────────────────────────────────────────────────────────────

func (w *simgWorld) snapshot() ([]simgEvent, map[string]string, []string) {
	w.rt.mu.Lock()
	defer w.rt.mu.Unlock()
	imgs := make(map[string]string, len(w.rt.images))
	for k, v := range w.rt.images {
		imgs[k] = v
	}
	return append([]simgEvent(nil), w.rt.events...), imgs, append([]string(nil), w.rt.order...)
}

// stepEvent returns the dispatch of step, or false.
func (w *simgWorld) stepEvent(step string) (simgEvent, bool) {
	events, _, _ := w.snapshot()
	for _, e := range events {
		if e.step == step {
			return e, true
		}
	}
	return simgEvent{}, false
}

// syncedBefore returns, for each sync, the sync and the step dispatched next.
func (w *simgWorld) syncedBefore() map[string]simgEvent {
	events, _, _ := w.snapshot()
	out := map[string]simgEvent{}
	for i, e := range events {
		if e.step != "" {
			continue
		}
		for _, next := range events[i+1:] {
			if next.step != "" {
				out[next.step] = e
				break
			}
		}
	}
	return out
}

// ── Resume (daemon resume RPC → resume pre-start in server.go) ──────────

func initStepLevelImagesScenarios(ctx *godog.ScenarioContext) {
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		simgDockerCleanup()
		if simg != nil {
			if simg.store != nil {
				simg.store.Close()
			}
			os.RemoveAll(simg.root)
			simg = nil
		}
		return c, nil
	})

	// ── Shared setup / actions (L1) ──────────────────────────────────────
	ctx.Step(`^a simg project declaring images "([^"]*)" and "([^"]*)"$`, simgProjectDeclaringImages)

	// ── L1: per-image containers, sync hook, sessions, resume ───────────

	// ── L2: real sync, owner-based extraction, failure, cleanup ─────────

	// ── L3: real Docker ─────────────────────────────────────────────────
	ctx.Step(`^simg docker containers running images "([^"]*)" and "([^"]*)" for one container id$`, simgDockerContainers)
	ctx.Step(`^the simg docker "([^"]*)" container's workspace has a new file and a deleted file$`, simgDockerEdits)
	ctx.Step(`^the simg docker workspace is synced from "([^"]*)" to "([^"]*)"$`, simgDockerSync)
	ctx.Step(`^the simg docker "([^"]*)" container's workspace matches the "([^"]*)" container's$`, simgDockerMatches)
	ctx.Step(`^the simg docker "([^"]*)" container's workspace files belong to the agent user$`, simgDockerOwners)
}

// ── L2: real sync, owner-based extraction, failure, cleanup ─────────────

// addStep appends a step to the scenario's develop workflow (on the first
// step's image) and rewrites it.
func (w *simgWorld) addStep(name, image string, act simgAction) error {
	w.steps = append(w.steps, simgStep{name: name, image: image})
	if act != nil {
		w.rt.mu.Lock()
		w.rt.actions[name] = act
		w.rt.mu.Unlock()
	}
	w.wfs = []string{"develop"}
	return w.writeCloche("develop.cloche", simgWorkflowSrc("develop", "", w.steps[0].image, w.steps))
}

// writeProjectFile adds a file to the project root, which every container's
// start-up copy includes.
func (w *simgWorld) writeProjectFile(name, body string) error {
	return os.WriteFile(filepath.Join(w.root, name), []byte(body), 0o644)
}

// containerFor returns the one container started on image.
func (w *simgWorld) containerFor(image string) (string, error) {
	_, imgs, order := w.snapshot()
	var found []string
	for _, id := range order {
		if imgs[id] == simgTag(image) {
			found = append(found, id)
		}
	}
	if len(found) != 1 {
		return "", fmt.Errorf("%d %s containers started (%v), want 1", len(found), image, found)
	}
	return found[0], nil
}
