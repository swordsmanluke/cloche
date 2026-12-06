package features_test

import (
	"archive/tar"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/ports"
)

func init() { registerScenarios(initContainerStartupScenarios) }

// L1 steps (single archive, host symlink refusal) are real; the rest are
// pending until L2 covers the freshness cache, running check and parallel DRA egress.

// startWorld is the per-scenario state of the L1 steps. Only the docker copy
// is faked (it records the stream); the archive is built by the real code.
type startWorld struct {
	in      docker.StartArchiveInput
	proj    string
	copies  int
	entries map[string]*tar.Header
	bodies  map[string]string

	linkDir string
	secret  string
	refuse  error
}

func initContainerStartupScenarios(ctx *godog.ScenarioContext) {
	w := &startWorld{}
	ctx.Step(`^a\ project\ with\ overrides,\ a\ prompt,\ an\ external\ module\ directory\ and\ credentials$`, func() error {
		*w = startWorld{}
		tmp, err := os.MkdirTemp("", "startarchive-feature")
		if err != nil {
			return err
		}
		proj, ext, stage := filepath.Join(tmp, "p"), filepath.Join(tmp, "e"), filepath.Join(tmp, "s")
		for _, d := range []string{proj, ext, stage} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				return err
			}
		}
		files := map[string]struct {
			mode os.FileMode
			body string
		}{
			proj + "/main.go":       {0o644, "package main"},
			proj + "/run.sh":        {0o755, "#!/bin/sh"},
			ext + "/mod.cloche":     {0o644, "module"},
			stage + "/override.txt": {0o644, "override"},
		}
		for p, f := range files {
			if err := os.WriteFile(p, []byte(f.body), f.mode); err != nil {
				return err
			}
			if err := os.Chmod(p, f.mode); err != nil {
				return err
			}
		}
		w.proj = proj
		w.in = docker.StartArchiveInput{
			ProjectDir: proj,
			StageDir:   stage,
			ExtraDirs:  []ports.ExtraDir{{Src: ext, Dst: ".cloche/modules/ext"}},
			TaskID:     "task-1",
			Prompt:     "the prompt",
			AuthFiles:  map[string][]byte{".credentials.json": []byte(`{"token":"t"}`)},
		}
		return nil
	})
	ctx.Step(`^a\ normal\ workflow\ container\ is\ started$`, func() error {
		cp := func(_ context.Context, _ string, r io.Reader) error {
			w.copies++
			w.entries, w.bodies = map[string]*tar.Header{}, map[string]string{}
			tr := tar.NewReader(r)
			for {
				h, err := tr.Next()
				if err == io.EOF {
					return nil
				}
				if err != nil {
					return err
				}
				b, _ := io.ReadAll(tr)
				w.entries[h.Name], w.bodies[h.Name] = h, string(b)
			}
		}
		return docker.SendStartArchiveVia(context.Background(), "container-1", w.in, cp)
	})
	ctx.Step(`^exactly\ one\ copy\ into\ the\ container\ is\ issued$`, func() error {
		if w.copies != 1 {
			return fmt.Errorf("expected exactly 1 copy, got %d", w.copies)
		}
		return nil
	})
	ctx.Step(`^the\ container\ holds\ the\ overrides,\ manifest,\ prompt,\ module\ directories,\ credentials\ and\ project$`, func() error {
		for name, want := range map[string]string{
			"workspace/override.txt":                   "override",
			"workspace/.cloche/runs/task-1/prompt.txt": "the prompt",
			"workspace/.cloche/modules/ext/mod.cloche": "module",
			"home/agent/.claude/.credentials.json":     `{"token":"t"}`,
			"workspace/main.go":                        "package main",
		} {
			if got, ok := w.bodies[name]; !ok || got != want {
				return fmt.Errorf("%s: got %q (present=%v), want %q", name, got, ok, want)
			}
		}
		if _, ok := w.entries["etc/cloche/overrides.json"]; !ok {
			return fmt.Errorf("overrides manifest missing from archive")
		}
		return nil
	})
	ctx.Step(`^every\ file\ in\ the\ container\ has\ the\ owner\ and\ mode\ it\ had\ before\ this\ change$`, func() error {
		// Project files keep their host mode and owner; the manifest is
		// root-owned; prompt and auth carry the host uid as docker cp of a
		// host file did. The workspace and .claude dirs are not re-stamped.
		fi, err := os.Stat(filepath.Join(w.proj, "run.sh"))
		if err != nil {
			return err
		}
		if h := w.entries["workspace/run.sh"]; h == nil || h.FileInfo().Mode().Perm() != fi.Mode().Perm() {
			return fmt.Errorf("run.sh mode not preserved: %+v", h)
		}
		if h := w.entries["etc/cloche/overrides.json"]; h == nil || h.Uid != 0 || h.Gid != 0 {
			return fmt.Errorf("manifest must be root-owned: %+v", h)
		}
		for _, n := range []string{"workspace/.cloche/runs/task-1/prompt.txt", "home/agent/.claude/.credentials.json"} {
			if h := w.entries[n]; h == nil || h.Uid != os.Getuid() || h.Mode&0o777 != 0o644 {
				return fmt.Errorf("%s: unexpected owner/mode: %+v", n, h)
			}
		}
		for _, n := range []string{"workspace/", "home/agent/.claude/"} {
			if _, ok := w.entries[n]; ok {
				return fmt.Errorf("%s must not be re-stamped by the archive", n)
			}
		}
		return nil
	})
	ctx.Step(`^the\ credentials\ are\ copies\ inside\ the\ container\ and\ not\ bind\ mounts$`, func() error {
		h := w.entries["home/agent/.claude/.credentials.json"]
		if h == nil || h.Typeflag != tar.TypeReg {
			return fmt.Errorf("credentials must be a regular file in the archive")
		}
		src, err := os.ReadFile(filepath.Join("..", "internal", "adapters", "docker", "runtime.go"))
		if err != nil {
			return err
		}
		for _, line := range strings.Split(string(src), "\n") {
			if strings.Contains(line, `"-v"`) && strings.Contains(line, ".claude") {
				return fmt.Errorf("auth is bind-mounted: %s", line)
			}
		}
		return nil
	})
	ctx.Step(`^a\ finished\ container\ that\ wrote\ a\ symlink\ where\ the\ host\ expects\ a\ regular\ file$`, func() error {
		tmp, err := os.MkdirTemp("", "symlink-feature")
		if err != nil {
			return err
		}
		w.secret = filepath.Join(tmp, "host-secret")
		if err := os.WriteFile(w.secret, []byte("secret"), 0o600); err != nil {
			return err
		}
		w.linkDir = filepath.Join(tmp, "run")
		if err := os.MkdirAll(w.linkDir, 0o755); err != nil {
			return err
		}
		return os.Symlink(w.secret, filepath.Join(w.linkDir, "notes.md"))
	})
	ctx.Step(`^the\ host\ copies\ or\ publishes\ that\ file$`, func() error {
		w.refuse = docker.RequireRegularFile(filepath.Join(w.linkDir, "notes.md"))
		return nil
	})
	ctx.Step(`^the\ host\ refuses\ it\ and\ nothing\ outside\ the\ run\ directory\ is\ read$`, func() error {
		if w.refuse == nil {
			return fmt.Errorf("symlink was accepted")
		}
		return nil
	})
	ctx.Step(`^a\ Dockerfile\ and\ base\ image\ that\ were\ already\ checked\ on\ this\ daemon$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^another\ container\ is\ started\ from\ them$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^no\ image\ freshness\ inspect\ checks\ run$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the\ Dockerfile\ changes\ or\ the\ base\ image\ is\ replaced$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a\ container\ is\ started$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the\ image\ freshness\ checks\ run\ again$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a\ normal\ workflow\ container\ that\ is\ running$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the\ start\-up\ waits\ for\ it\ to\ be\ running$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the\ wait\ ends\ well\ before\ the\ full\ settle\ window$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a\ locked\ DRA\ container\ that\ is\ running$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the\ full\ settle\ window\ is\ observed\ before\ the\ start\ succeeds$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a\ locked\ DRA\ with\ an\ egress\ allowlist$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the\ DRA\ container\ is\ started$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the\ egress\ sidecar\ and\ internal\ network\ are\ created\ while\ the\ files\ are\ being\ copied$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the\ DRA\ starts\ with\ egress\ limited\ to\ the\ allowlist$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the\ egress\ sidecar\ cannot\ be\ created$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the\ start\ fails\ and\ no\ agent\ runs$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^no\ container\ is\ left\ running\ without\ enforced\ egress$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the\ internal\ network\ cannot\ be\ created$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^two\ locked\ DRAs\ starting\ at\ the\ same\ time$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^both\ containers\ are\ started$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^each\ DRA\ has\ its\ own\ egress\ sidecar\ and\ its\ own\ internal\ network$`, func() error {
		return godog.ErrPending // pending: L2
	})
}
