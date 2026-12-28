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
	// taskAddr is the daemon-minted address of the run's task; the sender
	// address of everything the step sends, and the one agents-mailbox address
	// it may read.
	taskAddr       domain.TaskAddress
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
	// One address per task (D25). A run with no task is its own task.
	var taskAddr domain.TaskAddress
	if s.mail != nil {
		taskKey := run.TaskID
		if taskKey == "" {
			taskKey = run.ID
		}
		if taskAddr, err = s.mail.TaskAddress(ctx, run.ProjectDir, taskKey); err != nil {
			return nil, status.Errorf(codes.Internal, "mail: task address: %v", err)
		}
	}
	return &mailCaller{
		sender:         domain.Sender{Project: filepath.Base(run.ProjectDir), Task: run.TaskID, Run: run.ID, Step: step, Address: string(taskAddr)},
		taskAddr:       taskAddr,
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

// readTarget is the one place a step's list, check and search are confined: the
// agents mailbox and the step's own address both become its own address, any
// other task's address is refused, and any other mailbox goes through the
// mail block. A mail block listing agents grants nothing more. A human's
// target is used as given.
func (c *mailCaller) readTarget(target string) (string, error) {
	if c == nil {
		return "", status.Error(codes.Unauthenticated, "mail: caller not identified")
	}
	if c.human {
		return target, nil
	}
	t, err := domain.NarrowAgentsTarget(target, c.taskAddr)
	if err != nil {
		return "", status.Error(codes.PermissionDenied, fmt.Sprintf("workflow %q: %v", c.workflow, err))
	}
	if t == string(c.taskAddr) && c.taskAddr != "" {
		return t, nil
	}
	if err := c.authorize(domain.MailRead, t); err != nil {
		return "", err
	}
	return t, nil
}

// canReadMessage reports whether the caller may read m: a human always; a step
// when m was delivered to its own task address, or sits in a mailbox its
// workflow may read. A message in agents is never readable through the mail
// block: only through the address it was delivered to.
func (s *ClocheServer) canReadMessage(ctx context.Context, ms ports.MailStore, c *mailCaller, m domain.MailMessage) error {
	if c.human || (c.taskAddr != "" && domain.TaskAddress(m.Address) == c.taskAddr) {
		return nil
	}
	mb, err := ms.ResolveAddress(ctx, m.Address)
	if err != nil {
		return mailErr(err)
	}
	if domain.IsAgentsMailbox(mb.Name) {
		return status.Error(codes.PermissionDenied, fmt.Sprintf("workflow %q: a step may read only mail delivered to its own task address", c.workflow))
	}
	return c.authorize(domain.MailRead, mb.Name)
}

// humanOnly refuses a step: steps may only send, check, search, show and
// reply to mail.
func (s *ClocheServer) humanOnly(ctx context.Context, what string) error {
	c, err := s.callerFromContext(ctx)
	if err != nil {
		return err
	}
	if !c.human {
		return status.Error(codes.PermissionDenied, fmt.Sprintf("workflow %q: a step may only send, check, search, show and reply to mail (not %s); see the workflow's mail block", c.workflow, what))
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
	return domain.Sender{Human: s.Human, Project: s.Project, Task: s.Task, Run: s.Run, Step: s.Step} // the request's address is ignored
}

func mailMessageInfo(m domain.MailMessage) *pb.MailMessageInfo {
	info := &pb.MailMessageInfo{
		Id: m.ID, Thread: m.Thread, Address: m.Address,
		Sender: &pb.MailSender{Human: m.Sender.Human, Project: m.Sender.Project, Task: m.Sender.Task,
			Run: m.Sender.Run, Step: m.Sender.Step, Address: m.Sender.Address},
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

// mailAliases turns task addresses into display aliases (D26): the task and
// the attempt of its latest run. It reads the runs lazily and once per task.
type mailAliases struct {
	ctx    context.Context
	s      *ClocheServer
	tasks  map[string]domain.MailTask
	cached map[string]string
}

func (s *ClocheServer) newMailAliases(ctx context.Context, ms ports.MailStore) *mailAliases {
	a := &mailAliases{ctx: ctx, s: s, tasks: map[string]domain.MailTask{}, cached: map[string]string{}}
	if tasks, err := ms.ListTaskAddresses(ctx); err == nil {
		for _, t := range tasks {
			a.tasks[string(t.Address)] = t
		}
	}
	return a
}

// latestAttempt is the attempt id of the task's most recent run, or "".
func (s *ClocheServer) latestAttempt(ctx context.Context, projectDir, taskID string) string {
	runs, err := s.store.ListRunsFiltered(ctx, domain.RunListFilter{ProjectDir: projectDir, TaskID: taskID})
	if err != nil {
		return ""
	}
	var latest *domain.Run
	for _, r := range runs {
		if latest == nil || r.StartedAt.After(latest.StartedAt) {
			latest = r
		}
	}
	if latest == nil {
		return ""
	}
	return latest.AttemptID
}

// alias returns the alias of a task address, or "" when addr is not one.
func (a *mailAliases) alias(addr string) string {
	if v, ok := a.cached[addr]; ok {
		return v
	}
	t, ok := a.tasks[strings.ToLower(domain.MailName(addr))]
	v := ""
	if ok {
		t.LatestAttempt = a.s.latestAttempt(a.ctx, t.ProjectDir, t.TaskID)
		v = t.Alias()
	}
	a.cached[addr] = v
	return v
}

// forTaskID returns the tasks with the given task id, each with its latest
// attempt filled in. Other tasks' runs are not read.
func (a *mailAliases) forTaskID(taskID string) []domain.MailTask {
	var out []domain.MailTask
	for _, t := range a.tasks {
		if t.TaskID != taskID {
			continue
		}
		t.LatestAttempt = a.s.latestAttempt(a.ctx, t.ProjectDir, t.TaskID)
		out = append(out, t)
	}
	return out
}

// view builds the wire form of a message for a caller. People get the aliases
// and the UUIDs (for show --json); a step gets aliases, and no other task's
// address.
func (a *mailAliases) view(c *mailCaller, m domain.MailMessage) *pb.MailMessageInfo {
	info := mailMessageInfo(m)
	info.AddressAlias = a.alias(m.Address)
	if m.Sender.Address != "" {
		info.Sender.Alias = a.alias(m.Sender.Address)
		if c != nil && !c.human && domain.TaskAddress(m.Sender.Address) != c.taskAddr {
			info.Sender.Address = ""
		}
	}
	if c != nil && !c.human && domain.TaskAddress(m.Address) != c.taskAddr && info.AddressAlias != "" {
		info.Address = ""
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
		dq := domain.Question{ID: q.GetId(), Prompt: q.GetPrompt(), Detail: q.GetDetail(), Docs: q.GetDocs(), Attach: domain.QuestionAttachments(q.GetAttach())}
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
	return s.newMailAliases(ctx, ms).view(&mailCaller{human: true}, m), nil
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
	addr, err := s.resolveHumanTarget(ctx, ms, req.GetAddress())
	if err != nil {
		return nil, err
	}
	mb, err := ms.ResolveAddress(ctx, addr)
	if err != nil {
		return nil, mailErr(err)
	}
	return mailboxInfo(mb), nil
}

// resolveHumanTarget turns what a person typed into an address the store
// knows. A mailbox address, or a task address, is used as it is. Otherwise a
// task's alias ("@task (6gom)") or task id is resolved to that task's address;
// an alias matching more than one task is refused with the candidates.
func (s *ClocheServer) resolveHumanTarget(ctx context.Context, ms ports.MailStore, input string) (string, error) {
	if domain.IsTaskAddress(input) {
		return string(mustParseTaskAddress(input)), nil
	}
	if _, err := ms.ResolveAddress(ctx, input); !errors.Is(err, ports.ErrMailNotFound) {
		return input, nil // found, or a failure the caller will meet again
	}
	t, ok, err := s.ResolveMailTask(ctx, input)
	switch {
	case err != nil:
		return "", status.Error(codes.InvalidArgument, err.Error())
	case ok:
		return string(t.Address), nil
	}
	return input, nil
}

// ResolveMailTask finds the task a person means by an alias or task id. More
// than one match is an error listing the candidates.
func (s *ClocheServer) ResolveMailTask(ctx context.Context, input string) (domain.MailTask, bool, error) {
	ms, err := s.mailStore()
	if err != nil {
		return domain.MailTask{}, false, err
	}
	taskID, _ := domain.ParseMailTaskInput(input)
	t, ok, err := domain.ResolveMailTask(input, s.newMailAliases(ctx, ms).forTaskID(taskID))
	return t, ok, err
}

func mustParseTaskAddress(s string) domain.TaskAddress {
	a, _ := domain.ParseTaskAddress(s)
	return a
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
	address := req.GetAddress()
	if caller.human {
		if address, err = s.resolveHumanTarget(ctx, ms, address); err != nil {
			return nil, err
		}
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
	m, err := ms.SendMessage(ctx, address, sender, req.GetSubject(), req.GetBody(), req.GetExpectsReply(), batchFromProto(req.GetQuestions()), atts...)
	if err != nil {
		mailfiles.Remove(s.mailAttachDir, atts)
		return nil, mailErr(err)
	}
	return s.newMailAliases(ctx, ms).view(caller, m), nil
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
	// A step that names no mailbox checks its own task address, and its
	// project mailbox when that exists.
	if caller.human && req.GetMailbox() == "" {
		return nil, status.Error(codes.InvalidArgument, "mail: name a mailbox to check")
	}
	targets := []string{req.GetMailbox()}
	implicit := !caller.human && req.GetMailbox() == ""
	if req.GetTask() != "" {
		t, err := s.taskTarget(ctx, ms, caller, req.GetMailbox(), req.GetTask())
		if err != nil {
			return nil, err
		}
		targets, implicit = []string{t}, false
	} else if implicit {
		targets = []string{caller.projectMailbox, string(caller.taskAddr)}
	}
	resp := &pb.ReadMailboxResponse{}
	al := s.newMailAliases(ctx, ms)
	for _, target := range targets {
		t, err := caller.readTarget(target)
		if err != nil {
			return nil, err
		}
		var msgs []domain.MailMessage
		if req.GetPeek() {
			msgs, err = peekMailbox(ctx, ms, t)
		} else {
			msgs, err = ms.ReadMailbox(ctx, t)
		}
		if err != nil {
			if implicit && errors.Is(err, ports.ErrMailNotFound) {
				continue // the project has no mailbox yet
			}
			if len(resp.Messages) > 0 {
				// An earlier read already marked its mail read: return it
				// rather than lose it. The failed target is read next check.
				return resp, nil
			}
			return nil, mailErr(err)
		}
		for _, m := range msgs {
			resp.Messages = append(resp.Messages, al.view(caller, m))
		}
	}
	return resp, nil
}

// peekMailbox returns a mailbox's unread messages, oldest first, and leaves
// them unread.
func peekMailbox(ctx context.Context, ms ports.MailStore, target string) ([]domain.MailMessage, error) {
	all, err := ms.ListMessages(ctx, target)
	if err != nil {
		return nil, err
	}
	var unread []domain.MailMessage
	for _, m := range all {
		if !m.Read() {
			unread = append(unread, m)
		}
	}
	return unread, nil
}

// resolveTaskTarget is the address of the one task a person means by input
// (id or alias) when reading the agents mailbox; the mailbox must be agents.
func resolveTaskTarget(mailbox, input string, tasks []domain.MailTask) (string, error) {
	if !domain.IsAgentsMailbox(mailbox) {
		return "", status.Error(codes.InvalidArgument, "mail: --task applies only to the agents mailbox")
	}
	t, ok, err := domain.ResolveMailTask(input, tasks)
	if err != nil {
		return "", status.Error(codes.InvalidArgument, err.Error())
	}
	if !ok {
		return "", status.Errorf(codes.NotFound, "mail: no task %q has an address", input)
	}
	return string(t.Address), nil
}

// taskTarget turns a request's task into the task's address. A step may name
// only its own task.
func (s *ClocheServer) taskTarget(ctx context.Context, ms ports.MailStore, c *mailCaller, mailbox, task string) (string, error) {
	tasks, err := ms.ListTaskAddresses(ctx)
	if err != nil {
		return "", mailErr(err)
	}
	t, err := resolveTaskTarget(mailbox, task, tasks)
	if err != nil {
		return "", err
	}
	if !c.human && domain.TaskAddress(t) != c.taskAddr {
		return "", status.Error(codes.PermissionDenied, fmt.Sprintf("workflow %q: a step may read only mail delivered to its own task address", c.workflow))
	}
	return t, nil
}

// GetMailMessage returns one message by id. A human may read any; a step may
// read one delivered to its own task address or sitting in a mailbox it may
// read (canReadMessage), and sees it as a step does: no other task's address.
// Reading by id never changes read state.
func (s *ClocheServer) GetMailMessage(ctx context.Context, req *pb.GetMailMessageRequest) (*pb.MailMessageInfo, error) {
	ms, err := s.mailStore()
	if err != nil {
		return nil, err
	}
	caller, err := s.callerFromContext(ctx)
	if err != nil {
		return nil, err
	}
	m, err := ms.GetMessage(ctx, req.GetId())
	if err == nil {
		err = s.canReadMessage(ctx, ms, caller, m)
	} else {
		err = mailErr(err)
	}
	if err != nil {
		if c := status.Code(err); !caller.human && (c == codes.NotFound || c == codes.PermissionDenied) {
			// A step gets the same answer for a missing id as for a message
			// it may not read, so ids cannot be probed.
			return nil, status.Error(codes.PermissionDenied, fmt.Sprintf("workflow %q: no message with that id that this step may read (a step reads mail delivered to its own task address, its project mailbox, and the mailboxes under read in the workflow's mail block)", caller.workflow))
		}
		return nil, err
	}
	return s.newMailAliases(ctx, ms).view(caller, m), nil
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
		// A step may reply to mail it received: delivered to its own task
		// address, or in a mailbox it may read. A message it cannot read is
		// refused the same way as one that does not exist.
		orig, err := ms.GetMessage(ctx, req.GetToId())
		if err == nil {
			err = s.canReadMessage(ctx, ms, caller, orig)
		}
		if err != nil {
			if !errors.Is(err, ports.ErrMailNotFound) && status.Code(err) != codes.PermissionDenied && status.Code(err) != codes.NotFound {
				return nil, mailErr(err)
			}
			return nil, status.Error(codes.PermissionDenied, fmt.Sprintf("workflow %q: a step may reply only to a message delivered to its task address or in a mailbox it may read", caller.workflow))
		}
		sender = caller.sender
	}
	if err := sender.Validate(); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	m, err := ms.ReplyToMessage(ctx, req.GetToId(), sender, req.GetSubject(), req.GetBody(), req.GetExpectsReply())
	if err != nil {
		return nil, mailErr(err)
	}
	return s.newMailAliases(ctx, ms).view(caller, m), nil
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
	mailbox := req.GetMailbox()
	if req.GetTask() != "" {
		if mailbox, err = s.taskTarget(ctx, ms, caller, mailbox, req.GetTask()); err != nil {
			return nil, err
		}
	}
	target, err := caller.readTarget(mailbox)
	if err != nil {
		return nil, err
	}
	msgs, err := ms.ListMessages(ctx, target)
	if err != nil {
		return nil, mailErr(err)
	}
	resp := &pb.ListMailMessagesResponse{}
	al := s.newMailAliases(ctx, ms)
	for _, m := range msgs {
		resp.Messages = append(resp.Messages, al.view(caller, m))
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
		t, err := caller.readTarget(req.GetMailbox())
		if err != nil {
			return nil, err
		}
		boxes = []string{t}
	case !caller.human:
		boxes = domain.ReadableMailboxes(caller.cfg, caller.projectMailbox)
		// agents is only ever read through the step's own address
		kept := boxes[:0:0]
		for _, b := range boxes {
			if !domain.IsAgentsMailbox(b) {
				kept = append(kept, b)
			}
		}
		boxes = kept
		if caller.taskAddr != "" {
			boxes = append(boxes, string(caller.taskAddr))
		}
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
	al := s.newMailAliases(ctx, ms)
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
			shown := name
			if domain.IsTaskAddress(name) {
				shown = domain.AgentsMailbox
			}
			hit := &pb.SearchMailHit{Mailbox: shown, Message: al.view(caller, h.Message)}
			for _, r := range h.Replies {
				hit.Replies = append(hit.Replies, al.view(caller, r))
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
	if err := s.canReadMessage(ctx, ms, caller, m); err != nil {
		return err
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
