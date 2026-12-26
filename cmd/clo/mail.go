package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/mailid"
	"github.com/swordsmanluke/cloche/internal/mailjson"
	"google.golang.org/grpc"
	"google.golang.org/grpc/status"
)

// mailClient is the part of the daemon's client that clo mail uses.
type mailClient interface {
	SendMail(ctx context.Context, in *pb.SendMailRequest, opts ...grpc.CallOption) (*pb.MailMessageInfo, error)
	ReadMailbox(ctx context.Context, in *pb.ReadMailboxRequest, opts ...grpc.CallOption) (*pb.ReadMailboxResponse, error)
	SearchMail(ctx context.Context, in *pb.SearchMailRequest, opts ...grpc.CallOption) (*pb.SearchMailResponse, error)
	ReplyToMail(ctx context.Context, in *pb.ReplyToMailRequest, opts ...grpc.CallOption) (*pb.MailMessageInfo, error)
	GetMailMessage(ctx context.Context, in *pb.GetMailMessageRequest, opts ...grpc.CallOption) (*pb.MailMessageInfo, error)
}

// mailEnv is the step identity clo mail sends. The daemon resolves the
// project, task, workflow and step from the run; none of it is trusted from here.
type mailEnv struct {
	RunID  string
	Step   string
	Secret string // CLOCHE_RUN_SECRET: proves this step belongs to RunID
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
	err := mailCommand(ctx, pb.NewClocheServiceClient(conn), args, os.Stdin, os.Stdout, mailEnv{RunID: runID, Step: os.Getenv("CLOCHE_STEP"), Secret: os.Getenv(mailid.SecretEnv)})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

const mailUsage = "usage: clo mail send ADDRESS --subject S [--body B] [--expects-reply] [--attach FILE]...\n       clo mail reply ID [--subject S] [--body B] [--expects-reply]\n       clo mail check [MAILBOX] [--json]\n       clo mail show ID [--json]\n       clo mail search WORDS... [--mailbox MAILBOX]"

// mailCommand runs "clo mail send|reply|check|show|search". The daemon enforces the workflow's
// mail block and answers a refusal with an error naming it.
func mailCommand(ctx context.Context, client mailClient, args []string, in io.Reader, w io.Writer, env mailEnv) error {
	if len(args) == 0 {
		return fmt.Errorf("%s", mailUsage)
	}
	ctx = mailid.Outgoing(ctx, env.RunID, env.Step, env.Secret)
	switch args[0] {
	case "send":
		return mailSend(ctx, client, args[1:], in, w, env.RunID)
	case "reply":
		return mailReply(ctx, client, args[1:], in, w)
	case "check":
		return mailCheck(ctx, client, args[1:], w)
	case "show":
		return mailShow(ctx, client, args[1:], w)
	case "search":
		return mailSearch(ctx, client, args[1:], w)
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

const (
	stepCwd         = "/workspace"
	runsMountPrefix = "/workspace/.cloche/runs/"
)

// mapAttachPath turns a path as the step sees it into one relative to the
// run directory the container has mounted at /workspace/.cloche/runs/<runID>,
// which is what the daemon resolves attachments against. A relative path is
// relative to the step's cwd (/workspace). Anything not strictly inside the
// run directory is an error. It does no filesystem access.
func mapAttachPath(runID, p string) (string, error) {
	if runID == "" {
		return "", fmt.Errorf("--attach needs CLOCHE_RUN_ID to locate the run directory")
	}
	abs := p
	if !path.IsAbs(p) {
		abs = path.Join(stepCwd, p)
	}
	abs = path.Clean(abs)
	runDir := runsMountPrefix + runID
	rel := strings.TrimPrefix(abs, runDir+"/")
	if rel == abs || rel == "" {
		return "", fmt.Errorf("attachment %q is not inside the run directory %s", p, runDir)
	}
	return rel, nil
}

func mailSend(ctx context.Context, client mailClient, args []string, in io.Reader, w io.Writer, runID string) error {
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
	for i, a := range attach {
		rel, err := mapAttachPath(runID, a)
		if err != nil {
			return err
		}
		attach[i] = rel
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
// mailbox it checks the step's own task address (which needs no mail block)
// and the project's own mailbox. --json prints a JSON list instead, one entry
// per message with its metadata and answers but no body ("[]" when there is
// no new mail); show ID prints a body.
func mailCheck(ctx context.Context, client mailClient, args []string, w io.Writer) error {
	fs := flag.NewFlagSet("clo mail check", flag.ContinueOnError)
	box := fs.String("mailbox", "", "")
	asJSON := fs.Bool("json", false, "")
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
	if *asJSON {
		return mailjson.WriteList(w, resp.Messages)
	}
	if len(resp.Messages) == 0 {
		fmt.Fprintln(w, "no new mail")
		return nil
	}
	for i, m := range resp.Messages {
		if i > 0 {
			fmt.Fprintln(w, "\n----------------------------------------")
		}
		fmt.Fprintf(w, "ID:      %s\nFrom:    %s\nTo:      %s\nSubject: %s\n", m.Id, formatSender(m.Sender), shownAddress(m), m.Subject)
		if m.ExpectsReply && m.AnsweredAt == "" {
			fmt.Fprintln(w, "Expects: a reply")
		}
		fmt.Fprintf(w, "\n%s\n", strings.TrimRight(m.Body, "\n"))
	}
	return nil
}

// mailShow prints one message the step may read, by id, without changing its
// read state. --json prints it as one JSON object, body included, in the
// shape of cloche mail show --json.
func mailShow(ctx context.Context, client mailClient, args []string, w io.Writer) error {
	fs := flag.NewFlagSet("clo mail show", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "")
	pos, err := parseInterleaved(fs, args)
	if err != nil || len(pos) != 1 {
		return fmt.Errorf("%s", mailUsage)
	}
	m, err := client.GetMailMessage(ctx, &pb.GetMailMessageRequest{Id: pos[0]})
	if err != nil {
		return rpcMessage(err)
	}
	if *asJSON {
		return mailjson.WriteOne(w, m)
	}
	fmt.Fprintf(w, "ID:      %s\nFrom:    %s\nTo:      %s\nSubject: %s\nSent:    %s\nThread:  %s\n", m.Id, formatSender(m.Sender), shownAddress(m), m.Subject, m.SentAt, m.Thread)
	if m.ExpectsReply && m.AnsweredAt == "" {
		fmt.Fprintln(w, "Expects: a reply")
	}
	if m.ReplyId != "" {
		fmt.Fprintf(w, "Reply:   %s\n", m.ReplyId)
	}
	if m.AnsweredAt != "" {
		fmt.Fprintf(w, "Answered: %s\n", m.AnsweredAt)
	}
	writeMessageContent(w, m)
	if len(m.Attachments) > 0 {
		fmt.Fprintln(w, "\nAttachments:")
		for _, a := range m.Attachments {
			fmt.Fprintf(w, "  %s (%d bytes)\n", a.Name, a.Size)
		}
	}
	return nil
}

// shownAddress is where a message was delivered, as a person sees it: the
// task alias for a task address, never the UUID.
func shownAddress(m *pb.MailMessageInfo) string {
	if m.AddressAlias != "" {
		return m.AddressAlias
	}
	return m.Address
}

func formatSender(s *pb.MailSender) string {
	if s == nil {
		return "unknown"
	}
	if s.Human != "" {
		return s.Human
	}
	if s.Alias != "" {
		return s.Alias
	}
	parts := []string{s.Project}
	if s.Task != "" {
		parts = append(parts, s.Task)
	}
	return strings.Join(append(parts, s.Run, s.Step), "/")
}

// mailSearch prints earlier mail matching the words, with replies and answers,
// from the mailboxes the step may read. It does not mark anything read.
func mailSearch(ctx context.Context, client mailClient, args []string, w io.Writer) error {
	fs := flag.NewFlagSet("clo mail search", flag.ContinueOnError)
	box := fs.String("mailbox", "", "")
	words, err := parseInterleaved(fs, args)
	if err != nil || len(words) == 0 {
		return fmt.Errorf("%s", mailUsage)
	}
	resp, err := client.SearchMail(ctx, &pb.SearchMailRequest{Query: strings.Join(words, " "), Mailbox: *box})
	if err != nil {
		return rpcMessage(err)
	}
	if len(resp.Hits) == 0 {
		fmt.Fprintln(w, "no results")
		return nil
	}
	for i, h := range resp.Hits {
		if i > 0 {
			fmt.Fprintln(w, "\n----------------------------------------")
		}
		fmt.Fprintf(w, "Mailbox: %s\n", h.Mailbox)
		writeSearchMessage(w, h.Message)
		for _, r := range h.Replies {
			fmt.Fprintln(w, "\n  >> reply")
			writeSearchMessage(w, r)
		}
	}
	return nil
}

func writeSearchMessage(w io.Writer, m *pb.MailMessageInfo) {
	fmt.Fprintf(w, "ID:      %s\nFrom:    %s\nSubject: %s\n", m.Id, formatSender(m.Sender), m.Subject)
	writeMessageContent(w, m)
}

// writeMessageContent prints a message's body, questions and answers.
func writeMessageContent(w io.Writer, m *pb.MailMessageInfo) {
	if strings.TrimSpace(m.Body) != "" {
		fmt.Fprintf(w, "\n%s\n", strings.TrimRight(m.Body, "\n"))
	}
	if q := m.Questions; q != nil {
		fmt.Fprintf(w, "\nQuestions: %s\n", q.Title)
		for _, qu := range q.Questions {
			fmt.Fprintf(w, "  %s  %s\n", qu.Id, qu.Prompt)
		}
	}
	if len(m.Answers) > 0 {
		fmt.Fprintln(w, "\nAnswers:")
		for _, a := range m.Answers {
			fmt.Fprintf(w, "  %s  %s\n", a.Id, a.Prompt)
			if len(a.Selected) > 0 {
				fmt.Fprintf(w, "    selected: %s\n", strings.Join(a.Selected, ", "))
			}
			if a.Other != "" {
				fmt.Fprintf(w, "    other: %s\n", a.Other)
			}
			if a.Text != "" {
				fmt.Fprintf(w, "    text: %s\n", a.Text)
			}
		}
	}
}

// mailReply sends a reply to a message the step received. The daemon decides
// whether the step may reply and delivers the reply to the original sender's
// address; the sender is the run, never what is written here.
func mailReply(ctx context.Context, client mailClient, args []string, in io.Reader, w io.Writer) error {
	fs := flag.NewFlagSet("clo mail reply", flag.ContinueOnError)
	subject := fs.String("subject", "", "")
	var body string
	bodySet := false
	fs.Func("body", "", func(v string) error { body, bodySet = v, true; return nil })
	expects := fs.Bool("expects-reply", false, "")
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
	m, err := client.ReplyToMail(ctx, &pb.ReplyToMailRequest{ToId: pos[0], Subject: *subject, Body: body, ExpectsReply: *expects})
	if err != nil {
		return rpcMessage(err)
	}
	fmt.Fprintf(w, "sent %s as a reply to %s\n", m.Id, pos[0])
	return nil
}
