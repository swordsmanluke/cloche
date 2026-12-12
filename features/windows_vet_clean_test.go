package features_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
)

func init() { registerScenarios(initWindowsVetCleanScenarios) }

func runInRepo(env []string, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = ".."
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func initWindowsVetCleanScenarios(ctx *godog.ScenarioContext) {
	var (
		target  string
		vetText string
		vetFail error

		projectDir, outsideDir string
		manifest               map[string]string
		tarBytes               []byte
		copyErr                error

		checkResult error
	)
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		target, vetText, vetFail = "", "", nil
		projectDir, outsideDir, manifest, tarBytes, copyErr, checkResult = "", "", nil, nil, nil, nil
		return c, nil
	})

	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		for _, d := range []string{projectDir, outsideDir} {
			if d != "" {
				_ = os.RemoveAll(d)
			}
		}
		return c, nil
	})

	ctx.Step(`^the windows vet target "([^"]*)"$`, func(t string) error { target = t; return nil })
	ctx.Step(`^go vet runs with GOOS=windows$`, func() error {
		vetText, vetFail = runInRepo([]string{"GOOS=windows", "GOARCH=amd64"}, "go", "vet", target)
		return nil
	})
	ctx.Step(`^go vet runs for the host platform$`, func() error {
		vetText, vetFail = runInRepo(nil, "go", "vet", target)
		return nil
	})
	ctx.Step(`^vet exits successfully with no output$`, func() error {
		if vetFail != nil || strings.TrimSpace(vetText) != "" {
			return fmt.Errorf("vet of %s: err=%v output:\n%s", target, vetFail, vetText)
		}
		return nil
	})

	// The "vet succeeds" step must fail on any error, dependency errors included.
	ctx.Step(`^a vet run that failed with an error in a dependency package$`, func() error {
		vetText = "# github.com/example/dep\ndep/x.go:1:1: undefined: syscall.Kill\n"
		vetFail = fmt.Errorf("exit status 1")
		return nil
	})
	ctx.Step(`^the "vet succeeds" check evaluates the result$`, func() error {
		checkResult = evalVetSucceeds(target, vetText, vetFail)
		return nil
	})
	ctx.Step(`^the check fails and shows the vet output$`, func() error {
		if checkResult == nil {
			return fmt.Errorf("check passed despite a dependency vet error")
		}
		if !strings.Contains(checkResult.Error(), "undefined: syscall.Kill") {
			return fmt.Errorf("check error does not show the vet output: %v", checkResult)
		}
		return nil
	})

	ctx.Step(`^an include source that is a symlink to a file outside the project$`, func() error {
		projectDir, outsideDir = mkTemp(), mkTemp()
		if err := os.WriteFile(filepath.Join(outsideDir, "secret"), []byte("top-secret"), 0o644); err != nil {
			return err
		}
		return os.Symlink(filepath.Join(outsideDir, "secret"), filepath.Join(projectDir, "link"))
	})
	ctx.Step(`^an include source that is a regular file$`, func() error {
		projectDir = mkTemp()
		return os.WriteFile(filepath.Join(projectDir, "real.txt"), []byte("hello"), 0o644)
	})
	ctx.Step(`^the include is copied into a container workspace$`, func() error {
		var buf bytes.Buffer
		files := []string{"link", "real.txt"}
		manifest, copyErr = docker.WriteIncludeTar(&buf, projectDir, files)
		tarBytes = buf.Bytes()
		return nil
	})
	ctx.Step(`^the symlink is refused and its target is not copied$`, func() error {
		if copyErr != nil {
			return copyErr
		}
		if _, ok := manifest["link"]; ok {
			return fmt.Errorf("symlink was copied: %v", manifest)
		}
		if bytes.Contains(tarBytes, []byte("top-secret")) {
			return fmt.Errorf("symlink target contents were copied")
		}
		return nil
	})
	ctx.Step(`^the file is copied with its contents intact$`, func() error {
		if copyErr != nil {
			return copyErr
		}
		if _, ok := manifest["real.txt"]; !ok || !bytes.Contains(tarBytes, []byte("hello")) {
			return fmt.Errorf("regular file not copied: manifest=%v", manifest)
		}
		return nil
	})

	// The disk probe is unexported in the web package, so exercise it through
	// that package's own tests, and check the Windows build's file set.
	var webMode string
	ctx.Step(`^a running web handler on a unix host$`, func() error { webMode = "unix"; return nil })
	ctx.Step(`^a web handler built for Windows$`, func() error { webMode = "windows"; return nil })
	var webOut string
	var webErr error
	ctx.Step(`^the engine status is requested$`, func() error {
		// Unix: run the real disk probe tests. Windows: list files the build uses.
		if webMode == "windows" {
			webOut, webErr = runInRepo([]string{"GOOS=windows", "GOARCH=amd64"}, "go", "list", "-f", "{{.GoFiles}}", "./internal/adapters/web/")
			return nil
		}
		webOut, webErr = runInRepo(nil, "go", "test", "-count=1", "-run", "TestDiskPercent|EngineStatus", "./internal/adapters/web/")
		webErr = evalEngineStatusTests(webOut, webErr)
		return nil
	})
	ctx.Step(`^the response includes the free disk space for the data directory$`, func() error {
		if webErr != nil {
			return fmt.Errorf("web disk/engine status tests failed:\n%s", webOut)
		}
		return nil
	})
	ctx.Step(`^the response shows the disk usage as unknown rather than 0%$`, func() error {
		if webErr != nil {
			return fmt.Errorf("go list for windows failed:\n%s", webOut)
		}
		if !strings.Contains(webOut, "diskpercent_windows.go") || strings.Contains(webOut, "diskpercent_unix.go") {
			return fmt.Errorf("windows build uses wrong disk probe files: %s", webOut)
		}
		// The rendered page is covered by include_race_disk_unknown.feature;
		// here, check the Windows probe reports unknown and not 0.
		src, err := os.ReadFile(filepath.Join("..", "internal", "adapters", "web", "diskpercent_windows.go"))
		if err != nil {
			return err
		}
		if !strings.Contains(string(src), "return DiskUnknown") {
			return fmt.Errorf("the Windows disk probe does not report DiskUnknown:\n%s", src)
		}
		return nil
	})
}

// evalEngineStatusTests is the unix "engine status is requested" check: the go
// test run must succeed and must actually have run tests.
func evalEngineStatusTests(out string, err error) error {
	if err != nil {
		return err
	}
	if strings.Contains(out, "no tests to run") {
		return fmt.Errorf("no tests ran: the -run pattern matched nothing:\n%s", out)
	}
	return nil
}

func mkTemp() string {
	d, err := os.MkdirTemp("", "winvet-*")
	if err != nil {
		panic(err)
	}
	return d
}

// evalVetSucceeds is the "vet succeeds" check: any vet error fails it.
func evalVetSucceeds(target, out string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("vet of %s failed:\n%s", target, out)
}
