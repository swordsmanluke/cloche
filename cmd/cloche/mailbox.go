package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// errMailboxExists reports that the mailbox is already there. Projects may
// share a mailbox (D22), so it is not a failure.
var errMailboxExists = errors.New("mailbox already exists")

// createMailboxFunc creates a general mailbox with name and the address
// "@name" on the daemon; replaced in tests.
var createMailboxFunc = func(name string) error {
	conn, err := dialDaemon()
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = pb.NewClocheServiceClient(conn).CreateMailbox(ctx, &pb.CreateMailboxRequest{
		Name:      name,
		Type:      string(domain.MailboxGeneral),
		Addresses: []string{"@" + name},
	})
	if status.Code(err) == codes.AlreadyExists {
		return errMailboxExists
	}
	return err
}

// registeredProjectsFunc lists the directories of the projects registered
// with the daemon; nil when the daemon cannot be reached. Replaced in tests.
var registeredProjectsFunc = func() []string {
	conn, err := dialDaemon()
	if err != nil {
		return nil
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := pb.NewClocheServiceClient(conn).ListLoopOccupancy(ctx, &pb.ListLoopOccupancyRequest{})
	if err != nil {
		return nil
	}
	var dirs []string
	for _, p := range resp.GetProjects() {
		dirs = append(dirs, p.GetProjectDir())
	}
	return dirs
}

// knownMailboxNamesFunc returns every mailbox name and address on the daemon,
// without a leading "@"; ok is false when the daemon cannot be reached, so
// nothing is reported. Replaced in tests.
var knownMailboxNamesFunc = func() (map[string]bool, bool) {
	conn, err := dialDaemon()
	if err != nil {
		return nil, false
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := pb.NewClocheServiceClient(conn).ListMailboxes(ctx, &pb.ListMailboxesRequest{})
	if err != nil {
		return nil, false
	}
	known := map[string]bool{}
	for _, mb := range resp.GetMailboxes() {
		known[domain.MailName(mb.GetName())] = true
		for _, a := range mb.GetAddresses() {
			known[domain.MailName(a)] = true
		}
	}
	return known, true
}

// validateMailBlockWarnings reports each address a workflow's mail block names
// that no mailbox has. known is every mailbox name and address; the project's
// own mailbox is always fine. Workflows are reported in name order.
func validateMailBlockWarnings(workflows map[string]*workflowFileInfo, projectMailbox string, known map[string]bool) []string {
	names := make([]string, 0, len(workflows))
	for n := range workflows {
		names = append(names, n)
	}
	sort.Strings(names)
	var warns []string
	for _, n := range names {
		wfi := workflows[n]
		for _, list := range []struct {
			key   string
			items []string
		}{{"send", wfi.workflow.Mail.Send}, {"read", wfi.workflow.Mail.Read}} {
			for _, a := range list.items {
				if known[domain.MailName(a)] || domain.MailName(a) == domain.MailName(projectMailbox) {
					continue
				}
				warns = append(warns, fmt.Sprintf("%s: workflow %q: mail block %s names %q, which no mailbox has (create it with 'cloche mail create')", wfi.file, n, list.key, a))
			}
		}
	}
	return warns
}

// repositoryName and projectMailboxName live in internal/config so the
// daemon, which enforces mail access, names a project's mailbox the same way.
func repositoryName(dir string) string { return config.RepositoryName(dir) }

func repoNameFromURL(raw string) string { return config.RepoNameFromURL(raw) }

// projectMailboxName is the project's mailbox: the name set under [mail], or
// the repository's name. init and validate both use it.
func projectMailboxName(projectDir string, cfg *config.Config) string {
	return config.ProjectMailboxName(projectDir, cfg)
}

// projectMailboxNameOf loads dir's config and returns its mailbox name.
func projectMailboxNameOf(dir string) string { return config.ProjectMailbox(dir) }

// createProjectMailbox creates the project's mailbox. An existing mailbox is
// fine; an unreachable daemon is reported but never fails init.
func createProjectMailbox(w io.Writer, dir string) {
	name := projectMailboxNameOf(dir)
	err := createMailboxFunc(name)
	switch {
	case err == nil:
		fmt.Fprintf(w, "  created mailbox %q\n", name)
	case errors.Is(err, errMailboxExists), status.Code(err) == codes.AlreadyExists:
		fmt.Fprintf(w, "  mailbox %q already exists; sharing it\n", name)
	default:
		fmt.Fprintf(w, "Mailbox %q not created (%v).\n", name, err)
	}
}

// validateMailboxWarnings warns when the project's mailbox is also another
// registered project's. Sharing is allowed (D22), so these are warnings.
func validateMailboxWarnings(projectDir string, registered []string, nameOf func(dir string) string) []string {
	mine := nameOf(projectDir)
	var warns []string
	for _, other := range registered {
		if filepath.Clean(other) == filepath.Clean(projectDir) {
			continue
		}
		if nameOf(other) == mine {
			warns = append(warns, fmt.Sprintf("mailbox %q is also the mailbox of project %s; they share its mail (set [mail] name in .cloche/config.toml to separate them)", mine, other))
		}
	}
	return warns
}
