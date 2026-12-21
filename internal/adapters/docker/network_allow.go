package docker

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/adapters/egress"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/disclosure"
	"github.com/swordsmanluke/cloche/internal/netinfo"
	"github.com/swordsmanluke/cloche/internal/ports"
	"github.com/swordsmanluke/cloche/internal/sidecar"
)

// Network allowlist (`container { network_allow = [...] }`). A container with a
// network_allow list joins a Docker --internal network whose only member
// besides itself is the network sidecar, which relays only the allowed
// destinations and the daemon's ports. The sidecar runs from its own image
// (internal/sidecar), never the project's, and only after its files and image
// have been checked against the checksums compiled into the daemon.

const (
	egressProxyPort = "3128"
	labelEgressNet  = "cloche.egress-network"
	egressPrefix    = "cloche-egress-"
	sidecarSuffix   = "-sidecar"

	// Labels on the sidecar's container and network: what they are and which
	// run they belong to.
	labelKind      = "cloche.kind"
	labelRun       = "cloche.run"
	kindSidecar    = "network-sidecar"
	kindSidecarNet = "network-sidecar-net"
	// caMount is where a configured CA directory or bundle appears in the
	// sidecar, read-only. It is never mounted anywhere else.
	caMount = "/etc/cloche/ca"
)

// sidecarDeps are the sidecar's outside dependencies, replaceable in tests.
var sidecarDeps = struct {
	docker   sidecar.Docker
	root     func() string
	expected func() map[string]string
	caConfig func() (config.SidecarConfig, error)
}{
	docker:   func(ctx context.Context, args ...string) (string, error) { return dockerRun(ctx, args...) },
	root:     sidecar.DefaultRoot,
	expected: sidecar.Expected,
	caConfig: config.LoadSidecarConfig,
}

// egressConfig builds the egress setup for a workflow's network_allow
// list. The daemon is always forwarded, on both its gRPC port (CLOCHE_ADDR) and
// its HTTP port (CLOCHE_HTTP), since the agent reports to it.
func egressConfig(allowHosts []string) *ports.EgressConfig {
	lc := &ports.EgressConfig{AllowHosts: allowHosts}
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

func egressNames(containerName string) (network, sidecar string) {
	return egressPrefix + containerName, egressPrefix + containerName + sidecarSuffix
}

// egressCmd builds the sidecar's argv.
func egressCmd(lc *ports.EgressConfig, ca string) ([]string, error) {
	rules, err := egress.ParseRules(strings.Join(lc.AllowHosts, ","))
	if err != nil {
		return nil, err
	}
	// The image's entrypoint is the sidecar binary; these are its arguments.
	argv := []string{"--listen", ":" + egressProxyPort}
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
	if ca != "" {
		argv = append(argv, "--ca-dir", caMount)
	}
	return argv, nil
}

// networkAllowArgs are the docker create args that replace the default
// networking for a container with a network allowlist, given the sidecar's
// address on the internal network.
func networkAllowArgs(network, sidecarIP string) []string {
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

// mainCAArgs is the daemon-configured CA as the main (agent) container gets
// it: a read-only mount and the environment that points TLS clients at it. It
// takes only the daemon's own config, so nothing a project, workflow or run
// sets can name a CA. Both are empty when no CA is configured. A directory is
// named by SSL_CERT_DIR; a bundle file by SSL_CERT_FILE and NODE_EXTRA_CA_CERTS
// (node needs a file).
func mainCAArgs(ca config.SidecarConfig, isDir bool) (mount, env []string) {
	if ca.CAPath == "" {
		return nil, nil
	}
	mount = []string{"-v", ca.CAPath + ":" + caMount + ":ro"}
	if isDir {
		return mount, []string{"-e", "SSL_CERT_DIR=" + caMount}
	}
	return mount, []string{"-e", "SSL_CERT_FILE=" + caMount, "-e", "NODE_EXTRA_CA_CERTS=" + caMount}
}

// startEgress verifies the sidecar's image, then creates the internal network
// and the sidecar and returns the network name and the sidecar's IP on it. If
// the files or image differ from the checksums compiled into the daemon it
// fails before any docker network or container is created. On error nothing is
// left behind.
func startEgress(ctx context.Context, cfg ports.ContainerConfig, containerName string) (network, ip string, err error) {
	run := sidecarDeps.docker
	ca, err := sidecarDeps.caConfig()
	if err != nil {
		return "", "", err
	}
	argv, err := egressCmd(cfg.Egress, ca.CAPath)
	if err != nil {
		return "", "", err
	}
	img, err := sidecar.Ensure(ctx, sidecarDeps.docker, sidecarDeps.root(), sidecarDeps.expected())
	if err != nil {
		return "", "", err
	}
	runID := cfg.RunID
	if runID == "" {
		runID = containerName
	}
	network, sidecarName := egressNames(containerName)
	if _, err = run(ctx, "network", "create", "--internal",
		"--label", labelKind+"="+kindSidecarNet, "--label", labelRun+"="+runID, network); err != nil {
		return "", "", err
	}
	cleanup := func() { teardownEgress(context.Background(), network) }
	args := []string{"create", "--name", sidecarName,
		"--label", labelKind + "=" + kindSidecar, "--label", labelRun + "=" + runID,
		"--add-host=host.docker.internal:host-gateway",
		"--security-opt", "no-new-privileges", "--read-only", "--cap-drop", "ALL"}
	if ca.CAPath != "" {
		args = append(args, "-v", ca.CAPath+":"+caMount+":ro")
	}
	args = append(args, img.Tag)
	args = append(args, argv...)
	if _, err = run(ctx, args...); err != nil {
		cleanup()
		return "", "", err
	}
	if _, err = run(ctx, "network", "connect", network, sidecarName); err != nil {
		cleanup()
		return "", "", err
	}
	if _, err = run(ctx, "start", sidecarName); err != nil {
		cleanup()
		return "", "", err
	}
	ip, err = run(ctx, "inspect", "-f",
		fmt.Sprintf(`{{(index .NetworkSettings.Networks %q).IPAddress}}`, network), sidecarName)
	if err != nil || ip == "" {
		cleanup()
		return "", "", fmt.Errorf("egress sidecar has no address on %s: %v", network, err)
	}
	log.Printf("runtime.Start: egress sidecar %s on %s at %s (image %s)", sidecarName, network, ip, img.Tag)
	recordSidecar(cfg, runID, sidecarName, network, argv, img, ca)
	return network, ip, nil
}

// sidecarState is what is disclosed for a run's container.
func sidecarState(cfg ports.ContainerConfig, ca config.SidecarConfig) disclosure.State {
	st := disclosure.State{CAPath: ca.CAPath, CASource: ca.Source, Recording: cfg.RecordDomains}
	if cfg.Egress != nil {
		st.NetworkAllow = cfg.Egress.AllowHosts
	}
	return st
}

var noticeStore = func() disclosure.NoticeStore {
	return &disclosure.FileStore{Path: filepath.Join(config.StateDir(), "sidecar-notices.json")}
}

// recordSidecar writes what the web UI and `cloche network show` read, the
// first-run-after-a-change notice to the run's log, and starts copying each of
// the sidecar's decisions into the run's own log. All best effort: a failure
// here never fails the run, the sidecar itself has already been verified.
func recordSidecar(cfg ports.ContainerConfig, runID, sidecarName, network string, argv []string, img *sidecar.Image, ca config.SidecarConfig) {
	st := sidecarState(cfg, ca)
	rl := runLogFunc(cfg.RunLogDir)
	if cfg.ProjectDir != "" {
		rec := &netinfo.Sidecar{Run: runID, Attempt: cfg.AttemptID, Marker: disclosure.Marker(st), Container: sidecarName, Network: network, ImageTag: img.Tag, ImageID: img.ID,
			Args: argv, Checksums: img.Sums, Check: "ok: files and image match the checksums compiled into the daemon",
			Disclosures: disclosure.Disclosures(st), Started: time.Now().UTC()}
		if ca.CAPath != "" {
			rec.Customisations = append(rec.Customisations, netinfo.Customisation{
				Kind: "ca", Detail: ca.CAPath + " mounted read-only at " + caMount + " in the sidecar and in the agent container", Source: ca.Source})
		}
		if err := netinfo.SaveSidecar(cfg.ProjectDir, runID, rec); err != nil {
			log.Printf("runtime.Start: recording sidecar for %s: %v", runID, err)
		}
	}
	if notice, ok := disclosure.NoticeOnce(noticeStore(), cfg.ProjectDir, st); ok {
		for _, l := range strings.Split(strings.TrimSpace(notice), "\n") {
			rl(l)
		}
	}
	rl(disclosure.Marker(st))
	go relaySidecarLog(sidecarName, cfg.ProjectDir, runID, rl, observersFor(cfg))
}

// relaySidecarLog follows the sidecar's output until the sidecar is removed,
// keeping each decision in the run's record and writing it to the run's own
// log: host, port, allowed or refused, and the time.
func relaySidecarLog(sidecarName, projectDir, runID string, runLog func(string), obs observers) {
	cmd := exec.Command("docker", "logs", "-f", sidecarName)
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		return
	}
	go func() { _ = cmd.Wait(); pw.Close() }() // docker logs' exit status carries nothing we act on
	_ = egress.RelayEvents(pr, func(d egress.Decision) {
		obs.decision(d)
		if projectDir != "" {
			if err := netinfo.AppendDecision(projectDir, runID, d); err != nil {
				log.Printf("sidecar relay %s: recording decision: %v", runID, err)
			}
		}
		runLog(fmt.Sprintf("network: %s %s:%s at %s", d.Decision, d.Host, d.Port, d.Time.Format(time.RFC3339)))
	}, func(l egress.Lookup) {
		obs.lookup(l)
	}, func(line string) {
		if projectDir != "" {
			if err := netinfo.AppendLog(projectDir, runID, line); err != nil {
				log.Printf("sidecar relay %s: recording log line: %v", runID, err)
			}
		}
	})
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
	exec.CommandContext(ctx, "docker", "rm", "-f", network+sidecarSuffix).Run()
}

// teardownSidecarFor removes the egress sidecar of a stopped container with an allowlist,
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

// ApplyNetworkAllow applies a workflow's network_allow list to a container
// config: unless the list is empty or just "*", the container sits behind the
// egress sidecar on an internal network, which relays only the listed hosts and
// the daemon's ports. Otherwise cfg is left alone, with unrestricted network.
func ApplyNetworkAllow(cfg *ports.ContainerConfig, wfConfig map[string]string) {
	var hosts []string
	for _, h := range strings.Split(wfConfig["container.network_allow"], ",") {
		if h = strings.TrimSpace(h); h != "" && h != "*" {
			hosts = append(hosts, h)
		}
	}
	if len(hosts) > 0 {
		cfg.Egress = egressConfig(hosts)
	}
}

// SweepOrphanedEgress removes the egress sidecars and networks that runs
// interrupted by a daemon restart left behind: the pool that would have torn
// them down died with the old daemon, and each leaked network brings docker
// closer to running out of address pools. A cloche-egress-* network (or a
// sidecar whose network is gone) is removed unless a main container on it is
// still running. Stopped main containers are kept for debugging but
// disconnected first, as RemoveEgressNetwork does. It returns the networks
// swept; err reports only a failure to list docker's networks or containers.
func SweepOrphanedEgress(ctx context.Context) ([]string, error) {
	const prefix = egressPrefix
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
		if strings.HasPrefix(c, prefix) && strings.HasSuffix(c, sidecarSuffix) {
			candidates[strings.TrimSuffix(c, sidecarSuffix)] = true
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
	sweepOrphanedDNS(ctx)
	return swept, nil
}

// sweepOrphanedDNS removes the cloche-dns-* forwarder sidecars of domain
// recording whose main container (labelled with the sidecar's name) is not
// running: a daemon crash skipped their teardown. Best-effort: a failed
// listing, or a main container whose state is unknown, leaves the sidecar.
func sweepOrphanedDNS(ctx context.Context) {
	out, err := dockerRun(ctx, "ps", "-a", "--filter", "label="+labelKind+"="+kindSidecar,
		"--filter", "name="+dnsPrefix, "--format", "{{.Names}}")
	if err != nil {
		log.Printf("dns sweep: listing sidecars: %v", err)
		return
	}
	for _, name := range strings.Fields(out) {
		if !strings.HasPrefix(name, dnsPrefix) {
			continue
		}
		mains, err := dockerRun(ctx, "ps", "-a", "--filter", "label="+labelDNSRecord+"="+name,
			"--format", "{{.Names}} {{.State}}")
		if err != nil {
			log.Printf("dns sweep: listing containers of %s: %v", name, err)
			continue
		}
		if !noneRunning(mains) {
			continue
		}
		if _, err := dockerRun(ctx, "rm", "-f", name); err != nil {
			log.Printf("dns sweep: removing %s: %v", name, err)
		}
	}
}

// noneRunning reports whether no `Names State` line of out is running.
func noneRunning(out string) bool {
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) > 1 && f[1] == "running" {
			return false
		}
	}
	return true
}
