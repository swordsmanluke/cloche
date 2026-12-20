package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/mailid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/status"
)

// mailClient is the part of the daemon's client that clo mail uses.
type mailClient interface {
	SendMail(ctx context.Context, in *pb.SendMailRequest, opts ...grpc.CallOption) (*pb.MailMessageInfo, error)
	ReadMailbox(ctx context.Context, in *pb.ReadMailboxRequest, opts ...grpc.CallOption) (*pb.ReadMailboxResponse, error)
}

// mailEnv is the step identity clo mail sends. The daemon resolves the
// project, task, workflow and step from the run; none of it is trusted from here.
type mailEnv struct {
	RunID string
	Step  string
}

func cmdMail(args []string) {
	runID := os.Getenv("CLOCHE_RUN_ID")
	if runID == "" {
		fmt.Fprintln(os.Stderr, "CLOCHE_RUN_ID is not set; clo mail runs inside a workflow step")
		os.Exit(1)
	}
	conn, _, _, _ := dial()
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := mailCommand(ctx, pb.NewClocheServiceClient(conn), args, os.Stdin, os.Stdout, mailEnv{RunID: runID, Step: os.Getenv("CLOCHE_STEP")})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

const mailUsage = "usage: clo mail send ADDRESS --subject S [--body B] [--expects-reply] [--attach FILE]...\n       clo mail check [MAILBOX]"

// mailCommand runs "clo mail send|check". The daemon enforces the workflow's
// mail block and answers a refusal with an error naming it.
func mailCommand(ctx context.Context, client mailClient, args []string, in io.Reader, w io.Writer, env mailEnv) error {
	if len(args) == 0 {
		return fmt.Errorf("%s", mailUsage)
	}
	ctx = mailid.Outgoing(ctx, env.RunID, env.Step)
	switch args[0] {
	case "send":
		return mailSend(ctx, client, args[1:], in, w)
	case "check":
		return mailCheck(ctx, client, args[1:], w)
	}
	return fmt.Errorf("unknown mail subcommand %q\n%s", args[0], mailUsage)
}

func rpcMessage(err error) error {
	if s, ok := status.FromError(err); ok {
		return fmt.Errorf("%s", s.Message())
	}
	return err
}

// parseInterleaved parses flags and positionals in any order.
func parseInterleaved(fs *flag.FlagSet, args []string) ([]string, error) {
	fs.SetOutput(io.Discard)
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

func mailSend(ctx context.Context, client mailClient, args []string, in io.Reader, w io.Writer) error {
	fs := flag.NewFlagSet("clo mail send", flag.ContinueOnError)
	subject := fs.String("subject", "", "")
	var body string
	bodySet := false
	fs.Func("body", "", func(v string) error { body, bodySet = v, true; return nil })
	expects := fs.Bool("expects-reply", false, "")
	var attach []string
	fs.Func("attach", "", func(v string) error { attach = append(attach, v); return nil })
	pos, err := parseInterleaved(fs, args)
	if err != nil || len(pos) != 1 {
		return fmt.Errorf("%s", mailUsage)
	}
	if !bodySet {
		b, err := io.ReadAll(in)
		if err != nil {
			return fmt.Errorf("reading body from stdin: %w", err)
		}
		body = string(b)
	}
	m, err := client.SendMail(ctx, &pb.SendMailRequest{Address: pos[0], Subject: *subject, Body: body, ExpectsReply: *expects, AttachPaths: attach})
	if err != nil {
		return rpcMessage(err)
	}
	fmt.Fprintf(w, "sent %s to %s\n", m.Id, pos[0])
	return nil
}

// mailCheck prints a mailbox's unread mail and marks it read. With no
// mailbox it checks the project's own, which needs no listing.
func mailCheck(ctx context.Context, client mailClient, args []string, w io.Writer) error {
	fs := flag.NewFlagSet("clo mail check", flag.ContinueOnError)
	box := fs.String("mailbox", "", "")
	pos, err := parseInterleaved(fs, args)
	if err != nil || len(pos) > 1 || (len(pos) == 1 && *box != "") {
		return fmt.Errorf("%s", mailUsage)
	}
	if len(pos) == 1 {
		*box = pos[0]
	}
	resp, err := client.ReadMailbox(ctx, &pb.ReadMailboxRequest{Mailbox: *box})
	if err != nil {
		return rpcMessage(err)
	}
	if len(resp.Messages) == 0 {
		fmt.Fprintln(w, "no new mail")
		return nil
	}
	for i, m := range resp.Messages {
		if i > 0 {
			fmt.Fprintln(w, "\n----------------------------------------")
		}
		fmt.Fprintf(w, "ID:      %s\nFrom:    %s\nTo:      %s\nSubject: %s\n", m.Id, formatSender(m.Sender), m.Address, m.Subject)
		if m.ExpectsReply {
			fmt.Fprintln(w, "Expects: a reply")
		}
		fmt.Fprintf(w, "\n%s\n", strings.TrimRight(m.Body, "\n"))
	}
	return nil
}

func formatSender(s *pb.MailSender) string {
	if s == nil {
		return "unknown"
	}
	if s.Human != "" {
		return s.Human
	}
	parts := []string{s.Project}
	if s.Task != "" {
		parts = append(parts, s.Task)
	}
	return strings.Join(append(parts, s.Run, s.Step), "/")
}
