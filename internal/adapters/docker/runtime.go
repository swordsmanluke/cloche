package docker

import (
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
	"path"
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

	// wrapped containers run the root-side wrapper that waits for the seed.
	wrapped := cfg.Locked != nil || useAgentWrapper || cfg.Interactive
	seeded, err := seedPlanned(cfg, wrapped)
	if err != nil {
		return "", err
	}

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
	// .cloche/runs/ is untracked, so the pushed seed does not carry it and without
	// this mount those files would be invisible inside the container.
	// The mount sources from the LIVE project dir (HostProjectDir).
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

	// A locked start prepares its host side while the egress is set up; other
	// starts prepare once the container is running (below).
	var prep *hostPrep
	defer func() { prep.remove() }()
	if cfg.Locked != nil {
		if containerName == "" {
			return "", fmt.Errorf("locked container needs a run or attempt id for its name")
		}
		timer.Begin(domain.PhaseEgress)
		var network, ip string
		network, ip, prep, err = prepareWithEgress(ctx, cfg, seeded, containerName)
		if err != nil {
			return "", err
		}
		args = append(args, lockedNetworkArgs(network, ip)...)
	}
	// Normal runs have open network: the agent needs it for git push and API access.

	// An attempt with services joins its network; the label lets Remove drop
	// the network with the attempt's last container.
	if cfg.Locked == nil && cfg.Network != "" {
		args = append(args, "--network", cfg.Network, "--label", labelServiceNet+"="+cfg.Network)
	}

	// Every wrapped container waits for the ready marker before it locks down or
	// runs the agent: the workspace is seeded and filled after the container
	// starts (docker exec needs a running container), and the first step must
	// find all of it in place. The wrapper never walks /workspace: the seed and
	// the copies that follow hand their own files to the agent user.
	if cfg.Locked != nil {
		args = append(args, "--user", "root", cfg.Image, "sh", "-c",
			workspaceGate+lockedWrapperCmd(containerCmd, cfg.Locked.WritablePaths))
	} else if useAgentWrapper {
		// Start as root, then drop to the agent user via gosu (direct
		// setuid+exec, no intermediate shell — avoids stdout buffering issues
		// that su/sh cause).
		args = append(args, "--user", "root")
		wrappedCmd := fmt.Sprintf(
			workspaceGate+
				"chown -R agent:agent /home/agent/.claude 2>/dev/null"+
				" && f=/home/agent/.claude/settings.json"+
				` && [ -f "$f" ] && sed -i '/"enabledPlugins"/,/}/d' "$f"`+
				"; exec gosu agent %s",
			strings.Join(containerCmd, " "),
		)
		args = append(args, cfg.Image, "sh", "-c", wrappedCmd)
	} else if cfg.Interactive {
		// Interactive console: same gate + gosu wrapper so auth files and
		// project files are accessible to the agent user.
		args = append(args, "--user", "root")
		wrappedCmd := fmt.Sprintf(
			workspaceGate+
				"chown -R agent:agent /home/agent/.claude 2>/dev/null"+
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
		// The image may have been removed behind the daemon's back: drop its
		// cached freshness so the next start checks it again.
		imageFreshness.forget(cfg.Image)
		return "", fmt.Errorf("creating container: %s: %w", stderr.String(), err)
	}
	containerID := strings.TrimSpace(stdout.String())
	log.Printf("runtime.Start: container created %s (%.1fs)", containerID, time.Since(startTime).Seconds())

	// The start order is create, start, seed (init, push, checkout), the small
	// copies, then the ready marker that releases the wrapper to run the first
	// step. docker exec needs a running container, so nothing is copied before
	// the start. The live project tree is never copied in: only the base commit
	// is pushed, plus the .clocheinclude files.
	fail := func(err error) (string, error) {
		exec.CommandContext(context.Background(), "docker", "rm", "-f", containerID).Run()
		return "", err
	}

	log.Printf("runtime.Start: starting container %s", containerID)
	timer.Begin(domain.PhaseStart)
	startCmd := exec.CommandContext(ctx, "docker", "start", containerID)
	var startStderr bytes.Buffer
	startCmd.Stderr = &startStderr
	if err := startCmd.Run(); err != nil {
		return fail(fmt.Errorf("starting container: %s: %w", startStderr.String(), err))
	}

	// Verify the container actually transitioned to running. docker start
	// can return success while the container remains in "created" state on
	// some hosts. Catching this here surfaces a concrete error instead of
	// letting SessionFor hang for the full step timeout.
	log.Printf("runtime.Start: verifying container %s reached running state", containerID)
	timer.Begin(domain.PhaseRunning)
	if err := r.waitForRunning(ctx, containerID, false); err != nil {
		return fail(r.startFailure(containerID, err))
	}

	if wrapped {
		if seeded {
			timer.Begin(domain.PhaseSeed)
		}
		if prep == nil {
			if prep, err = prepareHost(cfg, seeded, containerName); err != nil {
				return fail(err)
			}
		}
		if seeded {
			log.Printf("runtime.Start: seeding /workspace of %s from %s", containerID, shortSHA(cfg.SeedPush.BaseSHA))
			if err := SeedWorkspace(ctx, dockerSeedTransport{containerID}, *cfg.SeedPush, prep.seedFilter); err != nil {
				return fail(err)
			}
		} else if out, err := (dockerSeedTransport{containerID}).Exec(ctx, "root", "sh", "-c",
			WorkspacePrepScript+" && rm -rf /workspace/.serena"); err != nil {
			// A resumed container's workspace came with its image.
			return fail(seedErr("preparing /workspace", out, err))
		}
		if err := r.copySmallFiles(ctx, cfg, containerID, prep, timer); err != nil {
			return fail(err)
		}
		// An interactive console is released when it is attached, so its
		// terminal sees the agent's first output.
		if !cfg.Interactive {
			if err := releaseWorkspace(ctx, containerID); err != nil {
				return fail(err)
			}
			if cfg.Locked != nil {
				// The lock-down runs now; its failure is only visible after it.
				if err := r.waitForRunning(ctx, containerID, true); err != nil {
					return fail(r.startFailure(containerID, err))
				}
			}
		}
	}

	log.Printf("runtime.Start: container %s ready (total %.1fs)", containerID, time.Since(startTime).Seconds())
	return containerID, nil
}

// projectPatterns is the run's copy filter: the repo selection (unselected
// repos left out, copy-only limits).
func projectPatterns(cfg ports.ContainerConfig, label string) ([]ignorePattern, error) {
	patterns := excludePatterns(cfg.ExcludePaths)
	if len(cfg.ExcludePaths) > 0 {
		log.Printf("runtime.Start: leaving unselected repos out of %s: %s", label, strings.Join(cfg.ExcludePaths, ", "))
	}
	if len(cfg.CopyOnly) > 0 {
		only, err := copyOnlyPatterns(cfg.ProjectDir, cfg.CopyOnly)
		if err != nil {
			return nil, fmt.Errorf("limiting project copy: %w", err)
		}
		patterns = append(patterns, only...)
		log.Printf("runtime.Start: limiting copy into %s to: %s", label, strings.Join(cfg.CopyOnly, ", "))
	}
	return patterns, nil
}

// seedPlanned reports whether cfg's workspace is seeded by push, which every
// start with a project dir is. A start with a project dir but no SeedPush is an
// error: copying the live tree instead would hand the container files the run
// never committed (CLOCHE-A236). A start with no project dir (a resume from a
// committed image) already has its workspace.
func seedPlanned(cfg ports.ContainerConfig, wrapped bool) (bool, error) {
	switch {
	case cfg.ProjectDir == "":
		return false, nil
	case cfg.SeedPush == nil:
		return false, fmt.Errorf("no committed base to seed the container from (CLOCHE-A236: the project's live tree is never copied in); commit the project first")
	case !wrapped:
		return false, fmt.Errorf("push seed requested for a container started without the agent wrapper")
	}
	return true, nil
}

// workspaceReadyFile is the marker the wrapper waits for. The runtime creates it
// once the workspace is seeded and filled.
const workspaceReadyFile = "/tmp/.cloche-workspace-ready"

// workspaceGate is the wrapper's first statement: wait (up to five minutes) for
// the marker, and refuse to run the agent without it.
const workspaceGate = `n=0; while [ ! -e ` + workspaceReadyFile + ` ] && [ "$n" -lt 3000 ]; do sleep 0.1; n=$((n+1)); done;` +
	` [ -e ` + workspaceReadyFile + ` ] || { echo 'cloche: workspace was never seeded; refusing to start the agent' >&2; exit 99; }; `

// releaseWorkspace lets a started wrapper go on to run the agent.
func releaseWorkspace(ctx context.Context, containerID string) error {
	if out, err := (dockerSeedTransport{containerID}).Exec(ctx, "root", "touch", workspaceReadyFile); err != nil {
		return seedErr("releasing the start wrapper", out, err)
	}
	return nil
}

// startFailure adds the container's output to a start error: a container that
// failed fast (e.g. the locked wrapper's lock-down failure) explains why only
// there.
func (r *Runtime) startFailure(containerID string, cause error) error {
	logs, _ := r.Logs(context.Background(), containerID)
	if logs = strings.TrimSpace(logs); logs != "" {
		if len(logs) > 2048 {
			logs = logs[len(logs)-2048:]
		}
		return fmt.Errorf("container %s: %w: container output: %s", containerID, cause, logs)
	}
	return fmt.Errorf("container %s: %w", containerID, cause)
}

// copySmallFiles puts everything but the repository into /workspace and the
// agent's home: .clocheinclude files, overrides and their manifest, external
// module dirs, the prompt and auth. Run after the push and checkout, while the
// container is running (the start wrapper is still waiting). docker cp leaves
// what it writes owned by root or the host user, so the copied paths are handed
// to the agent user.
func (r *Runtime) copySmallFiles(ctx context.Context, cfg ports.ContainerConfig, containerID string, prep *hostPrep, timer *domain.StartTimer) error {
	var owned, ownedTree []string      // container paths to chown: single, whole tree
	timer.Begin(domain.PhaseOverrides) // the seed phase is over
	if cfg.ProjectDir != "" {
		// .clocheinclude: copy untracked/ignored files named there from the
		// LIVE project dir (the pushed base has none of them). In only.
		includeDigests, err := copyIncludes(ctx, cfg, containerID)
		for rel := range includeDigests {
			owned = append(owned, "/workspace/"+rel)
		}
		if err != nil {
			return err
		}
		timer.Begin(domain.PhaseOverrides) // overrides, extra dirs, prompt, then auth

		stageDir := prep.overridesDir
		staged, err := stagedPaths(stageDir)
		if err != nil {
			return fmt.Errorf("listing staged overrides: %w", err)
		}
		for _, rel := range staged {
			owned = append(owned, "/workspace/"+rel)
		}
		if entries, _ := os.ReadDir(stageDir); len(entries) > 0 {
			log.Printf("runtime.Start: applying overrides for %s", containerID)
			overrideCmd := exec.CommandContext(ctx, "docker", "cp", stageDir+"/.", containerID+":/workspace/")
			var cpStderr bytes.Buffer
			overrideCmd.Stderr = &cpStderr
			if err := overrideCmd.Run(); err != nil {
				return fmt.Errorf("copying overrides: %s: %w", strings.TrimSpace(cpStderr.String()), err)
			}
			log.Printf("runtime.Start: overrides done for %s", containerID)
		}

		// Record what the overrides wrote (merged content included) so
		// extraction can keep it out of the result branch. Written even when
		// there are no overrides: a missing manifest then reliably means
		// "pre-manifest container".
		manifest := prep.manifest
		// Included files are recorded too, so unchanged ones stay out of the
		// result branch. An override at the same path wins: it was copied last.
		for rel, d := range includeDigests {
			if _, ok := manifest.Files[rel]; !ok {
				manifest.Files[rel] = d
			}
		}
		if err := writeOverridesManifest(ctx, containerID, manifest); err != nil {
			return fmt.Errorf("writing overrides manifest: %w", err)
		}
	}

	// 3a. Copy extra directories (local-path modules outside the project).
	for _, ed := range cfg.ExtraDirs {
		dst := "/workspace/" + strings.TrimPrefix(ed.Dst, "/")
		// The container is created but not started, so docker cp creates dst.
		cpCmd := exec.CommandContext(ctx, "docker", "cp", ed.Src+"/.", containerID+":"+dst)
		var cpStderr bytes.Buffer
		cpCmd.Stderr = &cpStderr
		ownedTree = append(ownedTree, dst)
		if err := cpCmd.Run(); err != nil {
			log.Printf("runtime.Start: copying %s into %s: %v: %s", ed.Src, dst, err, cpStderr.String())
		}
	}

	// 3b. Write prompt into container (.cloche/runs/ is untracked and not seeded,
	//      so prompt.txt must be injected separately).
	if cfg.Prompt != "" && cfg.TaskID != "" {
		log.Printf("runtime.Start: writing prompt for %s", containerID)
		promptDir := filepath.Join(os.TempDir(), "cloche-prompt-"+cfg.RunID)
		runsDir := filepath.Join(promptDir, ".cloche", "runs", cfg.TaskID)
		if err := os.MkdirAll(runsDir, 0755); err == nil {
			_ = os.WriteFile(filepath.Join(runsDir, "prompt.txt"), []byte(cfg.Prompt), 0644)
			cpCmd := exec.CommandContext(ctx, "docker", "cp", promptDir+"/.", containerID+":/workspace/")
			_ = cpCmd.Run()
			ownedTree = append(ownedTree, "/workspace/.cloche/runs/"+cfg.TaskID)
			os.RemoveAll(promptDir)
		}
		log.Printf("runtime.Start: prompt done for %s", containerID)
	}

	// 4. Copy Claude auth files into container (each gets its own copy), as
	// staged by stageAuthFiles.
	timer.Begin(domain.PhaseOverrides)
	log.Printf("runtime.Start: copying auth files for %s", containerID)
	if prep.authDir != "" {
		if _, err := dockerRun(ctx, "cp", prep.authDir+"/.", containerID+":/home/agent/.claude/"); err != nil {
			log.Printf("runtime.Start: copying auth files into %s: %v", containerID, err) // best effort
		}
		ownedTree = append(ownedTree, "/home/agent/.claude")
	}
	if home, err := os.UserHomeDir(); err == nil {
		// ~/.claude.json contains UI state needed by interactive Claude Code
		// sessions (e.g. "already set up" flag). Copy it for interactive
		// containers; skip for autonomous runs where it causes cached
		// rate-limit info to leak between containers.
		if cfg.Interactive {
			claudeJSON := home + "/.claude.json"
			if _, statErr := os.Stat(claudeJSON); statErr == nil {
				exec.CommandContext(ctx, "docker", "cp", claudeJSON, containerID+":/home/agent/.claude.json").Run()
				owned = append(owned, "/home/agent/.claude.json")
			}
		}
	}
	log.Printf("runtime.Start: auth copy done for %s", containerID)
	return chownCopied(ctx, containerID, owned, ownedTree)
}

// stagedPaths lists the files and directories under stageDir as slash paths
// relative to it.
func stagedPaths(stageDir string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(stageDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == stageDir {
			return nil
		}
		rel, err := filepath.Rel(stageDir, p)
		if err != nil {
			return err
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	return out, err
}

// chownScript reads one container path per line on stdin: "R:<path>" is
// chowned recursively, anything else alone. -h so a copied symlink is chowned
// itself, never its target: this runs as root.
const chownScript = `while IFS= read -r p; do case "$p" in R:*) chown -R -h agent:agent -- "${p#R:}" ;; *) chown -h agent:agent -- "$p" ;; esac; done`

// chownCopied hands the paths docker cp wrote into a running container to the
// agent user: each path in owned and every directory above it under /workspace,
// and whole trees for ownedTree. This replaces the wrapper's recursive chown of
// /workspace, which cannot cover files copied after the container started and
// would walk the whole checkout. A path with a newline in it is skipped.
func chownCopied(ctx context.Context, containerID string, owned, ownedTree []string) error {
	seen := map[string]bool{}
	var lines []string
	add := func(line, p string) {
		for dir := path.Dir(p); strings.HasPrefix(dir, "/workspace/"); dir = path.Dir(dir) {
			if !seen[dir] {
				seen[dir] = true
				lines = append(lines, dir)
			}
		}
		if !seen[line] && !strings.ContainsAny(p, "\n") {
			seen[line] = true
			lines = append(lines, line)
		}
	}
	for _, p := range owned {
		add(p, p)
	}
	for _, p := range ownedTree {
		add("R:"+p, p)
	}
	if len(lines) == 0 {
		return nil
	}
	cmd := exec.CommandContext(ctx, "docker", "exec", "-i", "--user", "root", containerID, "sh", "-c", chownScript)
	cmd.Stdin = strings.NewReader(strings.Join(lines, "\n") + "\n")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("giving copied files to the agent user in %s: %s: %w", containerID, strings.TrimSpace(out.String()), err)
	}
	return nil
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
	attempts, interval := runningPollSchedule(settle)
	if err := pollRunning(ctx, r.Inspect, containerID, settle, attempts, interval); err != errNotRunningYet {
		return err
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

// Running-check schedules. Normal runs poll every normalRunningInterval for
// about the same total window as before, so a container that is already
// Running is seen at once and a slow one within tens of milliseconds instead
// of 300ms. Locked containers keep the full settle window (5 observations,
// 300ms apart): the lock-down wrapper can fail after the container started,
// and shortening the window would let that failure be missed (G6).
const (
	normalRunningAttempts = 30
	normalRunningInterval = 50 * time.Millisecond
	settleAttempts        = 5
	settleInterval        = 300 * time.Millisecond
)

func runningPollSchedule(settle bool) (int, time.Duration) {
	if settle {
		return settleAttempts, settleInterval
	}
	return normalRunningAttempts, normalRunningInterval
}

// errNotRunningYet is pollRunning's "window elapsed without a verdict".
var errNotRunningYet = errors.New("not running within the polling window")

// pollRunning inspects the container up to attempts times, interval apart.
// It returns nil once the container counts as started (see waitForRunning),
// a definite error for a lock-down failure or cancellation, and
// errNotRunningYet when the window ends without a verdict.
func pollRunning(ctx context.Context, inspect func(context.Context, string) (*ports.ContainerStatus, error), containerID string, settle bool, attempts int, interval time.Duration) error {
	for i := 0; i < attempts; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return fmt.Errorf("waiting for running state: %w", ctx.Err())
			case <-time.After(interval):
			}
		}
		status, err := inspect(ctx, containerID)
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
	return errNotRunningYet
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
		_ = removeNetworkIfEmpty(ctx, serviceNet) // best effort: a missing network is fine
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
		return nil, inspectError("inspecting container", stderr.String(), err)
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

// inspectError describes a failed `docker inspect`, wrapping
// ports.ErrContainerNotFound when docker says there is no such container.
func inspectError(doing, stderr string, err error) error {
	msg := strings.ToLower(stderr)
	if strings.Contains(msg, "no such object") || strings.Contains(msg, "no such container") {
		return fmt.Errorf("%s: %s: %w", doing, strings.TrimSpace(stderr), ports.ErrContainerNotFound)
	}
	return fmt.Errorf("%s: %s: %w", doing, stderr, err)
}

// ContainerSize returns the size of the container's writable layer,
// satisfying ports.ContainerSizer. Requires `docker inspect
// --size`, which computes disk usage on demand and can be slow on hosts with
// many containers.
func (r *Runtime) ContainerSize(ctx context.Context, containerID string) (int64, error) {
	cmd := exec.CommandContext(ctx, "docker", "inspect", "--size",
		"--format", "{{.SizeRw}}", containerID)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return 0, inspectError("inspecting container size", stderr.String(), err)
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
	imageFreshness.forget(imageTag) // a removed image is no longer verified fresh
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

	// Start released nothing for a console: its wrapper is still waiting for the
	// workspace marker, so the agent's first output reaches this terminal.
	if err := releaseWorkspace(ctx, containerID); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, err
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
// ProjectDir for callers that don't distinguish the two. Empty when the
// container has no project dir at all (resume from committed image).
func runsMountRoot(cfg ports.ContainerConfig) string {
	if cfg.HostProjectDir != "" {
		return cfg.HostProjectDir
	}
	return cfg.ProjectDir
}

// copyIncludes streams the run's .clocheinclude files into the container and
// returns their digests. Only the run's repo selection (exclude and
// copy-only paths) scopes them.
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
	// A locked container's writable files (a DRA's notes.md) are usually
	// untracked, so the pushed base lacks them: copy in what is on the host.
	if cfg.Locked != nil {
		for _, w := range cfg.Locked.WritablePaths {
			if fi, err := os.Lstat(filepath.Join(srcDir, filepath.FromSlash(w))); err == nil && fi.Mode().IsRegular() {
				files = append(files, w)
			}
		}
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

// isInsideDir reports whether path is inside (or equal to) dir.
// Both should be absolute, clean paths.
func isInsideDir(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return !strings.HasPrefix(rel, "..")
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
