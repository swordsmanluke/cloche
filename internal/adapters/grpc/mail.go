package grpc

import (
	"context"
	"errors"
	"io"
	"os"
	"time"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/mailfiles"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
	"github.com/swordsmanluke/cloche/internal/safefile"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// SetMailStore attaches the daemon's mail store. Without one the mail RPCs
// answer FailedPrecondition.
func (s *ClocheServer) SetMailStore(ms ports.MailStore) { s.mail = ms }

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
	return info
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
	// Unsafe attachments refuse the whole message before anything is stored.
	var atts []domain.MailAttachment
	if paths := req.GetAttachPaths(); len(paths) > 0 {
		if s.mailAttachDir == "" {
			return nil, status.Error(codes.FailedPrecondition, "mail attachment store not configured")
		}
		if atts, err = mailfiles.Copy(paths, s.mailAttachDir, mailfiles.Hooks{}); err != nil {
			if errors.Is(err, safefile.ErrUnsafe) || errors.Is(err, os.ErrNotExist) {
				return nil, status.Error(codes.InvalidArgument, "attachment refused: "+err.Error())
			}
			return nil, status.Error(codes.Internal, "attachment: "+err.Error())
		}
	}
	m, err := ms.SendMessage(ctx, req.GetAddress(), sender, req.GetSubject(), req.GetBody(), req.GetExpectsReply(), atts...)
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

// GetMailAttachment streams one stored attachment of a message. The client
// names the message and the attachment; it never supplies a path.
func (s *ClocheServer) GetMailAttachment(req *pb.GetMailAttachmentRequest, stream pb.ClocheService_GetMailAttachmentServer) error {
	ms, err := s.mailStore()
	if err != nil {
		return err
	}
	m, err := ms.GetMessage(stream.Context(), req.GetId())
	if err != nil {
		return mailErr(err)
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
