package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/disclosure"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/netinfo"
	"github.com/swordsmanluke/cloche/internal/sidecar"
)

// cmdNetwork handles `cloche network show <run-or-attempt-id>` and
// `cloche network build`.
func cmdNetwork(args []string) {
	var projectDir string
	var pos []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--project" && i+1 < len(args) {
			i++
			projectDir = args[i]
			continue
		}
		pos = append(pos, args[i])
	}
	if projectDir == "" {
		projectDir, _ = os.Getwd()
	} else if abs, err := filepath.Abs(projectDir); err == nil {
		projectDir = abs
	}
	switch {
	case len(pos) == 2 && pos[0] == "show":
		if err := networkShow(os.Stdout, projectDir, pos[1]); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
	case len(pos) >= 1 && (pos[0] == "domains" || pos[0] == "allow"):
		conn, err := dialDaemon()
		if err == nil {
			defer conn.Close()
			err = domainsCommand(pos, projectDir, grpcDomains{pb.NewClocheServiceClient(conn)}, os.Stdout)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
	case len(pos) == 1 && pos[0] == "build":
		if err := networkBuild(os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintln(os.Stderr, "usage: cloche network show <run-or-attempt-id> [--project <dir>]\n       cloche network build\n       "+domainsUsage)
		os.Exit(1)
	}
}

// networkShow prints what the network sidecar of a run did and how it was
// verified: the same data as the web UI's network panel.
func networkShow(w io.Writer, projectDir, id string) error {
	info, err := netinfo.Find(projectDir, id)
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, info.Text())
	return err
}

// networkBuild checks the sidecar's files against the checksums compiled into
// the daemon and builds its image if it does not exist yet. `make install`
// runs it; the daemon does the same on first use.
func networkBuild(w io.Writer) error {
	run := func(ctx context.Context, args ...string) (string, error) {
		out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("docker %s: %s: %w", args[0], strings.TrimSpace(string(out)), err)
		}
		return strings.TrimSpace(string(out)), nil
	}
	img, err := sidecar.Ensure(context.Background(), run, sidecar.DefaultRoot(), sidecar.Expected())
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "Network sidecar image %s (%s) matches the checksums compiled into cloche.\nBuild context: %s\n", img.Tag, img.ID, img.Dir)
	return nil
}

// networkSidecarNotes are the notices `cloche validate` prints: for each
// workflow whose network_allow sets up a sidecar, what it sets up and what it
// does and does not record. Nothing for a workflow without one.
func networkSidecarNotes(wfs []*domain.Workflow, ca config.SidecarConfig) []string {
	var notes []string
	for _, wf := range wfs {
		var hosts []string
		for _, h := range strings.Split(wf.Config["container.network_allow"], ",") {
			hosts = append(hosts, h)
		}
		st := disclosure.State{NetworkAllow: hosts, CAPath: ca.CAPath, CASource: ca.Source}
		if n := disclosure.Notice(st); n != "" {
			notes = append(notes, fmt.Sprintf("workflow %q: %s", wf.Name, strings.TrimSpace(n)))
		}
	}
	return notes
}

// printNetworkMarker prints the plain marker line of `cloche status` for an
// attempt whose containers ran behind a network sidecar, and nothing for any
// other.
func printNetworkMarker(w io.Writer, projectDir, attemptID string) {
	if projectDir == "" {
		return
	}
	info, err := netinfo.Find(projectDir, attemptID)
	if err != nil || info == nil || info.Sidecar.Marker == "" {
		return
	}
	fmt.Fprintf(w, "Network: %s (cloche network show %s)\n", info.Sidecar.Marker, attemptID)
}
