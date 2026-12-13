package features_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/adapters/web/systemtest"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
	"github.com/swordsmanluke/cloche/internal/sweeper"
)

func init() { registerScenarios(initContainerSweeperScenarios) }

// sweepWorld is one scenario's daemon: a real run store holding the settings,
// the real System page over HTTP, a stand-in Docker and the real sweeper.
type sweepWorld struct {
	dir     string
	store   *sqlite.Store
	docker  *systemtest.Docker
	server  *httptest.Server
	handler *web.Handler
	page    string // the System page as last opened
	disk    int
	now     time.Time
	sweeper *sweeper.Sweeper
	ids     map[string]string // "8 day" -> container id
	logs    bytes.Buffer
	runs    int // sweeps counted by the daily-run scenario
	logSave io.Writer
}

// countingStore counts the sweeps: each one lists the runs once.
type countingStore struct {
	ports.RunStore
	w *sweepWorld
}

func (c countingStore) ListRuns(ctx context.Context, since time.Time) ([]*domain.Run, error) {
	c.w.runs++
	return c.RunStore.ListRuns(ctx, since)
}

func (w *sweepWorld) close() {
	if w.server != nil {
		w.server.Close()
	}
	if w.handler != nil {
		w.handler.Close()
	}
	if w.store != nil {
		w.store.Close()
		os.RemoveAll(w.dir)
	}
	if w.logSave != nil {
		log.SetOutput(w.logSave)
	}
	*w = sweepWorld{}
}

// ensure starts the daemon on first use.
func (w *sweepWorld) ensure() error {
	if w.store != nil {
		return nil
	}
	var err error
	if w.dir, err = os.MkdirTemp("", "container-sweeper"); err != nil {
		return err
	}
	if w.store, err = sqlite.NewStore(filepath.Join(w.dir, "cloche.db")); err != nil {
		return err
	}
	w.docker = systemtest.NewDocker()
	w.ids = map[string]string{}
	w.now = time.Now()
	if w.handler, err = web.NewHandler(w.store, w.store, web.WithCleanupSettings(w.store), web.WithContainerManager(w.docker)); err != nil {
		return err
	}
	w.server = httptest.NewServer(w.handler)
	w.sweeper = &sweeper.Sweeper{Runs: countingStore{w.store, w}, Settings: w.store, Containers: w.docker,
		DiskPercent: func() int { return w.disk }, Now: func() time.Time { return w.now }}
	return nil
}

func (w *sweepWorld) daemon() error { return w.ensure() }

func (w *sweepWorld) saveSettings(s sweeper.Settings) error {
	if err := w.ensure(); err != nil {
		return err
	}
	return sweeper.Save(context.Background(), w.store, s)
}

func (w *sweepWorld) keepAndNotFull() error {
	w.disk = 40
	return w.saveSettings(sweeper.Defaults)
}

func (w *sweepWorld) thresholdAndAge() error {
	return w.saveSettings(sweeper.Settings{KeepFailedDays: 7, DiskThresholdPercent: 90, FullDiskAgeHours: 4})
}

func (w *sweepWorld) diskIs(pct int) error { w.disk = pct; return w.ensure() }

// seed adds a stopped container that ended age ago.
func (w *sweepWorld) seed(label string, state domain.RunState, age time.Duration) error {
	if err := w.ensure(); err != nil {
		return err
	}
	id := "cl-" + strings.ReplaceAll(label, " ", "-")
	w.ids[label] = id
	w.docker.Add(id, 1<<20)
	return systemtest.SeedRun(context.Background(), w.store, systemtest.Run{ID: "run-" + id, ProjectDir: "/work/p", TaskID: "t-" + id,
		Container: id, State: state, Kept: true, Ended: w.now.Add(-age)})
}

const (
	hour = time.Hour
	day  = 24 * time.Hour
)

func (w *sweepWorld) failed8and6() error {
	if err := w.seed("8 day", domain.RunStateFailed, 8*day); err != nil {
		return err
	}
	return w.seed("6 day", domain.RunStateFailed, 6*day)
}

func (w *sweepWorld) stopped5and3h() error {
	if err := w.seed("5 hour", domain.RunStateFailed, 5*hour); err != nil {
		return err
	}
	return w.seed("3 hour", domain.RunStateFailed, 3*hour)
}

func (w *sweepWorld) stopped5hNotFailedPast() error {
	return w.seed("5 hour", domain.RunStateCancelled, 5*hour)
}

func (w *sweepWorld) running30d() error {
	if err := w.seed("running", domain.RunStateRunning, 30*day); err != nil {
		return err
	}
	w.docker.SetRunning(w.ids["running"])
	return nil
}

func (w *sweepWorld) foreign30d() error {
	if err := w.ensure(); err != nil {
		return err
	}
	w.ids["foreign"] = "someone-elses-db"
	w.docker.Add("someone-elses-db", 1<<20) // stopped 30 days ago, in no run
	return nil
}

func (w *sweepWorld) failed3d() error { return w.seed("3 day", domain.RunStateFailed, 3*day) }

func (w *sweepWorld) failed9dAndStopped5h() error {
	if err := w.seed("9 day", domain.RunStateFailed, 9*day); err != nil {
		return err
	}
	return w.seed("5 hour", domain.RunStateCancelled, 5*hour)
}

func (w *sweepWorld) sweep() error {
	if err := w.ensure(); err != nil {
		return err
	}
	if w.logSave == nil {
		w.logSave = log.Writer()
	}
	log.SetOutput(&w.logs)
	_, err := w.sweeper.Sweep(context.Background())
	return err
}

func (w *sweepWorld) container(label string) (id string, exists bool, err error) {
	id, ok := w.ids[label]
	if !ok {
		return "", false, fmt.Errorf("no %q container was set up", label)
	}
	return id, w.docker.Exists(id), nil
}

func (w *sweepWorld) isDeleted(label string) error {
	id, exists, err := w.container(label)
	if err != nil {
		return err
	}
	if exists {
		return fmt.Errorf("the %s container %s still exists", label, id)
	}
	runs, err := w.store.ListRuns(context.Background(), time.Time{})
	if err != nil {
		return err
	}
	for _, r := range runs {
		if r.ContainerID == id && r.ContainerKept {
			return fmt.Errorf("run %s still lists %s as retained", r.ID, id)
		}
	}
	return nil
}

func (w *sweepWorld) isKept(label string) error {
	id, exists, err := w.container(label)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("the %s container %s was deleted", label, id)
	}
	return nil
}

var inputRe = `<input[^>]*name="%s"[^>]*value="(\d+)"`

func (w *sweepWorld) open() error {
	if err := w.ensure(); err != nil {
		return err
	}
	resp, err := http.Get(w.server.URL + "/system")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return fmt.Errorf("GET /system: %s", resp.Status)
	}
	w.page = string(b)
	return nil
}

func (w *sweepWorld) shows(name, want string) error {
	m := regexp.MustCompile(fmt.Sprintf(inputRe, name)).FindStringSubmatch(w.page)
	if m == nil {
		return fmt.Errorf("the System page has no %s setting", name)
	}
	if m[1] != want {
		return fmt.Errorf("%s shows %s, want %s", name, m[1], want)
	}
	return nil
}

func (w *sweepWorld) post(days, pct, hours string) error {
	if err := w.ensure(); err != nil {
		return err
	}
	resp, err := http.PostForm(w.server.URL+"/system/cleanup", url.Values{"keep_days": {days}, "disk_percent": {pct}, "full_disk_hours": {hours}})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 { // the redirect back to the System page was followed
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("saving the settings: %s: %.300s", resp.Status, b)
	}
	return nil
}

// dailyRun runs the sweeper loop on a virtual clock for 49 hours.
func (w *sweepWorld) runFor49h() error {
	if err := w.ensure(); err != nil {
		return err
	}
	var mu sync.Mutex
	virtual := time.Duration(0)
	idle := make(chan struct{})
	w.sweeper.After = func(d time.Duration) <-chan time.Time {
		mu.Lock()
		defer mu.Unlock()
		virtual += d
		if virtual > 49*hour {
			select {
			case <-idle:
			default:
				close(idle)
			}
			return nil // the daemon would still be waiting
		}
		ch := make(chan time.Time, 1)
		ch <- w.now.Add(virtual)
		return ch
	}
	w.sweeper.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return w.now.Add(virtual) }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); w.sweeper.Run(ctx) }()
	select {
	case <-idle:
	case <-time.After(10 * time.Second):
		cancel()
		return errors.New("the sweeper did not reach the end of the 49 hours")
	}
	cancel()
	<-done
	return nil
}

func (w *sweepWorld) ranTwiceToThrice() error {
	if w.runs < 2 || w.runs > 3 {
		return fmt.Errorf("the sweeper ran %d times in 49 hours, want 2 or 3", w.runs)
	}
	return nil
}

func (w *sweepWorld) logNames() error {
	out := w.logs.String()
	for _, label := range []string{"9 day", "5 hour"} {
		if !strings.Contains(out, "deleted container "+w.ids[label]) {
			return fmt.Errorf("the log does not name %s as deleted:\n%s", w.ids[label], out)
		}
	}
	return nil
}

func (w *sweepWorld) logReasons() error {
	lineOf := func(label string) string {
		for _, l := range strings.Split(w.logs.String(), "\n") {
			if strings.Contains(l, "deleted container "+w.ids[label]) {
				return l
			}
		}
		return ""
	}
	if l := lineOf("9 day"); !strings.Contains(l, "keep setting") || strings.Contains(l, "disk") {
		return fmt.Errorf("the old failed container's log line gives no age reason: %q", l)
	}
	if l := lineOf("5 hour"); !strings.Contains(l, "disk 95% full") || strings.Contains(l, "keep setting") {
		return fmt.Errorf("the other container's log line gives no full-disk reason: %q", l)
	}
	return nil
}

// docSection is the System page section of the dashboard documentation.
type docWorld struct{ section string }

func (d *docWorld) load() error {
	b, err := os.ReadFile("../docs/web-dashboard.md")
	if err != nil {
		return err
	}
	d.section = string(b)
	return nil
}

func (d *docWorld) read() error {
	if err := d.load(); err != nil {
		return err
	}
	i := strings.Index(d.section, "## Container cleanup")
	if i < 0 {
		return errors.New("docs/web-dashboard.md has no \"Container cleanup\" section")
	}
	rest := d.section[i+3:]
	if j := strings.Index(rest, "\n## "); j >= 0 {
		rest = rest[:j]
	}
	d.section = rest
	return nil
}

func (d *docWorld) describes() error {
	low := strings.ToLower(d.section)
	for _, want := range []string{"7 days", "90%", "4 hours", "once a day", "disk", "never", "restart", "failed", "system page"} {
		if !strings.Contains(low, want) {
			return fmt.Errorf("the cleanup section does not mention %q", want)
		}
	}
	return nil
}

// sweepShared is the sweep world of the scenario being run; the disk-watch
// scenarios reuse its stand-in daemon and its container steps.
var sweepShared = &sweepWorld{}

func initContainerSweeperScenarios(ctx *godog.ScenarioContext) {
	w := sweepShared
	d := &docWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		return c, nil
	})
	step := func(re string, f any) { ctx.Step(re, f) }

	step(`^a fresh daemon whose cleanup settings were never changed$`, w.daemon)
	step(`^the daemon is running with the default cleanup settings$`, w.daemon)
	step(`^the owner opens the System page for cleanup settings$`, w.open)
	step(`^the owner reopens the System page for cleanup settings$`, w.open)
	step(`^the cleanup settings show failed containers kept for (\d+) days$`, func(n string) error { return w.shows("keep_days", n) })
	step(`^the cleanup settings show a disk fullness threshold of (\d+) percent$`, func(n string) error { return w.shows("disk_percent", n) })
	step(`^the cleanup settings show a full-disk container age of (\d+) hours$`, func(n string) error { return w.shows("full_disk_hours", n) })
	step(`^the owner saves cleanup settings of 3 days, 80 percent and 2 hours$`, func() error { return w.post("3", "80", "2") })
	step(`^the keep setting is 7 days and the disk is not full$`, w.keepAndNotFull)
	step(`^cloche has a stopped failed container 8 days old and another 6 days old$`, w.failed8and6)
	step(`^the daily sweep runs$`, w.sweep)
	step(`^the sweep runs$`, w.sweep)
	step(`^the next sweep runs without a daemon restart$`, w.sweep)
	step(`^the (\d+) (day|hour) old container is deleted$`, func(n, unit string) error { return w.isDeleted(n + " " + unit) })
	step(`^the (\d+) (day|hour) old container is kept$`, func(n, unit string) error { return w.isKept(n + " " + unit) })
	step(`^the disk threshold is 90 percent and the full-disk age is 4 hours$`, w.thresholdAndAge)
	step(`^the disk is (\d+) percent full$`, func(n int) error { return w.diskIs(n) })
	step(`^cloche has stopped containers 5 hours old and 3 hours old$`, w.stopped5and3h)
	step(`^cloche has a stopped container 5 hours old that is not a failed one past its keep days$`, w.stopped5hNotFailedPast)
	step(`^cloche has a running container 30 days old$`, w.running30d)
	step(`^a container that cloche did not create stopped 30 days ago$`, w.foreign30d)
	step(`^the running container is kept$`, func() error { return w.isKept("running") })
	step(`^the foreign container is kept$`, func() error { return w.isKept("foreign") })
	step(`^cloche has a stopped failed container 3 days old$`, w.failed3d)
	step(`^the owner saves a keep setting of 2 days on the System page$`, func() error { return w.post("2", "90", "4") })
	step(`^the daemon has been running for 49 hours$`, w.runFor49h)
	step(`^the sweeper has run at least twice and at most three times$`, w.ranTwiceToThrice)
	step(`^cloche has a stopped failed container 9 days old and a stopped container 5 hours old$`, w.failed9dAndStopped5h)
	step(`^the daemon log names each deleted container$`, w.logNames)
	step(`^the log gives the age reason for the old failed one and the full-disk reason for the other$`, w.logReasons)
	// "the dashboard documentation docs/web-dashboard.md" is bound in system_delete_progress_test.go;
	// a second binding would shadow it, so read loads the file itself.
	step(`^the System page section is read for cleanup$`, d.read)
	step(`^it describes the three settings, their defaults, the daily sweep and the full-disk rule$`, d.describes)
}
