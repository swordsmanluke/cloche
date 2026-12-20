package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"text/tabwriter"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/domain"
	"google.golang.org/grpc/status"
)

// mailSubcommands lists the subcommands of "cloche mail", in help order.
var mailSubcommands = []string{"create", "boxes", "list", "show", "send", "check", "reply", "unread", "delete"}

// cmdMail runs "cloche mail" against the daemon as the current OS user.
func cmdMail(ctx context.Context, client pb.ClocheServiceClient, args []string) {
	if err := mailCommand(ctx, client, args, os.Stdin, os.Stdout, currentUserName()); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func currentUserName() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return os.Getenv("USER")
}

// mailCommand dispatches "cloche mail <subcommand>". A human may use every
// mailbox (D12), so the host does no access check. userName is the human
// sender recorded on sent mail.
func mailCommand(ctx context.Context, client pb.ClocheServiceClient, args []string, in io.Reader, w io.Writer, userName string) error {
	valid := strings.Join(mailSubcommands, ", ")
	if len(args) == 0 {
		return fmt.Errorf("usage: cloche mail <%s> (see 'cloche help mail')", strings.Join(mailSubcommands, "|"))
	}
	rest := args[1:]
	switch args[0] {
	case "create":
		return mailCreate(ctx, client, rest, w)
	case "boxes":
		if len(rest) != 0 {
			return fmt.Errorf("usage: cloche mail boxes")
		}
		resp, err := client.ListMailboxes(ctx, &pb.ListMailboxesRequest{})
		if err != nil {
			return mailRPCError(err)
		}
		writeMailboxes(w, resp.Mailboxes)
		return nil
	case "list":
		pos, _, err := parseMailArgs("list", rest, nil, 1, "MAILBOX")
		if err != nil {
			return err
		}
		resp, err := client.ListMailMessages(ctx, &pb.ListMailMessagesRequest{Mailbox: pos[0]})
		if err != nil {
			return mailRPCError(err)
		}
		writeMessageList(w, resp.Messages)
		return nil
	case "show":
		var attName, out string
		pos, _, err := parseMailArgs("show", rest, func(fs *flag.FlagSet) {
			fs.StringVar(&attName, "attachment", "", "")
			fs.StringVar(&out, "out", "", "")
		}, 1, "ID [--attachment NAME --out PATH]")
		if err != nil {
			return err
		}
		if attName != "" || out != "" {
			if attName == "" || out == "" {
				return fmt.Errorf("usage: cloche mail show ID --attachment NAME --out PATH (both flags are needed to write an attachment out)")
			}
			return mailWriteAttachment(ctx, client, pos[0], attName, out, w)
		}
		m, err := client.GetMailMessage(ctx, &pb.GetMailMessageRequest{Id: pos[0]})
		if err != nil {
			return mailRPCError(err)
		}
		writeMessage(w, m)
		return nil
	case "check":
		pos, _, err := parseMailArgs("check", rest, nil, 1, "MAILBOX")
		if err != nil {
			return err
		}
		resp, err := client.ReadMailbox(ctx, &pb.ReadMailboxRequest{Mailbox: pos[0]})
		if err != nil {
			return mailRPCError(err)
		}
		writeCheck(w, resp.Messages)
		return nil
	case "send":
		return mailSend(ctx, client, rest, in, w, userName)
	case "reply":
		return mailReply(ctx, client, rest, in, w, userName)
	case "unread":
		pos, _, err := parseMailArgs("unread", rest, nil, 1, "ID")
		if err != nil {
			return err
		}
		if _, err := client.MarkMailUnread(ctx, &pb.MarkMailUnreadRequest{Id: pos[0]}); err != nil {
			return mailRPCError(err)
		}
		fmt.Fprintf(w, "marked %s unread\n", pos[0])
		return nil
	case "delete":
		pos, _, err := parseMailArgs("delete", rest, nil, 1, "ID")
		if err != nil {
			return err
		}
		if _, err := client.DeleteMailMessage(ctx, &pb.DeleteMailMessageRequest{Id: pos[0]}); err != nil {
			return mailRPCError(err)
		}
		fmt.Fprintf(w, "deleted %s\n", pos[0])
		return nil
	default:
		return fmt.Errorf("unknown mail subcommand: %s (valid: %s)", args[0], valid)
	}
}

// parseMailArgs parses flags and positionals in any order. define registers
// the subcommand's flags (nil for none); exactly nPos positionals are required.
func parseMailArgs(name string, args []string, define func(*flag.FlagSet), nPos int, posNames string) ([]string, *flag.FlagSet, error) {
	fs := flag.NewFlagSet("cloche mail "+name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if define != nil {
		define(fs)
	}
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, nil, fmt.Errorf("cloche mail %s: %v", name, err)
		}
		args = fs.Args()
		if len(args) == 0 {
			break
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
	if len(pos) != nPos {
		return nil, nil, fmt.Errorf("usage: cloche mail %s %s (see 'cloche help mail')", name, posNames)
	}
	return pos, fs, nil
}

type stringList []string

func (s *stringList) String() string     { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error { *s = append(*s, v); return nil }

func mailCreate(ctx context.Context, client pb.ClocheServiceClient, args []string, w io.Writer) error {
	var typ string
	var addrs stringList
	pos, _, err := parseMailArgs("create", args, func(fs *flag.FlagSet) {
		fs.StringVar(&typ, "type", string(domain.MailboxGeneral), "")
		fs.Var(&addrs, "address", "")
	}, 1, "NAME [--type general|qa] [--address ADDR]...")
	if err != nil {
		return err
	}
	if _, err := domain.ParseMailboxType(typ); err != nil {
		return err
	}
	if len(addrs) == 0 {
		addrs = stringList{"@" + pos[0]}
	}
	mb, err := client.CreateMailbox(ctx, &pb.CreateMailboxRequest{Name: pos[0], Type: typ, Addresses: addrs})
	if err != nil {
		return mailRPCError(err)
	}
	fmt.Fprintf(w, "created %s mailbox %s (%s)\n", mb.Type, mb.Name, strings.Join(mb.Addresses, ", "))
	return nil
}

// messageFlags are the flags send and reply share.
type messageFlags struct {
	subject, body string
	bodySet       bool
	expectsReply  bool
}

func (m *messageFlags) define(fs *flag.FlagSet) {
	fs.StringVar(&m.subject, "subject", "", "")
	fs.Func("body", "", func(v string) error { m.body, m.bodySet = v, true; return nil })
	fs.BoolVar(&m.expectsReply, "expects-reply", false, "")
}

// resolveBody returns the --body value, or all of stdin when --body is absent.
func (m *messageFlags) resolveBody(in io.Reader) (string, error) {
	if m.bodySet {
		return m.body, nil
	}
	b, err := io.ReadAll(in)
	if err != nil {
		return "", fmt.Errorf("reading body from stdin: %w", err)
	}
	return string(b), nil
}

func humanSender(userName string) (*pb.MailSender, error) {
	if userName == "" {
		return nil, fmt.Errorf("cannot determine the current user to record as sender")
	}
	return &pb.MailSender{Human: userName}, nil
}

func mailSend(ctx context.Context, client pb.ClocheServiceClient, args []string, in io.Reader, w io.Writer, userName string) error {
	var mf messageFlags
	var attach stringList
	pos, _, err := parseMailArgs("send", args, func(fs *flag.FlagSet) {
		mf.define(fs)
		fs.Var(&attach, "attach", "")
	}, 1, "ADDRESS --subject S [--body B] [--expects-reply] [--attach FILE]...")
	if err != nil {
		return err
	}
	// The daemon copies the files, so it needs paths that mean the same to it.
	var attachPaths []string
	for _, a := range attach {
		abs, err := filepath.Abs(a)
		if err != nil {
			return fmt.Errorf("attachment %s: %w", a, err)
		}
		attachPaths = append(attachPaths, abs)
	}
	sender, err := humanSender(userName)
	if err != nil {
		return err
	}
	body, err := mf.resolveBody(in)
	if err != nil {
		return err
	}
	m, err := client.SendMail(ctx, &pb.SendMailRequest{Address: pos[0], Sender: sender, Subject: mf.subject, Body: body, ExpectsReply: mf.expectsReply, AttachPaths: attachPaths})
	if err != nil {
		return mailRPCError(err)
	}
	fmt.Fprintf(w, "sent %s to %s\n", m.Id, pos[0])
	return nil
}

func mailReply(ctx context.Context, client pb.ClocheServiceClient, args []string, in io.Reader, w io.Writer, userName string) error {
	var mf messageFlags
	pos, _, err := parseMailArgs("reply", args, mf.define, 1, "ID [--subject S] [--body B] [--expects-reply]")
	if err != nil {
		return err
	}
	sender, err := humanSender(userName)
	if err != nil {
		return err
	}
	body, err := mf.resolveBody(in)
	if err != nil {
		return err
	}
	m, err := client.ReplyToMail(ctx, &pb.ReplyToMailRequest{ToId: pos[0], Sender: sender, Subject: mf.subject, Body: body, ExpectsReply: mf.expectsReply})
	if err != nil {
		return mailRPCError(err)
	}
	fmt.Fprintf(w, "sent %s as a reply to %s\n", m.Id, pos[0])
	return nil
}

// mailRPCError turns a gRPC status into its plain message.
func mailRPCError(err error) error {
	if s, ok := status.FromError(err); ok {
		return fmt.Errorf("%s", s.Message())
	}
	return err
}

func formatMailSender(s *pb.MailSender) string {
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
	parts = append(parts, s.Run, s.Step)
	return strings.Join(parts, "/")
}

func writeMailboxes(w io.Writer, boxes []*pb.MailboxInfo) {
	if len(boxes) == 0 {
		fmt.Fprintln(w, "no mailboxes")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tTYPE\tADDRESSES")
	for _, b := range boxes {
		fmt.Fprintf(tw, "%s\t%s\t%s\n", b.Name, b.Type, strings.Join(b.Addresses, ", "))
	}
	tw.Flush()
}

func writeMessageList(w io.Writer, msgs []*pb.MailMessageInfo) {
	if len(msgs) == 0 {
		fmt.Fprintln(w, "no messages")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATE\tFROM\tSUBJECT")
	for _, m := range msgs {
		state := "unread"
		if m.ReadAt != "" {
			state = "read"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", m.Id, state, formatMailSender(m.Sender), m.Subject)
	}
	tw.Flush()
}

func writeMessage(w io.Writer, m *pb.MailMessageInfo) {
	fmt.Fprintf(w, "ID:      %s\n", m.Id)
	fmt.Fprintf(w, "From:    %s\n", formatMailSender(m.Sender))
	fmt.Fprintf(w, "To:      %s\n", m.Address)
	fmt.Fprintf(w, "Subject: %s\n", m.Subject)
	fmt.Fprintf(w, "Sent:    %s\n", m.SentAt)
	fmt.Fprintf(w, "Thread:  %s\n", m.Thread)
	if m.ExpectsReply {
		fmt.Fprintln(w, "Expects: a reply")
	}
	if m.ReplyId != "" {
		fmt.Fprintf(w, "Reply:   %s\n", m.ReplyId)
	}
	fmt.Fprintf(w, "\n%s\n", strings.TrimRight(m.Body, "\n"))
	if len(m.Attachments) > 0 {
		fmt.Fprintln(w, "\nAttachments:")
		for _, a := range m.Attachments {
			fmt.Fprintf(w, "  %s (%d bytes)\n", a.Name, a.Size)
		}
		fmt.Fprintf(w, "Write one out with: cloche mail show %s --attachment NAME --out PATH\n", m.Id)
	}
}

// mailWriteAttachment streams an attachment from the daemon into a new file at
// out. It never replaces an existing path, so a link planted there is not
// followed.
func mailWriteAttachment(ctx context.Context, client pb.ClocheServiceClient, id, name, out string, w io.Writer) error {
	stream, err := client.GetMailAttachment(ctx, &pb.GetMailAttachmentRequest{Id: id, Name: name})
	if err != nil {
		return mailRPCError(err)
	}
	// Receive the first chunk before creating the file, so an unknown name
	// leaves nothing behind.
	chunk, err := stream.Recv()
	if err != nil && err != io.EOF {
		return mailRPCError(err)
	}
	f, ferr := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if ferr != nil {
		return fmt.Errorf("cannot write %s (it must not exist yet): %w", out, ferr)
	}
	var total int64
	fail := func(err error) error {
		f.Close()
		os.Remove(out)
		return err
	}
	for err == nil {
		n, werr := f.Write(chunk.Data)
		total += int64(n)
		if werr != nil {
			return fail(werr)
		}
		chunk, err = stream.Recv()
	}
	if err != io.EOF {
		return fail(mailRPCError(err))
	}
	if err := f.Close(); err != nil {
		return err
	}
	fmt.Fprintf(w, "wrote %s (%d bytes) to %s\n", name, total, out)
	return nil
}

func writeCheck(w io.Writer, msgs []*pb.MailMessageInfo) {
	if len(msgs) == 0 {
		fmt.Fprintln(w, "no new mail")
		return
	}
	for i, m := range msgs {
		if i > 0 {
			fmt.Fprintln(w, "\n----------------------------------------")
		}
		writeMessage(w, m)
	}
}
