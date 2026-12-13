package features_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initWorkflowsTabBuildCacheScenarios) }

const wfCacheSlug = "wfcacheproj"

func wfCacheWorkflow(entry string) string {
	return fmt.Sprintf(`workflow develop {
  step %[1]s { run = "true"
    results = [success, fail] }
  step finish { run = "true"
    results = [success, fail] }
  %[1]s:success -> finish
  %[1]s:fail -> abort
  finish:success -> done
  finish:fail -> abort
}
`, entry)
}

// wfCacheWorld is one scenario's dashboard over a project directory. Its build
// hook counts builds, can hold them at a gate, and can make them fail.
type wfCacheWorld struct {
	store  *sqlite.Store
	server *httptest.Server
	root   string
	dir    string
	file   string

	mu     sync.Mutex
	builds int
	gate   chan struct{} // builds wait for it to close; nil = no waiting
	fail   error

	body     string // the last page fetched
	answered bool   // the last page was fetched while the build was held
}

func (w *wfCacheWorld) close() {
	if w.gate != nil {
		w.release()
	}
	if w.server != nil {
		w.server.Close()
	}
	if w.store != nil {
		w.store.Close()
	}
	if w.root != "" {
		os.RemoveAll(w.root)
	}
}

func (w *wfCacheWorld) buildCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.builds
}

func (w *wfCacheWorld) hook(string) error {
	w.mu.Lock()
	w.builds++
	gate, fail := w.gate, w.fail
	w.mu.Unlock()
	if gate != nil {
		<-gate
	}
	return fail
}

func (w *wfCacheWorld) release() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.gate != nil {
		close(w.gate)
		w.gate = nil
	}
}

func (w *wfCacheWorld) setup(hold bool, fail error) error {
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	w.store = store
	if w.root, err = os.MkdirTemp("", "wf-cache"); err != nil {
		return err
	}
	w.dir = filepath.Join(w.root, wfCacheSlug)
	w.file = filepath.Join(w.dir, ".cloche", "develop.cloche")
	if err := os.MkdirAll(filepath.Dir(w.file), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(w.file, []byte(wfCacheWorkflow("start")), 0o644); err != nil {
		return err
	}
	if hold {
		w.gate = make(chan struct{})
	}
	w.fail = fail
	old := domain.NewRun("run-old", "develop")
	old.ProjectDir, old.State = w.dir, domain.RunStateSucceeded
	old.StartedAt = time.Now().Add(-3 * time.Hour)
	old.CompletedAt = old.StartedAt.Add(time.Minute)
	if err := store.CreateRun(context.Background(), old); err != nil {
		return err
	}
	h, err := web.NewHandler(store, store, web.WithWorkflowBuildHook(w.hook))
	if err != nil {
		return err
	}
	w.server = httptest.NewServer(h)
	return nil
}

func (w *wfCacheWorld) get(path string) (string, error) {
	client := http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(w.server.URL + path)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET %s: %s", path, resp.Status)
	}
	return string(data), err
}

func (w *wfCacheWorld) open() error {
	var err error
	w.body, err = w.get("/" + wfCacheSlug + "/workflows")
	return err
}

// buildState is what the page's own script asks to know whether to reload.
func (w *wfCacheWorld) buildState() (string, error) {
	body, err := w.get("/api/projects/" + wfCacheSlug + "/workflows/status")
	if err != nil {
		return "", err
	}
	for _, s := range []string{"building", "built", "failed"} {
		if strings.Contains(body, `"`+s+`"`) {
			return s, nil
		}
	}
	return "", fmt.Errorf("unexpected status %q", body)
}

// waitBuilt waits until the build is over, built or failed.
func (w *wfCacheWorld) waitBuilt() error {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if s, err := w.buildState(); err != nil {
			return err
		} else if s != "building" {
			return nil
		}
	}
	return errors.New("the build did not finish within 5s")
}

func (w *wfCacheWorld) showsSpinner() bool { return strings.Contains(w.body, "Building workflows...") }

func initWorkflowsTabBuildCacheScenarios(ctx *godog.ScenarioContext) {
	var w *wfCacheWorld
	var doc string
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		w, doc = &wfCacheWorld{}, ""
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		w.close()
		return c, nil
	})

	ctx.Step(`^a project whose workflow view has never been built$`, func() error { return w.setup(true, nil) })
	ctx.Step(`^a project whose workflow view has been built once$`, func() error {
		if err := w.setup(false, nil); err != nil {
			return err
		}
		if err := w.open(); err != nil {
			return err
		}
		if err := w.waitBuilt(); err != nil {
			return err
		}
		if n := w.buildCount(); n != 1 {
			return fmt.Errorf("the first load started %d builds, want 1", n)
		}
		return nil
	})
	ctx.Step(`^a project whose workflow view build fails$`, func() error {
		return w.setup(false, errors.New("the workflow store is unreadable"))
	})

	openTab := func() error {
		if err := w.open(); err != nil {
			return err
		}
		if s, err := w.buildState(); err == nil && s == "building" {
			w.answered = true
		}
		return nil
	}
	ctx.Step(`^the user opens the project's Workflows tab$`, openTab)
	ctx.Step(`^the user has opened the project's Workflows tab$`, openTab)
	ctx.Step(`^the user opens the project's Workflows tab again$`, openTab)
	ctx.Step(`^the user opens the project's Workflows tab and the build finishes$`, func() error {
		if err := w.open(); err != nil {
			return err
		}
		if err := w.waitBuilt(); err != nil {
			return err
		}
		return w.open()
	})
	ctx.Step(`^the build finishes$`, func() error {
		w.release()
		if err := w.waitBuilt(); err != nil {
			return err
		}
		return w.open()
	})

	ctx.Step(`^the page responds before the build finishes$`, func() error {
		if w.body == "" || !w.answered {
			return errors.New("the page did not respond while the build was still running")
		}
		if n := w.buildCount(); n != 1 {
			return fmt.Errorf("expected the load to start one build, got %d", n)
		}
		return nil
	})
	spinner := func() error {
		if !w.showsSpinner() {
			return errors.New("the page does not show the Building workflows... message")
		}
		if !strings.Contains(w.body, `class="pw-spinner"`) {
			return errors.New("the page has the message but no spinner")
		}
		return nil
	}
	ctx.Step(`^the page shows a spinner with the message "Building workflows\.\.\."$`, spinner)
	ctx.Step(`^the page shows the "Building workflows\.\.\." spinner$`, spinner)
	ctx.Step(`^the "Building workflows\.\.\." spinner is gone$`, func() error {
		if w.showsSpinner() || strings.Contains(w.body, `class="pw-spinner"`) {
			return errors.New("the page still shows the spinner")
		}
		return nil
	})
	ctx.Step(`^the tab shows the project's workflows and their graphs$`, func() error {
		for _, want := range []string{`id="pw-graph"`, "develop", "start", "finish"} {
			if !strings.Contains(w.body, want) {
				return fmt.Errorf("the page does not contain %q", want)
			}
		}
		return nil
	})
	ctx.Step(`^the workflows are shown without the "Building workflows\.\.\." spinner$`, func() error {
		if w.showsSpinner() {
			return errors.New("the page shows the spinner for an unchanged project")
		}
		return w.checkShown("start")
	})
	ctx.Step(`^the workflow files are not built a second time$`, func() error {
		if n := w.buildCount(); n != 1 {
			return fmt.Errorf("the workflows were built %d times, want 1", n)
		}
		return nil
	})
	ctx.Step(`^the content of one workflow DSL file is changed$`, func() error {
		return os.WriteFile(w.file, []byte(wfCacheWorkflow("changed_entry")), 0o644)
	})
	ctx.Step(`^the changed workflow shows its new content once built$`, func() error {
		if err := w.waitBuilt(); err != nil {
			return err
		}
		if err := w.open(); err != nil {
			return err
		}
		if w.showsSpinner() {
			return errors.New("the page still shows the spinner after the build")
		}
		return w.checkShown("changed_entry")
	})
	ctx.Step(`^a workflow DSL file is rewritten with identical content$`, func() error {
		if err := os.WriteFile(w.file, []byte(wfCacheWorkflow("start")), 0o644); err != nil {
			return err
		}
		later := time.Now().Add(time.Hour)
		return os.Chtimes(w.file, later, later)
	})
	ctx.Step(`^the tab names the problem instead of the workflows$`, func() error {
		for _, want := range []string{"could not be built", "the workflow store is unreadable"} {
			if !strings.Contains(w.body, want) {
				return fmt.Errorf("the page does not say %q", want)
			}
		}
		if strings.Contains(w.body, `id="pw-graph"`) {
			return errors.New("the page shows a graph for a failed build")
		}
		return nil
	})

	ctx.Step(`^the user reads the Workflows section of docs/web\-dashboard\.md$`, func() error {
		data, err := os.ReadFile(filepath.Join("..", "docs", "web-dashboard.md"))
		if err != nil {
			return err
		}
		doc = string(data)
		return nil
	})
	section := func() (string, error) {
		_, rest, ok := strings.Cut(doc, "\n### Workflows\n")
		if !ok {
			return "", errors.New("docs/web-dashboard.md has no Workflows section")
		}
		body, _, _ := strings.Cut(rest, "\n#")
		return body, nil
	}
	ctx.Step(`^its Workflows section mentions the "Building workflows\.\.\." state$`, func() error {
		s, err := section()
		if err != nil {
			return err
		}
		if !strings.Contains(s, "Building workflows...") {
			return errors.New(`the Workflows section does not mention "Building workflows..."`)
		}
		return nil
	})
	ctx.Step(`^its Workflows section says the built view is cached by workflow file content$`, func() error {
		s, err := section()
		if err != nil {
			return err
		}
		flat := strings.ToLower(strings.Join(strings.Fields(s), " "))
		if !strings.Contains(flat, "cached") || !strings.Contains(flat, "content") {
			return errors.New("the Workflows section does not say the built view is cached by file content")
		}
		return nil
	})
}

// checkShown checks the last page lists the workflow with the given entry step.
func (w *wfCacheWorld) checkShown(entry string) error {
	for _, want := range []string{`id="pw-data"`, "develop", entry} {
		if !strings.Contains(w.body, want) {
			return fmt.Errorf("the page does not contain %q", want)
		}
	}
	return nil
}
