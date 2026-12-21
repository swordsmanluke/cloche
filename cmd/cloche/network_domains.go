package main

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/domains"
)

// domainsAPI is the daemon side of `cloche network domains`.
type domainsAPI interface {
	List(ctx context.Context, project string) (recording bool, rows []domains.Row, err error)
	Clear(ctx context.Context, project string) error
}

// grpcDomains is domainsAPI over the daemon's gRPC API.
type grpcDomains struct{ client pb.ClocheServiceClient }

func (g grpcDomains) List(ctx context.Context, project string) (bool, []domains.Row, error) {
	resp, err := g.client.ListRequestedDomains(ctx, &pb.ListRequestedDomainsRequest{ProjectDir: project})
	if err != nil {
		return false, nil, err
	}
	var rows []domains.Row
	for _, d := range resp.Domains {
		first, err := time.Parse(time.RFC3339, d.FirstSeen)
		if err != nil {
			return false, nil, fmt.Errorf("daemon sent a bad first-seen time for %s: %w", d.Host, err)
		}
		last, err := time.Parse(time.RFC3339, d.LastSeen)
		if err != nil {
			return false, nil, fmt.Errorf("daemon sent a bad last-seen time for %s: %w", d.Host, err)
		}
		rows = append(rows, domains.Row{Project: project, Workflow: d.Workflow, Host: d.Host,
			Decision: domains.Decision(d.Decision), FirstSeen: first, LastSeen: last, Count: int(d.Count)})
	}
	return resp.Recording, rows, nil
}

func (g grpcDomains) Clear(ctx context.Context, project string) error {
	_, err := g.client.ClearRequestedDomains(ctx, &pb.ClearRequestedDomainsRequest{ProjectDir: project})
	return err
}

const domainsUsage = "usage: cloche network domains [--project <dir>]\n       cloche network domains clear [--project <dir>]\n       cloche network allow [<workflow>] [--project <dir>]"

// domainsCommand runs `cloche network domains [clear]` and `cloche network allow
// [workflow]`. It never writes a file: the allow line is printed, for a person
// to put in the workflow's container block.
func domainsCommand(pos []string, projectDir string, api domainsAPI, w io.Writer) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	switch {
	case len(pos) == 1 && pos[0] == "domains":
		recording, rows, err := api.List(ctx, projectDir)
		if err != nil {
			return err
		}
		FormatDomains(w, recording, rows)
		return nil
	case len(pos) == 2 && pos[0] == "domains" && pos[1] == "clear":
		if err := api.Clear(ctx, projectDir); err != nil {
			return err
		}
		fmt.Fprintln(w, "Cleared the recorded domains of this project.")
		return nil
	case (len(pos) == 1 || len(pos) == 2) && pos[0] == "allow":
		_, rows, err := api.List(ctx, projectDir)
		if err != nil {
			return err
		}
		workflow := ""
		if len(pos) == 2 {
			workflow = pos[1]
		} else if ws := workflowsOf(rows); len(ws) == 1 {
			workflow = ws[0]
		} else {
			return fmt.Errorf("name a workflow: recorded for %s", strings.Join(ws, ", "))
		}
		fmt.Fprintln(w, domains.NetworkAllowLine(domains.HostsFor(rows, workflow)))
		return nil
	}
	return fmt.Errorf("%s", domainsUsage)
}

func workflowsOf(rows []domains.Row) []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range rows {
		if !seen[r.Workflow] {
			seen[r.Workflow] = true
			out = append(out, r.Workflow)
		}
	}
	sort.Strings(out)
	return out
}

// FormatDomains prints the domains-requested list: host, workflow, what the
// sidecar did with it (refused or allowed; a name lookup has no decision),
// how many, and when first and last seen. A pure function of its rows.
func FormatDomains(w io.Writer, recording bool, rows []domains.Row) {
	if !recording {
		fmt.Fprintln(w, "Domain recording is off for this project ([network] record_domains in .cloche/config.toml).")
	}
	if len(rows) == 0 {
		fmt.Fprintln(w, "No domains recorded.")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "HOST\tWORKFLOW\tRESULT\tCOUNT\tFIRST SEEN\tLAST SEEN")
	for _, r := range rows {
		res := string(r.Decision)
		if res == "" {
			res = "looked up"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\n", r.Host, r.Workflow, res, r.Count,
			r.FirstSeen.UTC().Format(time.RFC3339), r.LastSeen.UTC().Format(time.RFC3339))
	}
	tw.Flush()
	fmt.Fprintln(w, "Counts are DNS lookups or CONNECT requests, not proof that a connection was made. `cloche network allow <workflow>` prints a network_allow line.")
}
