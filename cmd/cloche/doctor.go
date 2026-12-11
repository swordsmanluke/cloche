package main

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/images"
	"github.com/swordsmanluke/cloche/internal/module"
	"github.com/swordsmanluke/cloche/internal/version"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// checkStatus represents the outcome of a single doctor check.
type checkStatus int

const (
	checkOK      checkStatus = iota
	checkWarning             // non-fatal
	checkFail                // fatal
)

// checkResult holds the outcome of a single doctor check.
type checkResult struct {
	label       string
	status      checkStatus
	detail      string // extra info shown in verbose mode or on failure
	remediation string // actionable guidance shown on failure
}

func (r checkResult) statusString() string {
	switch r.status {
	case checkOK:
		return "ok"
	case checkWarning:
		return "warning"
	default:
		return "FAIL"
	}
}

// doctorRunner holds state shared across all checks.
type doctorRunner struct {
	verbose    bool
	addr       string
	projectDir string
	timeout    time.Duration
}

func cmdDoctor(args []string) {
	var verbose bool
	var projectDir string
	timeout := 60 * time.Second

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--verbose", "-v":
			verbose = true
		case "--project":
			if i+1 < len(args) {
				i++
				projectDir = args[i]
			}
		case "--timeout":
			if i+1 < len(args) {
				i++
				if d, err := time.ParseDuration(args[i]); err == nil {
					timeout = d
				}
			}
		}
	}

	if projectDir == "" {
		projectDir, _ = os.Getwd()
	} else {
		if abs, err := filepath.Abs(projectDir); err == nil {
			projectDir = abs
		}
	}

	addr := os.Getenv("CLOCHE_ADDR")
	if addr == "" {
		addr = config.DefaultAddr()
	}

	dr := &doctorRunner{
		verbose:    verbose,
		addr:       addr,
		projectDir: projectDir,
		timeout:    timeout,
	}

	results := []checkResult{
		dr.checkDocker(),
		dr.checkBaseImage(),
		dr.checkDaemon(),
		dr.checkAuth(),
		dr.checkSSHKey(),
		dr.checkBeads(),
		dr.checkGitVersion(),
	}

	// Project-level checks: only when inside a cloche project directory.
	clocheDir := filepath.Join(projectDir, ".cloche")
	if info, err := os.Stat(clocheDir); err == nil && info.IsDir() {
		results = append(results, dr.checkProjectConfig())
		results = append(results, dr.checkWorkflows())
		if r, ok := dr.checkLeftoverIgnore(); ok {
			results = append(results, r)
		}
		if r, ok := dr.checkClocheInclude(); ok {
			results = append(results, r)
		}
		if r, ok := dr.checkDRAImage(); ok {
			results = append(results, r)
			// A missing image has nothing to probe.
			if r.status != checkFail {
				results = append(results, dr.checkDRAImageGit())
			}
		}
		if r, ok := dr.checkDRAHTTPReach(resolveHTTPAddr()); ok {
			results = append(results, r)
		}
		results = append(results, dr.checkIntentStore())
		results = append(results, dr.checkModules()...)
		results = append(results, dr.checkImageSourceDir())

		imageResult := dr.checkImageBuild()
		results = append(results, imageResult)

		// Only check the agent binary if the image build succeeded.
		if imageResult.status != checkFail {
			results = append(results, dr.checkAgentBinary())
			results = append(results, dr.checkImageGit())
		}
	}

	dr.printResults(results)

	anyFail := false
	for _, r := range results {
		if r.status == checkFail {
			anyFail = true
			break
		}
	}
	if anyFail {
		os.Exit(1)
	}
}

// printResults prints a formatted table of check results.
func (dr *doctorRunner) printResults(results []checkResult) {
	const labelWidth = 40
	anyFail := false
	anyWarning := false

	for _, r := range results {
		label := r.label + "..."
		padding := labelWidth - len(label)
		if padding < 1 {
			padding = 1
		}
		statusStr := r.statusString()
		if r.status == checkOK && r.detail != "" && dr.verbose {
			statusStr = fmt.Sprintf("ok (%s)", r.detail)
		}
		fmt.Printf("%s%s%s\n", label, strings.Repeat(" ", padding), statusStr)
		if r.status != checkOK {
			if r.status == checkFail {
				anyFail = true
			} else {
				anyWarning = true
			}
			if r.remediation != "" {
				for _, line := range strings.Split(r.remediation, "\n") {
					fmt.Printf("  %s\n", line)
				}
			}
		}
	}

	fmt.Println()
	switch {
	case anyFail:
		fmt.Println("Some checks failed. See above for remediation steps.")
	case anyWarning:
		fmt.Println("All checks passed, with warnings. See above for details.")
	default:
		fmt.Println("All checks passed.")
	}
}

// checkDocker verifies that the Docker daemon is reachable by running `docker info`.
func (dr *doctorRunner) checkDocker() checkResult {
	label := "Checking Docker"
	cmd := exec.Command("docker", "info")
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Run(); err != nil {
		var remediation string
		if runtime.GOOS == "darwin" {
			remediation = "Is Docker Desktop running? Start it from the Applications folder or menubar."
		} else {
			remediation = "Is the docker service started? Try: sudo systemctl start docker"
		}
		return checkResult{
			label:       label,
			status:      checkFail,
			detail:      err.Error(),
			remediation: remediation,
		}
	}
	return checkResult{label: label, status: checkOK}
}

// checkBaseImage verifies that cloche-base:latest (or cloche-agent:latest) exists locally.
func (dr *doctorRunner) checkBaseImage() checkResult {
	label := "Checking base image"

	// Try cloche-base:latest first, then cloche-agent:latest for older setups.
	images := []string{"cloche-base:latest", "cloche-agent:latest"}
	for _, image := range images {
		cmd := exec.Command("docker", "image", "inspect", image)
		cmd.Stdout = nil
		cmd.Stderr = nil
		if err := cmd.Run(); err == nil {
			return checkResult{
				label:  label,
				status: checkOK,
				detail: image,
			}
		}
	}

	return checkResult{
		label:  label,
		status: checkFail,
		detail: "cloche-base:latest not found",
		remediation: "Build the base image with: make docker-base\n" +
			"Or pull it from your registry if distributed separately.",
	}
}

var draProfileRe = regexp.MustCompile(`(?m)(?:^|[{;])\s*profile\s*=\s*"dra"`)

// projectUsesDRAProfile reports whether any .cloche/*.cloche workflow file
// declares `container { profile = "dra" }`.
func projectUsesDRAProfile(projectDir string) bool {
	files, _ := filepath.Glob(filepath.Join(projectDir, ".cloche", "*.cloche"))
	more, _ := filepath.Glob(filepath.Join(projectDir, ".cloche", "*", "*.cloche"))
	for _, f := range append(files, more...) {
		if data, err := os.ReadFile(f); err == nil && draProfileRe.Match(data) {
			return true
		}
	}
	return false
}

// checkDRAImage verifies cloche-dra:latest exists when a workflow uses the
// "dra" container profile. The second result is false when the check does not apply.
func (dr *doctorRunner) checkDRAImage() (checkResult, bool) {
	if !projectUsesDRAProfile(dr.projectDir) {
		return checkResult{}, false
	}
	label := "Checking DRA image"
	cmd := exec.Command("docker", "image", "inspect", docker.DRAImage)
	if err := cmd.Run(); err != nil {
		return checkResult{
			label:  label,
			status: checkFail,
			detail: docker.DRAImage + " not found",
			remediation: "A workflow uses container profile \"dra\" but " + docker.DRAImage + " is missing.\n" +
				"Build it with: make docker-dra",
		}, true
	}
	return checkResult{label: label, status: checkOK, detail: docker.DRAImage}, true
}

// checkDRAImageGit runs the image git probe in cloche-dra:latest: an image
// built before git was added (CLOCHE-A366) exists but cannot be seeded. The
// caller has already established that a DRA is in use and the image is there.
func (dr *doctorRunner) checkDRAImageGit() checkResult {
	ctx, cancel := context.WithTimeout(context.Background(), dr.timeout)
	defer cancel()
	out, runErr := runImageGitProbe(ctx, docker.DRAImage)
	r := imageGitResult("Checking DRA image git", docker.DRAImage, out, runErr)
	if r.status == checkFail {
		r.remediation = "A DRA container's workspace is seeded by a git push, and " + docker.DRAImage + " has no usable git\n" +
			"(an image built before git was added to it, for one).\n" +
			"Rebuild it with: make docker-dra\n" +
			"Probe output:\n" + probeTail(out)
	}
	return r
}

// checkDRAHTTPReach warns when a project uses the "dra" container profile but
// the daemon's HTTP listener (the DRA API behind `cloche tasks ...`) cannot be
// reached from a DRA container: it is disabled, or bound to loopback only. The
// egress sidecar forwards to host.docker.internal, which on Linux is Docker's
// host gateway, not the host's loopback. The gRPC default (0.0.0.0) avoids
// this; the HTTP default ("localhost:8080") does not, and is left as it is
// because widening it exposes the dashboard. The second result is false when
// the check does not apply.
func (dr *doctorRunner) checkDRAHTTPReach(httpAddr string) (checkResult, bool) {
	if !projectUsesDRAProfile(dr.projectDir) {
		return checkResult{}, false
	}
	label := "Checking DRA access to the HTTP API"
	if httpAddr == "" {
		return checkResult{
			label:  label,
			status: checkWarning,
			detail: "the daemon HTTP listener is disabled",
			remediation: "DRAs use the daemon HTTP API for cloche tasks/questions.\n" +
				"Set [daemon] http in ~/.config/cloche/config (or CLOCHE_HTTP) and restart the daemon.",
		}, true
	}
	host, port, err := net.SplitHostPort(httpAddr)
	if err != nil {
		return checkResult{label: label, status: checkWarning, detail: fmt.Sprintf("cannot parse HTTP address %q: %v", httpAddr, err)}, true
	}
	ip := net.ParseIP(host)
	if host == "localhost" || (ip != nil && ip.IsLoopback()) {
		return checkResult{
			label:  label,
			status: checkWarning,
			detail: "daemon HTTP listens on " + httpAddr + " (loopback only)",
			remediation: "A DRA container reaches the HTTP API through its egress sidecar at host.docker.internal:" + port + ",\n" +
				"which on Linux is Docker's host gateway and cannot reach a loopback-only listener.\n" +
				"Bind it where the gateway can reach it, e.g. http = \"0.0.0.0:" + port + "\" in ~/.config/cloche/config\n" +
				"(this also exposes the dashboard on your other interfaces), then restart the daemon.",
		}, true
	}
	return checkResult{label: label, status: checkOK, detail: httpAddr}, true
}

// checkDaemon verifies the daemon is reachable by calling GetVersion over gRPC.
func (dr *doctorRunner) checkDaemon() checkResult {
	label := fmt.Sprintf("Checking daemon (%s)", dr.addr)

	conn, err := grpc.NewClient(dr.addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return checkResult{
			label:  label,
			status: checkFail,
			detail: err.Error(),
			remediation: "Start the daemon with: cloched\n" +
				"Or try: cloche shutdown --restart",
		}
	}
	defer conn.Close()

	client := pb.NewClocheServiceClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	resp, err := client.GetVersion(ctx, &pb.GetVersionRequest{})
	if err != nil {
		return checkResult{
			label:  label,
			status: checkFail,
			detail: err.Error(),
			remediation: "The daemon is not responding. Try:\n" +
				"  cloched            # start the daemon\n" +
				"  cloche shutdown --restart\n" +
				"Check whether another process holds port " + dr.addr,
		}
	}

	return checkResult{
		label:  label,
		status: checkOK,
		detail: "v" + resp.Version,
	}
}

// checkAuth verifies that Claude Code can authenticate inside containers.
// Containers do not receive the host's ~/.claude: the image carries
// CLAUDE_CODE_OAUTH_TOKEN, baked from .cloche/credentials/claude.env by
// setup-credentials.sh (create the token with `claude setup-token`). This is a
// soft check (warning, not fatal) since auth mechanisms vary by agent.
func (dr *doctorRunner) checkAuth() checkResult {
	label := "Checking agent auth"
	path := filepath.Join(dr.projectDir, ".cloche", "credentials", "claude.env")

	if data, err := os.ReadFile(path); err == nil {
		if !regexp.MustCompile(`(?m)^\s*(export\s+)?CLAUDE_CODE_OAUTH_TOKEN=\S`).Match(data) {
			return checkResult{
				label:       label,
				status:      checkWarning,
				detail:      ".cloche/credentials/claude.env has no CLAUDE_CODE_OAUTH_TOKEN",
				remediation: "Add a line CLAUDE_CODE_OAUTH_TOKEN=<token> (from `claude setup-token`), then rebuild the image.",
			}
		}
		if info, err := os.Stat(path); err == nil && info.Mode().Perm()&0o077 != 0 {
			return checkResult{
				label:       label,
				status:      checkWarning,
				detail:      fmt.Sprintf(".cloche/credentials/claude.env is mode %o, readable by others", info.Mode().Perm()),
				remediation: "chmod 600 .cloche/credentials/claude.env",
			}
		}
		return checkResult{
			label:  label,
			status: checkOK,
			detail: "claude.env token present (baked into the image: rebuild it after changing the token)",
		}
	}

	// Still forwarded into containers by the daemon.
	if os.Getenv("ANTHROPIC_API_KEY") != "" {
		return checkResult{
			label:  label,
			status: checkOK,
			detail: "ANTHROPIC_API_KEY set",
		}
	}

	return checkResult{
		label:  label,
		status: checkWarning,
		detail: "no .cloche/credentials/claude.env and no ANTHROPIC_API_KEY",
		remediation: "Run `claude setup-token` and put CLAUDE_CODE_OAUTH_TOKEN=<token> in .cloche/credentials/claude.env, then rebuild the image.\n" +
			"The host's ~/.claude is no longer copied into containers.\n" +
			"If using a different agent, ensure its credentials are configured.",
	}
}

// checkSSHKey verifies that the configured [git] ssh_key file exists and is readable.
// It loads the merged config (global + project) so it catches both sources.
func (dr *doctorRunner) checkSSHKey() checkResult {
	label := "Checking git SSH key"

	cfg, err := config.LoadMerged(dr.projectDir)
	if err != nil {
		return checkResult{
			label:       label,
			status:      checkFail,
			detail:      "cannot load config: " + err.Error(),
			remediation: "Fix the parse error in your cloche config.",
		}
	}

	keyPath := cfg.Git.SSHKey
	if keyPath == "" {
		return checkResult{label: label, status: checkOK, detail: "not configured"}
	}

	// Expand ~/ the same way the host executor does.
	if strings.HasPrefix(keyPath, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			keyPath = filepath.Join(home, keyPath[2:])
		}
	}

	f, err := os.Open(keyPath)
	if err != nil {
		remediation := fmt.Sprintf("ssh_key = %q points to a missing or unreadable file.\n", cfg.Git.SSHKey) +
			"Generate a key with:  ssh-keygen -t ed25519 -f " + keyPath + "\n" +
			"Or update ssh_key in ~/.config/cloche/config (global) or .cloche/config.toml (project)."
		return checkResult{
			label:       label,
			status:      checkWarning,
			detail:      err.Error(),
			remediation: remediation,
		}
	}
	f.Close()

	return checkResult{label: label, status: checkOK, detail: keyPath}
}

// minGitMajor/minGitMinor is the oldest host git the merge module supports:
// `git merge-tree --write-tree` first appeared in 2.38.
const (
	minGitMajor = 2
	minGitMinor = 38
)

// hostGitVersion returns the output of `git --version`. A variable so tests
// can fake an old git.
var hostGitVersion = func() (string, error) {
	out, err := exec.Command("git", "--version").Output()
	return strings.TrimSpace(string(out)), err
}

// parseGitVersion extracts major and minor from `git version 2.43.0` (vendor
// suffixes such as `2.39.3 (Apple Git-146)` are ignored).
func parseGitVersion(s string) (major, minor int, ok bool) {
	f := strings.Fields(s)
	if len(f) < 3 || f[0] != "git" || f[1] != "version" {
		return 0, 0, false
	}
	parts := strings.Split(f[2], ".")
	if len(parts) < 2 {
		return 0, 0, false
	}
	var err1, err2 error
	major, err1 = strconv.Atoi(parts[0])
	minor, err2 = strconv.Atoi(parts[1])
	return major, minor, err1 == nil && err2 == nil
}

// checkGitVersion verifies the host git is 2.38 or newer. The merge module
// lands runs with `git merge-tree --write-tree`, which older gits lack.
func (dr *doctorRunner) checkGitVersion() checkResult {
	label := "Checking host git version (>= 2.38)"
	remediation := "Upgrade git to 2.38 or newer: the merge module needs 'git merge-tree --write-tree'."
	out, err := hostGitVersion()
	if err != nil {
		return checkResult{label: label, status: checkFail, detail: "git not found or not runnable: " + err.Error(), remediation: remediation}
	}
	major, minor, ok := parseGitVersion(out)
	if !ok {
		return checkResult{label: label, status: checkWarning, detail: "cannot parse " + strconv.Quote(out), remediation: remediation}
	}
	if major < minGitMajor || (major == minGitMajor && minor < minGitMinor) {
		return checkResult{label: label, status: checkFail, detail: fmt.Sprintf("%s: older than 2.38", out), remediation: remediation}
	}
	return checkResult{label: label, status: checkOK, detail: out}
}

// checkBeads verifies the beads CLI (bd) used by the generated task workflow
// is available. Missing bd is a warning, not a failure — projects may use a
// different task tracker.
func (dr *doctorRunner) checkBeads() checkResult {
	label := "Checking beads CLI (bd)"

	if _, err := exec.LookPath("bd"); err != nil {
		return checkResult{
			label:  label,
			status: checkWarning,
			detail: "bd not found on PATH",
			remediation: "The generated task workflow reads tasks from beads.\n" +
				"Install it (https://github.com/steveyegge/beads), or swap in your own\n" +
				"task tracker — see .cloche/docs/init/6-swapping-the-task-tracker.md\n" +
				"(bundled by 'cloche init --new').",
		}
	}

	detail := "on PATH"
	if out, err := exec.Command("bd", "--version").Output(); err == nil {
		detail = strings.TrimSpace(string(out))
	}
	return checkResult{label: label, status: checkOK, detail: detail}
}

// checkProjectConfig loads .cloche/config.toml and checks for common issues.
func (dr *doctorRunner) checkProjectConfig() checkResult {
	label := "Checking project config"

	cfg, err := config.Load(dr.projectDir)
	if err != nil {
		return checkResult{
			label:       label,
			status:      checkFail,
			detail:      err.Error(),
			remediation: "Fix the parse error in .cloche/config.toml",
		}
	}

	if errs := componentConfigErrors(cfg, dr.projectDir); len(errs) > 0 {
		return checkResult{
			label:       label,
			status:      checkFail,
			detail:      strings.Join(errs, "; "),
			remediation: strings.Join(errs, "\n"),
		}
	}

	var warnings []string

	if !cfg.Active {
		warnings = append(warnings, "active = false (project is inactive; set active = true to enable)")
	}
	for _, key := range config.UndecodedKeys(dr.projectDir) {
		warnings = append(warnings, fmt.Sprintf("unknown key %q is ignored%s", key, configKeyHint(key)))
	}

	if cfg.Daemon.Image == "" {
		warnings = append(warnings, "no image configured in [daemon] image (will use default cloche-agent:latest)")
	} else if strings.ContainsAny(cfg.Daemon.Image, " \t\n") {
		warnings = append(warnings, "image name contains whitespace: "+cfg.Daemon.Image)
	}

	// Scan for TODO(cloche-init) markers in .cloche/ files.
	clocheDir := filepath.Join(dr.projectDir, ".cloche")
	todoCount := scanForTODOMarkers(clocheDir)
	if todoCount > 0 {
		warnings = append(warnings, fmt.Sprintf("%d file(s) still contain TODO(cloche-init) placeholders — run 'cloche init' to fill them in", todoCount))
	}

	if len(warnings) > 0 {
		return checkResult{
			label:       label,
			status:      checkWarning,
			detail:      strings.Join(warnings, "; "),
			remediation: strings.Join(warnings, "\n"),
		}
	}

	return checkResult{label: label, status: checkOK}
}

// checkIntentStore verifies the daemon can load .cloche/intent/ (domains.yaml
// and every requirement file). An unloadable store used to disable
// injection for the whole project with no visible symptom (cloche-etr2).
func (dr *doctorRunner) checkIntentStore() checkResult {
	label := "Checking intent store"
	if _, err := os.Stat(filepath.Join(dr.projectDir, ".cloche", "intent")); err != nil {
		return checkResult{label: label, status: checkOK, detail: "no .cloche/intent/ (intent continuity dormant until the first scan)"}
	}
	problems, nReqs, nDomains := validateIntentStore(dr.projectDir)
	if len(problems) > 0 {
		return checkResult{
			label:       label,
			status:      checkFail,
			detail:      strings.Join(problems, "; "),
			remediation: "Fix or remove the unreadable file(s); until then requirements are injected without domain scoping and unreadable requirements are skipped. `cloche intent validate` lists them.",
		}
	}
	return checkResult{label: label, status: checkOK, detail: fmt.Sprintf("%d requirements, %d domains", nReqs, nDomains)}
}

// scanForTODOMarkers counts files under clocheDir containing TODO(cloche-init) markers.
func scanForTODOMarkers(clocheDir string) int {
	patterns := []string{
		filepath.Join(clocheDir, "*.cloche"),
		filepath.Join(clocheDir, "Dockerfile"),
		filepath.Join(clocheDir, "prompts", "*.md"),
	}
	count := 0
	for _, pattern := range patterns {
		files, _ := filepath.Glob(pattern)
		for _, f := range files {
			data, err := os.ReadFile(f)
			if err == nil && strings.Contains(string(data), "TODO(cloche-init)") {
				count++
			}
		}
	}
	return count
}

// checkWorkflows validates all .cloche/*.cloche workflow files by reusing
// the same logic as `cloche validate`.
func (dr *doctorRunner) checkWorkflows() checkResult {
	label := "Checking workflow syntax"

	errs := validateProject(dr.projectDir, "")
	if len(errs) > 0 {
		return checkResult{
			label:       label,
			status:      checkFail,
			detail:      fmt.Sprintf("%d error(s)", len(errs)),
			remediation: strings.Join(errs, "\n"),
		}
	}

	return checkResult{label: label, status: checkOK}
}

// checkImageSourceDir verifies that the project image was built from the current
// project directory. It warns when the image exists but carries a source-dir label
// pointing elsewhere (EnsureImage will rebuild it, but this surfaces the anomaly).
func (dr *doctorRunner) checkImageSourceDir() checkResult {
	label := "Checking image source dir"

	cfg, err := config.Load(dr.projectDir)
	if err != nil {
		return checkResult{
			label:  label,
			status: checkFail,
			detail: "cannot load config: " + err.Error(),
		}
	}

	image := cfg.Daemon.Image
	if image == "" {
		image = strings.ToLower(filepath.Base(dr.projectDir)) + "-cloche-agent:latest"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	rt, err := docker.NewRuntime()
	if err != nil {
		// Docker not available — skip silently; checkDocker covers this.
		return checkResult{label: label, status: checkOK, detail: "docker not available"}
	}

	storedDir, err := rt.ImageSourceDir(ctx, image)
	if err != nil {
		// Image absent or label not present — nothing to warn about.
		return checkResult{label: label, status: checkOK, detail: "image not present or label absent"}
	}

	if storedDir != dr.projectDir {
		return checkResult{
			label:  label,
			status: checkWarning,
			detail: fmt.Sprintf("image %s was built from %s (current: %s)", image, storedDir, dr.projectDir),
			remediation: "The next image build will use the correct source directory.\n" +
				"To force a rebuild now: cloche doctor --project " + dr.projectDir + "\n" +
				"To remove the mismatched image manually: docker rmi " + image,
		}
	}

	return checkResult{label: label, status: checkOK, detail: image}
}

// checkImageBuild ensures the project Docker image is built and up-to-date.
func (dr *doctorRunner) checkImageBuild() checkResult {
	label := "Checking project image build"

	cfg, err := config.Load(dr.projectDir)
	if err != nil {
		return checkResult{
			label:  label,
			status: checkFail,
			detail: "cannot load config: " + err.Error(),
		}
	}

	image := cfg.Daemon.Image
	if image == "" {
		image = strings.ToLower(filepath.Base(dr.projectDir)) + "-cloche-agent:latest"
	}

	dockerfilePath := filepath.Join(dr.projectDir, ".cloche", "Dockerfile")
	if _, err := os.Stat(dockerfilePath); os.IsNotExist(err) {
		return checkResult{
			label:       label,
			status:      checkFail,
			detail:      ".cloche/Dockerfile not found",
			remediation: "Create a Dockerfile at .cloche/Dockerfile, or run 'cloche init' to scaffold one.",
		}
	}

	rt, err := docker.NewRuntime()
	if err != nil {
		return checkResult{
			label:       label,
			status:      checkFail,
			detail:      err.Error(),
			remediation: "Docker is required to build the project image.",
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	if err := rt.EnsureImage(ctx, dr.projectDir, images.Default(dr.projectDir, image)); err != nil {
		return checkResult{
			label:       label,
			status:      checkFail,
			detail:      err.Error(),
			remediation: "Fix the Docker build error shown above and retry:\n  cloche doctor --project " + dr.projectDir,
		}
	}

	return checkResult{
		label:  label,
		status: checkOK,
		detail: image,
	}
}

// checkAgentBinary starts a container from the project image and verifies the
// baked-in cloche-agent binary runs and matches the host version. A full
// daemon roundtrip is exercised by real runs; here we only prove the image
// contains a working, current agent.
func (dr *doctorRunner) checkAgentBinary() checkResult {
	label := "Checking agent binary"

	cfg, err := config.Load(dr.projectDir)
	if err != nil {
		return checkResult{
			label:  label,
			status: checkFail,
			detail: "cannot load config: " + err.Error(),
		}
	}

	image := cfg.Daemon.Image
	if image == "" {
		image = strings.ToLower(filepath.Base(dr.projectDir)) + "-cloche-agent:latest"
	}

	ctx, cancel := context.WithTimeout(context.Background(), dr.timeout)
	defer cancel()

	start := time.Now()

	cmd := exec.CommandContext(ctx, "docker", "run", "--rm",
		image,
		"cloche-agent", "--version",
	)

	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out

	runErr := cmd.Run()
	elapsed := time.Since(start)

	if ctx.Err() == context.DeadlineExceeded {
		return checkResult{
			label:  label,
			status: checkFail,
			detail: fmt.Sprintf("timed out after %v", dr.timeout),
			remediation: "The agent container did not complete within " + dr.timeout.String() + ".\n" +
				"Check whether the agent binary starts correctly:\n" +
				"  docker run --rm " + image + " cloche-agent --version",
		}
	}

	if runErr != nil {
		logs := strings.TrimSpace(out.String())
		if len(logs) > 800 {
			logs = logs[:800] + "\n..."
		}
		return checkResult{
			label:       label,
			status:      checkFail,
			detail:      runErr.Error(),
			remediation: "Container output:\n" + logs,
		}
	}

	agentVersion := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(out.String()), "cloche-agent"))
	if agentVersion != version.Version() {
		return checkResult{
			label:  label,
			status: checkWarning,
			detail: fmt.Sprintf("image agent is %s but host is %s", agentVersion, version.Version()),
			remediation: "The agent baked into " + image + " is out of date.\n" +
				"Rebuild the project image (a new run rebuilds it automatically, or run 'make install').",
		}
	}

	return checkResult{
		label:  label,
		status: checkOK,
		detail: fmt.Sprintf("agent %s responded in %v", agentVersion, elapsed.Round(time.Second)),
	}
}

// checkModules verifies that each loaded module's required binaries are
// on PATH (a failure) and its credentials are set (a warning).
func (dr *doctorRunner) checkModules() []checkResult {
	reg, err := module.Load(dr.projectDir)
	if err != nil {
		return []checkResult{{label: "Checking modules", status: checkFail, detail: err.Error(), remediation: err.Error()}}
	}
	var results []checkResult
	for _, name := range reg.UninstalledBlocks() {
		results = append(results, checkResult{
			label:       fmt.Sprintf("Checking module %s", name),
			status:      checkFail,
			detail:      module.UninstalledBlock(name),
			remediation: "Install it with `cloche module add`, or delete the block",
		})
	}
	for _, name := range reg.Names() {
		m := reg.Modules[name]
		label := fmt.Sprintf("Checking module %s", name)
		if missing := m.MissingRequires(); len(missing) > 0 {
			results = append(results, checkResult{
				label:       label,
				status:      checkFail,
				detail:      "missing binaries: " + strings.Join(missing, ", "),
				remediation: "Install the required binaries on the host: " + strings.Join(missing, ", "),
			})
			continue
		}
		if missing := m.MissingCredentials(); len(missing) > 0 {
			results = append(results, checkResult{
				label:       label,
				status:      checkWarning,
				detail:      "credentials not set: " + strings.Join(missing, ", "),
				remediation: "Set them in the environment or pass via CLOCHE_EXTRA_ENV",
			})
			continue
		}
		results = append(results, checkResult{label: label, status: checkOK})
	}
	return results
}

// checkLeftoverIgnore warns about a .clocheignore that no longer does anything.
// It reports nothing when there is none.
func (dr *doctorRunner) checkLeftoverIgnore() (checkResult, bool) {
	warns := validateLeftoverIgnoreWarnings(dr.projectDir)
	if len(warns) == 0 {
		return checkResult{}, false
	}
	return warningResult("Checking for a leftover .clocheignore", warns), true
}

// checkClocheInclude warns about .clocheinclude patterns that match nothing or
// name a tracked path. ok is false when there is nothing to report on (no
// .clocheinclude), so a project without one sees no extra line.
func (dr *doctorRunner) checkClocheInclude() (checkResult, bool) {
	if _, err := os.Stat(filepath.Join(dr.projectDir, docker.IncludeFileName)); err != nil {
		return checkResult{}, false
	}
	label := "Checking " + docker.IncludeFileName
	warns := validateIncludeWarnings(dr.projectDir)
	if len(warns) == 0 {
		return checkResult{label: label, status: checkOK}, true
	}
	return warningResult(label, warns), true
}

// warningResult reports a check whose warnings double as its remediation.
func warningResult(label string, warns []string) checkResult {
	return checkResult{
		label:       label,
		status:      checkWarning,
		detail:      strings.Join(warns, "; "),
		remediation: strings.Join(warns, "\n"),
	}
}

// runImageGitProbe runs the probe in a throwaway container of image. A
// variable so tests can fake an image.
var runImageGitProbe = func(ctx context.Context, image string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", "run", "--rm", "--entrypoint", "sh", image, "-c", docker.ImageGitProbeScript)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.String(), err
}

// checkImageGit verifies the project image's git can receive the filtered seed
// (cone sparse checkout, sparse:oid filters, promisor packs; git 2.27 or newer).
func (dr *doctorRunner) checkImageGit() checkResult {
	label := "Checking image git (sparse checkout)"
	cfg, err := config.Load(dr.projectDir)
	if err != nil {
		return checkResult{label: label, status: checkFail, detail: "cannot load config: " + err.Error()}
	}
	image := cfg.Daemon.Image
	if image == "" {
		image = strings.ToLower(filepath.Base(dr.projectDir)) + "-cloche-agent:latest"
	}
	ctx, cancel := context.WithTimeout(context.Background(), dr.timeout)
	defer cancel()
	out, runErr := runImageGitProbe(ctx, image)
	return imageGitResult(label, image, out, runErr)
}

func imageGitResult(label, image, out string, runErr error) checkResult {
	missing := docker.ImageGitMissing(out, runErr)
	if len(missing) == 0 {
		return checkResult{label: label, status: checkOK, detail: image}
	}
	return checkResult{
		label:  label,
		status: checkFail,
		detail: "the image's git does not support " + strings.Join(missing, ", "),
		remediation: "A run that hides paths (a trimmed wrapper root, a component run) seeds the container with a filtered pack,\n" +
			"which needs git 2.27 or newer in " + image + " (cone sparse checkout and --filter=sparse:oid).\n" +
			"Install a newer git in the image (a Debian 12 / Ubuntu 22.04 base has one).\n" +
			"Probe output:\n" + probeTail(out),
	}
}

// probeTail is the end of the git probe's output, for a remediation message.
func probeTail(out string) string {
	logs := strings.TrimSpace(out)
	if len(logs) > 800 {
		logs = logs[len(logs)-800:]
	}
	return logs
}
