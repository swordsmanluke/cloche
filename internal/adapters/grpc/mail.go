package grpc

import (
	"context"
	"errors"
	"time"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/attention"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// SetMailStore attaches the daemon's mail store. Without one the mail RPCs
// answer FailedPrecondition.
func (s *ClocheServer) SetMailStore(ms ports.MailStore) { s.mail = ms }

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
	sender := mailSender(req.GetSender())
	if err := sender.Validate(); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	m, err := ms.SendMessage(ctx, req.GetAddress(), sender, req.GetSubject(), req.GetBody(), req.GetExpectsReply(), batchFromProto(req.GetQuestions()))
	if err != nil {
		return nil, mailErr(err)
	}
	return mailMessageInfo(m), nil
}

func (s *ClocheServer) ReadMailbox(ctx context.Context, req *pb.ReadMailboxRequest) (*pb.ReadMailboxResponse, error) {
	ms, err := s.mailStore()
	if err != nil {
		return nil, err
	}
	msgs, err := ms.ReadMailbox(ctx, req.GetMailbox())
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
	ms, err := s.mailStore()
	if err != nil {
		return nil, err
	}
	if err := ms.DeleteMessage(ctx, req.GetId()); err != nil {
		return nil, mailErr(err)
	}
	return &pb.DeleteMailMessageResponse{}, nil
}

func (s *ClocheServer) ListMailboxes(ctx context.Context, _ *pb.ListMailboxesRequest) (*pb.ListMailboxesResponse, error) {
	ms, err := s.mailStore()
	if err != nil {
		return nil, err
	}
	boxes, err := ms.ListMailboxes(ctx)
	if err != nil {
		return nil, mailErr(err)
	}
	resp := &pb.ListMailboxesResponse{}
	for _, mb := range boxes {
		resp.Mailboxes = append(resp.Mailboxes, mailboxInfo(mb))
	}
	return resp, nil
}

func (s *ClocheServer) ListMailMessages(ctx context.Context, req *pb.ListMailMessagesRequest) (*pb.ListMailMessagesResponse, error) {
	ms, err := s.mailStore()
	if err != nil {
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

// mailReplyItems derives the daemon-wide "Needs you" items for messages that
// expect a reply and have none. Without a mail store, or when it can't be
// read, there are none: status must still print the rest.
func (s *ClocheServer) mailReplyItems(ctx context.Context) []attention.Item {
	if s.mail == nil {
		return nil
	}
	boxes, err := s.mail.ListMailboxes(ctx)
	if err != nil {
		return nil
	}
	var all []attention.MailBox
	for _, mb := range boxes {
		msgs, err := s.mail.ListMessages(ctx, mb.Name)
		if err != nil {
			continue
		}
		all = append(all, attention.MailBox{Name: mb.Name, Messages: msgs})
	}
	return attention.ComputeMailReplies(all)
}
