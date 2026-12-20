package grpc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/mailfiles"
	"github.com/swordsmanluke/cloche/internal/attention"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dsl"
	"github.com/swordsmanluke/cloche/internal/mailid"
	"github.com/swordsmanluke/cloche/internal/ports"
	"github.com/swordsmanluke/cloche/internal/runcontext"
	"github.com/swordsmanluke/cloche/internal/safefile"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// SetMailStore attaches the daemon's mail store. Without one the mail RPCs
// answer FailedPrecondition.
func (s *ClocheServer) SetMailStore(ms ports.MailStore) { s.mail = ms }

// SetMailAccessSources replaces how the server finds a workflow's mail block
// and a project's mailbox name. Tests substitute fakes.
func (s *ClocheServer) SetMailAccessSources(workflowMail func(projectDir, workflow string) (domain.MailConfig, error), projectMailbox func(projectDir string) string) {
	s.mailWorkflow = workflowMail
	s.mailProjectBox = projectMailbox
}

// workflowMailConfig reads the mail block of a project's workflow from its
// .cloche files (a user override replaces the project's copy).
func workflowMailConfig(projectDir, workflow string) (domain.MailConfig, error) {
	path, _ := config.WorkflowPath(projectDir, config.UserDir(projectDir), workflow)
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return domain.MailConfig{}, fmt.Errorf("%s: %w", path, err)
		}
		// A workflow in another file, or a built-in one, declares no mail block
		// the daemon can find; scan the project's files for it.
		return scanWorkflowMail(projectDir, workflow)
	}
	wfs, err := dsl.ParseAll(string(data), dsl.WithSourceFile(path))
	if err != nil {
		return domain.MailConfig{}, fmt.Errorf("%s: %w", path, err)
	}
	if wf, ok := wfs[workflow]; ok {
		return wf.Mail, nil
	}
	return scanWorkflowMail(projectDir, workflow)
}

// scanWorkflowMail searches the project's .cloche files for the workflow. A
// file that cannot be read or parsed is not skipped silently: if no other file
// declares the workflow, the first such error is returned, so a send is not
// refused as "not listed" when the block was simply unreadable.
func scanWorkflowMail(projectDir, workflow string) (domain.MailConfig, error) {
	files, _ := filepath.Glob(filepath.Join(projectDir, ".cloche", "*.cloche"))
	var firstErr error
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", f, err)
			}
			continue
		}
		wfs, err := dsl.ParseAll(string(data), dsl.WithSourceFile(f))
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", f, err)
			}
			continue
		}
		if wf, ok := wfs[workflow]; ok {
			return wf.Mail, nil
		}
	}
	return domain.MailConfig{}, firstErr
}

// mailCaller is a step's identity and mail permissions.
type mailCaller struct {
	// human is a positively identified human: every mailbox, any sender name.
	// Only callerFromContext sets it, after checking the human proof.
	human          bool
	sender         domain.Sender
	workflow       string
	cfg            domain.MailConfig
	projectMailbox string
	// runDir is the run's own directory on the host: the only place the
	// caller's attachments may come from.
	runDir string
}

// SetMailKey installs the key that run secrets and the human proof are checked
// against. Without one every mail request is refused.
func (s *ClocheServer) SetMailKey(k mailid.Key) { s.mailKey = k }

// callerFromContext identifies the caller of a mail RPC. A human presents the
// human proof (read from a file containers do not get); a step presents its
// run id with that run's secret. Anything else is refused: the result is never
// nil without an error, and a run id alone is never enough.
func (s *ClocheServer) callerFromContext(ctx context.Context) (*mailCaller, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	first := func(k string) string {
		if v := md.Get(k); len(v) > 0 {
			return v[0]
		}
		return ""
	}
	runID := first(mailid.RunKey)
	if runID == "" {
		if s.mailKey.VerifyHuman(first(mailid.HumanKey)) {
			return &mailCaller{human: true}, nil
		}
		return nil, status.Error(codes.Unauthenticated, "mail: caller not identified; run cloche as the daemon's user, or send from a workflow step")
	}
	if !s.mailKey.VerifyRun(runID, first(mailid.SecretKey)) {
		return nil, status.Error(codes.Unauthenticated, "mail: run credential missing or wrong for this run")
	}
	run, err := s.store.GetRun(ctx, runID)
	if err != nil || run == nil {
		return nil, status.Errorf(codes.NotFound, "mail: no run %q", runID)
	}
	step := ""
	if hint := md.Get(mailid.StepKey); len(hint) > 0 && hint[0] != "" {
		for _, a := range run.ActiveSteps {
			if a == hint[0] {
				step = a
			}
		}
		if step == "" {
			return nil, status.Errorf(codes.FailedPrecondition, "mail: step %q is not active in run %s", hint[0], run.ID)
		}
	} else if len(run.ActiveSteps) == 1 {
		step = run.ActiveSteps[0]
	} else {
		return nil, status.Errorf(codes.FailedPrecondition, "mail: run %s has %d active steps; set CLOCHE_STEP to say which one is sending", run.ID, len(run.ActiveSteps))
	}
	wfMail, projectBox := s.mailWorkflow, s.mailProjectBox
	if wfMail == nil {
		wfMail = workflowMailConfig
	}
	if projectBox == nil {
		projectBox = config.ProjectMailbox
	}
	cfg, err := wfMail(run.ProjectDir, run.WorkflowName)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "mail: reading the mail block of workflow %q: %v", run.WorkflowName, err)
	}
	return &mailCaller{
		sender:         domain.Sender{Project: filepath.Base(run.ProjectDir), Task: run.TaskID, Run: run.ID, Step: step},
		workflow:       run.WorkflowName,
		cfg:            cfg,
		projectMailbox: projectBox(run.ProjectDir),
		runDir:         mountedRunDir(run.ProjectDir, run.ID),
	}, nil
}

// mountedRunDir is the host directory the docker adapter bind-mounts at
// /workspace/.cloche/runs/<runID> (docker/runtime.go): keyed by run ID, not
// task ID. Attachments resolve against it.
func mountedRunDir(projectDir, runID string) string {
	return runcontext.RunDir(projectDir, runID)
}

// authorize refuses what the caller's workflow does not allow. A human is
// refused nothing.
func (c *mailCaller) authorize(action domain.MailAction, target string) error {
	if c == nil {
		return status.Error(codes.Unauthenticated, "mail: caller not identified")
	}
	if c.human {
		return nil
	}
	if err := domain.MailAccess(c.workflow, c.cfg, c.projectMailbox, action, target); err != nil {
		return status.Error(codes.PermissionDenied, err.Error())
	}
	return nil
}

// humanOnly refuses a step: steps may only send and check mail.
func (s *ClocheServer) humanOnly(ctx context.Context, what string) error {
	c, err := s.callerFromContext(ctx)
	if err != nil {
		return err
	}
	if !c.human {
		return status.Error(codes.PermissionDenied, fmt.Sprintf("workflow %q: a step may only send and check mail (not %s); see the workflow's mail block", c.workflow, what))
	}
	return nil
}

// SetMailAttachmentDir sets the daemon's own directory for mail attachments.
// SendMail copies each attached file here, so it outlives the run. Without it
// a message with attachments is refused with FailedPrecondition.
func (s *ClocheServer) SetMailAttachmentDir(dir string) { s.mailAttachDir = dir }

func (s *ClocheServer) mailStore() (ports.MailStore, error) {
	if s.mail == nil {
		return nil, status.Error(codes.FailedPrecondition, "mail store not configured")
	}
	return s.mail, nil
}

// mailErr maps a mail store error to a gRPC status.
func mailErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ports.ErrMailNotFound):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, ports.ErrMailInvalid):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, ports.ErrMailExists), errors.Is(err, ports.ErrMailAlreadyReplied):
		return status.Error(codes.AlreadyExists, err.Error())
	}
	return status.Error(codes.Internal, err.Error())
}

func mailboxInfo(mb domain.Mailbox) *pb.MailboxInfo {
	return &pb.MailboxInfo{Name: mb.Name, Type: string(mb.Type), Addresses: mb.Addresses}
}

func mailSender(s *pb.MailSender) domain.Sender {
	if s == nil {
		return domain.Sender{}
	}
	return domain.Sender{Human: s.Human, Project: s.Project, Task: s.Task, Run: s.Run, Step: s.Step}
}

func mailMessageInfo(m domain.MailMessage) *pb.MailMessageInfo {
	info := &pb.MailMessageInfo{
		Id: m.ID, Thread: m.Thread, Address: m.Address,
		Sender: &pb.MailSender{Human: m.Sender.Human, Project: m.Sender.Project, Task: m.Sender.Task,
			Run: m.Sender.Run, Step: m.Sender.Step},
		Subject: m.Subject, Body: m.Body, ExpectsReply: m.ExpectsReply,
		SentAt: m.SentAt.Format(time.RFC3339Nano), ReplyId: m.ReplyID,
	}
	for _, a := range m.Attachments {
		info.Attachments = append(info.Attachments, &pb.MailAttachment{Name: a.Name, Size: a.Size})
	}
	if m.Read() {
		info.ReadAt = m.ReadAt.Format(time.RFC3339Nano)
	}
	if m.Questions != nil {
		info.Questions = batchToProto(*m.Questions)
	}
	for _, a := range m.Answers {
		info.Answers = append(info.Answers, answerToProto(a))
	}
	if m.Answered() {
		info.AnsweredAt = m.AnsweredAt.Format(time.RFC3339Nano)
	}
	return info
}

func batchToProto(b domain.QuestionBatch) *pb.MailQuestionBatch {
	out := &pb.MailQuestionBatch{Title: b.Title, Context: b.Context, Docs: b.Docs}
	for _, q := range b.Questions {
		pq := &pb.MailQuestion{Id: q.ID, Prompt: q.Prompt, Detail: q.Detail, Docs: q.Docs, Attach: q.Attach}
		for _, o := range q.Options {
			pq.Options = append(pq.Options, &pb.MailQuestionOption{Label: o.Label, Description: o.Description, Recommended: o.Recommended})
		}
		out.Questions = append(out.Questions, pq)
	}
	return out
}

func batchFromProto(b *pb.MailQuestionBatch) *domain.QuestionBatch {
	if b == nil {
		return nil
	}
	out := &domain.QuestionBatch{Title: b.GetTitle(), Context: b.GetContext(), Docs: b.GetDocs()}
	for _, q := range b.GetQuestions() {
		dq := domain.Question{ID: q.GetId(), Prompt: q.GetPrompt(), Detail: q.GetDetail(), Docs: q.GetDocs(), Attach: q.GetAttach()}
		for _, o := range q.GetOptions() {
			dq.Options = append(dq.Options, domain.QuestionOption{Label: o.GetLabel(), Description: o.GetDescription(), Recommended: o.GetRecommended()})
		}
		out.Questions = append(out.Questions, dq)
	}
	return out
}

func answerToProto(a domain.Answer) *pb.MailAnswer {
	return &pb.MailAnswer{Id: a.ID, Prompt: a.Prompt, Selected: a.Selected, Other: a.Other, Text: a.Text, Author: a.Author}
}

func (s *ClocheServer) AnswerMail(ctx context.Context, req *pb.AnswerMailRequest) (*pb.MailMessageInfo, error) {
	ms, err := s.mailStore()
	if err != nil {
		return nil, err
	}
	var answers []domain.Answer
	for _, a := range req.GetAnswers() {
		answers = append(answers, domain.Answer{ID: a.GetId(), Prompt: a.GetPrompt(), Selected: a.GetSelected(),
			Other: a.GetOther(), Text: a.GetText(), Author: a.GetAuthor()})
	}
	m, err := ms.AnswerMessage(ctx, req.GetId(), answers)
	if err != nil {
		return nil, mailErr(err)
	}
	return mailMessageInfo(m), nil
}

func (s *ClocheServer) CreateMailbox(ctx context.Context, req *pb.CreateMailboxRequest) (*pb.MailboxInfo, error) {
	if err := s.humanOnly(ctx, "creating mailboxes"); err != nil {
		return nil, err
	}
	ms, err := s.mailStore()
	if err != nil {
		return nil, err
	}
	typ, err := domain.ParseMailboxType(req.GetType())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	mb := domain.Mailbox{Name: req.GetName(), Type: typ, Addresses: req.GetAddresses()}
	if err := mb.Validate(); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if err := ms.CreateMailbox(ctx, mb); err != nil {
		return nil, mailErr(err)
	}
	got, err := ms.GetMailbox(ctx, mb.Name)
	if err != nil {
		return nil, mailErr(err)
	}
	return mailboxInfo(got), nil
}

func (s *ClocheServer) ResolveMailAddress(ctx context.Context, req *pb.ResolveMailAddressRequest) (*pb.MailboxInfo, error) {
	if err := s.humanOnly(ctx, "resolving addresses"); err != nil {
		return nil, err
	}
	ms, err := s.mailStore()
	if err != nil {
		return nil, err
	}
	mb, err := ms.ResolveAddress(ctx, req.GetAddress())
	if err != nil {
		return nil, mailErr(err)
	}
	return mailboxInfo(mb), nil
}

func (s *ClocheServer) SendMail(ctx context.Context, req *pb.SendMailRequest) (*pb.MailMessageInfo, error) {
	ms, err := s.mailStore()
	if err != nil {
		return nil, err
	}
	caller, err := s.callerFromContext(ctx)
	if err != nil {
		return nil, err
	}
	sender := mailSender(req.GetSender())
	if !caller.human {
		if err := caller.authorize(domain.MailSend, req.GetAddress()); err != nil {
			return nil, err
		}
		sender = caller.sender
	}
	if err := sender.Validate(); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	// Unsafe attachments refuse the whole message before anything is stored.
	var atts []domain.MailAttachment
	if paths := req.GetAttachPaths(); len(paths) > 0 {
		if s.mailAttachDir == "" {
			return nil, status.Error(codes.FailedPrecondition, "mail attachment store not configured")
		}
		if !caller.human {
			// A container may name only files in its own run directory; the
			// daemon would otherwise read any host file for it.
			if paths, err = resolveRunAttachments(caller.runDir, paths); err != nil {
				return nil, status.Error(codes.InvalidArgument, err.Error())
			}
		}
		if atts, err = mailfiles.Copy(paths, s.mailAttachDir, mailfiles.Hooks{}); err != nil {
			if errors.Is(err, safefile.ErrUnsafe) || errors.Is(err, os.ErrNotExist) {
				return nil, status.Error(codes.InvalidArgument, "attachment refused: "+err.Error())
			}
			return nil, status.Error(codes.Internal, "attachment: "+err.Error())
		}
	}
	m, err := ms.SendMessage(ctx, req.GetAddress(), sender, req.GetSubject(), req.GetBody(), req.GetExpectsReply(), batchFromProto(req.GetQuestions()), atts...)
	if err != nil {
		mailfiles.Remove(s.mailAttachDir, atts)
		return nil, mailErr(err)
	}
	return mailMessageInfo(m), nil
}

func (s *ClocheServer) ReadMailbox(ctx context.Context, req *pb.ReadMailboxRequest) (*pb.ReadMailboxResponse, error) {
	ms, err := s.mailStore()
	if err != nil {
		return nil, err
	}
	caller, err := s.callerFromContext(ctx)
	if err != nil {
		return nil, err
	}
	mailbox := req.GetMailbox()
	if !caller.human && mailbox == "" {
		mailbox = caller.projectMailbox
	}
	if err := caller.authorize(domain.MailRead, mailbox); err != nil {
		return nil, err
	}
	msgs, err := ms.ReadMailbox(ctx, mailbox)
	if err != nil {
		return nil, mailErr(err)
	}
	resp := &pb.ReadMailboxResponse{}
	for _, m := range msgs {
		resp.Messages = append(resp.Messages, mailMessageInfo(m))
	}
	return resp, nil
}

func (s *ClocheServer) GetMailMessage(ctx context.Context, req *pb.GetMailMessageRequest) (*pb.MailMessageInfo, error) {
	if err := s.humanOnly(ctx, "reading a message by id"); err != nil {
		return nil, err
	}
	ms, err := s.mailStore()
	if err != nil {
		return nil, err
	}
	m, err := ms.GetMessage(ctx, req.GetId())
	if err != nil {
		return nil, mailErr(err)
	}
	return mailMessageInfo(m), nil
}

func (s *ClocheServer) MarkMailUnread(ctx context.Context, req *pb.MarkMailUnreadRequest) (*pb.MarkMailUnreadResponse, error) {
	if err := s.humanOnly(ctx, "marking unread"); err != nil {
		return nil, err
	}
	ms, err := s.mailStore()
	if err != nil {
		return nil, err
	}
	if err := ms.MarkUnread(ctx, req.GetId()); err != nil {
		return nil, mailErr(err)
	}
	return &pb.MarkMailUnreadResponse{}, nil
}

func (s *ClocheServer) ReplyToMail(ctx context.Context, req *pb.ReplyToMailRequest) (*pb.MailMessageInfo, error) {
	if err := s.humanOnly(ctx, "replying"); err != nil {
		return nil, err
	}
	ms, err := s.mailStore()
	if err != nil {
		return nil, err
	}
	sender := mailSender(req.GetSender())
	if err := sender.Validate(); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	m, err := ms.ReplyToMessage(ctx, req.GetToId(), sender, req.GetSubject(), req.GetBody(), req.GetExpectsReply())
	if err != nil {
		return nil, mailErr(err)
	}
	return mailMessageInfo(m), nil
}

func (s *ClocheServer) DeleteMailMessage(ctx context.Context, req *pb.DeleteMailMessageRequest) (*pb.DeleteMailMessageResponse, error) {
	if err := s.humanOnly(ctx, "deleting"); err != nil {
		return nil, err
	}
	ms, err := s.mailStore()
	if err != nil {
		return nil, err
	}
	m, err := ms.GetMessage(ctx, req.GetId())
	if err != nil {
		return nil, mailErr(err)
	}
	if err := ms.DeleteMessage(ctx, req.GetId()); err != nil {
		return nil, mailErr(err)
	}
	if s.mailAttachDir != "" {
		mailfiles.Remove(s.mailAttachDir, m.Attachments)
	}
	return &pb.DeleteMailMessageResponse{}, nil
}

func (s *ClocheServer) DeleteMailbox(ctx context.Context, req *pb.DeleteMailboxRequest) (*pb.DeleteMailboxResponse, error) {
	if err := s.humanOnly(ctx, "deleting a mailbox"); err != nil {
		return nil, err
	}
	ms, err := s.mailStore()
	if err != nil {
		return nil, err
	}
	res, err := ms.DeleteMailbox(ctx, req.GetName(), req.GetForce())
	var notEmpty *ports.MailboxNotEmptyError
	if errors.As(err, &notEmpty) {
		return nil, status.Error(codes.FailedPrecondition, notEmpty.Error())
	}
	if err != nil {
		return nil, mailErr(err)
	}
	if s.mailAttachDir != "" {
		mailfiles.Remove(s.mailAttachDir, res.Attachments)
	}
	return &pb.DeleteMailboxResponse{MessagesDeleted: int32(res.Messages)}, nil
}

func (s *ClocheServer) ListMailboxes(ctx context.Context, _ *pb.ListMailboxesRequest) (*pb.ListMailboxesResponse, error) {
	if err := s.humanOnly(ctx, "listing mailboxes"); err != nil {
		return nil, err
	}
	ms, err := s.mailStore()
	if err != nil {
		return nil, err
	}
	boxes, err := ms.ListMailboxes(ctx)
	if err != nil {
		return nil, mailErr(err)
	}
	unread, err := ms.UnreadCounts(ctx)
	if err != nil {
		return nil, mailErr(err)
	}
	resp := &pb.ListMailboxesResponse{}
	for _, mb := range boxes {
		info := mailboxInfo(mb)
		info.Unread = int32(unread[mb.Name])
		resp.Mailboxes = append(resp.Mailboxes, info)
	}
	return resp, nil
}

func (s *ClocheServer) ListMailMessages(ctx context.Context, req *pb.ListMailMessagesRequest) (*pb.ListMailMessagesResponse, error) {
	ms, err := s.mailStore()
	if err != nil {
		return nil, err
	}
	caller, err := s.callerFromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := caller.authorize(domain.MailRead, req.GetMailbox()); err != nil {
		return nil, err
	}
	msgs, err := ms.ListMessages(ctx, req.GetMailbox())
	if err != nil {
		return nil, mailErr(err)
	}
	resp := &pb.ListMailMessagesResponse{}
	for _, m := range msgs {
		resp.Messages = append(resp.Messages, mailMessageInfo(m))
	}
	return resp, nil
}

// SearchMail finds earlier messages, with their replies and answers, without
// changing read state. A step searches exactly the mailboxes it may read; a
// human searches all of them.
func (s *ClocheServer) SearchMail(ctx context.Context, req *pb.SearchMailRequest) (*pb.SearchMailResponse, error) {
	ms, err := s.mailStore()
	if err != nil {
		return nil, err
	}
	caller, err := s.callerFromContext(ctx)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.GetQuery()) == "" {
		return nil, status.Error(codes.InvalidArgument, "mail search needs a query")
	}
	var boxes []string
	implicit := req.GetMailbox() == ""
	switch {
	case !implicit:
		if err := caller.authorize(domain.MailRead, req.GetMailbox()); err != nil {
			return nil, err
		}
		boxes = []string{req.GetMailbox()}
	case !caller.human:
		boxes = domain.ReadableMailboxes(caller.cfg, caller.projectMailbox)
	default:
		all, err := ms.ListMailboxes(ctx)
		if err != nil {
			return nil, mailErr(err)
		}
		for _, mb := range all {
			boxes = append(boxes, mb.Name)
		}
	}
	resp := &pb.SearchMailResponse{}
	for _, name := range boxes {
		msgs, err := ms.ListMessages(ctx, name)
		if err != nil {
			// A listed or project mailbox that does not exist yet has nothing to find.
			if implicit && errors.Is(err, ports.ErrMailNotFound) {
				continue
			}
			return nil, mailErr(err)
		}
		for _, h := range domain.SearchMail(msgs, req.GetQuery()) {
			hit := &pb.SearchMailHit{Mailbox: name, Message: mailMessageInfo(h.Message)}
			for _, r := range h.Replies {
				hit.Replies = append(hit.Replies, mailMessageInfo(r))
			}
			resp.Hits = append(resp.Hits, hit)
		}
	}
	return resp, nil
}

// mailReplyItems derives the daemon-wide "Needs you" items for messages that
// expect a reply and have none. Without a mail store, or when it can't be
// read, there are none: status must still print the rest.
func (s *ClocheServer) mailReplyItems(ctx context.Context) []attention.Item {
	if s.mail == nil {
		return nil
	}
	pending, err := s.mail.ListUnansweredRequests(ctx)
	if err != nil {
		return nil
	}
	return attention.ComputeMailReplies(pending)
}

// GetMailAttachment streams one stored attachment of a message. The client
// names the message and the attachment; it never supplies a path.
func (s *ClocheServer) GetMailAttachment(req *pb.GetMailAttachmentRequest, stream pb.ClocheService_GetMailAttachmentServer) error {
	ms, err := s.mailStore()
	if err != nil {
		return err
	}
	ctx := stream.Context()
	caller, err := s.callerFromContext(ctx)
	if err != nil {
		return err
	}
	m, err := ms.GetMessage(ctx, req.GetId())
	if err != nil {
		if !caller.human && status.Code(mailErr(err)) == codes.NotFound {
			// A step gets the same answer for a missing id as for one in a
			// mailbox it may not read, so ids cannot be probed.
			return status.Error(codes.PermissionDenied, "mail: no readable message with that id")
		}
		return mailErr(err)
	}
	if !caller.human {
		mb, err := ms.ResolveAddress(ctx, m.Address)
		if err != nil {
			return mailErr(err)
		}
		if err := caller.authorize(domain.MailRead, mb.Name); err != nil {
			return err
		}
	}
	for _, a := range m.Attachments {
		if a.Name != req.GetName() {
			continue
		}
		if s.mailAttachDir == "" {
			return status.Error(codes.FailedPrecondition, "mail attachment store not configured")
		}
		f, err := mailfiles.Open(s.mailAttachDir, a)
		if err != nil {
			return status.Error(codes.Internal, "attachment "+a.Name+": "+err.Error())
		}
		defer f.Close()
		buf := make([]byte, 256<<10)
		for {
			n, rerr := f.Read(buf)
			if n > 0 {
				if err := stream.Send(&pb.MailAttachmentChunk{Data: buf[:n]}); err != nil {
					return err
				}
			}
			if rerr == io.EOF {
				return nil
			}
			if rerr != nil {
				return status.Error(codes.Internal, "attachment "+a.Name+": "+rerr.Error())
			}
		}
	}
	return status.Errorf(codes.NotFound, "message %s has no attachment %q", req.GetId(), req.GetName())
}

// resolveRunAttachments maps the paths a run's step attached onto the host.
// A relative path is relative to runDir; an absolute one must already lie in
// it. Escapes (".."), and parent directories that are links leading out, are
// refused with one error that says nothing about what exists outside.
// The final component is left for the safe-file check, which refuses links.
func resolveRunAttachments(runDir string, paths []string) ([]string, error) {
	realRun, err := filepath.EvalSymlinks(runDir)
	if err != nil {
		return nil, fmt.Errorf("attachment refused: the run directory is not available")
	}
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		refuse := fmt.Errorf("attachment refused: %s is not a file in the run directory", p)
		if p == "" {
			return nil, refuse
		}
		abs := p
		if !filepath.IsAbs(p) {
			abs = filepath.Join(runDir, p)
		}
		abs = filepath.Clean(abs)
		if !within(runDir, abs) && !within(realRun, abs) {
			return nil, refuse
		}
		parent, err := filepath.EvalSymlinks(filepath.Dir(abs))
		if err != nil || (parent != realRun && !within(realRun, parent)) {
			return nil, refuse
		}
		out = append(out, filepath.Join(parent, filepath.Base(abs)))
	}
	return out, nil
}

// within reports whether path is strictly inside dir (lexically).
func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
