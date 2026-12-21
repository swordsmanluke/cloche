package docker

import (
	"context"
	"fmt"
	"github.com/swordsmanluke/cloche/internal/config"
	"log"
	"os/exec"
	"strings"

	"github.com/swordsmanluke/cloche/internal/adapters/egress"
	"github.com/swordsmanluke/cloche/internal/domains"
	"github.com/swordsmanluke/cloche/internal/ports"
	"github.com/swordsmanluke/cloche/internal/sidecar"
)

// Domain recording ([network] record_domains = true). An unrestricted container
// of a recording project is started with a DNS forwarder as its resolver: a
// sidecar container from the dedicated, checksum-verified sidecar image that
// passes each query to the host's resolvers unchanged and logs the name asked
// for. A restricted container's decisions come from its egress sidecar instead.
//
// Recording is an aid, not a safety control: a forwarder that cannot be started
// never fails the run; the container starts with its ordinary DNS settings and
// the run log says recording is off for it.

const (
	dnsPrefix      = "cloche-dns-"
	labelDNSRecord = "cloche.dns-sidecar"
	dnsPort        = "53"
)

// defaultResolvers are the --dns servers of an ordinary container.
var defaultResolvers = []string{"8.8.8.8", "8.8.4.4"}

// recorderStarter starts the forwarder for a container and returns the
// forwarder's name and address on the container's network.
type recorderStarter func(ctx context.Context, cfg ports.ContainerConfig, containerName string) (name, ip string, err error)

// startRecorder is replaceable in tests.
var startRecorder recorderStarter = startDNSRecorder

// recorderArgs returns the docker create arguments that make the forwarder the
// container's resolver. It returns nothing when recording is off for the
// project, or when the forwarder could not be started (and then says so in the
// run log, once). It never returns an error.
func recorderArgs(ctx context.Context, cfg ports.ContainerConfig, containerName string, start recorderStarter, runLog func(string)) []string {
	if !cfg.RecordDomains || cfg.Egress != nil {
		return nil
	}
	name, ip, err := start(ctx, cfg, containerName)
	if err != nil {
		log.Printf("runtime.Start: domain recording off for %s: %v", containerName, err)
		runLog(fmt.Sprintf("network: domain recording is off for this run: the DNS forwarder could not be started (%v)", err))
		return nil
	}
	return []string{"--dns", ip, "--label", labelDNSRecord + "=" + name}
}

func dnsSidecarName(containerName string) string { return dnsPrefix + containerName }

// startDNSRecorder verifies the sidecar image, then starts the forwarder next
// to the container (on the attempt's network when there is one, else on docker's
// default bridge) and returns its name and address.
func startDNSRecorder(ctx context.Context, cfg ports.ContainerConfig, containerName string) (string, string, error) {
	run := sidecarDeps.docker
	img, err := sidecar.Ensure(ctx, run, sidecarDeps.root(), sidecarDeps.expected())
	if err != nil {
		return "", "", err
	}
	runID := cfg.RunID
	if runID == "" {
		runID = containerName
	}
	name := dnsSidecarName(containerName)
	// The forwarder asks the resolvers an ordinary container is given, so
	// turning recording on changes which names are seen, not what they resolve to.
	argv := []string{"--listen", "", "--dns-listen", ":" + dnsPort}
	for _, up := range defaultResolvers {
		argv = append(argv, "--dns-upstream", up+":"+dnsPort)
	}
	args := []string{"create", "--name", name,
		"--label", labelKind + "=" + kindSidecar, "--label", labelRun + "=" + runID,
		"--security-opt", "no-new-privileges", "--read-only", "--cap-drop", "ALL"}
	if cfg.Network != "" {
		args = append(args, "--network", cfg.Network)
	}
	args = append(args, img.Tag)
	args = append(args, argv...)
	if _, err := run(ctx, args...); err != nil {
		return "", "", err
	}
	if _, err := run(ctx, "start", name); err != nil {
		removeDNSSidecar(context.Background(), name)
		return "", "", err
	}
	ip, err := run(ctx, "inspect", "-f", `{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}`, name)
	ip = strings.TrimSpace(strings.Fields(ip + " ")[0])
	if err != nil || ip == "" {
		removeDNSSidecar(context.Background(), name)
		return "", "", fmt.Errorf("DNS forwarder has no address: %v", err)
	}
	network := cfg.Network
	if network == "" {
		network = "bridge"
	}
	log.Printf("runtime.Start: DNS forwarder %s at %s (image %s)", name, ip, img.Tag)
	// The forwarder is created without the CA, and the agent container only gets
	// it with an allowlist, so the record must not claim one.
	recordSidecar(cfg, runID, name, network, argv, img, config.SidecarConfig{})
	return name, ip, nil
}

func removeDNSSidecar(ctx context.Context, name string) {
	if name != "" {
		// Best-effort cleanup: the forwarder may already be gone, and recording
		// must never fail a run.
		_ = exec.CommandContext(ctx, "docker", "rm", "-f", name).Run()
	}
}

// dnsSidecarOf is the forwarder of a container, from its label.
func dnsSidecarOf(ctx context.Context, containerID string) string {
	out, err := dockerRun(ctx, "inspect", "-f", fmt.Sprintf(`{{index .Config.Labels %q}}`, labelDNSRecord), containerID)
	if err != nil || out == "<no value>" {
		return ""
	}
	return out
}

// observers turn what a sidecar logged into observations for the project's
// recorder. They do nothing while the project's switch was off at start or
// there is no recorder.
type observers struct{ cfg ports.ContainerConfig }

func observersFor(cfg ports.ContainerConfig) observers { return observers{cfg} }

func (o observers) record(host string, dec domains.Decision) {
	if !o.cfg.RecordDomains || o.cfg.DomainRecorder == nil {
		return
	}
	o.cfg.DomainRecorder.Record(domains.Observation{
		Project: o.cfg.ProjectDir, Workflow: o.cfg.WorkflowName, Host: host, Decision: dec})
}

func (o observers) decision(d egress.Decision) {
	dec := domains.Allowed
	if d.Decision == egress.DecisionRefused {
		dec = domains.Refused
	}
	o.record(d.Host, dec)
}

func (o observers) lookup(l egress.Lookup) { o.record(l.Name, domains.None) }
