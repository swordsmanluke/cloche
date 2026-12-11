package features_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// localTransport is a docker.SeedTransport whose "container" is a local
// directory standing in for /workspace: git runs for real, only the docker exec
// hop is replaced. failPush makes pushes fail like a dead container.
type localTransport struct {
	root     string
	failPush bool
}

func (l *localTransport) Exec(ctx context.Context, user string, argv ...string) ([]byte, error) {
	return l.ExecStdin(ctx, user, nil, argv...)
}

func (l *localTransport) ExecStdin(ctx context.Context, user string, stdin io.Reader, argv ...string) ([]byte, error) {
	if user == "root" {
		return nil, nil // chown/rm -rf of root-owned paths: nothing to do locally
	}
	mapped := make([]string, len(argv))
	for i, a := range argv {
		mapped[i] = strings.Replace(a, "/workspace", l.root, 1)
	}
	cmd := exec.CommandContext(ctx, mapped[0], mapped[1:]...)
	cmd.Stdin = stdin
	return cmd.CombinedOutput()
}

func (l *localTransport) PushURL(dir string) string {
	if l.failPush {
		return "ext::sh -c 'echo container is not running >&2; exit 1' %s"
	}
	return "ext::git -c safe.directory=* -c receive.denyCurrentBranch=ignore -c receive.shallowUpdate=true %s " + strings.Replace(dir, "/workspace", l.root, 1)
}

// localDeepener is the production deepen (docker.DeepenWorkspace) against the
// local workspace; it counts its calls.
type localDeepener struct {
	tr    *localTransport
	calls int
}

func (d *localDeepener) Deepen(ctx context.Context, _ string, seed *ports.PushSeed) error {
	d.calls++
	return docker.DeepenWorkspace(ctx, d.tr, *seed)
}

type deepenWorld struct {
	repo     string // the host project, a real git repository
	commits  []string
	culprit  string // the commit that broke bug.txt
	other    string // another run's commit in the same object store
	hidden   bool   // base is delivered as a seed commit hiding secret/
	dir      string // the workspace
	tr       *localTransport
	slot     string
	deepener *localDeepener
	gate     *grpc.DeepenGate
	timer    *domain.StartTimer
	lastErr  error
	history  string // git_history of the workflow just started
	fsckOut  string
	fsckErr  error
	bisect   string
	failPush bool
}

const (
	dwTracked     = "work/committed.txt"
	dwUncommitted = "work/scratch.txt"
	dwContents    = "uncommitted contents\n"
)

var dw = &deepenWorld{}

func (w *deepenWorld) git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "safe.directory=*"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %s: %w", strings.Join(args, " "), strings.TrimSpace(string(out)), err)
	}
	return strings.TrimSpace(string(out)), nil
}

// project makes a host repository with five commits; bug.txt says "good" until
// the third commit breaks it. otherRun adds a commit of another run in the same
// object store; seedCommit hides secret/ so the base arrives as a seed commit.
func (w *deepenWorld) project(otherRun, seedCommit bool) error {
	dir, err := os.MkdirTemp("", "deepen-repo-")
	if err != nil {
		return err
	}
	w.repo, w.hidden = dir, seedCommit
	if _, err := w.git(dir, "init", "-q", "-b", "master"); err != nil {
		return err
	}
	for i := 1; i <= 5; i++ {
		bug := "good\n"
		if i >= 3 {
			bug = "bad\n"
		}
		// work/ exists in the base so a sparse checkout (hidden paths) keeps it as a
		// cone directory the dev commit can add to.
		files := map[string]string{"bug.txt": bug, "n.txt": fmt.Sprint(i), "work/base.txt": "base\n"}
		if i == 5 {
			files["secret/s.txt"] = "classified\n"
		}
		for f, c := range files {
			if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, f)), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(dir, f), []byte(c), 0o644); err != nil {
				return err
			}
		}
		if _, err := w.git(dir, "add", "-A"); err != nil {
			return err
		}
		if _, err := w.git(dir, "commit", "-q", "-m", fmt.Sprint("commit ", i)); err != nil {
			return err
		}
		sha, err := w.git(dir, "rev-parse", "HEAD")
		if err != nil {
			return err
		}
		w.commits = append(w.commits, sha)
	}
	w.culprit = w.commits[2]
	if otherRun {
		if _, err := w.git(dir, "checkout", "-q", "-b", "other-run", w.commits[3]); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "other.txt"), []byte("other run\n"), 0o644); err != nil {
			return err
		}
		if _, err := w.git(dir, "add", "-A"); err != nil {
			return err
		}
		if _, err := w.git(dir, "commit", "-q", "-m", "other run"); err != nil {
			return err
		}
		if w.other, err = w.git(dir, "rev-parse", "HEAD"); err != nil {
			return err
		}
		if _, err := w.git(dir, "checkout", "-q", "master"); err != nil {
			return err
		}
	}
	return nil
}

func (w *deepenWorld) seed() *ports.PushSeed {
	return &ports.PushSeed{RepoDir: w.repo, BaseSHA: w.commits[len(w.commits)-1], Branch: "master"}
}

// newWorkspace seeds a shallow workspace by the real seed push, then plays an
// earlier shallow workflow in it: a commit and an uncommitted file.
func (w *deepenWorld) newWorkspace(attempt string) error {
	if w.repo == "" {
		if err := w.project(false, false); err != nil {
			return err
		}
	}
	dir, err := os.MkdirTemp("", "deepen-ws-")
	if err != nil {
		return err
	}
	w.dir = filepath.Join(dir, "workspace")
	if err := os.MkdirAll(w.dir, 0o755); err != nil {
		return err
	}
	w.tr = &localTransport{root: w.dir}
	var filter docker.PathFilter
	if w.hidden {
		// Cone mode hides directories, not root files.
		filter = func(rel string) bool { return strings.HasPrefix(rel, "secret/") }
	}
	if err := docker.SeedWorkspace(context.Background(), w.tr, *w.seed(), filter); err != nil {
		return err
	}
	if !w.shallow() {
		return fmt.Errorf("seeded workspace is not shallow")
	}
	if err := os.MkdirAll(filepath.Join(w.dir, "work"), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(w.dir, dwTracked), []byte("dev commit\n"), 0o644); err != nil {
		return err
	}
	if _, err := w.git(w.dir, "add", dwTracked); err != nil {
		return err
	}
	if _, err := w.git(w.dir, "commit", "-q", "-m", "dev commit"); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(w.dir, dwUncommitted), []byte(dwContents), 0o644); err != nil {
		return err
	}
	w.slot = attempt + ":main"
	w.deepener = &localDeepener{tr: w.tr}
	w.gate = grpc.NewDeepenGate(w.deepener)
	w.timer = domain.NewStartTimer(nil)
	w.lastErr = nil
	return nil
}

func (w *deepenWorld) start(history string) error {
	w.history = history
	w.tr.failPush = w.failPush
	ctx := domain.WithStartTimer(context.Background(), w.timer)
	_, w.lastErr = w.gate.BeforeFirstStep(ctx, w.slot, "c1", history, w.seed())
	return w.lastErr
}

func (w *deepenWorld) shallow() bool {
	_, err := os.Stat(filepath.Join(w.dir, ".git", "shallow"))
	return err == nil
}

func (w *deepenWorld) expectCalls(n int) error {
	if w.deepener.calls != n {
		return fmt.Errorf("deepen called %d times, want %d", w.deepener.calls, n)
	}
	return nil
}

func (w *deepenWorld) alreadyDeepened() error {
	if err := w.newWorkspace("a1"); err != nil {
		return err
	}
	if err := w.start("full"); err != nil {
		return err
	}
	return w.expectCalls(1)
}

// fullLog checks the workspace's log reaches the root commit through every
// host commit, with the shallow workflow's commit on top.
func (w *deepenWorld) fullLog() error {
	out, err := w.git(w.dir, "rev-list", "HEAD")
	if err != nil {
		return err
	}
	got := strings.Fields(out)
	if len(got) != len(w.commits)+1 {
		return fmt.Errorf("log has %d commits, want %d (the host's %d plus the shallow workflow's)", len(got), len(w.commits)+1, len(w.commits))
	}
	root, err := w.git(w.dir, "rev-list", "--max-parents=0", "HEAD")
	if err != nil {
		return err
	}
	if root != w.commits[0] {
		return fmt.Errorf("root commit is %s, want %s", root, w.commits[0])
	}
	return nil
}

// BDD plan for git-transport 5 (history on demand). Every step is pending until
// its layer lands:
//   L1: trigger/decision logic (deepen called once per workspace; shallow
//       workflows never call it).
//   L2: the real in-place deepen (docker.DeepenWorkspace) with real git: log,
//       fsck, bisect, seed commit, failure, G8 isolation, docs. Only the
//       docker exec hop is replaced by a local directory (localTransport).

func init() { registerScenarios(initGitHistoryOnDemandScenarios) }

func initGitHistoryOnDemandScenarios(ctx *godog.ScenarioContext) {
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if dw.dir != "" {
			os.RemoveAll(filepath.Dir(dw.dir))
		}
		if dw.repo != "" {
			os.RemoveAll(dw.repo)
		}
		*dw = deepenWorld{}
		return c, nil
	})
	ctx.Step(`^a project with several commits and a workspace where a shallow workflow committed a change and left an uncommitted file$`, step0)
	ctx.Step(`^a workflow with git_history = \"full\" starts in that workspace$`, step1)
	ctx.Step(`^the workflow's first step sees the full commit log down to the root commit$`, step2)
	ctx.Step(`^it sees the shallow workflow's commit on top of the base commit$`, step3)
	ctx.Step(`^it sees the shallow workflow's uncommitted file with its contents unchanged$`, step4)
	ctx.Step(`^a project with several commits and a workspace that a shallow workflow then a full workflow have run in$`, step5)
	ctx.Step(`^the full workflow's step runs git fsck and a git bisect between the root commit and the tip$`, step6)
	ctx.Step(`^git fsck reports no errors$`, step7)
	ctx.Step(`^git bisect runs end to end and names the culprit commit$`, step8)
	ctx.Step(`^a project with several commits and a workflow with git_history = \"full\"$`, step9)
	ctx.Step(`^the workflow starts in a fresh workspace$`, step10)
	ctx.Step(`^the workspace is deepened once, after the seed push and before the first step$`, step11)
	ctx.Step(`^the first step sees the full commit log$`, step12)
	ctx.Step(`^a project with several commits and a workflow with git_history = \"shallow\"$`, step13)
	ctx.Step(`^the workspace is not deepened$`, step14)
	ctx.Step(`^the workspace stays shallow with only the base commit$`, step15)
	ctx.Step(`^the start phases and their timings are the same as before this feature$`, step16)
	ctx.Step(`^a project with several commits and a workspace that a full workflow has already deepened$`, step17)
	ctx.Step(`^another workflow with git_history = \"full\" starts in that workspace$`, step18)
	ctx.Step(`^the workspace is not deepened again$`, step19)
	ctx.Step(`^deepening ran once in total for the workspace$`, step20)
	ctx.Step(`^a workflow with git_history = \"shallow\" starts in that workspace$`, step21)
	ctx.Step(`^the earlier workflow's history is still present$`, step22)
	ctx.Step(`^a project with several commits and a workspace that a full workflow has deepened$`, step23)
	ctx.Step(`^the user starts a new attempt of the same workflow with git_history = \"shallow\"$`, step24)
	ctx.Step(`^the new attempt's workspace is shallow$`, step25)
	ctx.Step(`^a project whose base is delivered as a seed commit carrying the base's parents$`, step26)
	ctx.Step(`^a workflow with git_history = \"full\" starts in a shallow workspace seeded that way$`, step27)
	ctx.Step(`^the workflow's first step sees the full commit log through the seed commit's parents$`, step28)
	ctx.Step(`^pushing history into the container will fail$`, step29)
	ctx.Step(`^the run fails before its first step$`, step30)
	ctx.Step(`^the error says that deepening the workspace history failed$`, step31)
	ctx.Step(`^a project with several commits and another run's commit in the same host object store$`, step32)
	ctx.Step(`^a workflow with git_history = \"full\" starts in a shallow workspace$`, step33)
	ctx.Step(`^the container can read the base commit's history$`, step34)
	ctx.Step(`^the container cannot read the other run's commit$`, step35)
	ctx.Step(`^it explains that git_history = \"full\" deepens a shallow workspace in place$`, step37)
	ctx.Step(`^it states that earlier shallow workflows pay nothing$`, step38)
}

func step0() error {
	return dw.newWorkspace("a1")
}

func step1() error {
	return dw.start("full")
}

func step2() error {
	return dw.fullLog()
}

func step3() error {
	if out, err := dw.git(dw.dir, "rev-parse", "HEAD~1"); err != nil || out != dw.commits[len(dw.commits)-1] {
		return fmt.Errorf("the shallow workflow's commit is not on top of the base: %q %v", out, err)
	}
	b, err := os.ReadFile(filepath.Join(dw.dir, dwTracked))
	if err != nil || string(b) != "dev commit\n" {
		return fmt.Errorf("shallow workflow's change lost: %q %v", b, err)
	}
	return nil
}

func step4() error {
	b, err := os.ReadFile(filepath.Join(dw.dir, dwUncommitted))
	if err != nil || string(b) != dwContents {
		return fmt.Errorf("uncommitted file changed: %q %v", b, err)
	}
	if dw.shallow() {
		return fmt.Errorf("workspace still shallow after the full workflow started")
	}
	return nil
}

func step5() error {
	if err := dw.newWorkspace("a1"); err != nil {
		return err
	}
	if err := dw.start("shallow"); err != nil {
		return err
	}
	return dw.start("full")
}

func step6() error {
	dw.fsckOut, dw.fsckErr = dw.git(dw.dir, "fsck", "--strict")
	if _, err := dw.git(dw.dir, "bisect", "start", "HEAD", dw.commits[0]); err != nil {
		return err
	}
	dw.bisect, _ = dw.git(dw.dir, "bisect", "run", "grep", "-q", "good", "bug.txt")
	_, err := dw.git(dw.dir, "bisect", "reset")
	return err
}

func step7() error {
	if dw.fsckOut == "" && dw.fsckErr == nil {
		return nil
	}
	if dw.fsckErr != nil {
		return dw.fsckErr
	}
	return fmt.Errorf("git fsck reported: %s", dw.fsckOut)
}

func step8() error {
	if !strings.Contains(dw.bisect, dw.culprit+" is the first bad commit") {
		return fmt.Errorf("bisect did not name %s: %s", dw.culprit, dw.bisect)
	}
	return nil
}

func step9() error {
	dw.history = "full"
	return dw.newWorkspace("a1")
}

func step10() error {
	err := dw.start(dw.history)
	if dw.failPush {
		return nil // the failure is asserted by later steps
	}
	return err
}

func step11() error {
	if err := dw.expectCalls(1); err != nil {
		return err
	}
	if dw.shallow() {
		return fmt.Errorf("workspace not deepened before the first step")
	}
	return nil
}

func step12() error {
	return dw.fullLog()
}

func step13() error {
	dw.history = "shallow"
	return dw.newWorkspace("a1")
}

func step14() error {
	return dw.expectCalls(0)
}

func step15() error {
	if !dw.shallow() {
		return fmt.Errorf("workspace is no longer shallow")
	}
	return nil
}

func step16() error {
	// Shallow starts record no phase of their own: the gate adds nothing.
	if n := len(dw.timer.Finish().Phases); n != 0 {
		return fmt.Errorf("shallow workflow start recorded %d phases through the deepen gate", n)
	}
	return nil
}

func step17() error {
	return dw.alreadyDeepened()
}

func step18() error {
	return dw.start("full")
}

func step19() error {
	return dw.expectCalls(1)
}

func step20() error {
	return dw.expectCalls(1)
}

func step21() error {
	return dw.start("shallow")
}

func step22() error {
	if _, err := os.Stat(filepath.Join(dw.dir, dwTracked)); err != nil {
		return err
	}
	return nil
}

func step23() error {
	return dw.alreadyDeepened()
}

func step24() error {
	// A new attempt has its own workspace and an empty deepened record.
	if err := dw.newWorkspace("a2"); err != nil {
		return err
	}
	return dw.start("shallow")
}

func step25() error {
	if !dw.shallow() {
		return fmt.Errorf("new attempt's workspace is not shallow")
	}
	return nil
}

func step26() error {
	return dw.project(false, true)
}

func step27() error {
	if err := dw.newWorkspace("a1"); err != nil {
		return err
	}
	return dw.start("full")
}

func step28() error {
	if _, err := os.Stat(filepath.Join(dw.dir, "secret", "s.txt")); err == nil {
		return fmt.Errorf("the hidden path is in the checkout: base was not a seed commit")
	}
	return dw.fullLog()
}

func step29() error {
	dw.failPush = true
	return nil
}

func step30() error {
	if dw.lastErr == nil {
		return fmt.Errorf("start succeeded; the run should have failed before its first step")
	}
	if !dw.shallow() {
		return fmt.Errorf("a failed deepen left the workspace deepened")
	}
	return nil
}

func step31() error {
	if dw.lastErr == nil || !strings.Contains(dw.lastErr.Error(), "deepening workspace history failed") {
		return fmt.Errorf("error = %v, want it to say deepening the workspace history failed", dw.lastErr)
	}
	return nil
}

func step32() error {
	return dw.project(true, false)
}

func step33() error {
	if err := dw.newWorkspace("a1"); err != nil {
		return err
	}
	return dw.start("full")
}

func step34() error {
	if err := dw.expectCalls(1); err != nil {
		return err
	}
	return dw.fullLog()
}

func step35() error {
	if _, err := dw.git(dw.dir, "cat-file", "-e", dw.other+"^{commit}"); err == nil {
		return fmt.Errorf("the container holds another run's commit %s", dw.other)
	}
	return nil
}

func step37() error {
	b, err := os.ReadFile("../docs/workflows.md")
	if err != nil {
		return err
	}
	if !strings.Contains(strings.ToLower(strings.Join(strings.Fields(string(b)), " ")), "deepens a shallow workspace in place") {
		return fmt.Errorf("docs/workflows.md does not say %q", "deepens a shallow workspace in place")
	}
	return nil
}

func step38() error {
	b, err := os.ReadFile("../docs/workflows.md")
	if err != nil {
		return err
	}
	if !strings.Contains(strings.ToLower(strings.Join(strings.Fields(string(b)), " ")), "earlier shallow workflows pay nothing") {
		return fmt.Errorf("docs/workflows.md does not say %q", "earlier shallow workflows pay nothing")
	}
	return nil
}
