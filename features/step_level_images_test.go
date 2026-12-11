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
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"
	"google.golang.org/grpc/metadata"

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

var simgStepOnImage = regexp.MustCompile(`"([^"]+)" on "([^"]+)"`)
var simgQuoted = regexp.MustCompile(`"([^"]+)"`)

func simgList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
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

func simgWorkflowOnImageWithSteps(image, steps string) error {
	var parsed []simgStep
	if strings.Contains(steps, "no step-level image") {
		for _, m := range simgQuoted.FindAllStringSubmatch(steps, -1) {
			parsed = append(parsed, simgStep{name: m[1]})
		}
	} else {
		for _, m := range simgStepOnImage.FindAllStringSubmatch(steps, -1) {
			parsed = append(parsed, simgStep{name: m[1], image: m[2]})
		}
	}
	if len(parsed) == 0 {
		return fmt.Errorf("no steps parsed from %q", steps)
	}
	simg.wfs = []string{"develop"}
	return simg.writeCloche("develop.cloche", simgWorkflowSrc("develop", "", image, parsed))
}

func simgTwoWorkflowsSharingContainer(id, image string) error {
	simg.wfs = []string{"first", "second"}
	if err := simg.writeCloche("first.cloche", simgWorkflowSrc("first", id, image, []simgStep{{name: "one"}})); err != nil {
		return err
	}
	return simg.writeCloche("second.cloche", simgWorkflowSrc("second", id, image, []simgStep{{name: "two"}}))
}

// simgPromptStepsWorkflow runs in resume mode: the executor's resume flag is
// how an agent session carries over to the next prompt step (the in-container
// adapter continues its conversation), so it is what an image switch must
// turn off.
func simgPromptStepsWorkflow(first, firstImage, second, secondImage string) error {
	simg.wfs = []string{"develop"}
	simg.resume = true
	return simg.writeCloche("develop.cloche", simgWorkflowSrc("develop", "", firstImage, []simgStep{
		{name: first, image: firstImage, prompt: true},
		{name: second, image: secondImage, prompt: true},
	}))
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

func simgRunsWorkflowToCompletion() error { return simg.runAll() }
func simgRunsBothWorkflows() error        { return simg.runAll() }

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

func simgAttemptStartedContainers(n int) error {
	_, _, order := simg.snapshot()
	if len(order) != n {
		return fmt.Errorf("started %d containers %v, want %d", len(order), order, n)
	}
	return nil
}

func simgStepsRanInContainer(steps, image string) error {
	_, imgs, _ := simg.snapshot()
	want := simgTag(image)
	container := ""
	for _, s := range simgList(steps) {
		e, ok := simg.stepEvent(s)
		if !ok {
			return fmt.Errorf("step %q never ran", s)
		}
		if imgs[e.container] != want {
			return fmt.Errorf("step %q ran in %s (image %s), want image %s", s, e.container, imgs[e.container], want)
		}
		if container != "" && e.container != container {
			return fmt.Errorf("steps %s ran in different %s containers (%s, %s)", steps, image, container, e.container)
		}
		container = e.container
	}
	return nil
}

func simgNoSyncHappened() error {
	events, _, _ := simg.snapshot()
	for _, e := range events {
		if e.step == "" {
			return fmt.Errorf("unexpected workspace sync %s -> %s", e.from, e.to)
		}
	}
	return nil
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

func simgSyncsBeforeSteps(steps string) error {
	got := simg.syncedBefore()
	want := simgList(steps)
	if len(got) != len(want) {
		return fmt.Errorf("syncs happened before %d steps %v, want %v", len(got), got, want)
	}
	for _, s := range want {
		if _, ok := got[s]; !ok {
			return fmt.Errorf("no sync before step %q (syncs: %v)", s, got)
		}
	}
	return nil
}

func simgSyncDirection(step, from, to string) error {
	sync, ok := simg.syncedBefore()[step]
	if !ok {
		return fmt.Errorf("no sync before step %q", step)
	}
	_, imgs, _ := simg.snapshot()
	if imgs[sync.from] != simgTag(from) || imgs[sync.to] != simgTag(to) {
		return fmt.Errorf("sync before %q went %s (%s) -> %s (%s), want %s -> %s",
			step, sync.from, imgs[sync.from], sync.to, imgs[sync.to], from, to)
	}
	e, _ := simg.stepEvent(step)
	if e.container != sync.to {
		return fmt.Errorf("sync before %q targeted %s but the step ran in %s", step, sync.to, e.container)
	}
	return nil
}

func simgFreshSession(step, previous string) error {
	prev, ok := simg.stepEvent(previous)
	if !ok {
		return fmt.Errorf("step %q never ran", previous)
	}
	cur, ok := simg.stepEvent(step)
	if !ok {
		return fmt.Errorf("step %q never ran", step)
	}
	if !prev.resume {
		return fmt.Errorf("step %q was not sent resume=true; the scenario needs a session to carry over", previous)
	}
	if cur.container == prev.container {
		return fmt.Errorf("steps %q and %q ran in the same container %s", previous, step, cur.container)
	}
	if cur.resume {
		return fmt.Errorf("step %q in new container %s was sent resume=true (continued %q's session)", step, cur.container, previous)
	}
	return nil
}

// ── Resume (daemon resume RPC → resume pre-start in server.go) ──────────

// simgParkedRun records a budget-parked container run: step "a" (on "web")
// succeeded and the run parked before step (on image), which a resume
// re-runs from a pre-started container.
func simgParkedRun(step, image string) error {
	if err := simg.writeCloche("develop.cloche", simgWorkflowSrc("develop", "", "web", []simgStep{
		{name: "a", image: "web"},
		{name: step, image: image},
	})); err != nil {
		return err
	}
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	simg.store = store
	ctx := context.Background()
	const taskID, attemptID = "simg-task", "simg0"
	if err := store.SaveTask(ctx, &domain.Task{ID: taskID, Title: "simg", ProjectDir: simg.root, CreatedAt: time.Now()}); err != nil {
		return err
	}
	if err := store.SaveAttempt(ctx, &domain.Attempt{ID: attemptID, TaskID: taskID, StartedAt: time.Now(), Result: domain.AttemptResultRunning}); err != nil {
		return err
	}
	run := domain.NewRun(domain.GenerateRunID("develop", attemptID), "develop")
	run.TaskID, run.AttemptID, run.ProjectDir = taskID, attemptID, simg.root
	run.State = domain.RunStateParked
	run.ParkedTitle = "budget" // budget-parked: resumable without a help thread
	if err := store.CreateRun(ctx, run); err != nil {
		return err
	}
	if err := store.SaveCapture(ctx, run.ID, &domain.StepExecution{StepName: "a", Result: "success", CompletedAt: time.Now()}); err != nil {
		return err
	}
	return store.SetContextKey(ctx, taskID, attemptID, run.ID, "_budget.park_step", step)
}

func simgResumesRun() error {
	ctx := context.Background()
	srv := adaptgrpc.NewClocheServerWithCaptures(simg.store, simg.store, simg.rt, simgProjectImage)
	srv.SetTaskStore(simg.store)
	srv.SetContainerPool(simg.rt.pool)
	runs, err := simg.store.ListRunsByProject(ctx, simg.root, time.Time{})
	if err != nil || len(runs) != 1 {
		return fmt.Errorf("finding parked run: %v (%d runs)", err, len(runs))
	}
	_, _, order := simg.snapshot()
	simg.startsSeen = len(order)
	md := metadata.Pairs("x-cloche-resume-run-id", runs[0].ID)
	resp, err := srv.RunWorkflow(metadata.NewIncomingContext(ctx, md), &pb.RunWorkflowRequest{})
	if err != nil {
		return fmt.Errorf("resume: %w", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		run, err := simg.store.GetRun(ctx, resp.RunId)
		if err == nil && run.State != domain.RunStateRunning && run.State != domain.RunStatePending {
			if run.State != domain.RunStateSucceeded {
				return fmt.Errorf("resumed run ended %s: %s", run.State, run.ErrorMessage)
			}
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fmt.Errorf("resumed run %s did not finish", resp.RunId)
}

func simgRanInPreStarted(step, image string) error {
	_, imgs, order := simg.snapshot()
	if len(order) <= simg.startsSeen {
		return fmt.Errorf("the resume started no container")
	}
	preStarted := order[simg.startsSeen]
	if imgs[preStarted] != simgTag(image) {
		return fmt.Errorf("pre-started container %s has image %s, want %s", preStarted, imgs[preStarted], simgTag(image))
	}
	e, ok := simg.stepEvent(step)
	if !ok {
		return fmt.Errorf("step %q never ran", step)
	}
	if e.container != preStarted {
		return fmt.Errorf("step %q ran in %s, not the pre-started %s", step, e.container, preStarted)
	}
	return nil
}

func simgNoExtraContainer(image string) error {
	_, imgs, order := simg.snapshot()
	n := 0
	for _, id := range order[simg.startsSeen:] {
		if imgs[id] == simgTag(image) {
			n++
		}
	}
	if n != 1 {
		return fmt.Errorf("the resume started %d %s containers, want 1 (the pre-started one)", n, image)
	}
	return nil
}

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
	ctx.Step(`^a simg workflow on image "([^"]*)" with steps (.+)$`, simgWorkflowOnImageWithSteps)
	ctx.Step(`^the simg user runs the workflow to completion$`, simgRunsWorkflowToCompletion)

	// ── L1: per-image containers, sync hook, sessions, resume ───────────
	ctx.Step(`^the simg attempt started exactly (\d+) containers?$`, simgAttemptStartedContainers)
	ctx.Step(`^simg steps "([^"]*)" ran in the "([^"]*)" container$`, simgStepsRanInContainer)
	ctx.Step(`^no simg workspace sync happened$`, simgNoSyncHappened)
	ctx.Step(`^two simg workflows with container id "([^"]*)" on image "([^"]*)"$`, simgTwoWorkflowsSharingContainer)
	ctx.Step(`^the simg user runs both workflows in one attempt$`, simgRunsBothWorkflows)
	ctx.Step(`^simg workspace syncs happened exactly before steps "([^"]*)"$`, simgSyncsBeforeSteps)
	ctx.Step(`^the simg sync before step "([^"]*)" went from the "([^"]*)" container to the "([^"]*)" container$`, simgSyncDirection)
	ctx.Step(`^a simg workflow with prompt step "([^"]*)" on "([^"]*)" followed by prompt step "([^"]*)" on "([^"]*)"$`, simgPromptStepsWorkflow)
	ctx.Step(`^simg prompt step "([^"]*)" did not continue the agent session of step "([^"]*)"$`, simgFreshSession)
	ctx.Step(`^a simg run that parked at step "([^"]*)" on image "([^"]*)"$`, simgParkedRun)
	ctx.Step(`^the simg user resumes the run$`, simgResumesRun)
	ctx.Step(`^simg step "([^"]*)" ran in the pre-started "([^"]*)" container$`, simgRanInPreStarted)
	ctx.Step(`^no extra simg container was started for image "([^"]*)"$`, simgNoExtraContainer)

	// ── L2: real sync, owner-based extraction, failure, cleanup ─────────
	ctx.Step(`^a simg workflow where step "([^"]*)" on "([^"]*)" creates "([^"]*)" and deletes "([^"]*)"$`, simgWorkflowCreatesAndDeletes)
	ctx.Step(`^simg step "([^"]*)" on "([^"]*)" lists the workspace$`, simgStepListsWorkspace)
	ctx.Step(`^simg step "([^"]*)" on "([^"]*)" reads "([^"]*)" written by step "([^"]*)"$`, simgStepReadsFile)
	ctx.Step(`^simg step "([^"]*)" saw "([^"]*)" and did not see "([^"]*)"$`, simgStepSawNotSaw)
	ctx.Step(`^simg step "([^"]*)" saw "([^"]*)"$`, simgStepSaw)
	ctx.Step(`^a simg workflow whose last step "([^"]*)" runs on "([^"]*)" and writes "([^"]*)"$`, simgLastStepWrites)
	ctx.Step(`^the simg extracted branch contains "([^"]*)"$`, simgBranchContains)
	ctx.Step(`^the simg extracted branch matches the "([^"]*)" container's workspace$`, simgBranchMatchesOwner)
	ctx.Step(`^a simg workflow with step "([^"]*)" on "([^"]*)" followed by step "([^"]*)" on "([^"]*)"$`, simgTwoStepWorkflow)
	ctx.Step(`^the simg runtime fails "([^"]*)" during the sync before step "([^"]*)"$`, simgRuntimeFails)
	ctx.Step(`^the simg user runs the workflow$`, simgRunsWorkflow)
	ctx.Step(`^simg step "([^"]*)" fails with an error mentioning the workspace sync$`, simgStepFailsSync)
	ctx.Step(`^the simg "([^"]*)" container's workspace is unchanged$`, simgOwnerWorkspaceUnchanged)
	ctx.Step(`^the simg "([^"]*)" container is still the workspace owner$`, simgStillOwner)
	ctx.Step(`^no simg container for the attempt remains$`, simgNoContainerRemains)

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

func simgWorkflowCreatesAndDeletes(step, image, created, deleted string) error {
	if err := simg.writeProjectFile(deleted, "project file\n"); err != nil {
		return err
	}
	return simg.addStep(step, image, func(ws map[string]string) []string {
		ws[created] = "created by " + step
		delete(ws, deleted)
		return nil
	})
}

func simgStepListsWorkspace(step, image string) error {
	return simg.addStep(step, image, func(ws map[string]string) []string {
		var names []string
		for p := range ws {
			names = append(names, p)
		}
		ws[step+".txt"] = "written by " + step // read by a later step
		return names
	})
}

func simgStepReadsFile(step, image, file, writer string) error {
	if file != writer+".txt" {
		return fmt.Errorf("step %q writes %s.txt, not %s", writer, writer, file)
	}
	return simg.addStep(step, image, func(ws map[string]string) []string {
		if body, ok := ws[file]; ok && body == "written by "+writer {
			return []string{file}
		}
		return nil
	})
}

func (w *simgWorld) stepSaw(step, file string) (bool, error) {
	w.rt.mu.Lock()
	defer w.rt.mu.Unlock()
	seen, ok := w.rt.seen[step]
	if !ok {
		return false, fmt.Errorf("step %q never ran its action", step)
	}
	for _, p := range seen {
		if p == file {
			return true, nil
		}
	}
	return false, nil
}

func simgStepSawNotSaw(step, seen, unseen string) error {
	if err := simgStepSaw(step, seen); err != nil {
		return err
	}
	saw, err := simg.stepSaw(step, unseen)
	if err != nil {
		return err
	}
	if saw {
		return fmt.Errorf("step %q still saw %q, deleted by an earlier step", step, unseen)
	}
	return nil
}

func simgStepSaw(step, file string) error {
	saw, err := simg.stepSaw(step, file)
	if err != nil {
		return err
	}
	if !saw {
		simg.rt.mu.Lock()
		defer simg.rt.mu.Unlock()
		return fmt.Errorf("step %q did not see %q (saw %v)", step, file, simg.rt.seen[step])
	}
	return nil
}

// simgLastStepWrites builds a git project and a host workflow "main" that
// dispatches develop, whose steps run on the other image first, then step
// (the last one) on image, writing file. Extraction runs as in production
// (worktree, branch, ExtractOptions.ContainerID); only the docker cp is faked.
func simgLastStepWrites(step, image, file string) error {
	first := "web"
	if image == "web" {
		first = "cli"
	}
	if err := simg.writeProjectFile("README.md", "project\n"); err != nil {
		return err
	}
	if err := simg.addStep("a", first, func(ws map[string]string) []string {
		ws["a.txt"] = "written by a"
		return nil
	}); err != nil {
		return err
	}
	if err := simg.addStep(step, image, func(ws map[string]string) []string {
		ws[file] = "written by " + step
		return nil
	}); err != nil {
		return err
	}
	if err := simg.writeCloche("main.cloche", `workflow main {
  host {}
  step develop {
    workflow_name = "develop"
    results = [success, fail]
  }
  develop:success -> done
  develop:fail -> abort
}
`); err != nil {
		return err
	}
	simg.wfs = []string{"main"}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-q", "-m", "init"}} {
		if _, err := simgGit(simg.root, args...); err != nil {
			return err
		}
	}
	return nil
}

// extractedBranch is the branch DaemonExecutor extracts container id
// "_default" of attempt simg1 to.
const simgExtractedBranch = "cloche/simg1-" + domain.DefaultContainerID

func simgBranchFiles() ([]string, error) {
	out, err := simgGit(simg.root, "ls-tree", "-r", "--name-only", simgExtractedBranch)
	if err != nil {
		return nil, err
	}
	return strings.Fields(out), nil
}

func simgBranchContains(file string) error {
	files, err := simgBranchFiles()
	if err != nil {
		return err
	}
	for _, f := range files {
		if f == file {
			return nil
		}
	}
	return fmt.Errorf("branch %s has %v, no %q", simgExtractedBranch, files, file)
}

func simgBranchMatchesOwner(image string) error {
	id, err := simg.containerFor(image)
	if err != nil {
		return err
	}
	simg.rt.mu.Lock()
	var want []string
	for p := range simg.rt.files[id] {
		want = append(want, p)
	}
	simg.rt.mu.Unlock()
	got, err := simgBranchFiles()
	if err != nil {
		return err
	}
	sort.Strings(want)
	sort.Strings(got)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		return fmt.Errorf("branch %s has %v; the %s container's workspace has %v", simgExtractedBranch, got, image, want)
	}
	return nil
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

func simgTwoStepWorkflow(first, firstImage, second, secondImage string) error {
	if err := simg.addStep(first, firstImage, func(ws map[string]string) []string {
		ws[first+".txt"] = "written by " + first
		return nil
	}); err != nil {
		return err
	}
	return simg.addStep(second, secondImage, nil)
}

func simgRuntimeFails(operation, step string) error {
	if operation != "CopyTarFrom" && operation != "CopyTarTo" {
		return fmt.Errorf("unknown runtime operation %q", operation)
	}
	// The scenario's only sync is the one before step: the workflow
	// switches images there and nowhere else.
	simg.rt.mu.Lock()
	simg.rt.failOp = operation
	simg.rt.mu.Unlock()
	return nil
}

func simgRunsWorkflow() error {
	simg.runErr = simg.runAll()
	return nil
}

func simgStepFailsSync(step string) error {
	if simg.runErr == nil {
		return fmt.Errorf("the workflow succeeded; want step %q to fail", step)
	}
	msg := simg.runErr.Error()
	if !strings.Contains(msg, fmt.Sprintf("step %q", step)) || !strings.Contains(msg, "workspace sync") {
		return fmt.Errorf("error %q does not name step %q and the workspace sync", msg, step)
	}
	if _, ran := simg.stepEvent(step); ran {
		return fmt.Errorf("step %q was dispatched despite the failed sync", step)
	}
	return nil
}

func simgOwnerWorkspaceUnchanged(image string) error {
	id, err := simg.containerFor(image)
	if err != nil {
		return err
	}
	simg.rt.mu.Lock()
	defer simg.rt.mu.Unlock()
	want, got := simg.rt.afterStep[id], simg.rt.files[id]
	if want == nil {
		return fmt.Errorf("no step ran in the %s container", image)
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		return fmt.Errorf("the %s container's workspace changed: %v, was %v after its last step", image, got, want)
	}
	return nil
}

func simgStillOwner(image string) error {
	owner := simg.exec.WorkspaceOwner(domain.DefaultContainerID)
	if !strings.HasSuffix(owner, ":"+image) {
		return fmt.Errorf("workspace owner is %q, want the %s container's pool key", owner, image)
	}
	return nil
}

func simgNoContainerRemains() error {
	_, _, order := simg.snapshot()
	if len(order) == 0 {
		return fmt.Errorf("no container started")
	}
	simg.rt.mu.Lock()
	defer simg.rt.mu.Unlock()
	for _, id := range order {
		if _, running := simg.rt.stops[id]; running || !simg.rt.removed[id] {
			return fmt.Errorf("container %s (%s) was not stopped and removed", id, simg.rt.images[id])
		}
	}
	return nil
}
