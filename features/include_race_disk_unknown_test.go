package features_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
)

func init() { registerScenarios(initIncludeRaceDiskUnknownScenarios) }

type windowsHost struct{}

func (windowsHost) HostStats(string) web.HostStats {
	return web.HostStats{DiskPercent: web.DiskUnknown, CPUPercent: 10, MemPercent: 20}
}

type raceWorld struct {
	dir, outside string
	swap         func(full string) error
	manifest     map[string]string
	tarBytes     []byte
	copyErr      error

	windows bool
	page    string
	status  int
	srv     *httptest.Server

	featureText string
	scenario    string
	evalErr     error
}

func (w *raceWorld) close() {
	if w.srv != nil {
		w.srv.Close()
	}
}

const raceOutsideSecret = "outside-secret-contents"

func initIncludeRaceDiskUnknownScenarios(ctx *godog.ScenarioContext) {
	w := &raceWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		w.close()
		*w = raceWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		return c, nil
	})

	ctx.Step(`^an include source that is a regular file when first checked$`, func() error {
		w.dir, w.outside = mkTemp(), mkTemp()
		if err := os.WriteFile(filepath.Join(w.outside, "secret"), []byte(raceOutsideSecret), 0o644); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(w.dir, "real.txt"), []byte("hello"), 0o644)
	})
	ctx.Step(`^the source is replaced by a symlink to a file outside the project before it is opened$`, func() error {
		w.swap = func(full string) error {
			if err := os.Remove(full); err != nil {
				return err
			}
			return os.Symlink(filepath.Join(w.outside, "secret"), full)
		}
		return nil
	})
	ctx.Step(`^a different file is in its place by the time it is opened$`, func() error {
		w.swap = func(full string) error {
			// Created before the old file is freed, so it has another identity.
			if err := os.WriteFile(full+".new", []byte("different"), 0o644); err != nil {
				return err
			}
			return os.Rename(full+".new", full)
		}
		return nil
	})
	ctx.Step(`^a directory or device is in its place by the time it is opened$`, func() error {
		w.swap = func(full string) error {
			if err := os.Remove(full); err != nil {
				return err
			}
			return os.Mkdir(full, 0o755)
		}
		return nil
	})
	ctx.Step(`^the include is copied into a container workspace on a platform without no\-follow opens$`, func() error {
		var buf bytes.Buffer
		var swapErr error
		w.manifest, w.copyErr = docker.WriteIncludeTarWithoutNoFollow(&buf, w.dir, []string{"real.txt"}, func(full string) {
			if w.swap != nil {
				swapErr = w.swap(full)
			}
		})
		w.tarBytes = buf.Bytes()
		return swapErr
	})
	ctx.Step(`^nothing is copied for that include$`, func() error {
		if w.copyErr != nil {
			return w.copyErr
		}
		if _, ok := w.manifest["real.txt"]; ok || len(w.manifest) != 0 {
			return fmt.Errorf("include was copied: %v", w.manifest)
		}
		return nil
	})
	ctx.Step(`^the outside file's contents do not appear in the container workspace$`, func() error {
		if bytes.Contains(w.tarBytes, []byte(raceOutsideSecret)) {
			return fmt.Errorf("outside file contents were copied")
		}
		return nil
	})
	ctx.Step(`^the file is copied to the container workspace with its contents intact$`, func() error {
		if w.copyErr != nil {
			return w.copyErr
		}
		if _, ok := w.manifest["real.txt"]; !ok || !bytes.Contains(w.tarBytes, []byte("hello")) {
			return fmt.Errorf("regular file not copied: %v", w.manifest)
		}
		return nil
	})

	ctx.Step(`^a status page handler configured as on Windows$`, func() error { w.windows = true; return nil })
	ctx.Step(`^a web handler on a unix host$`, func() error { w.windows = false; return nil })
	ctx.Step(`^the engine status page is requested$`, func() error {
		store, err := sqlite.NewStore(":memory:")
		if err != nil {
			return err
		}
		opts := []web.HandlerOption{web.WithEngineStatusConfig(web.EngineStatusConfig{DataDir: os.TempDir()})}
		if w.windows {
			opts = append(opts, web.WithHostProbe(windowsHost{}))
		}
		h, err := web.NewHandler(store, store, opts...)
		if err != nil {
			return err
		}
		w.srv = httptest.NewServer(h)
		resp, err := http.Get(w.srv.URL + "/")
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		w.status, w.page = resp.StatusCode, string(b)
		return err
	})
	ctx.Step(`^the page is served successfully$`, func() error {
		if w.status != http.StatusOK {
			return fmt.Errorf("status page returned %d", w.status)
		}
		return nil
	})
	ctx.Step(`^the page does not contain "Disk 0%"$`, func() error {
		if strings.Contains(w.page, "Disk 0%") {
			return fmt.Errorf("page contains %q", "Disk 0%")
		}
		return nil
	})
	ctx.Step(`^the page shows the disk usage as unknown or omits it$`, func() error {
		m := regexp.MustCompile(`data-widget="disk"[^>]*aria-label="([^"]*)"`).FindStringSubmatch(w.page)
		if m == nil {
			if strings.Contains(w.page, `data-widget="disk"`) {
				return fmt.Errorf("disk widget present but its label could not be read")
			}
			return nil // omitted
		}
		if !strings.Contains(strings.ToLower(m[1]), "unknown") {
			return fmt.Errorf("disk widget label %q does not say unknown", m[1])
		}
		return nil
	})
	ctx.Step(`^the page shows a disk usage percentage for the data directory$`, func() error {
		if w.status != http.StatusOK {
			return fmt.Errorf("status page returned %d", w.status)
		}
		m := regexp.MustCompile(`data-widget="disk"[^>]*aria-label="Disk (\d+)% used`).FindStringSubmatch(w.page)
		if m == nil || m[1] == "0" {
			return fmt.Errorf("no real Disk percentage on the page: %v", m)
		}
		return nil
	})

	ctx.Step(`^the feature file "windows_vet_clean\.feature"$`, func() error {
		b, err := os.ReadFile("windows_vet_clean.feature")
		w.featureText = string(b)
		return err
	})
	ctx.Step(`^its Windows engine status scenario is read$`, func() error {
		for _, blk := range strings.Split(w.featureText, "Scenario:")[1:] {
			if strings.Contains(blk, "Windows") && strings.Contains(blk, "engine status is requested") {
				w.scenario = blk
				return nil
			}
		}
		return fmt.Errorf("no Windows engine status scenario found")
	})
	ctx.Step(`^its steps assert that disk usage is unknown or omitted, not merely that the page is served$`, func() error {
		var then []string
		for _, l := range strings.Split(w.scenario, "\n") {
			if l = strings.TrimSpace(l); strings.HasPrefix(l, "Then ") || strings.HasPrefix(l, "And ") {
				then = append(then, strings.ToLower(l))
			}
		}
		for _, l := range then {
			if strings.Contains(l, "unknown") || strings.Contains(l, "omit") {
				return nil
			}
		}
		return fmt.Errorf("no step asserts unknown or omitted disk usage: %v", then)
	})

	ctx.Step(`^a go test run whose output says "no tests to run"$`, func() error {
		w.evalErr = nil
		w.page = "ok  \tgithub.com/x/web\t0.01s [no tests to run]\n"
		return nil
	})
	ctx.Step(`^the unix "engine status is requested" step evaluates the result$`, func() error {
		w.evalErr = evalEngineStatusTests(w.page, nil)
		return nil
	})
	ctx.Step(`^the step fails and reports that no tests ran$`, func() error {
		if w.evalErr == nil || !strings.Contains(w.evalErr.Error(), "no tests ran") {
			return fmt.Errorf("step did not fail with a no-tests message: %v", w.evalErr)
		}
		return nil
	})
}
