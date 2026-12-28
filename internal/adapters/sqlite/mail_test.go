package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

var (
	human = domain.Sender{Human: "lucas"}
	agent = domain.Sender{Project: "proj", Task: "t-1", Run: "run-1", Step: "implement"}
)

func newMailStore(t *testing.T) *Store {
	t.Helper()
	s, err := NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func mustMailbox(t *testing.T, s *Store, name string, typ domain.MailboxType, addrs ...string) {
	t.Helper()
	if err := s.CreateMailbox(context.Background(), domain.Mailbox{Name: name, Type: typ, Addresses: addrs}); err != nil {
		t.Fatalf("CreateMailbox(%s): %v", name, err)
	}
}

func mustSend(t *testing.T, s *Store, addr, subject string) domain.MailMessage {
	t.Helper()
	m, err := s.SendMessage(context.Background(), addr, human, subject, "body "+subject, false, nil)
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	return m
}

func ids(ms []domain.MailMessage) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.ID)
	}
	return out
}

func TestMailbox_CreateWithSeveralAddresses(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	mustMailbox(t, s, "alerts", domain.MailboxGeneral, "@alerts", "@oncall", "@pager")
	mb, err := s.GetMailbox(ctx, "alerts")
	if err != nil {
		t.Fatal(err)
	}
	got := append([]string(nil), mb.Addresses...)
	sort.Strings(got)
	if mb.Name != "alerts" || mb.Type != domain.MailboxGeneral || strings.Join(got, ",") != "@alerts,@oncall,@pager" {
		t.Fatalf("mailbox = %+v", mb)
	}
	if _, err := s.GetMailbox(ctx, "nope"); !errors.Is(err, ports.ErrMailNotFound) {
		t.Fatalf("unknown mailbox err = %v", err)
	}
}

func TestMailbox_AddressResolvesToOneMailbox(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	mustMailbox(t, s, "a", domain.MailboxGeneral, "@a1", "@a2")
	mustMailbox(t, s, "b", domain.MailboxQA, "@b")
	for addr, want := range map[string]string{"@a1": "a", "@a2": "a", "@b": "b"} {
		mb, err := s.ResolveAddress(ctx, addr)
		if err != nil || mb.Name != want {
			t.Errorf("Resolve(%s) = %+v, %v; want %s", addr, mb, err, want)
		}
	}
	if _, err := s.ResolveAddress(ctx, "@zzz"); !errors.Is(err, ports.ErrMailNotFound) {
		t.Fatalf("unknown address err = %v", err)
	}
}

func TestMailbox_DuplicateAddressRefused(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	mustMailbox(t, s, "a", domain.MailboxGeneral, "@a")

	err := s.CreateMailbox(ctx, domain.Mailbox{Name: "b", Type: domain.MailboxGeneral, Addresses: []string{"@b", "@a"}})
	if !errors.Is(err, ports.ErrMailExists) {
		t.Fatalf("address on second mailbox: err = %v", err)
	}
	err = s.CreateMailbox(ctx, domain.Mailbox{Name: "c", Type: domain.MailboxGeneral, Addresses: []string{"@c", "@c"}})
	if !errors.Is(err, ports.ErrMailExists) {
		t.Fatalf("address twice on one mailbox: err = %v", err)
	}
	err = s.CreateMailbox(ctx, domain.Mailbox{Name: "a", Type: domain.MailboxQA, Addresses: []string{"@other"}})
	if !errors.Is(err, ports.ErrMailExists) {
		t.Fatalf("duplicate name: err = %v", err)
	}
	// Failed creates leave nothing behind.
	for _, name := range []string{"b", "c"} {
		if _, err := s.GetMailbox(ctx, name); !errors.Is(err, ports.ErrMailNotFound) {
			t.Errorf("mailbox %s left behind: %v", name, err)
		}
	}
	for _, addr := range []string{"@b", "@c", "@other"} {
		if _, err := s.ResolveAddress(ctx, addr); !errors.Is(err, ports.ErrMailNotFound) {
			t.Errorf("address %s left behind: %v", addr, err)
		}
	}
	if mb, _ := s.GetMailbox(ctx, "a"); len(mb.Addresses) != 1 || mb.Type != domain.MailboxGeneral {
		t.Errorf("first mailbox changed: %+v", mb)
	}
}

func TestMailbox_InvalidRefused(t *testing.T) {
	s := newMailStore(t)
	err := s.CreateMailbox(context.Background(), domain.Mailbox{Name: "x", Type: "bogus", Addresses: []string{"@x"}})
	if err == nil || errors.Is(err, ports.ErrMailExists) {
		t.Fatalf("bad type err = %v", err)
	}
}

func TestMail_SendStoresFields(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	mustMailbox(t, s, "a", domain.MailboxGeneral, "@a")

	h, err := s.SendMessage(ctx, "@a", human, "hi", "hello", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	g, err := s.SendMessage(ctx, "@a", agent, "from agent", "log", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if h.ID == "" || g.ID == h.ID || h.Thread == "" || h.Thread == g.Thread {
		t.Fatalf("ids/threads: %+v %+v", h, g)
	}
	for _, want := range []domain.MailMessage{h, g} {
		got, err := s.GetMessage(ctx, want.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !got.SentAt.Equal(want.SentAt) {
			t.Errorf("sent at %v, want %v", got.SentAt, want.SentAt)
		}
		got.SentAt, want.SentAt = want.SentAt, got.SentAt
		if !reflect.DeepEqual(got, want) {
			t.Errorf("round trip:\n got %+v\nwant %+v", got, want)
		}
		if got.Read() || got.ReplyID != "" || got.SentAt.IsZero() {
			t.Errorf("fresh message state: %+v", got)
		}
	}
	got, _ := s.GetMessage(ctx, h.ID)
	if got.Address != "@a" || got.Sender != human || got.Subject != "hi" || got.Body != "hello" || !got.ExpectsReply {
		t.Errorf("human message = %+v", got)
	}
	got, _ = s.GetMessage(ctx, g.ID)
	if got.Sender != agent || got.ExpectsReply {
		t.Errorf("agent message = %+v", got)
	}

	if _, err := s.SendMessage(ctx, "@nope", human, "s", "b", false, nil); !errors.Is(err, ports.ErrMailNotFound) {
		t.Errorf("unknown address err = %v", err)
	}
	if _, err := s.SendMessage(ctx, "@a", domain.Sender{}, "s", "b", false, nil); err == nil {
		t.Error("empty sender accepted")
	}
	if _, err := s.GetMessage(ctx, "nope"); !errors.Is(err, ports.ErrMailNotFound) {
		t.Errorf("unknown id err = %v", err)
	}
}

func TestMail_ReadMarksRead(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	mustMailbox(t, s, "a", domain.MailboxGeneral, "@a1", "@a2")
	mustMailbox(t, s, "b", domain.MailboxGeneral, "@b")
	m1 := mustSend(t, s, "@a1", "one")
	m2 := mustSend(t, s, "@a2", "two")
	other := mustSend(t, s, "@b", "other")

	got, err := s.ReadMailbox(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(ids(got), ",") != m1.ID+","+m2.ID {
		t.Fatalf("read = %v, want [%s %s]", ids(got), m1.ID, m2.ID)
	}
	for _, m := range got {
		if !m.Read() {
			t.Errorf("returned message not marked read: %+v", m)
		}
	}
	if again, _ := s.ReadMailbox(ctx, "a"); len(again) != 0 {
		t.Fatalf("second read = %v", ids(again))
	}
	stored, _ := s.GetMessage(ctx, m1.ID)
	if !stored.Read() {
		t.Error("stored message not read")
	}
	if o, _ := s.GetMessage(ctx, other.ID); o.Read() {
		t.Error("other mailbox's message was marked read")
	}
	if _, err := s.ReadMailbox(ctx, "nope"); !errors.Is(err, ports.ErrMailNotFound) {
		t.Errorf("unknown mailbox err = %v", err)
	}
}

func TestMail_ConcurrentReadersNeverShareMessage(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	mustMailbox(t, s, "a", domain.MailboxGeneral, "@a")
	const n, readers = 60, 8
	want := map[string]bool{}
	for i := 0; i < n; i++ {
		want[mustSend(t, s, "@a", "m").ID] = true
	}

	var mu sync.Mutex
	seen := map[string]int{}
	var wg sync.WaitGroup
	for r := 0; r < readers; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 5; i++ {
				got, err := s.ReadMailbox(ctx, "a")
				if err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				for _, m := range got {
					seen[m.ID]++
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(seen) != n {
		t.Fatalf("saw %d distinct messages, want %d", len(seen), n)
	}
	for id, c := range seen {
		if c != 1 || !want[id] {
			t.Errorf("message %s read %d times (known=%v)", id, c, want[id])
		}
	}
}

func TestMail_MarkUnread(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	mustMailbox(t, s, "a", domain.MailboxGeneral, "@a")
	m := mustSend(t, s, "@a", "x")
	s.ReadMailbox(ctx, "a")
	if err := s.MarkUnread(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := s.ReadMailbox(ctx, "a")
	if len(got) != 1 || got[0].ID != m.ID {
		t.Fatalf("read after unread = %v", ids(got))
	}
	if err := s.MarkUnread(ctx, "nope"); !errors.Is(err, ports.ErrMailNotFound) {
		t.Errorf("unknown id err = %v", err)
	}
}

func TestMail_MarkRead(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	mustMailbox(t, s, "a", domain.MailboxGeneral, "@a")
	m1 := mustSend(t, s, "@a", "x")
	m2 := mustSend(t, s, "@a", "y")
	if err := s.MarkRead(ctx, m1.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := s.ReadMailbox(ctx, "a")
	if len(got) != 1 || got[0].ID != m2.ID {
		t.Fatalf("unread after MarkRead = %v", ids(got))
	}
	first, _ := s.GetMessage(ctx, m1.ID)
	if !first.Read() {
		t.Error("marked message is not read")
	}
	// Marking again keeps the first read time.
	if err := s.MarkRead(ctx, m1.ID); err != nil {
		t.Fatal(err)
	}
	again, _ := s.GetMessage(ctx, m1.ID)
	if !again.ReadAt.Equal(first.ReadAt) {
		t.Errorf("read time moved: %v -> %v", first.ReadAt, again.ReadAt)
	}
	if err := s.MarkRead(ctx, "nope"); !errors.Is(err, ports.ErrMailNotFound) {
		t.Errorf("unknown id err = %v", err)
	}
}

func TestMail_ReplyJoinsThread(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	mustMailbox(t, s, "a", domain.MailboxGeneral, "@a")
	orig, _ := s.SendMessage(ctx, "@a", agent, "q", "b", true, nil)
	r1, err := s.ReplyToMessage(ctx, orig.ID, human, "re", "answer", false)
	if err != nil {
		t.Fatal(err)
	}
	if r1.Thread != orig.Thread || r1.Address != orig.Address || r1.ID == orig.ID {
		t.Fatalf("reply = %+v, orig = %+v", r1, orig)
	}
	got, _ := s.GetMessage(ctx, orig.ID)
	if got.ReplyID != r1.ID {
		t.Fatalf("original reply = %q, want %s", got.ReplyID, r1.ID)
	}
	r2, err := s.ReplyToMessage(ctx, r1.ID, agent, "re re", "thanks", false)
	if err != nil || r2.Thread != orig.Thread {
		t.Fatalf("reply to reply = %+v, %v", r2, err)
	}
	if _, err := s.ReplyToMessage(ctx, orig.ID, human, "again", "x", false); !errors.Is(err, ports.ErrMailAlreadyReplied) {
		t.Errorf("second reply err = %v", err)
	}
	if _, err := s.ReplyToMessage(ctx, "nope", human, "s", "b", false); !errors.Is(err, ports.ErrMailNotFound) {
		t.Errorf("reply to unknown err = %v", err)
	}
	if _, err := s.ReplyToMessage(ctx, orig.ID, domain.Sender{}, "s", "b", false); err == nil {
		t.Error("reply with empty sender accepted")
	}
}

func TestMail_NoCaps(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	mustMailbox(t, s, "a", domain.MailboxGeneral, "@a")
	big := strings.Repeat("x", 5<<20)
	m, err := s.SendMessage(ctx, "@a", human, "big", big, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetMessage(ctx, m.ID); got.Body != big {
		t.Fatalf("5 MB body not kept intact (len %d)", len(got.Body))
	}
	for i := 0; i < 2000; i++ {
		mustSend(t, s, "@a", "m")
	}
	got, err := s.ReadMailbox(ctx, "a")
	if err != nil || len(got) != 2001 {
		t.Fatalf("read %d messages, err %v; want 2001", len(got), err)
	}
}

func TestMail_DeleteExplicit(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	mustMailbox(t, s, "a", domain.MailboxGeneral, "@a")
	keep := mustSend(t, s, "@a", "keep")
	gone := mustSend(t, s, "@a", "gone")
	if err := s.DeleteMessage(ctx, gone.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetMessage(ctx, gone.ID); !errors.Is(err, ports.ErrMailNotFound) {
		t.Errorf("deleted message fetched: %v", err)
	}
	got, _ := s.ReadMailbox(ctx, "a")
	if len(got) != 1 || got[0].ID != keep.ID {
		t.Errorf("read after delete = %v", ids(got))
	}
	if err := s.DeleteMessage(ctx, "nope"); !errors.Is(err, ports.ErrMailNotFound) {
		t.Errorf("unknown id err = %v", err)
	}

	// Reply links: deleting the replied-to message keeps the reply, in its
	// thread, with nothing pointing at the gone message; deleting a reply
	// frees the original to be answered again.
	orig := mustSend(t, s, "@a", "orig")
	r, _ := s.ReplyToMessage(ctx, orig.ID, human, "re", "b", false)
	if err := s.DeleteMessage(ctx, orig.ID); err != nil {
		t.Fatal(err)
	}
	if kept, err := s.GetMessage(ctx, r.ID); err != nil || kept.Thread != orig.Thread {
		t.Fatalf("reply after original deleted = %+v, %v", kept, err)
	}
	orig2 := mustSend(t, s, "@a", "orig2")
	r2, _ := s.ReplyToMessage(ctx, orig2.ID, human, "re", "b", false)
	if err := s.DeleteMessage(ctx, r2.ID); err != nil {
		t.Fatal(err)
	}
	if o, _ := s.GetMessage(ctx, orig2.ID); o.ReplyID != "" {
		t.Errorf("original still points at deleted reply: %q", o.ReplyID)
	}
	if _, err := s.ReplyToMessage(ctx, orig2.ID, human, "again", "b", false); err != nil {
		t.Errorf("reply after reply deleted: %v", err)
	}
}

func TestMail_SurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mail.db")
	ctx := context.Background()
	s, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	mustMailbox(t, s, "a", domain.MailboxGeneral, "@a1", "@a2")
	read := mustSend(t, s, "@a1", "read")
	s.ReadMailbox(ctx, "a")
	unread := mustSend(t, s, "@a2", "unread")
	reply, _ := s.ReplyToMessage(ctx, read.ID, human, "re", "b", false)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s, err = NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	mb, err := s.ResolveAddress(ctx, "@a2")
	if err != nil || mb.Name != "a" || mb.Type != domain.MailboxGeneral || len(mb.Addresses) != 2 {
		t.Fatalf("mailbox after reopen = %+v, %v", mb, err)
	}
	r, _ := s.GetMessage(ctx, read.ID)
	if !r.Read() || r.ReplyID != reply.ID {
		t.Errorf("read message = %+v", r)
	}
	if u, _ := s.GetMessage(ctx, unread.ID); u.Read() || u.Subject != "unread" {
		t.Errorf("unread message = %+v", u)
	}
	if rp, _ := s.GetMessage(ctx, reply.ID); rp.Thread != read.Thread {
		t.Errorf("reply thread = %q, want %q", rp.Thread, read.Thread)
	}
	got, _ := s.ReadMailbox(ctx, "a")
	if strings.Join(ids(got), ",") != unread.ID+","+reply.ID {
		t.Errorf("unread after reopen = %v", ids(got))
	}
}

func TestListMailboxes(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	// a fresh store holds only the reserved agents mailbox
	if got, err := s.ListMailboxes(ctx); err != nil || len(got) != 1 || got[0].Name != domain.AgentsMailbox {
		t.Fatalf("empty = %v, %v", got, err)
	}
	mustMailbox(t, s, "ops", domain.MailboxGeneral, "@oncall", "@ops")
	mustMailbox(t, s, "ask", domain.MailboxQA, "@ask")
	got, err := s.ListMailboxes(ctx)
	if err != nil || len(got) != 3 {
		t.Fatalf("ListMailboxes = %v, %v", got, err)
	}
	got = got[1:] // agents sorts first
	if got[0].Name != "ask" || got[0].Type != domain.MailboxQA || len(got[0].Addresses) != 1 {
		t.Errorf("got[0] = %+v", got[0])
	}
	if got[1].Name != "ops" || got[1].Type != domain.MailboxGeneral || strings.Join(got[1].Addresses, ",") != "@oncall,@ops" {
		t.Errorf("got[1] = %+v", got[1])
	}
}

func TestListMessages_LeavesReadStateAlone(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	mustMailbox(t, s, "ops", domain.MailboxGeneral, "@ops", "@oncall")
	mustMailbox(t, s, "other", domain.MailboxGeneral, "@other")
	a := mustSend(t, s, "@ops", "a")
	if _, err := s.ReadMailbox(ctx, "ops"); err != nil {
		t.Fatal(err)
	}
	b := mustSend(t, s, "@oncall", "b")
	mustSend(t, s, "@other", "x")

	got, err := s.ListMessages(ctx, "ops")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(ids(got), ",") != a.ID+","+b.ID {
		t.Fatalf("ids = %v, want [%s %s]", ids(got), a.ID, b.ID)
	}
	if !got[0].Read() || got[1].Read() {
		t.Errorf("read state = %v, %v", got[0].Read(), got[1].Read())
	}
	// b is still unread afterwards.
	unread, _ := s.ReadMailbox(ctx, "ops")
	if len(unread) != 1 || unread[0].ID != b.ID {
		t.Errorf("ReadMailbox after list = %v", ids(unread))
	}
	if _, err := s.ListMessages(ctx, "zzz"); !errors.Is(err, ports.ErrMailNotFound) {
		t.Errorf("unknown mailbox err = %v", err)
	}
}

func TestMail_ReplySubjectDefault(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	mustMailbox(t, s, "a", domain.MailboxGeneral, "@a")
	o1, _ := s.SendMessage(ctx, "@a", agent, "first", "b", true, nil)
	r1, err := s.ReplyToMessage(ctx, o1.ID, human, "", "x", false)
	if err != nil || r1.Subject != "Re: first" {
		t.Fatalf("default = %q, %v", r1.Subject, err)
	}
	o2, _ := s.SendMessage(ctx, "@a", agent, "Re: first", "b", true, nil)
	r2, _ := s.ReplyToMessage(ctx, o2.ID, human, "", "x", false)
	if r2.Subject != "Re: first" {
		t.Errorf("doubled prefix: %q", r2.Subject)
	}
	o3, _ := s.SendMessage(ctx, "@a", agent, "third", "b", true, nil)
	r3, _ := s.ReplyToMessage(ctx, o3.ID, human, "custom", "x", false)
	if r3.Subject != "custom" {
		t.Errorf("explicit subject = %q", r3.Subject)
	}
}

func qaBatch() *domain.QuestionBatch {
	return &domain.QuestionBatch{
		Title: "T", Context: "ctx", Docs: []string{"d"},
		Questions: []domain.Question{
			{Prompt: "A?", Detail: "det", Options: []domain.QuestionOption{{Label: "x", Description: "dx", Recommended: true}}, Docs: []string{"qd"}, Attach: domain.QuestionAttachments{"f", "g"}},
			{Prompt: "B?"},
		},
	}
}

func sendQuestion(t *testing.T, s *Store) domain.MailMessage {
	t.Helper()
	m, err := s.SendMessage(context.Background(), "@qa", agent, "ask", "", true, qaBatch())
	if err != nil {
		t.Fatalf("SendMessage batch: %v", err)
	}
	return m
}

func qaStore(t *testing.T) *Store {
	s := newMailStore(t)
	mustMailbox(t, s, "qa", domain.MailboxQA, "@qa")
	mustMailbox(t, s, "gen", domain.MailboxGeneral, "@gen")
	return s
}

func TestMail_QuestionBatchStoredIntact(t *testing.T) {
	s := qaStore(t)
	ctx := context.Background()
	m := sendQuestion(t, s)
	want := qaBatch().WithQuestionIDs(m.ID)
	got, err := s.GetMessage(ctx, m.ID)
	if err != nil || got.Questions == nil || !reflect.DeepEqual(*got.Questions, want) {
		t.Fatalf("GetMessage = %+v, %v; want batch %+v", got.Questions, err, want)
	}
	list, err := s.ListMessages(ctx, "qa")
	if err != nil || len(list) != 1 || !reflect.DeepEqual(list[0].Questions, got.Questions) {
		t.Fatalf("ListMessages = %+v, %v", list, err)
	}
	plain := mustSend(t, s, "@gen", "plain")
	if g, _ := s.GetMessage(ctx, plain.ID); g.Questions != nil || g.Answers != nil || g.Answered() {
		t.Fatalf("plain message has question state: %+v", g)
	}
}

func TestMail_TypesAreStrict(t *testing.T) {
	s := qaStore(t)
	ctx := context.Background()
	if _, err := s.SendMessage(ctx, "@qa", human, "s", "b", false, nil); !errors.Is(err, ports.ErrMailInvalid) {
		t.Errorf("plain to qa: %v", err)
	}
	if _, err := s.SendMessage(ctx, "@gen", human, "s", "b", false, qaBatch()); !errors.Is(err, ports.ErrMailInvalid) {
		t.Errorf("batch to general: %v", err)
	}
	if _, err := s.SendMessage(ctx, "@qa", human, "s", "b", false, &domain.QuestionBatch{Title: "T"}); !errors.Is(err, ports.ErrMailInvalid) {
		t.Errorf("empty batch: %v", err)
	}
	for _, mb := range []string{"qa", "gen"} {
		if l, _ := s.ListMessages(ctx, mb); len(l) != 0 {
			t.Errorf("%s stored %d refused messages", mb, len(l))
		}
	}
}

func TestMail_AnswersStoredInIDOrder(t *testing.T) {
	s := qaStore(t)
	ctx := context.Background()
	m := sendQuestion(t, s)
	id1, id2 := m.ID+".1", m.ID+".2"
	got, err := s.AnswerMessage(ctx, m.ID, []domain.Answer{
		{ID: id2, Prompt: "B?", Text: "free", Author: "human"},
		{ID: id1, Prompt: "A?", Selected: []string{"x"}, Author: "human"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.Answer{
		{ID: id1, Prompt: "A?", Selected: []string{"x"}, Author: "human"},
		{ID: id2, Prompt: "B?", Selected: []string{}, Text: "free", Author: "human"},
	}
	back, _ := s.GetMessage(ctx, m.ID)
	if !reflect.DeepEqual(got.Answers, want) || !reflect.DeepEqual(back.Answers, want) || !back.Answered() {
		t.Fatalf("answers: returned %+v, stored %+v", got.Answers, back.Answers)
	}
	if _, err := s.AnswerMessage(ctx, m.ID, want); !errors.Is(err, ports.ErrMailExists) {
		t.Errorf("second answer: %v", err)
	}
	plain := mustSend(t, s, "@gen", "plain")
	if _, err := s.AnswerMessage(ctx, plain.ID, want); !errors.Is(err, ports.ErrMailNotFound) {
		t.Errorf("answer plain: %v", err)
	}
	if _, err := s.AnswerMessage(ctx, "nope", want); !errors.Is(err, ports.ErrMailNotFound) {
		t.Errorf("answer unknown message: %v", err)
	}
	m2 := sendQuestion(t, s)
	if _, err := s.AnswerMessage(ctx, m2.ID, []domain.Answer{{ID: "zz"}}); !errors.Is(err, ports.ErrMailInvalid) {
		t.Errorf("unknown question id: %v", err)
	}
	if g, _ := s.GetMessage(ctx, m2.ID); g.Answered() {
		t.Error("refused answers marked the message answered")
	}
}

func TestMail_AnsweredIsSeparateFromRead(t *testing.T) {
	s := qaStore(t)
	ctx := context.Background()
	read := sendQuestion(t, s)
	if _, err := s.ReadMailbox(ctx, "qa"); err != nil {
		t.Fatal(err)
	}
	g, _ := s.GetMessage(ctx, read.ID)
	if !g.Read() || g.Answered() || len(g.Answers) != 0 {
		t.Fatalf("after read: read=%v answered=%v", g.Read(), g.Answered())
	}
	unread := sendQuestion(t, s)
	answers := []domain.Answer{{ID: unread.ID + ".1", Text: "a"}, {ID: unread.ID + ".2", Text: "b"}}
	if _, err := s.AnswerMessage(ctx, unread.ID, answers); err != nil {
		t.Fatal(err)
	}
	g, _ = s.GetMessage(ctx, unread.ID)
	if g.Read() || !g.Answered() {
		t.Fatalf("after answer: read=%v answered=%v", g.Read(), g.Answered())
	}
	if err := s.MarkUnread(ctx, unread.ID); err != nil {
		t.Fatal(err)
	}
	if g, _ = s.GetMessage(ctx, unread.ID); !g.Answered() || len(g.Answers) != 2 {
		t.Fatalf("MarkUnread cleared answers: %+v", g)
	}
}

func TestMail_MigrationKeepsOldRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	s, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	mustMailbox(t, s, "gen", domain.MailboxGeneral, "@gen")
	m := mustSend(t, s, "@gen", "old")
	// Rebuild the table as it was before the question columns.
	for _, q := range []string{
		`ALTER TABLE mail_messages DROP COLUMN questions`,
		`ALTER TABLE mail_messages DROP COLUMN answers`,
		`ALTER TABLE mail_messages DROP COLUMN answered_at`,
	} {
		if _, err := s.write.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	s, err = NewStore(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s.Close()
	g, err := s.GetMessage(context.Background(), m.ID)
	if err != nil || g.Subject != "old" || g.Questions != nil || g.Answered() {
		t.Fatalf("old row = %+v, %v", g, err)
	}
}

func TestMail_Attachments(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	mustMailbox(t, s, "a", domain.MailboxGeneral, "@a")
	atts := []domain.MailAttachment{{Name: "x.txt", Size: 3, Ref: "r1/x.txt"}, {Name: "y.bin", Size: 0, Ref: "r2/y.bin"}}
	with, err := s.SendMessage(ctx, "@a", human, "with", "b", false, nil, atts...)
	if err != nil {
		t.Fatal(err)
	}
	other, _ := s.SendMessage(ctx, "@a", human, "other", "b", false, nil, domain.MailAttachment{Name: "z", Size: 1, Ref: "r3/z"})
	plain := mustSend(t, s, "@a", "plain")

	got, _ := s.GetMessage(ctx, with.ID)
	if len(got.Attachments) != 2 || got.Attachments[0] != atts[0] || got.Attachments[1] != atts[1] {
		t.Errorf("attachments = %+v", got.Attachments)
	}
	if p, _ := s.GetMessage(ctx, plain.ID); len(p.Attachments) != 0 {
		t.Errorf("plain message has attachments: %+v", p.Attachments)
	}
	list, _ := s.ListMessages(ctx, "a")
	if len(list) != 3 || len(list[0].Attachments) != 2 {
		t.Errorf("list attachments lost: %+v", list)
	}
	read, _ := s.ReadMailbox(ctx, "a")
	if len(read[0].Attachments) != 2 {
		t.Errorf("read attachments lost")
	}
	if err := s.DeleteMessage(ctx, with.ID); err != nil {
		t.Fatal(err)
	}
	if o, _ := s.GetMessage(ctx, other.ID); len(o.Attachments) != 1 {
		t.Errorf("deleting one message touched another's attachments: %+v", o.Attachments)
	}
}

func TestMail_ReplyToQAMailboxRefused(t *testing.T) {
	s := qaStore(t)
	ctx := context.Background()
	m := sendQuestion(t, s)
	_, err := s.ReplyToMessage(ctx, m.ID, human, "", "plain reply", false)
	if !errors.Is(err, ports.ErrMailInvalid) {
		t.Fatalf("reply to qa = %v, want ErrMailInvalid", err)
	}
	if !strings.Contains(err.Error(), "cloche mail answer") {
		t.Errorf("error %q does not point at cloche mail answer", err)
	}
	got, err := s.GetMessage(ctx, m.ID)
	if err != nil || got.ReplyID != "" {
		t.Errorf("original after refused reply = %+v, %v", got, err)
	}
	if l, _ := s.ListMessages(ctx, "qa"); len(l) != 1 {
		t.Errorf("qa mailbox holds %d messages, want 1", len(l))
	}
}

func TestMail_ListUnansweredRequests(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	mustMailbox(t, s, "ops", domain.MailboxGeneral, "@ops", "@oncall")
	mustMailbox(t, s, "dev", domain.MailboxGeneral, "@dev")
	send := func(addr, subj string, expects bool) domain.MailMessage {
		m, err := s.SendMessage(ctx, addr, agent, subj, "body", expects, nil)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	if got, err := s.ListUnansweredRequests(ctx); err != nil || len(got) != 0 {
		t.Fatalf("empty = %v, %v", got, err)
	}
	q1 := send("@ops", "deploy?", true)
	send("@ops", "fyi", false)
	q2 := send("@oncall", "page?", true)
	q3 := send("@dev", "merge?", true)
	if _, err := s.ReadMailbox(ctx, "ops"); err != nil { // read still counts
		t.Fatal(err)
	}

	got, err := s.ListUnansweredRequests(ctx)
	if err != nil {
		t.Fatal(err)
	}
	type row struct{ Mailbox, ID, Subject string }
	var rows []row
	for _, r := range got {
		if r.SentAt.IsZero() {
			t.Errorf("SentAt unset: %+v", r)
		}
		rows = append(rows, row{r.Mailbox, r.ID, r.Subject})
	}
	want := []row{{"dev", q3.ID, "merge?"}, {"ops", q1.ID, "deploy?"}, {"ops", q2.ID, "page?"}}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("got %+v, want %+v", rows, want)
	}

	if _, err := s.ReplyToMessage(ctx, q1.ID, human, "re", "yes", false); err != nil {
		t.Fatal(err)
	}
	got, _ = s.ListUnansweredRequests(ctx)
	if len(got) != 2 || got[1].ID != q2.ID {
		t.Fatalf("after reply: %+v", got)
	}
}

func TestMail_UnreadCounts(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	mustMailbox(t, s, "ops", domain.MailboxGeneral, "@ops", "@oncall")
	mustMailbox(t, s, "dev", domain.MailboxGeneral, "@dev")
	mustMailbox(t, s, "idle", domain.MailboxGeneral, "@idle")
	a := mustSend(t, s, "@ops", "a")
	mustSend(t, s, "@oncall", "b")
	mustSend(t, s, "@dev", "c")

	counts := func() map[string]int {
		c, err := s.UnreadCounts(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if got, want := counts(), map[string]int{"ops": 2, "dev": 1}; !reflect.DeepEqual(got, want) {
		t.Fatalf("counts = %v, want %v (empty mailboxes are absent)", got, want)
	}
	counts() // querying marks nothing read
	if got := counts(); got["ops"] != 2 {
		t.Fatalf("query marked mail read: %v", got)
	}
	if _, err := s.ReadMailbox(ctx, "ops"); err != nil {
		t.Fatal(err)
	}
	if got, want := counts(), map[string]int{"dev": 1}; !reflect.DeepEqual(got, want) {
		t.Fatalf("after read = %v, want %v", got, want)
	}
	if err := s.MarkUnread(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if got, want := counts(), map[string]int{"ops": 1, "dev": 1}; !reflect.DeepEqual(got, want) {
		t.Fatalf("after MarkUnread = %v, want %v", got, want)
	}
}

func TestMail_MailboxSummaries(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	mustMailbox(t, s, "ops", domain.MailboxGeneral, "@ops", "@oncall")
	mustMailbox(t, s, "dev", domain.MailboxGeneral, "@dev")
	mustMailbox(t, s, "idle", domain.MailboxGeneral, "@idle")
	mustSend(t, s, "@ops", "first")
	mustSend(t, s, "@oncall", "second")
	mustSend(t, s, "@dev", "only")

	get := func() map[string]ports.MailboxSummary {
		t.Helper()
		got, err := s.MailboxSummaries(ctx)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]ports.MailboxSummary{}
		for _, x := range got {
			m[x.Mailbox] = x
		}
		return m
	}
	got := get()
	if got["ops"].Unread != 2 || got["ops"].NewestSubject != "second" {
		t.Fatalf("ops = %+v", got["ops"])
	}
	if got["dev"].Unread != 1 || got["dev"].NewestSubject != "only" {
		t.Fatalf("dev = %+v", got["dev"])
	}
	if idle := got["idle"]; idle.Unread != 0 || idle.NewestSubject != "" {
		t.Fatalf("idle = %+v", idle)
	}
	get() // marks nothing read
	if get()["ops"].Unread != 2 {
		t.Fatal("summaries marked mail read")
	}
	if _, err := s.ReadMailbox(ctx, "ops"); err != nil {
		t.Fatal(err)
	}
	if got := get()["ops"]; got.Unread != 0 || got.NewestSubject != "second" {
		t.Fatalf("after read, ops = %+v (read mail still has a newest subject)", got)
	}
}

// sent_at is RFC3339Nano text with trailing zeros trimmed, so "…05Z" sorts
// after "…05.1Z" as text; the newest subject must follow time, not text.
func TestMail_MailboxSummaries_NewestSubjectFractionalSecond(t *testing.T) {
	s := newMailStore(t)
	mustMailbox(t, s, "ops", domain.MailboxGeneral, "@ops")
	at := func(ts string) {
		t.Helper()
		v, err := time.Parse(time.RFC3339Nano, ts)
		if err != nil {
			t.Fatal(err)
		}
		s.mailNow = func() time.Time { return v }
	}
	newest := func() string {
		t.Helper()
		got, err := s.MailboxSummaries(context.Background())
		if err != nil || len(got) != 1 {
			t.Fatalf("MailboxSummaries = %v, %v", got, err)
		}
		return got[0].NewestSubject
	}

	at("2026-01-01T12:00:05Z")
	mustSend(t, s, "@ops", "whole")
	at("2026-01-01T12:00:05.1Z")
	mustSend(t, s, "@ops", "frac")
	if got := newest(); got != "frac" {
		t.Fatalf("whole then fractional: newest = %q, want frac", got)
	}

	at("2026-01-01T12:00:15.1Z")
	mustSend(t, s, "@ops", "frac2")
	at("2026-01-01T12:00:15Z")
	mustSend(t, s, "@ops", "whole2")
	if got := newest(); got != "frac2" {
		t.Fatalf("fractional then older whole: newest = %q, want frac2", got)
	}
}

func rowCount(t *testing.T, s *Store, q string, args ...any) int {
	t.Helper()
	var n int
	if err := s.read.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestDeleteMailbox_EmptyFreesNameAndAddresses(t *testing.T) {
	ctx := context.Background()
	s := newMailStore(t)
	mustMailbox(t, s, "proj", domain.MailboxGeneral, "@proj", "@proj-alt")
	res, err := s.DeleteMailbox(ctx, "proj", false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Messages != 0 {
		t.Errorf("messages = %d", res.Messages)
	}
	if l, _ := s.ListMailboxes(ctx); len(l) != 1 {
		t.Errorf("mailboxes left: %+v", l)
	}
	if _, err := s.ResolveAddress(ctx, "@proj"); !errors.Is(err, ports.ErrMailNotFound) {
		t.Errorf("address still resolves: %v", err)
	}
	mustMailbox(t, s, "proj", domain.MailboxGeneral, "@proj", "@proj-alt")
	if _, err := s.DeleteMailbox(ctx, "nope", false); !errors.Is(err, ports.ErrMailNotFound) {
		t.Errorf("unknown: %v", err)
	}
}

func TestDeleteMailbox_NonEmptyRefusedWithCount(t *testing.T) {
	ctx := context.Background()
	s := newMailStore(t)
	mustMailbox(t, s, "proj", domain.MailboxGeneral, "@proj", "@proj-alt")
	mustSend(t, s, "@proj", "one")
	mustSend(t, s, "@proj", "two")
	mustSend(t, s, "@proj-alt", "three")
	_, err := s.DeleteMailbox(ctx, "proj", false)
	var ne *ports.MailboxNotEmptyError
	if !errors.As(err, &ne) || ne.Messages != 3 || ne.Name != "proj" {
		t.Fatalf("err = %v", err)
	}
	if l, _ := s.ListMessages(ctx, "proj"); len(l) != 3 {
		t.Errorf("messages after refusal = %d", len(l))
	}
	if _, err := s.GetMailbox(ctx, "proj"); err != nil {
		t.Errorf("mailbox gone after refusal: %v", err)
	}
}

func TestDeleteMailbox_ForceRemovesEverythingOfThatMailboxOnly(t *testing.T) {
	ctx := context.Background()
	s := newMailStore(t)
	mustMailbox(t, s, "proj", domain.MailboxGeneral, "@proj")
	mustMailbox(t, s, "ask", domain.MailboxQA, "@ask")
	mustMailbox(t, s, "other", domain.MailboxGeneral, "@other")
	att := domain.MailAttachment{Name: "x.txt", Size: 3, Ref: "r1/x.txt"}
	first, err := s.SendMessage(ctx, "@proj", human, "s", "b", true, nil, att)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReplyToMessage(ctx, first.ID, agent, "re", "b", false); err != nil {
		t.Fatal(err)
	}
	q, err := s.SendMessage(ctx, "@ask", agent, "q", "b", false, qaBatch())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AnswerMessage(ctx, q.ID, []domain.Answer{{ID: q.ID + ".1", Prompt: "A?", Selected: []string{"x"}, Author: "human"}, {ID: q.ID + ".2", Prompt: "B?", Text: "t", Author: "human"}}); err != nil {
		t.Fatal(err)
	}
	keep, err := s.SendMessage(ctx, "@other", human, "keep", "b", false, nil, domain.MailAttachment{Name: "k", Size: 1, Ref: "k/k"})
	if err != nil {
		t.Fatal(err)
	}

	res, err := s.DeleteMailbox(ctx, "proj", true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Messages != 2 || len(res.Attachments) != 1 || res.Attachments[0] != att {
		t.Errorf("result = %+v", res)
	}
	if _, err := s.GetMailbox(ctx, "proj"); !errors.Is(err, ports.ErrMailNotFound) {
		t.Errorf("mailbox: %v", err)
	}
	if n := rowCount(t, s, `SELECT COUNT(*) FROM mail_messages WHERE address = '@proj'`); n != 0 {
		t.Errorf("messages left: %d", n)
	}
	if n := rowCount(t, s, `SELECT COUNT(*) FROM mail_attachments WHERE message_id = ?`, first.ID); n != 0 {
		t.Errorf("attachments left: %d", n)
	}
	if n := rowCount(t, s, `SELECT COUNT(*) FROM mailbox_addresses WHERE mailbox = 'proj'`); n != 0 {
		t.Errorf("addresses left: %d", n)
	}
	// the other mailboxes are untouched, including the answered question
	if _, err := s.GetMessage(ctx, keep.ID); err != nil {
		t.Errorf("other message: %v", err)
	}
	if got, err := s.GetMessage(ctx, q.ID); err != nil || len(got.Answers) != 2 {
		t.Errorf("qa message: %+v %v", got, err)
	}
	if n := rowCount(t, s, `SELECT COUNT(*) FROM mail_attachments`); n != 1 {
		t.Errorf("attachment rows = %d, want the other mailbox's 1", n)
	}
	// deleting the answered mailbox with force removes its answers with it
	if _, err := s.DeleteMailbox(ctx, "ask", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetMessage(ctx, q.ID); !errors.Is(err, ports.ErrMailNotFound) {
		t.Errorf("answered message survived: %v", err)
	}
}

func TestMail_ListUnansweredRequests_QAAnswered(t *testing.T) {
	s := qaStore(t)
	ctx := context.Background()
	q := sendQuestion(t, s) // expects a reply
	gen, err := s.SendMessage(ctx, "@gen", agent, "deploy?", "", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	ids := func() []string {
		got, err := s.ListUnansweredRequests(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range got {
			out = append(out, r.ID)
		}
		return out
	}
	if got := ids(); !reflect.DeepEqual(got, []string{gen.ID, q.ID}) && !reflect.DeepEqual(got, []string{q.ID, gen.ID}) {
		t.Fatalf("before answering: %v", got)
	}
	if _, err := s.AnswerMessage(ctx, q.ID, []domain.Answer{
		{ID: q.ID + ".1", Prompt: "A?", Selected: []string{"x"}, Author: "human"},
		{ID: q.ID + ".2", Prompt: "B?", Text: "free", Author: "human"},
	}); err != nil {
		t.Fatal(err)
	}
	if got := ids(); !reflect.DeepEqual(got, []string{gen.ID}) {
		t.Fatalf("after answering the qa message: %v", got)
	}
}

// An unanswered question batch counts as unread in the summary even after it
// was read, and stops counting once it is answered and read.
func TestMail_MailboxSummaries_UnansweredBatchCountsAsUnread(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	if err := s.CreateMailbox(ctx, domain.Mailbox{Name: "qa", Type: domain.MailboxQA, Addresses: []string{"@qa"}}); err != nil {
		t.Fatal(err)
	}
	batch := domain.QuestionBatch{Title: "T", Questions: []domain.Question{{Prompt: "One?"}}}
	m, err := s.SendMessage(ctx, "@qa", domain.Sender{Human: "ann"}, "T", "", false, &batch)
	if err != nil {
		t.Fatal(err)
	}
	unread := func() int {
		t.Helper()
		got, err := s.MailboxSummaries(ctx)
		if err != nil || len(got) != 1 {
			t.Fatalf("MailboxSummaries = %v, %v", got, err)
		}
		return got[0].Unread
	}
	if err := s.MarkRead(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	if n := unread(); n != 1 {
		t.Fatalf("read but unanswered: unread = %d, want 1", n)
	}
	if _, err := s.AnswerMessage(ctx, m.ID, []domain.Answer{{ID: m.ID + ".1", Other: "yes", Author: "human"}}); err != nil {
		t.Fatal(err)
	}
	if n := unread(); n != 0 {
		t.Fatalf("answered and read: unread = %d, want 0", n)
	}
}
