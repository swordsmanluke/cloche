package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

// lookupMailboxFunc resolves the address "@name" on the daemon and returns
// the name and type of the mailbox that holds it; replaced in tests.
var lookupMailboxFunc = func(name string) (gotName, gotType string, err error) {
	conn, err := dialDaemon()
	if err != nil {
		return "", "", err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	info, err := pb.NewClocheServiceClient(conn).ResolveMailAddress(ctx, &pb.ResolveMailAddressRequest{Address: "@" + name})
	if err != nil {
		return "", "", err
	}
	return info.GetName(), info.GetType(), nil
}

// classifyExisting decides whether the mailbox found after an AlreadyExists
// can be shared: it must be a general mailbox named name. Otherwise it
// returns the reason it cannot.
func classifyExisting(name, gotName, gotType string, lookupErr error) (shareable bool, reason string) {
	switch {
	case lookupErr != nil:
		return false, fmt.Sprintf("could not look up the existing mailbox: %v", lookupErr)
	case gotName != name:
		return false, fmt.Sprintf("address @%s is held by a different mailbox, %q", name, gotName)
	case gotType != string(domain.MailboxGeneral):
		return false, fmt.Sprintf("a %q mailbox named %q already exists, not a general one", gotType, gotName)
	}
	return true, ""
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

// repositoryName names the repository checked out in dir: the last element
// of its origin URL, so checkouts of one repository agree, or the directory's
// base name when there is no origin.
func repositoryName(dir string) string {
	if out, err := exec.Command("git", "-C", dir, "remote", "get-url", "origin").Output(); err == nil {
		if n := repoNameFromURL(strings.TrimSpace(string(out))); n != "" {
			return n
		}
	}
	return filepath.Base(dir)
}

func repoNameFromURL(raw string) string {
	raw = strings.TrimRight(raw, "/")
	if u, err := url.Parse(raw); err == nil && u.Path != "" {
		raw = u.Path
	}
	if i := strings.LastIndexAny(raw, "/:"); i >= 0 {
		raw = raw[i+1:]
	}
	return strings.TrimSuffix(raw, ".git")
}

// projectMailboxName is the project's mailbox: the name set under [mail], or
// the repository's name. init and validate both use it.
func projectMailboxName(projectDir string, cfg *config.Config) string {
	if cfg != nil && cfg.Mail.Name != "" {
		return cfg.Mail.Name
	}
	return repositoryName(projectDir)
}

// projectMailboxNameOf loads dir's config and returns its mailbox name.
// On a config load error it still returns the fallback name, plus the error.
func projectMailboxNameOf(dir string) (string, error) {
	cfg, err := config.Load(dir)
	if err != nil {
		return projectMailboxName(dir, nil), err
	}
	return projectMailboxName(dir, cfg), nil
}

// createProjectMailbox creates the project's mailbox. An existing mailbox is
// fine; an unreachable daemon is reported but never fails init.
func createProjectMailbox(w io.Writer, dir string) {
	name, _ := projectMailboxNameOf(dir) // init falls back to the repo name
	err := createMailboxFunc(name)
	switch {
	case err == nil:
		fmt.Fprintf(w, "  created mailbox %q\n", name)
	case errors.Is(err, errMailboxExists), status.Code(err) == codes.AlreadyExists:
		gotName, gotType, lerr := lookupMailboxFunc(name)
		if ok, reason := classifyExisting(name, gotName, gotType, lerr); ok {
			fmt.Fprintf(w, "  mailbox %q already exists; sharing it\n", name)
		} else {
			fmt.Fprintf(w, "Warning: mailbox %q not created and not shareable: %s.\n", name, reason)
		}
	default:
		fmt.Fprintf(w, "Mailbox %q not created (%v).\n", name, err)
	}
}

// validateMailboxWarnings warns when the project's mailbox is also another
// registered project's. Sharing is allowed (D22), so these are warnings.
func validateMailboxWarnings(projectDir string, registered []string, nameOf func(dir string) (string, error)) []string {
	var warns []string
	mine, err := nameOf(projectDir)
	if err != nil {
		warns = append(warns, fmt.Sprintf("could not load config for %s: %v", projectDir, err))
	}
	for _, other := range registered {
		if filepath.Clean(other) == filepath.Clean(projectDir) {
			continue
		}
		// Stale registrations (moved/deleted, or no .cloche) are not real projects.
		if fi, err := os.Stat(filepath.Join(other, ".cloche")); err != nil || !fi.IsDir() {
			continue
		}
		name, err := nameOf(other)
		if err != nil {
			warns = append(warns, fmt.Sprintf("could not load config for project %s: %v", other, err))
			continue
		}
		if name == mine {
			warns = append(warns, fmt.Sprintf("mailbox %q is also the mailbox of project %s; they share its mail (set [mail] name in .cloche/config.toml to separate them)", mine, other))
		}
	}
	return warns
}
