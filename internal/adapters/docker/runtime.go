package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/draauth"
	"github.com/swordsmanluke/cloche/internal/mcpauth"
	"github.com/swordsmanluke/cloche/internal/ports"
)

type Runtime struct {
	// mcpSecret is the daemon-generated HMAC key used to mint per-run bearer
	// tokens for the /mcp ask_user tool. Empty disables MCP config injection.
	mcpSecret []byte
}

func NewRuntime() (*Runtime, error) {
	if _, err := exec.LookPath("docker"); err != nil {
		return nil, fmt.Errorf("docker not found in PATH: %w", err)
	}
	return &Runtime{}, nil
}

// SetMCPSecret configures the HMAC key used to mint per-run bearer tokens
// (CLOCHE_MCP_TOKEN) for containers started by this runtime. Must match the
// secret the daemon's web handler validates against (see web.WithHelpMCP).
func (r *Runtime) SetMCPSecret(secret []byte) {
	r.mcpSecret = secret
}

// mcpEnvArgs returns the "-e KEY=VALUE" docker create flags exposing the
// ask_user MCP endpoint to a container, or nil if the help channel isn't
// configured (no secret) or the web dashboard isn't enabled (no httpAddr).
func mcpEnvArgs(mcpSecret []byte, httpAddr, runID string) []string {
	if runID == "" || len(mcpSecret) == 0 || httpAddr == "" {
		return nil
	}
	containerHTTPAddr := httpAddr
	containerHTTPAddr = strings.Replace(containerHTTPAddr, "127.0.0.1:", "host.docker.internal:", 1)
	containerHTTPAddr = strings.Replace(containerHTTPAddr, "0.0.0.0:", "host.docker.internal:", 1)
	mcpURL := fmt.Sprintf("http://%s/mcp?run_id=%s", containerHTTPAddr, runID)
	return []string{
		"-e", "CLOCHE_MCP_URL=" + mcpURL,
		"-e", "CLOCHE_MCP_TOKEN=" + mcpauth.Token(mcpSecret, runID),
	}
}

// draEnvArgs returns the docker create flags giving a DRA wake-up container
// its credential for the daemon's DRA API: CLOCHE_DRA_URL (the API base),
// CLOCHE_DRA_TOKEN (valid only while the run is active) and CLOCHE_DRA_NAME.
// It returns nil for any other container.
func draEnvArgs(secret []byte, httpAddr string, cfg ports.ContainerConfig) []string {
	if cfg.DRA == "" || cfg.RunID == "" || len(secret) == 0 || httpAddr == "" {
		return nil
	}
	project := cfg.HostProjectDir
	if project == "" {
		project = cfg.ProjectDir
	}
	tok := draauth.Token(secret, draauth.Claims{RunID: cfg.RunID, Project: project, DRA: cfg.DRA})
	if tok == "" {
		return nil
	}
	return []string{
		"-e", "CLOCHE_DRA_URL=http://" + draContainerHTTPAddr(httpAddr),
		"-e", "CLOCHE_DRA_TOKEN=" + tok,
		"-e", "CLOCHE_DRA_NAME=" + cfg.DRA,
	}
}

// draContainerHTTPAddr maps the daemon's HTTP listen address to the address
// a DRA container dials. A listen address on this host (loopback, a wildcard
// or no host: "127.0.0.1:8080", "localhost:8080", "0.0.0.0:8080", ":8080")
// means nothing inside the container; there host.docker.internal resolves to
// the egress sidecar, which forwards the same port to the daemon (DRAProfile).
// Any other host is returned unchanged.
func draContainerHTTPAddr(httpAddr string) string {
	addr := strings.TrimPrefix(httpAddr, "http://")
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	switch host {
	case "", "localhost", "0.0.0.0", "::":
	default:
		if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
			return addr
		}
	}
	return net.JoinHostPort("host.docker.internal", port)
}

func (r *Runtime) Start(ctx context.Context, cfg ports.ContainerConfig) (string, error) {
	id, err := r.start(ctx, cfg)
	if err != nil && cfg.Locked != nil {
		// Don't leak the egress sidecar/network of a container that never started.
		// A container docker created but failed to start is still attached
		// to the network, which docker will not remove until it is gone.
		name := containerNameFor(cfg)
		network, _ := egressNames(name)
		bg := context.Background()
		removeSidecar(bg, network)
		// Best effort: the container may never have been created, and the
		// original start error is the one the caller needs.
		_ = exec.CommandContext(bg, "docker", "rm", "-f", name).Run()
		teardownEgress(bg, network)
	}
	return id, err
}

// containerNameFor is the docker name Start gives a container.
func containerNameFor(cfg ports.ContainerConfig) string {
	if cfg.TaskID != "" && cfg.AttemptID != "" {
		return cfg.AttemptID + "-" + cfg.WorkflowName
	}
	return cfg.RunID
}

func (r *Runtime) start(ctx context.Context, cfg ports.ContainerConfig) (string, error) {
	startTime := time.Now()
	// timer is nil (a no-op) when the caller is not recording a start.
	timer := domain.StartTimerFrom(ctx)
	log.Printf("runtime.Start: creating container (image=%s workflow=%s attempt=%s)", cfg.Image, cfg.WorkflowName, cfg.AttemptID)

	// Build docker create args
	containerCmd := cfg.Cmd
	useDefaultCmd := len(containerCmd) == 0
	if useDefaultCmd {
		containerCmd = []string{"cloche-agent", ".cloche/" + cfg.WorkflowName + ".cloche"}
	}
	// Any cloche-agent invocation (default workflow-file mode or explicit
	// session mode) needs the root chown+gosu wrapper: docker creates the
	// .cloche/runs bind-mount target parents as root at start, and without
	// the chown the agent user cannot create .cloche/output. Only genuinely
	// custom commands (e.g. tests on non-cloche images) run raw.
	useAgentWrapper := useDefaultCmd || containerCmd[0] == "cloche-agent"

	args := []string{
		"create",
		"--workdir", "/workspace",
		"--log-driver", "json-file",
	}
	// Locked containers get their network from the egress sidecar below
	// (no host-gateway, no public DNS).
	if cfg.Locked == nil {
		args = append(args,
			"--add-host=host.docker.internal:host-gateway",
			"--dns", "8.8.8.8",
			"--dns", "8.8.4.4")
	}

	if cfg.Interactive {
		args = append(args, "-i", "-t")
	}

	// Name container uniquely. Use task-attempt-workflow when available
	// (allows concurrent runs of the same workflow), fall back to run ID.
	containerName := cfg.RunID
	if cfg.TaskID != "" && cfg.AttemptID != "" {
		containerName = cfg.AttemptID + "-" + cfg.WorkflowName
	}
	if containerName != "" {
		args = append(args, "--name", containerName)
	}

	// Pass run ID, task ID, and attempt ID into container
	if cfg.RunID != "" {
		args = append(args, "-e", "CLOCHE_RUN_ID="+cfg.RunID)
	}
	if cfg.TaskID != "" {
		args = append(args, "-e", "CLOCHE_TASK_ID="+cfg.TaskID)
	}
	if cfg.AttemptID != "" {
		args = append(args, "-e", "CLOCHE_ATTEMPT_ID="+cfg.AttemptID)
	}
	// Pass ANTHROPIC_API_KEY into container if set
	if key := os.Getenv("ANTHROPIC_API_KEY"); key != "" {
		args = append(args, "-e", "ANTHROPIC_API_KEY")
	}

	// Pass daemon gRPC address so in-container clo commands can reach the daemon.
	// The host is reachable at host.docker.internal (added via --add-host above).
	clocheAddr := os.Getenv("CLOCHE_ADDR")
	if clocheAddr == "" {
		clocheAddr = config.DefaultAddr()
	}
	// Convert localhost addresses to host.docker.internal for container access.
	containerAddr := clocheAddr
	containerAddr = strings.Replace(containerAddr, "127.0.0.1:", "host.docker.internal:", 1)
	containerAddr = strings.Replace(containerAddr, "0.0.0.0:", "host.docker.internal:", 1)
	args = append(args, "-e", "CLOCHE_ADDR="+containerAddr)

	// Pass the ask_user MCP endpoint + a per-run bearer token so the prompt
	// adapter can wire --mcp-config. Only available when both the web
	// dashboard (CLOCHE_HTTP) and the help channel (r.mcpSecret) are enabled.
	args = append(args, mcpEnvArgs(r.mcpSecret, os.Getenv("CLOCHE_HTTP"), cfg.RunID)...)
	args = append(args, draEnvArgs(r.mcpSecret, os.Getenv("CLOCHE_HTTP"), cfg)...)

	// Claude auth files are copied (not mounted) after docker create so each
	// container gets its own copy — avoids concurrent write conflicts.

	// Bind-mount the host run directory (.cloche/runs/<run-id>) into the container
	// so that files written by host workflow steps (e.g. task_prompt.md written by
	// prepare-prompt.sh) are accessible to container steps via clo get task_prompt_path.
	// .cloche/runs/ is excluded from the project copy by .clocheignore, so without
	// this mount those files would be invisible inside the container.
	// The mount sources from the LIVE project dir (HostProjectDir), never the
	// seed dir: when ProjectDir is a clean-snapshot clone it has no runtime
	// state and is deleted right after start, which would leave the mount
	// pointing at an empty orphaned directory.
	// Both dirs are empty for resume containers (committed image has workspace
	// state); skip the mount in that case.
	if mountRoot := runsMountRoot(cfg); mountRoot != "" && cfg.RunID != "" {
		hostRunDir := filepath.Join(mountRoot, ".cloche", "runs", cfg.RunID)
		if err := os.MkdirAll(hostRunDir, 0755); err == nil {
			args = append(args, "-v", hostRunDir+":/workspace/.cloche/runs/"+cfg.RunID)
		}
	}

	for _, v := range cfg.Volumes {
		args = append(args, "-v", v)
	}

	// Support extra volume mounts via CLOCHE_EXTRA_MOUNTS (comma-separated host:container pairs).
	// Locked containers never get these: they are how credentials reach runs.
	if mounts := os.Getenv("CLOCHE_EXTRA_MOUNTS"); mounts != "" && cfg.Locked == nil {
		for _, m := range strings.Split(mounts, ",") {
			if strings.Contains(m, ":") {
				args = append(args, "-v", m)
			}
		}
	}

	// Support extra env vars via CLOCHE_EXTRA_ENV (comma-separated KEY=VALUE pairs)
	if extraEnv := os.Getenv("CLOCHE_EXTRA_ENV"); extraEnv != "" && cfg.Locked == nil {
		for _, e := range strings.Split(extraEnv, ",") {
			if strings.Contains(e, "=") {
				args = append(args, "-e", e)
			}
		}
	}

	for _, e := range cfg.Env {
		args = append(args, "-e", e)
	}

	if cfg.Locked != nil {
		if containerName == "" {
			return "", fmt.Errorf("locked container needs a run or attempt id for its name")
		}
		timer.Begin(domain.PhaseEgress)
		network, ip, err := startEgress(ctx, containerName, cfg.Image, cfg.Locked)
		if err != nil {
			return "", fmt.Errorf("starting egress sidecar: %w", err)
		}
		args = append(args, lockedNetworkArgs(network, ip)...)
	}
	// Normal runs have open network: the agent needs it for git push and API access.

	// An attempt with services joins its network; the label lets Remove drop
	// the network with the attempt's last container.
	if cfg.Locked == nil && cfg.Network != "" {
		args = append(args, "--network", cfg.Network, "--label", labelServiceNet+"="+cfg.Network)
	}

	if cfg.Locked != nil {
		args = append(args, "--user", "root", cfg.Image, "sh", "-c",
			lockedWrapperCmd(containerCmd, cfg.Locked.WritablePaths))
	} else if useAgentWrapper {
		// Start as root to fix ownership of docker-cp'd files and
		// root-created mount-point directories, then drop to the agent user
		// via gosu (direct setuid+exec, no intermediate shell — avoids
		// stdout buffering issues that su/sh cause).
		args = append(args, "--user", "root")
		wrappedCmd := fmt.Sprintf(
			"chown -R agent:agent /workspace"+
				" && chown -R agent:agent /home/agent/.claude 2>/dev/null"+
				" && rm -rf /workspace/.serena"+
				" && f=/home/agent/.claude/settings.json"+
				` && [ -f "$f" ] && sed -i '/"enabledPlugins"/,/}/d' "$f"`+
				"; exec gosu agent %s",
			strings.Join(containerCmd, " "),
		)
		args = append(args, cfg.Image, "sh", "-c", wrappedCmd)
	} else if cfg.Interactive {
		// Interactive console: same chown + gosu wrapper so auth files
		// and project files are accessible to the agent user.
		args = append(args, "--user", "root")
		wrappedCmd := fmt.Sprintf(
			"chown -R agent:agent /workspace"+
				" && chown -R agent:agent /home/agent/.claude 2>/dev/null"+
				" && chown agent:agent /home/agent/.claude.json 2>/dev/null"+
				" && f=/home/agent/.claude/settings.json"+
				` && [ -f "$f" ] && sed -i '/"enabledPlugins"/,/}/d' "$f"`+
				"; exec gosu agent %s",
			strings.Join(containerCmd, " "),
		)
		args = append(args, cfg.Image, "sh", "-c", wrappedCmd)
	} else {
		// Custom command on a non-cloche image (e.g. tests with alpine).
		args = append(args, cfg.Image)
		args = append(args, containerCmd...)
	}

	// docker create
	timer.Begin(domain.PhaseCreate)
	createCmd := exec.CommandContext(ctx, "docker", args...)
	var stdout, stderr bytes.Buffer
	createCmd.Stdout = &stdout
	createCmd.Stderr = &stderr
	if err := createCmd.Run(); err != nil {
		return "", fmt.Errorf("creating container: %s: %w", stderr.String(), err)
	}
	containerID := strings.TrimSpace(stdout.String())
	log.Printf("runtime.Start: container created %s (%.1fs)", containerID, time.Since(startTime).Seconds())

	// 3. Copy project files into container, respecting .clocheignore
	if cfg.ProjectDir != "" {
		timer.Begin(domain.PhaseCopy)
		t := time.Now()
		log.Printf("runtime.Start: copying project files into %s", containerID)
		patterns, err := parseClocheignore(cfg.ProjectDir)
		if err != nil {
			exec.CommandContext(ctx, "docker", "rm", "-f", containerID).Run()
			return "", fmt.Errorf("parsing .clocheignore: %w", err)
		}

		patterns = append(patterns, excludePatterns(cfg.ExcludePaths)...)
		if len(cfg.ExcludePaths) > 0 {
			log.Printf("runtime.Start: leaving unselected repos out of %s: %s", containerID, strings.Join(cfg.ExcludePaths, ", "))
		}
		if len(cfg.CopyOnly) > 0 {
			only, err := copyOnlyPatterns(cfg.ProjectDir, cfg.CopyOnly)
			if err != nil {
				exec.CommandContext(ctx, "docker", "rm", "-f", containerID).Run()
				return "", fmt.Errorf("limiting project copy: %w", err)
			}
			patterns = append(patterns, only...)
			log.Printf("runtime.Start: limiting copy into %s to: %s", containerID, strings.Join(cfg.CopyOnly, ", "))
		}
		if err := copyProjectToContainer(ctx, cfg.ProjectDir, containerID, patterns); err != nil {
			exec.CommandContext(ctx, "docker", "rm", "-f", containerID).Run()
			return "", err
		}
		log.Printf("runtime.Start: project copy done for %s (%.1fs)", containerID, time.Since(t).Seconds())

		// .clocheinclude: copy untracked/ignored files named there from the
		// LIVE project dir (a clean-snapshot seed has none of them). In only.
		includeDigests, err := copyIncludes(ctx, cfg, containerID)
		if err != nil {
			exec.CommandContext(ctx, "docker", "rm", "-f", containerID).Run()
			return "", err
		}
		timer.Begin(domain.PhaseOverrides) // overrides, extra dirs, prompt, then auth

		// Apply .cloche/overrides/ on top of the workspace: plain files are
		// copied, *.merge.<ext> files are merged into their targets. Staged
		// on the host first so a bad merge file fails the run before
		// anything reaches the container.
		stageDir, err := os.MkdirTemp("", "cloche-overrides")
		if err != nil {
			exec.CommandContext(ctx, "docker", "rm", "-f", containerID).Run()
			return "", fmt.Errorf("staging overrides: %w", err)
		}
		defer os.RemoveAll(stageDir)
		if err := stageOverrides(cfg.ProjectDir, patterns, stageDir); err != nil {
			exec.CommandContext(ctx, "docker", "rm", "-f", containerID).Run()
			return "", fmt.Errorf("applying .cloche/overrides: %w", err)
		}
		if entries, _ := os.ReadDir(stageDir); len(entries) > 0 {
			log.Printf("runtime.Start: applying overrides for %s", containerID)
			overrideCmd := exec.CommandContext(ctx, "docker", "cp", stageDir+"/.", containerID+":/workspace/")
			var cpStderr bytes.Buffer
			overrideCmd.Stderr = &cpStderr
			if err := overrideCmd.Run(); err != nil {
				exec.CommandContext(ctx, "docker", "rm", "-f", containerID).Run()
				return "", fmt.Errorf("copying overrides: %s: %w", strings.TrimSpace(cpStderr.String()), err)
			}
			log.Printf("runtime.Start: overrides done for %s", containerID)
		}

		// Record what the overrides wrote (merged content included) so
		// extraction can keep it out of the result branch. Written even when
		// there are no overrides: a missing manifest then reliably means
		// "pre-manifest container".
		manifest, err := buildOverridesManifest(stageDir)
		// Included files are recorded too, so unchanged ones stay out of the
		// result branch. An override at the same path wins: it was copied last.
		for rel, d := range includeDigests {
			if _, ok := manifest.Files[rel]; !ok && err == nil {
				manifest.Files[rel] = d
			}
		}
		if err == nil {
			err = writeOverridesManifest(ctx, containerID, manifest)
		}
		if err != nil {
			exec.CommandContext(ctx, "docker", "rm", "-f", containerID).Run()
			return "", fmt.Errorf("writing overrides manifest: %w", err)
		}
	}

	// 3a. Copy extra directories (local-path modules outside the project).
	for _, ed := range cfg.ExtraDirs {
		dst := "/workspace/" + strings.TrimPrefix(ed.Dst, "/")
		// The container is created but not started, so docker cp creates dst.
		cpCmd := exec.CommandContext(ctx, "docker", "cp", ed.Src+"/.", containerID+":"+dst)
		var cpStderr bytes.Buffer
		cpCmd.Stderr = &cpStderr
		if err := cpCmd.Run(); err != nil {
			log.Printf("runtime.Start: copying %s into %s: %v: %s", ed.Src, dst, err, cpStderr.String())
		}
	}

	// 3b. Write prompt into container (.cloche/runs/ is excluded by .clocheignore,
	//      so prompt.txt must be injected separately).
	if cfg.Prompt != "" && cfg.TaskID != "" {
		log.Printf("runtime.Start: writing prompt for %s", containerID)
		promptDir := filepath.Join(os.TempDir(), "cloche-prompt-"+cfg.RunID)
		runsDir := filepath.Join(promptDir, ".cloche", "runs", cfg.TaskID)
		if err := os.MkdirAll(runsDir, 0755); err == nil {
			_ = os.WriteFile(filepath.Join(runsDir, "prompt.txt"), []byte(cfg.Prompt), 0644)
			cpCmd := exec.CommandContext(ctx, "docker", "cp", promptDir+"/.", containerID+":/workspace/")
			_ = cpCmd.Run()
			os.RemoveAll(promptDir)
		}
		log.Printf("runtime.Start: prompt done for %s", containerID)
	}

	// 4. Copy Claude auth files into container (each gets its own copy).
	// Only copy auth-relevant files — not the full ~/.claude directory
	// which contains large history, session, and debug data.
	timer.Begin(domain.PhaseOverrides)
	log.Printf("runtime.Start: copying auth files for %s", containerID)
	if home, err := os.UserHomeDir(); err == nil {
		claudeDir := home + "/.claude"
		// Stage auth files in a temp directory, then docker cp the
		// directory into the container. This avoids needing `docker exec`
		// (container isn't running yet) and ensures the directory exists.
		tmpAuth, tmpErr := os.MkdirTemp("", "cloche-auth")
		if tmpErr == nil {
			defer os.RemoveAll(tmpAuth)
			// Autonomous runs get credentials plus the auth/env keys of
			// settings.json only (see filterAgentSettings); settings.local.json
			// is host permissions and is not copied. Interactive consoles get
			// all three files unchanged.
			for _, name := range []string{".credentials.json", "settings.json", "settings.local.json"} {
				src := filepath.Join(claudeDir, name)
				data, err := os.ReadFile(src)
				if err != nil {
					continue
				}
				if !cfg.Interactive {
					if name == "settings.local.json" {
						continue
					}
					if name == "settings.json" {
						var kept []string
						data, kept = filterAgentSettings(data)
						log.Printf("runtime.Start: settings.json for %s reduced to auth keys %v (autonomous run)", containerID, kept)
					}
				}
				os.WriteFile(filepath.Join(tmpAuth, name), data, 0644)
			}
			exec.CommandContext(ctx, "docker", "cp", tmpAuth+"/.", containerID+":/home/agent/.claude/").Run()
		}
		// ~/.claude.json contains UI state needed by interactive Claude Code
		// sessions (e.g. "already set up" flag). Copy it for interactive
		// containers; skip for autonomous runs where it causes cached
		// rate-limit info to leak between containers.
		if cfg.Interactive {
			claudeJSON := home + "/.claude.json"
			if _, statErr := os.Stat(claudeJSON); statErr == nil {
				exec.CommandContext(ctx, "docker", "cp", claudeJSON, containerID+":/home/agent/.claude.json").Run()
			}
		}
	}
	log.Printf("runtime.Start: auth copy done for %s", containerID)

	// 5. Start the container (skip for interactive — Attach handles start).
	if !cfg.Interactive {
		log.Printf("runtime.Start: starting container %s", containerID)
		timer.Begin(domain.PhaseStart)
		startCmd := exec.CommandContext(ctx, "docker", "start", containerID)
		var startStderr bytes.Buffer
		startCmd.Stderr = &startStderr
		if err := startCmd.Run(); err != nil {
			exec.CommandContext(ctx, "docker", "rm", "-f", containerID).Run()
			return "", fmt.Errorf("starting container: %s: %w", startStderr.String(), err)
		}

		// Verify the container actually transitioned to running. docker start
		// can return success while the container remains in "created" state on
		// some hosts. Catching this here surfaces a concrete error instead of
		// letting SessionFor hang for the full step timeout.
		log.Printf("runtime.Start: verifying container %s reached running state", containerID)
		timer.Begin(domain.PhaseRunning)
		if err := r.waitForRunning(ctx, containerID, cfg.Locked != nil); err != nil {
			// Capture logs before removal: a container that failed fast (e.g.
			// the locked wrapper's lock-down failure) explains why only there.
			logs, _ := r.Logs(context.Background(), containerID)
			exec.CommandContext(context.Background(), "docker", "rm", "-f", containerID).Run()
			if logs = strings.TrimSpace(logs); logs != "" {
				if len(logs) > 2048 {
					logs = logs[len(logs)-2048:]
				}
				return "", fmt.Errorf("container %s: %w: container output: %s", containerID, err, logs)
			}
			return "", fmt.Errorf("container %s: %w", containerID, err)
		}
	}

	log.Printf("runtime.Start: container %s ready (total %.1fs)", containerID, time.Since(startTime).Seconds())
	return containerID, nil
}

// startedSuccessfully reports whether a container's inspect status counts as
// a successful start: either it's currently running, or it already exited
// with code 0 (a container can only reach "exited" by first being "running",
// so a short-lived command finishing between polls is not a failure).
func startedSuccessfully(status *ports.ContainerStatus) bool {
	return status.Running || (!status.FinishedAt.IsZero() && status.ExitCode == 0)
}

// waitForRunning polls docker inspect until the container reports Running=true,
// returning an error if it does not transition within a short window. This
// catches the "container stuck in Created" failure mode where docker start
// returns success but the container never actually runs.
//
// With settle=true (locked containers) a Running observation is not enough:
// the lock-down wrapper runs before the agent and can fail after the container
// has already started, so the whole window is observed and the wrapper's
// lockdownFailedExitCode anywhere in it is reported as a failure.
func (r *Runtime) waitForRunning(ctx context.Context, containerID string, settle bool) error {
	const attempts = 5
	const interval = 300 * time.Millisecond

	for i := 0; i < attempts; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return fmt.Errorf("waiting for running state: %w", ctx.Err())
			case <-time.After(interval):
			}
		}
		status, err := r.Inspect(ctx, containerID)
		if err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("waiting for running state: %w", ctx.Err())
			}
			continue // transient inspect error; retry
		}
		if settle {
			exited := !status.Running && !status.FinishedAt.IsZero()
			if exited && status.ExitCode == lockdownFailedExitCode {
				return fmt.Errorf("exited with code %d during startup (lock-down could not be applied)", status.ExitCode)
			}
			// Any other exit means the wrapper got as far as exec'ing the
			// agent command: the container started, and its exit code is
			// Wait's to report.
			if exited || (i == attempts-1 && status.Running) {
				return nil
			}
			continue
		}
		if startedSuccessfully(status) {
			return nil
		}
	}

	if ctx.Err() != nil {
		return fmt.Errorf("waiting for running state: %w", ctx.Err())
	}

	// Fetch the actual status string for a meaningful error message.
	stateCmd := exec.CommandContext(context.Background(), "docker", "inspect",
		"--format", "{{.State.Status}}", containerID)
	stateOut, _ := stateCmd.Output()
	state := strings.TrimSpace(string(stateOut))
	if state == "" {
		state = "unknown"
	}
	return fmt.Errorf("stuck in %q state after start (not running)", state)
}

// TeardownSidecar removes the egress sidecar of a locked container, if any.
// Safe to call more than once.
func (r *Runtime) TeardownSidecar(ctx context.Context, containerID string) {
	teardownSidecarFor(ctx, containerID)
}

// RemoveEgressNetwork removes the egress network (and sidecar) of a stopped
// locked container, if it had one, while keeping the container for debugging.
// The container is disconnected first: docker will not remove a network that
// still has containers attached. A kept container cannot be restarted
// afterwards, but its logs and filesystem stay inspectable.
func (r *Runtime) RemoveEgressNetwork(ctx context.Context, containerID string) {
	network := egressNetworkOf(ctx, containerID)
	if network == "" {
		return
	}
	// Best-effort like the rest of egress teardown: the disconnect fails
	// harmlessly when the container is already detached or gone, and if it
	// fails otherwise the network rm below fails too, leaving the network for
	// Remove to delete with the container.
	_ = exec.CommandContext(ctx, "docker", "network", "disconnect", "-f", network, containerID).Run()
	teardownEgress(ctx, network)
}

func (r *Runtime) Stop(ctx context.Context, containerID string) error {
	cmd := exec.CommandContext(ctx, "docker", "stop", containerID)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	err := cmd.Run()
	// Every run end stops the main container; a locked one no longer needs
	// its egress proxy even if the container is kept for debugging.
	teardownSidecarFor(context.WithoutCancel(ctx), containerID)
	if err != nil {
		return fmt.Errorf("stopping container: %s: %w", stderr.String(), err)
	}
	return nil
}

func (r *Runtime) AttachOutput(ctx context.Context, containerID string) (io.ReadCloser, error) {
	cmd := exec.CommandContext(ctx, "docker", "logs", "-f", containerID)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("creating stdout pipe: %w", err)
	}
	// Merge container stderr into the same pipe so we capture all output.
	cmd.Stderr = cmd.Stdout

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("attaching to container output: %w", err)
	}

	return &cmdReadCloser{ReadCloser: stdout, cmd: cmd}, nil
}

func (r *Runtime) Wait(ctx context.Context, containerID string) (int, error) {
	cmd := exec.CommandContext(ctx, "docker", "wait", containerID)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return -1, fmt.Errorf("waiting for container: %s: %w", stderr.String(), err)
	}

	code, err := strconv.Atoi(strings.TrimSpace(stdout.String()))
	if err != nil {
		return -1, fmt.Errorf("parsing exit code %q: %w", stdout.String(), err)
	}
	return code, nil
}

func (r *Runtime) CopyFrom(ctx context.Context, containerID string, srcPath, dstPath string) error {
	cmd := exec.CommandContext(ctx, "docker", "cp", containerID+":"+srcPath, dstPath)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("copying from container: %s: %w", stderr.String(), err)
	}
	return nil
}

func (r *Runtime) Logs(ctx context.Context, containerID string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", "logs", containerID)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("getting container logs: %s: %w", stderr.String(), err)
	}
	// Combine stdout and stderr
	combined := stdout.String() + stderr.String()
	return combined, nil
}

func (r *Runtime) Remove(ctx context.Context, containerID string) error {
	// Read the network names first: they come from the container's labels.
	egressNet := egressNetworkOf(ctx, containerID)
	if egressNet != "" {
		removeSidecar(ctx, egressNet)
	}
	serviceNet := serviceNetworkOf(ctx, containerID)
	cmd := exec.CommandContext(ctx, "docker", "rm", "-f", containerID)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	// The egress network can only be removed once the main container is gone
	// (docker refuses while one is attached, including a stopped one), so it
	// is removed after the container, and even if removing the container
	// failed (it is then disconnected first).
	if egressNet != "" {
		if err != nil {
			// Best effort: the rm error below is the one returned; a failed
			// disconnect only means the network removal may also fail.
			_ = exec.CommandContext(ctx, "docker", "network", "disconnect", "-f", egressNet, containerID).Run()
		}
		teardownEgress(ctx, egressNet)
	}
	if err != nil {
		return fmt.Errorf("removing container: %s: %w", stderr.String(), err)
	}
	// The attempt's service network goes with its last container (agent or
	// service); while one is attached docker could not remove it anyway.
	if serviceNet != "" {
		removeNetworkIfEmpty(ctx, serviceNet)
	}
	return nil
}

func (r *Runtime) Inspect(ctx context.Context, containerID string) (*ports.ContainerStatus, error) {
	cmd := exec.CommandContext(ctx, "docker", "inspect",
		"--format", "{{.State.Running}} {{.State.ExitCode}} {{.State.FinishedAt}}",
		containerID)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("inspecting container: %s: %w", stderr.String(), err)
	}

	parts := strings.SplitN(strings.TrimSpace(stdout.String()), " ", 3)
	if len(parts) < 3 {
		return nil, fmt.Errorf("unexpected inspect output: %s", stdout.String())
	}

	running := parts[0] == "true"
	exitCode := 0
	fmt.Sscanf(parts[1], "%d", &exitCode)
	finishedAt, _ := time.Parse(time.RFC3339Nano, parts[2])

	return &ports.ContainerStatus{
		Running:    running,
		ExitCode:   exitCode,
		FinishedAt: finishedAt,
	}, nil
}

// ContainerSize returns the container's total disk usage (writable layer +
// root filesystem), satisfying ports.ContainerSizer. Requires `docker inspect
// --size`, which computes disk usage on demand and can be slow on hosts with
// many containers.
func (r *Runtime) ContainerSize(ctx context.Context, containerID string) (int64, error) {
	cmd := exec.CommandContext(ctx, "docker", "inspect", "--size",
		"--format", "{{.SizeRootFs}}", containerID)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return 0, fmt.Errorf("inspecting container size: %s: %w", stderr.String(), err)
	}

	size, err := strconv.ParseInt(strings.TrimSpace(stdout.String()), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parsing container size %q: %w", stdout.String(), err)
	}
	return size, nil
}

func (r *Runtime) Commit(ctx context.Context, containerID string) (string, error) {
	short := containerID
	if len(short) > 12 {
		short = short[:12]
	}
	tag := "cloche-resume-" + short
	cmd := exec.CommandContext(ctx, "docker", "commit", containerID, tag)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("committing container: %s: %w", stderr.String(), err)
	}
	return tag, nil
}

// CommitContainer creates a Docker image from the given container, preserving
// its filesystem state for cross-attempt resume. The image is tagged as
// "cloche-resume:<attemptID>-<containerID>" for traceability.
func (r *Runtime) CommitContainer(ctx context.Context, containerID, attemptID string) (string, error) {
	tag := "cloche-resume:" + attemptID + "-" + containerID
	cmd := exec.CommandContext(ctx, "docker", "commit", containerID, tag)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("committing container: %s: %w", stderr.String(), err)
	}
	return tag, nil
}

// CommitContainerAs creates a Docker image from the given container tagged
// exactly as given (no derived naming), used by the help-channel park
// mechanism ("cloche-park-<run-id>").
func (r *Runtime) CommitContainerAs(ctx context.Context, containerID, tag string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", "commit", containerID, tag)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("committing container: %s: %w", stderr.String(), err)
	}
	return tag, nil
}

// RemoveImage removes a Docker image by tag.
func (r *Runtime) RemoveImage(ctx context.Context, imageTag string) error {
	cmd := exec.CommandContext(ctx, "docker", "rmi", imageTag)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("removing image %s: %s: %w", imageTag, stderr.String(), err)
	}
	return nil
}

func (r *Runtime) CopyTo(ctx context.Context, containerID string, srcPath, dstPath string) error {
	cmd := exec.CommandContext(ctx, "docker", "cp", srcPath, containerID+":"+dstPath)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("copying to container: %s: %w", stderr.String(), err)
	}
	return nil
}

// CopyTarFrom streams a tar archive of srcPath from the container to w using
// "docker cp containerID:srcPath -". The archive contains the contents of
// srcPath (a directory) and can be re-injected with CopyTarTo.
func (r *Runtime) CopyTarFrom(ctx context.Context, containerID, srcPath string, w io.Writer) error {
	cmd := exec.CommandContext(ctx, "docker", "cp", containerID+":"+srcPath, "-")
	var stderr bytes.Buffer
	cmd.Stdout = w
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("copying tar from container: %s: %w", stderr.String(), err)
	}
	return nil
}

// CopyTarTo streams a tar archive from r into the container at dst using
// "docker cp - containerID:dst". The destination directory must already exist
// (docker cp - auto-extracts the archive into dst). Mirrors the project-copy
// path that pipes a tar stream into "docker cp -".
func (r *Runtime) CopyTarTo(ctx context.Context, containerID string, rd io.Reader, dst string) error {
	cmd := exec.CommandContext(ctx, "docker", "cp", "-", containerID+":"+dst)
	var stderr bytes.Buffer
	cmd.Stdin = rd
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("copying tar to container: %s: %w", stderr.String(), err)
	}
	return nil
}

// emptyDirScript deletes everything inside $1 but not $1 itself, which may
// be a mount point. The three globs cover plain names, dotfiles and
// "..name"; a glob that matches nothing stays literal and rm -f ignores it.
// Shell globs rather than find, so images need neither findutils nor a
// busybox built with `find -exec {} +`.
const emptyDirScript = `cd "$1" && rm -rf -- * .[!.]* ..?*`

// matchDirOwnerScript gives everything under $1 the owner of $1. Files
// "docker cp -" writes are owned by root; the container's start-up wrapper
// already chowned /workspace itself to the agent user. -h makes every
// chown (GNU or busybox, whatever its -R default) change a symlink itself,
// never its target: the script runs as root, and a copied symlink to, say,
// /etc/shadow must not hand that file to the agent user.
const matchDirOwnerScript = `chown -R -h "$(stat -c %u:%g "$1")" "$1"`

// EmptyDir removes the contents of dir inside the container, running as
// root so files of any owner go.
func (r *Runtime) EmptyDir(ctx context.Context, containerID, dir string) error {
	return execAsRoot(ctx, containerID, emptyDirScript, dir)
}

// MatchDirOwner chowns everything under dir to dir's own owner, so files
// copied in with CopyTarTo are writable by the user the container runs as.
func (r *Runtime) MatchDirOwner(ctx context.Context, containerID, dir string) error {
	return execAsRoot(ctx, containerID, matchDirOwnerScript, dir)
}

// execAsRoot runs `sh -c script sh arg` in the container as root.
func execAsRoot(ctx context.Context, containerID, script, arg string) error {
	cmd := exec.CommandContext(ctx, "docker", "exec", "--user", "root", containerID, "sh", "-c", script, "sh", arg)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker exec in %s: %s: %w", containerID, strings.TrimSpace(stderr.String()), err)
	}
	return nil
}

// Attach connects to a running interactive container's stdin/stdout/stderr.
// The container must have been started with Interactive=true. Returns a
// ReadWriteCloser that forwards writes to the container's stdin and reads
// from its merged stdout/stderr.
func (r *Runtime) Attach(ctx context.Context, containerID string) (io.ReadWriteCloser, error) {
	// Use "docker start -ai" rather than separate start + attach so stdin is
	// connected from the moment the container process begins. This prevents
	// agents from seeing "the input device is not a TTY" on startup.
	cmd := exec.CommandContext(ctx, "docker", "start", "-ai", containerID)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("creating stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("creating stdout pipe: %w", err)
	}
	// Merge container stderr into the stdout pipe.
	cmd.Stderr = cmd.Stdout

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("attaching to container: %w", err)
	}

	return &attachConn{stdin: stdin, stdout: stdout, cmd: cmd}, nil
}

// ResizeTerminal resizes the pseudo-TTY of a running interactive container
// using docker exec stty.
func (r *Runtime) ResizeTerminal(ctx context.Context, containerID string, rows, cols int) error {
	cmd := exec.CommandContext(ctx, "docker", "exec", containerID,
		"stty", "rows", strconv.Itoa(rows), "cols", strconv.Itoa(cols))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("resizing terminal: %s: %w", stderr.String(), err)
	}
	return nil
}

// attachConn implements io.ReadWriteCloser for a docker attach session,
// forwarding reads from the container's stdout and writes to its stdin.
type attachConn struct {
	stdin  io.WriteCloser
	stdout io.ReadCloser
	cmd    *exec.Cmd
}

func (a *attachConn) Read(p []byte) (int, error) {
	return a.stdout.Read(p)
}

func (a *attachConn) Write(p []byte) (int, error) {
	return a.stdin.Write(p)
}

func (a *attachConn) Close() error {
	err := a.stdin.Close()
	a.stdout.Close()
	a.cmd.Wait()
	return err
}

// runsMountRoot returns the host directory whose .cloche/runs/<run-id> is
// bind-mounted into the container: the live project root when set, otherwise
// the seed dir for callers that don't distinguish the two. Empty when the
// container has no project dir at all (resume from committed image).
func runsMountRoot(cfg ports.ContainerConfig) string {
	if cfg.HostProjectDir != "" {
		return cfg.HostProjectDir
	}
	return cfg.ProjectDir
}

// copyIncludes streams the run's .clocheinclude files into the container and
// returns their digests. Only the run's repo selection (exclude and
// copy-only paths) scopes them; .clocheignore does not hide an included file.
func copyIncludes(ctx context.Context, cfg ports.ContainerConfig, containerID string) (map[string]string, error) {
	srcDir := cfg.HostProjectDir
	if srcDir == "" {
		srcDir = cfg.ProjectDir
	}
	scope := excludePatterns(cfg.ExcludePaths)
	if len(cfg.CopyOnly) > 0 {
		only, err := copyOnlyPatterns(srcDir, cfg.CopyOnly)
		if err != nil {
			return nil, fmt.Errorf("limiting .clocheinclude copy: %w", err)
		}
		scope = append(scope, only...)
	}
	files, err := includeFilesFor(GitIncludeResolver{}, srcDir, cfg.RepoPaths, scope)
	if err != nil {
		return nil, fmt.Errorf("resolving .clocheinclude: %w", err)
	}
	if len(files) == 0 {
		return nil, nil
	}
	digests, err := TarIncludeCopier{}.CopyIn(ctx, srcDir, containerID, files)
	if err != nil {
		return nil, err
	}
	log.Printf("runtime.Start: copied %d .clocheinclude file(s) into %s", len(digests), containerID)
	return digests, nil
}

// copyProjectToContainer creates a filtered tar archive of the project
// (honoring .clocheignore patterns) and pipes it into the container via
// "docker cp - container:/workspace/".
func copyProjectToContainer(ctx context.Context, projectDir, containerID string, patterns []ignorePattern) error {
	// If no ignore patterns, use the fast path (plain docker cp).
	if len(patterns) == 0 {
		cmd := exec.CommandContext(ctx, "docker", "cp", projectDir+"/.", containerID+":/workspace/")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("copying files to container: %s: %w", stderr.String(), err)
		}
		return nil
	}

	// Ensure /workspace/ exists in the container (docker cp - requires
	// the destination directory to exist already).
	initDir, err := os.MkdirTemp("", "cloche-init")
	if err != nil {
		return fmt.Errorf("creating temp dir: %w", err)
	}
	defer os.RemoveAll(initDir)
	exec.CommandContext(ctx, "docker", "cp", initDir+"/.", containerID+":/workspace/").Run()

	// Pipe a filtered tar into "docker cp -".
	cmd := exec.CommandContext(ctx, "docker", "cp", "-", containerID+":/workspace/")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	pipeR, pipeW := io.Pipe()
	cmd.Stdin = pipeR

	errCh := make(chan error, 1)
	go func() {
		errCh <- cmd.Run()
	}()

	// Write tar archive, skipping ignored files.
	tw := tar.NewWriter(pipeW)
	walkErr := writeTarFromProject(tw, projectDir, patterns)

	if walkErr != nil {
		// Tar build failed: do NOT write the end-of-archive marker. Closing
		// the pipe with an error signals docker cp that the stream is broken,
		// so it returns a non-zero exit code instead of treating the truncated
		// archive as successfully complete.
		pipeW.CloseWithError(walkErr)
	} else {
		tw.Close()
		pipeW.Close()
	}

	cmdErr := <-errCh
	if walkErr != nil {
		return fmt.Errorf("building tar archive: %w", walkErr)
	}
	if cmdErr != nil {
		return fmt.Errorf("copying files to container: %s: %w", stderr.String(), cmdErr)
	}
	// Surface any stderr output as an error even when docker cp exits 0.
	// docker cp can silently skip or truncate entries (tarslip protection,
	// ENOSPC mid-stream, Docker version differences) and still exit cleanly,
	// leaving the container workspace incomplete with no non-zero exit code.
	if stderrOut := strings.TrimSpace(stderr.String()); stderrOut != "" {
		return fmt.Errorf("copying files to container: %s", stderrOut)
	}
	return nil
}

// writeTarFromProject walks projectDir and writes matching files into tw,
// honoring patterns. Symlinks that point outside the project tree are
// dereferenced — their real content is inlined — so Docker's tarslip
// protection does not silently drop them and leave the container workspace
// incomplete.
func writeTarFromProject(tw *tar.Writer, projectDir string, patterns []ignorePattern) error {
	absProjectDir, err := filepath.Abs(projectDir)
	if err != nil {
		return fmt.Errorf("resolving project dir: %w", err)
	}

	// Each git repo's object store is copied last, after its refs, HEAD and
	// packed-refs. Walked in lexical order, .git/objects came before
	// .git/refs, so a commit landing on the host mid-copy (another run's
	// merge) left the copy's refs pointing at objects it didn't have, and the
	// container couldn't commit (manager-pq7v). Objects are append-only, so a
	// store copied after the refs holds everything they point at.
	walk := tarWalkFunc(tw, projectDir, absProjectDir, patterns)
	var objectDirs []string
	err = filepath.Walk(projectDir, func(path string, info os.FileInfo, err error) error {
		if err == nil && info.IsDir() && isGitObjectsDir(path) {
			objectDirs = append(objectDirs, path)
			return filepath.SkipDir
		}
		return walk(path, info, err)
	})
	if err != nil {
		return err
	}
	for _, dir := range objectDirs {
		if err := filepath.Walk(dir, walk); err != nil {
			return err
		}
	}
	return nil
}

// isGitObjectsDir reports whether path is a repository's object store:
// <repo>/.git/objects.
func isGitObjectsDir(path string) bool {
	return filepath.Base(path) == "objects" && filepath.Base(filepath.Dir(path)) == ".git"
}

// tarWalkFunc adds one walked path to the archive. A file that disappears
// between the directory read and its lstat/open (another process's temp file,
// e.g. bd's .beads/issues.jsonl.tmp.* written by a concurrent claim) is
// skipped: it is not part of the project's state, and failing the whole copy
// for it aborted run 01s0.
func tarWalkFunc(tw *tar.Writer, projectDir, absProjectDir string, patterns []ignorePattern) filepath.WalkFunc {
	return func(absPath string, info os.FileInfo, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && absPath != projectDir {
				return nil
			}
			return err
		}

		relPath, _ := filepath.Rel(projectDir, absPath)
		if relPath == "." {
			return nil
		}
		// Normalize to forward slashes for matching.
		relPath = filepath.ToSlash(relPath)

		if isIgnored(patterns, relPath, info.IsDir()) {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		// Skip sockets, devices, and other special files that tar cannot represent.
		mode := info.Mode()
		if mode&(os.ModeSocket|os.ModeDevice|os.ModeNamedPipe|os.ModeCharDevice) != 0 {
			return nil
		}

		// Read symlink target (if any) before creating the header.
		var link string
		if mode&os.ModeSymlink != 0 {
			link, err = os.Readlink(absPath)
			if err != nil {
				return err
			}

			// Resolve the symlink to determine whether its target is inside
			// the project tree. External symlinks are dereferenced: Docker's
			// tarslip protection silently rejects tar entries whose link target
			// escapes the destination directory, causing the copy to truncate.
			target := link
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(absPath), target)
			}
			if resolved, resolveErr := filepath.EvalSymlinks(target); resolveErr == nil && !isInsideDir(resolved, absProjectDir) {
				return addDereferencedEntry(tw, resolved, relPath)
			}
		}

		// Open before writing the header, so a file that vanished is skipped
		// without leaving a header with no content behind.
		var f *os.File
		if info.Mode().IsRegular() {
			f, err = os.Open(absPath)
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			defer f.Close()
		}

		header, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return fmt.Errorf("creating tar header for %s: %w", relPath, err)
		}
		header.Name = relPath

		if err := tw.WriteHeader(header); err != nil {
			return err
		}

		if f == nil {
			return nil
		}
		_, err = io.Copy(tw, f)
		return err
	}
}

// isInsideDir reports whether path is inside (or equal to) dir.
// Both should be absolute, clean paths.
func isInsideDir(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return !strings.HasPrefix(rel, "..")
}

// addDereferencedEntry inlines the content of an external symlink target into
// the tar archive under relPath. For files the content is written as a regular
// file entry; for directories all contents are added recursively. This avoids
// creating symlink tar entries that Docker's tarslip protection would silently
// drop when the link target escapes /workspace/.
func addDereferencedEntry(tw *tar.Writer, resolvedTarget, relPath string) error {
	info, err := os.Stat(resolvedTarget)
	if err != nil {
		return fmt.Errorf("external symlink %q: target inaccessible: %w", relPath, err)
	}

	if !info.IsDir() {
		hdr, herr := tar.FileInfoHeader(info, "")
		if herr != nil {
			return fmt.Errorf("creating tar header for %s: %w", relPath, herr)
		}
		hdr.Name = relPath
		if werr := tw.WriteHeader(hdr); werr != nil {
			return werr
		}
		if info.Mode().IsRegular() {
			f, ferr := os.Open(resolvedTarget)
			if ferr != nil {
				return ferr
			}
			defer f.Close()
			_, cerr := io.Copy(tw, f)
			return cerr
		}
		return nil
	}

	// Directory: walk and include all contents under relPath.
	return filepath.Walk(resolvedTarget, func(path string, fi os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}

		sub, _ := filepath.Rel(resolvedTarget, path)
		sub = filepath.ToSlash(sub)

		var entryPath string
		if sub == "." {
			entryPath = relPath
		} else {
			entryPath = relPath + "/" + sub
		}

		fMode := fi.Mode()
		if fMode&(os.ModeSocket|os.ModeDevice|os.ModeNamedPipe|os.ModeCharDevice) != 0 {
			if fi.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		var linkTarget string
		if fMode&os.ModeSymlink != 0 {
			var lerr error
			linkTarget, lerr = os.Readlink(path)
			if lerr != nil {
				return lerr
			}
			// filepath.Walk does not follow symlinks, so nested symlinks that
			// escape resolvedTarget must be recursively dereferenced — emitting
			// them as plain symlink tar entries would re-trigger Docker's
			// tarslip silent-truncation for any target that escapes /workspace/.
			absTarget := linkTarget
			if !filepath.IsAbs(absTarget) {
				absTarget = filepath.Join(filepath.Dir(path), absTarget)
			}
			if innerResolved, innerErr := filepath.EvalSymlinks(absTarget); innerErr == nil && !isInsideDir(innerResolved, resolvedTarget) {
				return addDereferencedEntry(tw, innerResolved, entryPath)
			}
		}

		hdr, herr := tar.FileInfoHeader(fi, linkTarget)
		if herr != nil {
			return fmt.Errorf("creating tar header for %s: %w", entryPath, herr)
		}
		hdr.Name = entryPath

		if werr := tw.WriteHeader(hdr); werr != nil {
			return werr
		}

		if !fi.Mode().IsRegular() {
			return nil
		}

		f, ferr := os.Open(path)
		if ferr != nil {
			return ferr
		}
		defer f.Close()
		_, cerr := io.Copy(tw, f)
		return cerr
	})
}

type cmdReadCloser struct {
	io.ReadCloser
	cmd *exec.Cmd
}

func (c *cmdReadCloser) Close() error {
	err := c.ReadCloser.Close()
	c.cmd.Wait()
	return err
}
