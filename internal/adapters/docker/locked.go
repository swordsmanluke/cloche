package docker

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"sort"
	"strings"

	"github.com/swordsmanluke/cloche/internal/adapters/egress"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// Locked-down containers (`container { locked = true }`, CLOCHE-A118). Three limits on top of a normal
// run, none needing extra capabilities (req-b8f2):
//
//   - the project is read-only: everything under /workspace is root-owned and
//     not writable by the agent user;
//   - the network is an allowlist: the container joins a Docker --internal
//     network whose only member besides itself is an egress sidecar
//     (`cloche-agent egress`), which relays the allowed destinations;
//   - no-new-privileges.

const (
	egressProxyPort = "3128"
	labelEgressNet  = "cloche.egress-network"
)

// defaultLockedHosts are reachable from a locked container when the workflow
// sets no network_allow: the model API.
var defaultLockedHosts = []string{"api.anthropic.com"}

// lockedConfig builds the lock-down for a workflow's `container { locked =
// true }` block: allowHosts is its network_allow list (empty = the model API).
// The daemon is always forwarded, on both its gRPC port (CLOCHE_ADDR) and its
// HTTP port (CLOCHE_HTTP), since the agent reports to it.
func lockedConfig(allowHosts []string) *ports.LockedConfig {
	if len(allowHosts) == 0 {
		allowHosts = defaultLockedHosts
	}
	lc := &ports.LockedConfig{AllowHosts: allowHosts}
	daemon := os.Getenv("CLOCHE_ADDR")
	if daemon == "" {
		daemon = config.DefaultAddr()
	}
	// Each forward becomes a sidecar listener on the same port, so skip
	// duplicates and the proxy's own CONNECT listen port.
	add := func(addr string) {
		_, port, err := net.SplitHostPort(addr)
		if err != nil || port == egressProxyPort {
			return
		}
		fwd := "host.docker.internal:" + port
		for _, f := range lc.ForwardAddrs {
			if f == fwd {
				return
			}
		}
		lc.ForwardAddrs = append(lc.ForwardAddrs, fwd)
	}
	add(daemon)
	if httpAddr := os.Getenv("CLOCHE_HTTP"); httpAddr != "" {
		add(strings.TrimPrefix(httpAddr, "http://"))
	}
	return lc
}

// lockdownFailedExitCode is the wrapper's own exit code, so a lock-down failure
// can be told apart from the agent command itself exiting non-zero.
const lockdownFailedExitCode = 97

// lockedWrapperCmd is the root-side setup + privilege drop for a locked
// container. Project files become root-owned and non-writable; the agent user
// owns only the run's own state dirs.
//
// Symlinks in the project are locked as links, never followed (CLOCHE-A164):
// `chown -h` changes the link itself, and the mode pass skips links, because
// GNU chmod dereferences them and fails on a dangling one (Linux has no mode
// on a symlink; in-tree targets are visited by find on their own).
func lockedWrapperCmd(containerCmd []string) string {
	var b strings.Builder
	b.WriteString("find /workspace -path /workspace/.cloche/runs -prune -o -exec chown -h root:root {} +")
	b.WriteString(" && find /workspace -path /workspace/.cloche/runs -prune -o ! -type l -exec chmod go-w,u-w {} +")
	b.WriteString(" && mkdir -p /workspace/.cloche/output /workspace/.cloche/runs")
	b.WriteString(" && chown -R agent:agent /workspace/.cloche/output /workspace/.cloche/runs")
	// The .claude dir may not exist; that is the only step allowed to fail.
	b.WriteString(" && { chown -R agent:agent /home/agent/.claude 2>/dev/null || true; }")
	// Fail closed: the agent is only exec'd when every lock step succeeded.
	// Otherwise exit non-zero with a message (surfaced via the container logs
	// in the run's error) instead of starting an unlocked agent.
	b.WriteString(" && exec gosu agent " + strings.Join(containerCmd, " "))
	fmt.Fprintf(&b, " || { echo 'cloche: locked container lock-down could not be applied; refusing to start the agent' >&2; exit %d; }", lockdownFailedExitCode)
	return b.String()
}

// LockedWrapperCmd exposes lockedWrapperCmd to the BDD features
// (features/lockdown_symlinks_test.go), which run it against a temp
// project with stubbed chown/gosu.
func LockedWrapperCmd(containerCmd []string) string {
	return lockedWrapperCmd(containerCmd)
}

func egressNames(containerName string) (network, sidecar string) {
	return "cloche-locked-" + containerName, "cloche-locked-" + containerName + "-egress"
}

// egressCmd builds the sidecar's argv.
func egressCmd(lc *ports.LockedConfig) ([]string, error) {
	rules, err := egress.ParseRules(strings.Join(lc.AllowHosts, ","))
	if err != nil {
		return nil, err
	}
	argv := []string{"cloche-agent", "egress", "--listen", ":" + egressProxyPort}
	for _, r := range rules {
		argv = append(argv, "--allow", r.Host+":"+r.Port)
	}
	for _, f := range lc.ForwardAddrs {
		_, port, err := net.SplitHostPort(f)
		if err != nil {
			return nil, fmt.Errorf("invalid forward %q: %w", f, err)
		}
		argv = append(argv, "--forward", ":"+port+"="+f)
	}
	return argv, nil
}

// lockedNetworkArgs are the docker create args that replace the default
// networking for a locked container, given the sidecar's address on the
// internal network.
func lockedNetworkArgs(network, sidecarIP string, lc *ports.LockedConfig) []string {
	proxy := "http://" + sidecarIP + ":" + egressProxyPort
	args := []string{
		"--network", network,
		"--add-host", "host.docker.internal:" + sidecarIP,
		"--label", labelEgressNet + "=" + network,
		"-e", "HTTPS_PROXY=" + proxy,
		"-e", "https_proxy=" + proxy,
		"-e", "NO_PROXY=host.docker.internal,localhost,127.0.0.1",
		"-e", "no_proxy=host.docker.internal,localhost,127.0.0.1",
	}
	if lc.ReadOnlyProject() {
		args = append(args, "--security-opt", "no-new-privileges")
	}
	return args
}

func dockerRun(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("docker %s: %s: %w", strings.Join(args[:1], " "), strings.TrimSpace(errb.String()), err)
	}
	return strings.TrimSpace(out.String()), nil
}

// startEgress creates the internal network and the sidecar and returns the
// network name and the sidecar's IP on it. On error nothing is left behind.
func startEgress(ctx context.Context, containerName, image string, lc *ports.LockedConfig) (network, ip string, err error) {
	argv, err := egressCmd(lc)
	if err != nil {
		return "", "", err
	}
	network, sidecar := egressNames(containerName)
	if _, err = dockerRun(ctx, "network", "create", "--internal", network); err != nil {
		return "", "", err
	}
	cleanup := func() { teardownEgress(context.Background(), network) }
	args := append([]string{"create", "--name", sidecar,
		"--add-host=host.docker.internal:host-gateway",
		"--security-opt", "no-new-privileges", "--read-only",
		"--user", "agent", image}, argv...)
	if _, err = dockerRun(ctx, args...); err != nil {
		cleanup()
		return "", "", err
	}
	if _, err = dockerRun(ctx, "network", "connect", network, sidecar); err != nil {
		cleanup()
		return "", "", err
	}
	if _, err = dockerRun(ctx, "start", sidecar); err != nil {
		cleanup()
		return "", "", err
	}
	ip, err = dockerRun(ctx, "inspect", "-f",
		fmt.Sprintf(`{{(index .NetworkSettings.Networks %q).IPAddress}}`, network), sidecar)
	if err != nil || ip == "" {
		cleanup()
		return "", "", fmt.Errorf("egress sidecar has no address on %s: %v", network, err)
	}
	log.Printf("runtime.Start: egress sidecar %s on %s at %s", sidecar, network, ip)
	return network, ip, nil
}

// teardownEgress removes the sidecar and internal network for a network name.
// Safe to call more than once.
func teardownEgress(ctx context.Context, network string) {
	removeSidecar(ctx, network)
	exec.CommandContext(ctx, "docker", "network", "rm", network).Run()
}

// removeSidecar force-removes only the egress sidecar of a network. The
// network stays: it cannot be removed while a (kept) main container is
// attached, so Remove deletes it later.
func removeSidecar(ctx context.Context, network string) {
	exec.CommandContext(ctx, "docker", "rm", "-f", network+"-egress").Run()
}

// teardownSidecarFor removes the egress sidecar of a stopped locked container,
// if it had one. The container is kept, but a stopped container needs no proxy.
func teardownSidecarFor(ctx context.Context, containerID string) {
	if network := egressNetworkOf(ctx, containerID); network != "" {
		removeSidecar(ctx, network)
	}
}

func egressNetworkOf(ctx context.Context, containerID string) string {
	out, err := dockerRun(ctx, "inspect", "-f",
		fmt.Sprintf(`{{index .Config.Labels %q}}`, labelEgressNet), containerID)
	if err != nil || out == "<no value>" {
		return ""
	}
	return out
}

// ApplyLockdown applies a workflow's container restrictions to a container
// config.
//
//   - `locked = true`: the project is read-only and the network is limited to
//     network_allow (default: the model API) through the egress sidecar.
//   - network_allow without `locked` (and not just "*"): the same sidecar and
//     internal network, relaying only the listed hosts and the daemon's
//     ports; the project stays writable.
//   - neither: cfg is left alone, with unrestricted network.
//
// A locked value other than true or false is an error rather than a silent
// fall-back to an unrestricted container.
func ApplyLockdown(cfg *ports.ContainerConfig, wfConfig map[string]string) error {
	var hosts []string
	for _, h := range strings.Split(wfConfig["container.network_allow"], ",") {
		if h = strings.TrimSpace(h); h != "" && h != "*" {
			hosts = append(hosts, h)
		}
	}
	switch v := wfConfig["container.locked"]; v {
	case "", "false":
		if len(hosts) == 0 {
			return nil
		}
		cfg.Locked = lockedConfig(hosts)
		cfg.Locked.EgressOnly = true
		return nil
	case "true":
		cfg.Locked = lockedConfig(hosts)
		return nil
	default:
		return fmt.Errorf("container.locked %q must be true or false", v)
	}
}

// SweepOrphanedEgress removes the egress sidecars and networks that wakes
// interrupted by a daemon restart left behind: the pool that would have torn
// them down died with the old daemon, and each leaked network brings docker
// closer to running out of address pools. A cloche-locked-* network (or a
// sidecar whose network is gone) is removed unless a main container on it is
// still running. Stopped main containers are kept for debugging but
// disconnected first, as RemoveEgressNetwork does. It returns the networks
// swept; err reports only a failure to list docker's networks or containers.
func SweepOrphanedEgress(ctx context.Context) ([]string, error) {
	const prefix = "cloche-locked-"
	candidates := map[string]bool{}
	out, err := dockerRun(ctx, "network", "ls", "--filter", "name="+prefix, "--format", "{{.Name}}")
	if err != nil {
		return nil, err
	}
	for _, n := range strings.Fields(out) {
		if strings.HasPrefix(n, prefix) {
			candidates[n] = true
		}
	}
	out, err = dockerRun(ctx, "ps", "-a", "--filter", "name="+prefix, "--format", "{{.Names}}")
	if err != nil {
		return nil, err
	}
	for _, c := range strings.Fields(out) {
		if strings.HasPrefix(c, prefix) && strings.HasSuffix(c, "-egress") {
			candidates[strings.TrimSuffix(c, "-egress")] = true
		}
	}

	var swept []string
	for network := range candidates {
		out, err := dockerRun(ctx, "ps", "-a", "--filter", "label="+labelEgressNet+"="+network,
			"--format", "{{.Names}} {{.State}}")
		if err != nil {
			log.Printf("egress sweep: listing containers on %s: %v", network, err)
			continue
		}
		var mains []string
		running := false
		for _, line := range strings.Split(out, "\n") {
			f := strings.Fields(line)
			if len(f) == 0 {
				continue
			}
			mains = append(mains, f[0])
			if len(f) > 1 && f[1] == "running" {
				running = true
			}
		}
		if running {
			continue
		}
		// Best-effort, as in RemoveEgressNetwork: a failed disconnect makes
		// the network rm fail too, and the next startup tries again.
		for _, m := range mains {
			_ = exec.CommandContext(ctx, "docker", "network", "disconnect", "-f", network, m).Run()
		}
		teardownEgress(ctx, network)
		swept = append(swept, network)
	}
	sort.Strings(swept)
	return swept, nil
}
