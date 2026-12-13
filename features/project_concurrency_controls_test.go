package features_test

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"google.golang.org/grpc"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/adapters/web/systemtest"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initProjectConcurrencyControlsScenarios) }

// Real daemon (store, ClocheServer, orchestration loop over a temporary
// project), the real web handler over HTTP and the real `cloche status`
// binary over gRPC.
type concCtlWorld struct {
	d      *systemtest.Daemon
	http   *httptest.Server
	grpc   *grpc.Server
	addr   string
	page   string
	status string
	tasks  []string
}

const concCtlProject = "alpha"

var concCtlValue = regexp.MustCompile(`id="pp-concurrency-value"[^>]*>(\d+)<`)

func (w *concCtlWorld) close() {
	if w.http != nil {
		w.http.Close()
	}
	if w.grpc != nil {
		w.grpc.Stop()
	}
	if w.d != nil {
		w.d.Close()
	}
	*w = concCtlWorld{}
}

func (w *concCtlWorld) daemon() error {
	w.close()
	var err error
	if w.d, err = systemtest.New(web.DaemonInfo{Addr: "127.0.0.1:0"}); err != nil {
		return err
	}
	w.http = httptest.NewServer(w.d.Handler)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	w.grpc = grpc.NewServer()
	pb.RegisterClocheServiceServer(w.grpc, w.d.Server)
	w.addr = lis.Addr().String()
	go w.grpc.Serve(lis)
	if err := w.d.AddProject(systemtest.Project{Name: concCtlProject, Concurrency: 3}); err != nil {
		return err
	}
	return w.d.StartLoop(concCtlProject)
}

func (w *concCtlWorld) get() error {
	resp, err := http.Get(w.http.URL + "/" + concCtlProject)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET project page: %s", resp.Status)
	}
	w.page = string(b)
	return nil
}

func (w *concCtlWorld) shows(n int) error {
	if err := w.get(); err != nil {
		return err
	}
	m := concCtlValue.FindStringSubmatch(w.page)
	if m == nil || m[1] != fmt.Sprint(n) {
		return fmt.Errorf("project page concurrency = %v, want %d", m, n)
	}
	return nil
}

func (w *concCtlWorld) hasControl(id string) error {
	if !strings.Contains(w.page, `id="`+id+`"`) {
		return fmt.Errorf("project page has no #%s control", id)
	}
	return nil
}

// press submits the control's form as a browser would and keeps the page it
// lands on.
func (w *concCtlWorld) press(action string) error {
	form := `<input type="hidden" name="action" value="` + action + `">`
	if err := w.get(); err != nil {
		return err
	}
	if !strings.Contains(w.page, form) {
		return fmt.Errorf("project page has no %s form", action)
	}
	resp, err := http.PostForm(w.http.URL+"/system/projects/"+concCtlProject+"/concurrency", url.Values{"action": {action}})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("pressing %s: %s\n%s", action, resp.Status, b)
	}
	w.page = string(b)
	return nil
}

func (w *concCtlWorld) reports(n int) error {
	bin, err := questionsBinary()
	if err != nil {
		return err
	}
	home, err := os.MkdirTemp("", "cloche-pcc-home-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(home)
	cmd := exec.Command(bin, "status", "--no-color")
	cmd.Dir = w.d.Dir(concCtlProject)
	cmd.Env = append(os.Environ(), "CLOCHE_ADDR="+w.addr, "HOME="+home, "CLOCHE_FORCE_COLOR=")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("cloche status: %v\n%s", err, out)
	}
	w.status = string(out)
	if !regexp.MustCompile(fmt.Sprintf(`Slots: \d+/%d busy`, n)).MatchString(w.status) {
		return fmt.Errorf("cloche status does not report %d slots:\n%s", n, out)
	}
	return nil
}

// active counts the project's tasks with a running attempt.
func (w *concCtlWorld) active() (int, error) {
	n := 0
	for _, id := range w.tasks {
		attempts, err := w.d.Store.ListAttempts(context.Background(), id)
		if err != nil {
			return 0, err
		}
		for _, a := range attempts {
			if a.Result == domain.AttemptResultRunning {
				n++
			}
		}
	}
	return n, nil
}

func (w *concCtlWorld) waitActive(n int) error {
	return systemtest.Wait(fmt.Sprintf("%d active runs", n), func() (bool, error) {
		got, err := w.active()
		return got == n, err
	})
}

func (w *concCtlWorld) threeActive() error {
	w.tasks = []string{"t-1", "t-2", "t-3", "t-4"}
	if err := w.d.SetTasks(concCtlProject, w.tasks...); err != nil {
		return err
	}
	return w.waitActive(3)
}

func (w *concCtlWorld) lowerTo(n int) error {
	cur := 3
	for cur > n {
		if err := w.press("decrease"); err != nil {
			return err
		}
		cur--
	}
	return w.shows(n)
}

// fourthNotStarted gives the loop time to start work it should not start.
func (w *concCtlWorld) fourthNotStarted() error {
	time.Sleep(600 * time.Millisecond)
	started, err := w.d.Attempted("t-4")
	if err == nil && started {
		err = fmt.Errorf("task t-4 started while the loop was over its limit")
	}
	return err
}

func (w *concCtlWorld) releaseDownTo(n int) error {
	for {
		got, err := w.active()
		if err != nil || got <= n {
			return err
		}
		if err := w.d.ReleaseOne(concCtlProject); err != nil {
			return err
		}
		if err := w.waitActive(got - 1); err != nil {
			return err
		}
	}
}

func (w *concCtlWorld) keepRunning() error {
	time.Sleep(300 * time.Millisecond)
	return w.waitActive(3)
}

func (w *concCtlWorld) noNewWhileTwoOrMore() error {
	if err := w.releaseDownTo(2); err != nil {
		return err
	}
	return w.fourthNotStarted()
}

func (w *concCtlWorld) newStartsBelowOne() error {
	if err := w.releaseDownTo(1); err != nil {
		return err
	}
	if err := w.fourthNotStarted(); err != nil { // 1 active is not under the limit of 1
		return err
	}
	if err := w.d.ReleaseOne(concCtlProject); err != nil {
		return err
	}
	return w.d.WaitAttempt("t-4", domain.AttemptResultRunning)
}

func (w *concCtlWorld) minimumNote() error {
	if !strings.Contains(w.page, `id="pp-concurrency-note"`) || !strings.Contains(w.page, "Minimum reached") {
		return fmt.Errorf("page does not say the minimum has been reached")
	}
	return nil
}

func (w *concCtlWorld) configStill3() error {
	b, err := os.ReadFile(filepath.Join(w.d.Dir(concCtlProject), ".cloche", "config.toml"))
	if err != nil {
		return err
	}
	if !strings.Contains(string(b), "concurrency = 3") {
		return fmt.Errorf("config.toml changed:\n%s", b)
	}
	return nil
}

func concCtlDoc() (string, error) {
	b, err := os.ReadFile(filepath.Join("..", "docs", "web-dashboard.md"))
	return string(b), err
}

func concCtlDocHas(sub string) error {
	doc, err := concCtlDoc()
	if err != nil {
		return err
	}
	if !strings.Contains(doc, sub) {
		return fmt.Errorf("docs/web-dashboard.md does not contain %q", sub)
	}
	return nil
}

func initProjectConcurrencyControlsScenarios(ctx *godog.ScenarioContext) {
	w := &concCtlWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		return c, nil
	})

	ctx.Step(`^a running daemon with a project whose concurrency is 3$`, w.daemon)
	ctx.Step(`^the user opens the project page$`, w.get)
	ctx.Step(`^the page shows the project's concurrency as 3$`, func() error { return w.shows(3) })
	ctx.Step(`^the page has a control to increase concurrency$`, func() error { return w.hasControl("pp-concurrency-increase") })
	ctx.Step(`^the page has a control to decrease concurrency$`, func() error { return w.hasControl("pp-concurrency-decrease") })
	ctx.Step(`^the user presses the increase concurrency control$`, func() error { return w.press("increase") })
	ctx.Step(`^the project page shows the concurrency as 4$`, func() error { return w.shows(4) })
	ctx.Step("^`cloche status` in the project reports 4 slots$", func() error { return w.reports(4) })
	ctx.Step(`^the user presses the decrease concurrency control$`, func() error { return w.press("decrease") })
	ctx.Step(`^the project page shows the concurrency as 2$`, func() error { return w.shows(2) })
	ctx.Step("^`cloche status` in the project reports 2 slots$", func() error { return w.reports(2) })
	ctx.Step(`^3 runs are active and a further task is ready$`, w.threeActive)
	ctx.Step(`^the user lowers the concurrency to 1$`, func() error { return w.lowerTo(1) })
	ctx.Step(`^all 3 active runs keep running$`, w.keepRunning)
	ctx.Step(`^no new run starts while 2 or more runs are active$`, w.noNewWhileTwoOrMore)
	ctx.Step(`^a new run starts once fewer than 1 run is active$`, w.newStartsBelowOne)
	ctx.Step(`^the project's concurrency is 1$`, func() error { return w.lowerTo(1) })
	ctx.Step(`^the concurrency stays at 1$`, func() error {
		// The page the press answered with, not a fresh one: it carries the note.
		if m := concCtlValue.FindStringSubmatch(w.page); m == nil || m[1] != "1" {
			return fmt.Errorf("page after the press shows concurrency %v, want 1", m)
		}
		return w.reports(1)
	})
	ctx.Step(`^the page tells the user the minimum has been reached$`, w.minimumNote)
	ctx.Step(`^the project's \.cloche/config\.toml still says concurrency = 3$`, w.configStill3)
	ctx.Step(`^docs/web-dashboard\.md describes the concurrency controls on the project page$`, func() error {
		for _, s := range []string{"**Concurrency** controls", "decrease", "increase", "never stops active runs"} {
			if err := concCtlDocHas(s); err != nil {
				return err
			}
		}
		return nil
	})
	ctx.Step(`^docs/web-dashboard\.md states the change is not written to \.cloche/config\.toml$`, func() error {
		return concCtlDocHas("**not written to\n`.cloche/config.toml`**")
	})
}
