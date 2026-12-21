package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"golang.org/x/term"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/mailid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// mailSubcommands lists the subcommands of "cloche mail", in help order.
var mailSubcommands = []string{"create", "boxes", "list", "show", "send", "answer", "check", "search", "reply", "unread", "delete", "delete-mailbox"}

// cmdMail runs "cloche mail" against the daemon as the current OS user. Inside
// a workflow step (CLOCHE_RUN_ID set) it carries the run identity, and the
// daemon applies the workflow's mail block exactly as for clo mail.
func cmdMail(ctx context.Context, client pb.ClocheServiceClient, args []string) {
	user := currentUserName()
	runID := os.Getenv("CLOCHE_RUN_ID")
	if runID != "" {
		// The daemon replaces the sender with the run's identity; the name
		// here only has to be non-empty.
		user = "step"
	}
	// A step proves its run with CLOCHE_RUN_SECRET; a human on the host proves
	// it with the mail key file, which a step never reads.
	ctx = mailid.Identify(ctx, runID, os.Getenv("CLOCHE_STEP"), os.Getenv(mailid.SecretEnv), func() string {
		k, err := mailid.LoadKey(config.MailKeyPath())
		if err != nil {
			return ""
		}
		return k.HumanProof()
	})
	if err := mailCommand(ctx, client, args, os.Stdin, os.Stdout, user); err != nil {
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
		var task string
		pos, _, err := parseMailArgs("list", rest, func(fs *flag.FlagSet) {
			fs.StringVar(&task, "task", "", "")
		}, 1, "MAILBOX [--task ID]")
		if err != nil {
			return err
		}
		resp, err := client.ListMailMessages(ctx, &pb.ListMailMessagesRequest{Mailbox: pos[0], Task: task})
		if err != nil {
			return mailRPCError(err)
		}
		writeMessageList(w, resp.Messages)
		return nil
	case "show":
		var attName, out string
		var asJSON bool
		pos, _, err := parseMailArgs("show", rest, func(fs *flag.FlagSet) {
			fs.StringVar(&attName, "attachment", "", "")
			fs.StringVar(&out, "out", "", "")
			fs.BoolVar(&asJSON, "json", false, "")
		}, 1, "ID [--json] [--attachment NAME --out PATH]")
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
		if asJSON {
			return writeMessageJSON(w, m)
		}
		writeMessage(w, m)
		return nil
	case "check":
		// A step may name no mailbox: the daemon then reads the step's own task
		// address. A person must name one (the daemon refuses an empty name).
		// --peek prints the unread messages and leaves them unread.
		var peek, asJSON bool
		var task string
		pos, _, err := parseMailArgsRange("check", rest, func(fs *flag.FlagSet) {
			fs.BoolVar(&peek, "peek", false, "")
			fs.StringVar(&task, "task", "", "")
			fs.BoolVar(&asJSON, "json", false, "")
		}, 0, 1, "[MAILBOX] [--peek] [--task ID] [--json]")
		if err != nil {
			return err
		}
		box := ""
		if len(pos) > 0 {
			box = pos[0]
		}
		resp, err := client.ReadMailbox(ctx, &pb.ReadMailboxRequest{Mailbox: box, Peek: peek, Task: task})
		if err != nil {
			return mailRPCError(err)
		}
		if asJSON {
			return writeMessagesJSON(w, resp.Messages)
		}
		writeCheck(w, resp.Messages)
		return nil
	case "search":
		return mailSearch(ctx, client, rest, w)
	case "send":
		return mailSend(ctx, client, rest, in, w, userName)
	case "answer":
		return mailAnswer(ctx, client, rest, w)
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
	case "delete-mailbox":
		var withMessages bool
		pos, _, err := parseMailArgs("delete-mailbox", rest, func(fs *flag.FlagSet) {
			fs.BoolVar(&withMessages, "with-messages", false, "")
		}, 1, "NAME")
		if err != nil {
			return err
		}
		resp, err := client.DeleteMailbox(ctx, &pb.DeleteMailboxRequest{Name: pos[0], Force: withMessages})
		if err != nil {
			if s, ok := status.FromError(err); ok && s.Code() == codes.FailedPrecondition {
				return fmt.Errorf("%s; add --with-messages to delete the mailbox together with its messages, replies, answers and attachments", s.Message())
			}
			return mailRPCError(err)
		}
		if n := resp.GetMessagesDeleted(); n > 0 {
			fmt.Fprintf(w, "deleted mailbox %s and its %d message(s)\n", pos[0], n)
		} else {
			fmt.Fprintf(w, "deleted mailbox %s\n", pos[0])
		}
		return nil
	default:
		return fmt.Errorf("unknown mail subcommand: %s (valid: %s)", args[0], valid)
	}
}

// parseMailArgs parses flags and positionals in any order. define registers
// the subcommand's flags (nil for none); exactly nPos positionals are required.
func parseMailArgs(name string, args []string, define func(*flag.FlagSet), nPos int, posNames string) ([]string, *flag.FlagSet, error) {
	return parseMailArgsRange(name, args, define, nPos, nPos, posNames)
}

// parseMailArgsRange is parseMailArgs for a command whose positional
// arguments number anywhere from minPos to maxPos.
func parseMailArgsRange(name string, args []string, define func(*flag.FlagSet), minPos, maxPos int, posNames string) ([]string, *flag.FlagSet, error) {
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
	if len(pos) < minPos || len(pos) > maxPos {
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

// stdinIsTerminal reports whether in is an interactive terminal. A variable so
// tests can stand in for a tty.
var stdinIsTerminal = func(in io.Reader) bool {
	f, ok := in.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// resolveBody returns the --body value, or all of stdin when --body is absent.
// Reading a terminal would hang with no prompt, so that is an error; so is an
// empty stdin (</dev/null, closed stdin). An explicit --body "" is allowed.
func (m *messageFlags) resolveBody(in io.Reader) (string, error) {
	if m.bodySet {
		return m.body, nil
	}
	if stdinIsTerminal(in) {
		return "", fmt.Errorf("no message body: pass --body or pipe the body on stdin")
	}
	b, err := io.ReadAll(in)
	if err != nil {
		return "", fmt.Errorf("reading body from stdin: %w", err)
	}
	if len(b) == 0 {
		return "", fmt.Errorf("no message body: pass --body or pipe the body on stdin")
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
	var questionsFile string
	var attach stringList
	pos, _, err := parseMailArgs("send", args, func(fs *flag.FlagSet) {
		mf.define(fs)
		fs.StringVar(&questionsFile, "questions", "", "")
		fs.Var(&attach, "attach", "")
	}, 1, "ADDRESS --subject S [--body B] [--expects-reply] [--questions FILE] [--attach FILE]...")
	if err != nil {
		return err
	}
	if mf.subject == "" {
		return fmt.Errorf("cloche mail send: --subject is required")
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
	var batch *pb.MailQuestionBatch
	body := mf.body
	if questionsFile != "" {
		data, err := os.ReadFile(questionsFile)
		if err != nil {
			return fmt.Errorf("reading questions file: %w", err)
		}
		b, err := domain.ParseQuestionBatch(data)
		if err != nil {
			return err
		}
		batch = questionBatchToProto(b)
	} else if body, err = mf.resolveBody(in); err != nil {
		return err
	}
	m, err := client.SendMail(ctx, &pb.SendMailRequest{Address: pos[0], Sender: sender, Subject: mf.subject, Body: body, ExpectsReply: mf.expectsReply, Questions: batch, AttachPaths: attachPaths})
	if err != nil {
		return mailRPCError(err)
	}
	fmt.Fprintf(w, "sent %s to %s\n", m.Id, pos[0])
	return nil
}

func questionBatchToProto(b domain.QuestionBatch) *pb.MailQuestionBatch {
	out := &pb.MailQuestionBatch{Title: b.Title, Context: b.Context, Docs: b.Docs}
	for _, q := range b.Questions {
		pq := &pb.MailQuestion{Prompt: q.Prompt, Detail: q.Detail, Docs: q.Docs, Attach: q.Attach}
		for _, o := range q.Options {
			pq.Options = append(pq.Options, &pb.MailQuestionOption{Label: o.Label, Description: o.Description, Recommended: o.Recommended})
		}
		out.Questions = append(out.Questions, pq)
	}
	return out
}

// mailAnswer records the answers in an answers file against a question
// message. It never reads the mailbox, so read state is untouched.
func mailAnswer(ctx context.Context, client pb.ClocheServiceClient, args []string, w io.Writer) error {
	var file string
	pos, _, err := parseMailArgs("answer", args, func(fs *flag.FlagSet) {
		fs.StringVar(&file, "answers", "", "")
	}, 1, "ID --answers FILE")
	if err != nil {
		return err
	}
	if file == "" {
		return fmt.Errorf("usage: cloche mail answer ID --answers FILE (see 'cloche help mail')")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return fmt.Errorf("reading answers file: %w", err)
	}
	answers, err := domain.ParseAnswers(data)
	if err != nil {
		return err
	}
	req := &pb.AnswerMailRequest{Id: pos[0]}
	for _, a := range answers {
		req.Answers = append(req.Answers, &pb.MailAnswer{Id: a.ID, Prompt: a.Prompt, Selected: a.Selected,
			Other: a.Other, Text: a.Text, Author: a.Author})
	}
	if _, err := client.AnswerMail(ctx, req); err != nil {
		return mailRPCError(err)
	}
	fmt.Fprintf(w, "recorded %d answers on %s\n", len(req.Answers), pos[0])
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
	if s.Alias != "" {
		return s.Alias // a task, as people know it; never its address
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
		if m.AnsweredAt != "" {
			state += ", answered"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", m.Id, state, formatMailSender(m.Sender), m.Subject)
	}
	tw.Flush()
}

// writeMessageJSON prints the parts of a message a script reads back: its id
// and its answers, with every value exact (the text form is for people, and
// cannot tell a multi-line answer from the lines around it).
func writeMessageJSON(w io.Writer, m *pb.MailMessageInfo) error {
	data, err := json.Marshal(messageDoc(m))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s\n", data)
	return err
}

// writeMessagesJSON prints a JSON list with one entry per message, each in
// the shape of `show --json`; `check --json` uses it.
func writeMessagesJSON(w io.Writer, ms []*pb.MailMessageInfo) error {
	docs := make([]mailJSONDoc, 0, len(ms))
	for _, m := range ms {
		docs = append(docs, messageDoc(m))
	}
	data, err := json.Marshal(docs)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s\n", data)
	return err
}

type mailJSONAnswer struct {
	ID       string   `json:"id"`
	Prompt   string   `json:"prompt"`
	Selected []string `json:"selected"`
	Other    string   `json:"other"`
	Text     string   `json:"text"`
	Author   string   `json:"author"`
}

// address and sender_address are the task addresses (UUIDs): the only place
// they are printed.
type mailJSONDoc struct {
	ID            string           `json:"id"`
	Address       string           `json:"address,omitempty"`
	SenderAddress string           `json:"sender_address,omitempty"`
	Answers       []mailJSONAnswer `json:"answers"`
}

func messageDoc(m *pb.MailMessageInfo) mailJSONDoc {
	doc := mailJSONDoc{ID: m.Id, Address: m.Address, Answers: []mailJSONAnswer{}}
	if m.Sender != nil {
		doc.SenderAddress = m.Sender.Address
	}
	for _, a := range m.Answers {
		sel := a.Selected
		if sel == nil {
			sel = []string{}
		}
		doc.Answers = append(doc.Answers, mailJSONAnswer{a.Id, a.Prompt, sel, a.Other, a.Text, a.Author})
	}
	return doc
}

func writeMessage(w io.Writer, m *pb.MailMessageInfo) {
	fmt.Fprintf(w, "ID:      %s\n", m.Id)
	fmt.Fprintf(w, "From:    %s\n", formatMailSender(m.Sender))
	to := m.Address
	if m.AddressAlias != "" {
		to = m.AddressAlias
	}
	fmt.Fprintf(w, "To:      %s\n", to)
	fmt.Fprintf(w, "Subject: %s\n", m.Subject)
	fmt.Fprintf(w, "Sent:    %s\n", m.SentAt)
	fmt.Fprintf(w, "Thread:  %s\n", m.Thread)
	if m.ExpectsReply && m.AnsweredAt == "" {
		fmt.Fprintln(w, "Expects: a reply")
	}
	if m.ReplyId != "" {
		fmt.Fprintf(w, "Reply:   %s\n", m.ReplyId)
	}
	if m.AnsweredAt != "" {
		fmt.Fprintf(w, "Answered: %s\n", m.AnsweredAt)
	}
	if strings.TrimSpace(m.Body) != "" || m.Questions == nil {
		fmt.Fprintf(w, "\n%s\n", strings.TrimRight(m.Body, "\n"))
	}
	if m.Questions != nil {
		writeQuestions(w, m.Questions)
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
			if a.Author != "" {
				fmt.Fprintf(w, "    by: %s\n", a.Author)
			}
		}
	}
	if len(m.Attachments) > 0 {
		fmt.Fprintln(w, "\nAttachments:")
		for _, a := range m.Attachments {
			fmt.Fprintf(w, "  %s (%d bytes)\n", a.Name, a.Size)
		}
		fmt.Fprintf(w, "Write one out with: cloche mail show %s --attachment NAME --out PATH\n", m.Id)
	}
}

func writeQuestions(w io.Writer, b *pb.MailQuestionBatch) {
	fmt.Fprintf(w, "\nQuestions: %s\n", b.Title)
	if b.Context != "" {
		fmt.Fprintf(w, "\n%s\n", strings.TrimRight(b.Context, "\n"))
	}
	for _, d := range b.Docs {
		fmt.Fprintf(w, "  doc: %s\n", d)
	}
	for _, q := range b.Questions {
		fmt.Fprintf(w, "\n  %s  %s\n", q.Id, q.Prompt)
		if q.Detail != "" {
			fmt.Fprintf(w, "    %s\n", strings.ReplaceAll(strings.TrimRight(q.Detail, "\n"), "\n", "\n    "))
		}
		for _, o := range q.Options {
			rec := ""
			if o.Recommended {
				rec = " (recommended)"
			}
			fmt.Fprintf(w, "    - %s%s", o.Label, rec)
			if o.Description != "" {
				fmt.Fprintf(w, ": %s", o.Description)
			}
			fmt.Fprintln(w)
		}
		for _, d := range q.Docs {
			fmt.Fprintf(w, "    doc: %s\n", d)
		}
		if q.Attach != "" {
			fmt.Fprintf(w, "    attach: %s\n", q.Attach)
		}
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

// mailSearch runs "cloche mail search WORDS... [--mailbox M]": earlier mail
// with its replies and answers; read state is untouched.
func mailSearch(ctx context.Context, client pb.ClocheServiceClient, args []string, w io.Writer) error {
	fs := flag.NewFlagSet("cloche mail search", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	box := fs.String("mailbox", "", "")
	var words []string
	for {
		if err := fs.Parse(args); err != nil {
			return fmt.Errorf("cloche mail search: %v", err)
		}
		args = fs.Args()
		if len(args) == 0 {
			break
		}
		words, args = append(words, args[0]), args[1:]
	}
	if len(words) == 0 {
		return fmt.Errorf("usage: cloche mail search WORDS... [--mailbox MAILBOX] (see 'cloche help mail')")
	}
	resp, err := client.SearchMail(ctx, &pb.SearchMailRequest{Query: strings.Join(words, " "), Mailbox: *box})
	if err != nil {
		return mailRPCError(err)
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
		writeMessage(w, h.Message)
		for _, r := range h.Replies {
			fmt.Fprintln(w, "\n  >> reply")
			writeMessage(w, r)
		}
	}
	return nil
}
