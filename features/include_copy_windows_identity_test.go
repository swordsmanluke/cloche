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

func init() { registerScenarios(initIncludeCopyWindowsIdentityScenarios) }

func initIncludeCopyWindowsIdentityScenarios(ctx *godog.ScenarioContext) {
	var (
		vetText, swapKind string
		vetFail           error
		dir, outside      string
		tarBytes          []byte
		digests           map[string]string
		copyErr           error
		winSources        map[string]string
		testText          string
		testFail          error
	)
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		vetText, swapKind, vetFail = "", "", nil
		dir, outside, tarBytes, digests, copyErr = "", "", nil, nil, nil
		winSources, testText, testFail = nil, "", nil
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		for _, d := range []string{dir, outside} {
			if d != "" {
				_ = os.RemoveAll(d)
			}
		}
		return c, nil
	})

	ctx.Step(`^the docker adapter package is vetted with GOOS=windows$`, func() error {
		vetText, vetFail = runInRepo([]string{"GOOS=windows", "GOARCH=amd64"}, "go", "vet", "./internal/adapters/docker/")
		return nil
	})
	ctx.Step(`^the vet completes with no errors$`, func() error {
		if vetFail != nil || strings.TrimSpace(vetText) != "" {
			return fmt.Errorf("vet failed: %v\n%s", vetFail, vetText)
		}
		return nil
	})

	ctx.Step(`^the docker adapter's Windows-specific source files$`, func() error {
		out, err := exec.Command("git", "-C", "..", "ls-files", "--cached", "--others", "--exclude-standard", "internal/adapters/docker").Output()
		if err != nil {
			return err
		}
		winSources = map[string]string{}
		for _, f := range strings.Fields(string(out)) {
			if !strings.HasSuffix(f, ".go") || strings.HasSuffix(f, "_test.go") {
				continue
			}
			b, err := os.ReadFile(filepath.Join("..", f))
			if err != nil {
				return err
			}
			src := string(b)
			if strings.HasSuffix(f, "_windows.go") || strings.Contains(src, "//go:build windows") {
				winSources[f] = src
			}
		}
		if len(winSources) == 0 {
			return fmt.Errorf("no Windows-specific source files found")
		}
		return nil
	})
	ctx.Step(`^they obtain the volume serial number and file index from the opened handle$`, func() error {
		for _, src := range winSources {
			if strings.Contains(src, "GetFileInformationByHandle") && strings.Contains(src, "VolumeSerialNumber") &&
				strings.Contains(src, "FileIndexHigh") && strings.Contains(src, "FileIndexLow") && strings.Contains(src, ".Fd()") {
				return nil
			}
		}
		return fmt.Errorf("no Windows file uses GetFileInformationByHandle on the opened file's handle")
	})
	ctx.Step(`^the include copy does not rely on os\.SameFile of an Lstat result on Windows$`, func() error {
		b, err := os.ReadFile("../internal/adapters/docker/include_copy.go")
		if err != nil {
			return err
		}
		if strings.Contains(string(b), "os.SameFile") {
			return fmt.Errorf("include_copy.go (shared with Windows) still calls os.SameFile")
		}
		for f, src := range winSources {
			if strings.Contains(src, "os.SameFile") {
				return fmt.Errorf("%s calls os.SameFile", f)
			}
		}
		return nil
	})

	ctx.Step(`^an include directory containing a regular file "([^"]*)"$`, func(name string) error {
		dir, outside = mkTemp(), mkTemp()
		return os.WriteFile(filepath.Join(dir, name), []byte("original-content"), 0o644)
	})
	ctx.Step(`^the file is replaced by a different file after it is inspected but before it is opened$`, func() error {
		swapKind = "file"
		return nil
	})
	ctx.Step(`^the file is replaced by a symlink to a secret outside the directory before it is opened$`, func() error {
		swapKind = "symlink"
		return os.WriteFile(filepath.Join(outside, "secret"), []byte("top-secret"), 0o644)
	})
	ctx.Step(`^the include files are copied into the container archive$`, func() error {
		var buf bytes.Buffer
		swap := func(full string) {
			switch swapKind {
			case "file":
				// Create the new file before freeing the old so the inode is not reused.
				tmp := full + ".new"
				if err := os.WriteFile(tmp, []byte("swapped-in-content"), 0o644); err != nil {
					copyErr = err
					return
				}
				copyErr = os.Rename(tmp, full)
			case "symlink":
				_ = os.Remove(full)
				copyErr = os.Symlink(filepath.Join(outside, "secret"), full)
			}
		}
		if swapKind == "" {
			digests, copyErr = docker.WriteIncludeTar(&buf, dir, []string{"a.txt"})
		} else {
			// The no-O_NOFOLLOW path is the one Windows takes: only the
			// identity check guards the swap.
			var err error
			digests, err = docker.WriteIncludeTarWithoutNoFollow(&buf, dir, []string{"a.txt"}, swap)
			if copyErr == nil {
				copyErr = err
			}
		}
		tarBytes = buf.Bytes()
		return copyErr
	})
	ctx.Step(`^the archive does not contain the swapped-in content$`, func() error {
		if _, ok := digests["a.txt"]; ok || bytes.Contains(tarBytes, []byte("swapped-in-content")) {
			return fmt.Errorf("swapped file was copied: %v", digests)
		}
		return nil
	})
	ctx.Step(`^the archive does not contain the secret$`, func() error {
		if _, ok := digests["a.txt"]; ok || bytes.Contains(tarBytes, []byte("top-secret")) {
			return fmt.Errorf("secret was copied: %v", digests)
		}
		return nil
	})
	ctx.Step(`^the archive contains "([^"]*)" with its original content$`, func(name string) error {
		if _, ok := digests[name]; !ok || !bytes.Contains(tarBytes, []byte("original-content")) {
			return fmt.Errorf("%s not copied intact: %v", name, digests)
		}
		return nil
	})

	ctx.Step(`^the docker adapter package tests are run$`, func() error {
		testText, testFail = runInRepo(nil, "go", "test", "-count=1", "./internal/adapters/docker/")
		return nil
	})
	ctx.Step(`^they pass$`, func() error {
		if testFail != nil {
			return fmt.Errorf("docker adapter tests failed: %v\n%s", testFail, testText)
		}
		return nil
	})
}
