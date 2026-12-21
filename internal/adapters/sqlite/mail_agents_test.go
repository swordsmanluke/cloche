package sqlite

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

func TestAgentsMailbox_ExistsOnceAfterOpen(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	mb, err := s.GetMailbox(ctx, domain.AgentsMailbox)
	if err != nil || mb.Type != domain.MailboxGeneral {
		t.Fatalf("agents = %+v, %v", mb, err)
	}
	if err := migrateMail(s.write); err != nil { // a second ensure changes nothing
		t.Fatal(err)
	}
	boxes, _ := s.ListMailboxes(ctx)
	n := 0
	for _, b := range boxes {
		if b.Name == domain.AgentsMailbox {
			n++
		}
	}
	if n != 1 {
		t.Errorf("agents listed %d times", n)
	}
}

func TestAgentsMailbox_CannotBeCreatedOrDeleted(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	if err := s.CreateMailbox(ctx, domain.Mailbox{Name: "agents", Type: domain.MailboxGeneral, Addresses: []string{"@agents"}}); err == nil {
		t.Error("create agents: want refused")
	}
	if _, err := s.DeleteMailbox(ctx, "agents", true); !errors.Is(err, ports.ErrMailInvalid) {
		t.Errorf("delete agents: %v", err)
	}
}

func TestTaskAddress_OnePerTaskFromTheEntropySourceOnly(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	s.mailRand = bytes.NewReader(append(bytes.Repeat([]byte{1}, 16), bytes.Repeat([]byte{2}, 16)...))
	a, err := s.TaskAddress(ctx, "/p", "t-1")
	if err != nil {
		t.Fatal(err)
	}
	if string(a) != "01010101-0101-4101-8101-010101010101" {
		t.Errorf("address %s not taken from the reader", a)
	}
	again, _ := s.TaskAddress(ctx, "/p", "t-1")
	if again != a {
		t.Errorf("second run of the task got %s, want %s", again, a)
	}
	other, err := s.TaskAddress(ctx, "/p", "t-2")
	if err != nil || other == a {
		t.Errorf("another task: %s, %v", other, err)
	}
	if _, err := s.TaskAddress(ctx, "/p", ""); err == nil {
		t.Error("empty task id: want refused")
	}
	// the same task id in another project is another task
	if b, _ := s.TaskAddress(ctx, "/q", "t-1"); b == a || b == other {
		t.Error("same task id in another project shares an address")
	}
}

func TestTaskAddress_MailIsPerAddressAndResolvesToAgents(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	a, _ := s.TaskAddress(ctx, "/p", "t-1")
	b, _ := s.TaskAddress(ctx, "/p", "t-2")
	for _, to := range []domain.TaskAddress{a, a, b} {
		if _, err := s.SendMessage(ctx, string(to), human, "hi "+string(to)[:4], "x", false, nil); err != nil {
			t.Fatal(err)
		}
	}
	for addr, want := range map[domain.TaskAddress]int{a: 2, b: 1} {
		got, err := s.ListMessages(ctx, string(addr))
		if err != nil || len(got) != want {
			t.Fatalf("list %s = %d, %v; want %d", addr, len(got), err, want)
		}
		for _, m := range got {
			if m.Address != string(addr) {
				t.Errorf("message delivered to %s, recorded %s", addr, m.Address)
			}
		}
	}
	if mb, err := s.ResolveAddress(ctx, string(a)); err != nil || mb.Name != domain.AgentsMailbox {
		t.Errorf("resolve = %+v, %v", mb, err)
	}
	all, _ := s.ListMessages(ctx, domain.AgentsMailbox)
	if len(all) != 3 {
		t.Errorf("agents holds %d, want 3", len(all))
	}
	mb, _ := s.GetMailbox(ctx, domain.AgentsMailbox)
	if len(mb.Addresses) != 0 {
		t.Errorf("agents lists addresses %v: task addresses must not be listed", mb.Addresses)
	}
	// reading one task's address marks only its mail read
	got, err := s.ReadMailbox(ctx, string(a))
	if err != nil || len(got) != 2 {
		t.Fatalf("read a = %d, %v", len(got), err)
	}
	if left, _ := s.ReadMailbox(ctx, string(b)); len(left) != 1 {
		t.Errorf("b's mail was marked read by reading a: %d unread left", len(left))
	}
	if _, err := s.ListMessages(ctx, "ffffffff-ffff-4fff-8fff-ffffffffffff"); !errors.Is(err, ports.ErrMailNotFound) {
		t.Errorf("unknown task address: %v", err)
	}
}

func TestTaskAddress_SenderAddressAndReplyRouting(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	mustMailbox(t, s, "alerts", domain.MailboxGeneral, "@alerts")
	a, _ := s.TaskAddress(ctx, "/p", "t-1")
	from := domain.Sender{Project: "p", Task: "t-1", Run: "r1", Step: "s", Address: string(a)}
	m, err := s.SendMessage(ctx, "@alerts", from, "q", "b", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetMessage(ctx, m.ID)
	if got.Sender.Address != string(a) {
		t.Errorf("sender address = %q", got.Sender.Address)
	}
	// a step's reply goes to the original sender's address
	b, _ := s.TaskAddress(ctx, "/p", "t-2")
	replier := domain.Sender{Project: "p", Task: "t-2", Run: "r2", Step: "s", Address: string(b)}
	r, err := s.ReplyToMessage(ctx, m.ID, replier, "", "ans", false)
	if err != nil {
		t.Fatal(err)
	}
	if r.Address != string(a) || r.Thread != m.Thread {
		t.Errorf("reply delivered to %s thread %s; want %s in thread %s", r.Address, r.Thread, a, m.Thread)
	}
	if msgs, _ := s.ListMessages(ctx, string(a)); len(msgs) != 1 || msgs[0].ID != r.ID {
		t.Errorf("task a's mail = %v", ids(msgs))
	}
	// a human's message has no sender address
	h := mustSend(t, s, "@alerts", "from me")
	if h.Sender.Address != "" {
		t.Errorf("human sender address = %q", h.Sender.Address)
	}
}

func TestTaskAddress_ReplyToHumanMessageAtOwnAddressRefused(t *testing.T) {
	s := newMailStore(t)
	ctx := context.Background()
	a, _ := s.TaskAddress(ctx, "/p", "t-1")
	h, err := s.SendMessage(ctx, string(a), human, "ping", "b", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	step := domain.Sender{Project: "p", Task: "t-1", Run: "r1", Step: "s", Address: string(a)}
	_, err = s.ReplyToMessage(ctx, h.ID, step, "", "pong", false)
	if !errors.Is(err, ports.ErrMailInvalid) || !strings.Contains(err.Error(), "own address") {
		t.Fatalf("err = %v, want ErrMailInvalid naming the own address", err)
	}
	if msgs, _ := s.ListMessages(ctx, string(a)); len(msgs) != 1 {
		t.Errorf("task address has %d messages, want 1", len(msgs))
	}
	if got, _ := s.GetMessage(ctx, h.ID); got.ReplyID != "" {
		t.Errorf("original ReplyID = %q, want unreplied", got.ReplyID)
	}
	// a person can still answer it
	if _, err := s.ReplyToMessage(ctx, h.ID, human, "", "me", false); err != nil {
		t.Errorf("human reply: %v", err)
	}
}

func TestTaskAddress_SurvivesReopenAndFinishedRuns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.db")
	s, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	a, _ := s.TaskAddress(ctx, "/p", "t-1")
	mustSend2 := func(st *Store) {
		if _, err := st.SendMessage(ctx, string(a), human, "kept", "b", false, nil); err != nil {
			t.Fatal(err)
		}
	}
	mustSend2(s)
	s.Close()
	s, err = NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if again, _ := s.TaskAddress(ctx, "/p", "t-1"); again != a {
		t.Errorf("after reopen %s, want %s", again, a)
	}
	if msgs, _ := s.ListMessages(ctx, string(a)); len(msgs) != 1 {
		t.Errorf("mail after reopen: %d", len(msgs))
	}
	tasks, _ := s.ListTaskAddresses(ctx)
	if len(tasks) != 1 || tasks[0].TaskID != "t-1" || tasks[0].ProjectDir != "/p" {
		t.Errorf("tasks = %+v", tasks)
	}
}

func deliveryFixture(t *testing.T) (*Store, domain.Sender, string, domain.Sender, string) {
	t.Helper()
	s := qaStore(t)
	ctx := context.Background()
	a, _ := s.TaskAddress(ctx, "/p", "t-1")
	b, _ := s.TaskAddress(ctx, "/p", "t-2")
	from := domain.Sender{Project: "p", Task: "t-1", Run: "r1", Step: "s", Address: string(a)}
	other := domain.Sender{Project: "p", Task: "t-2", Run: "r2", Step: "s", Address: string(b)}
	return s, from, string(a), other, string(b)
}

func TestHumanReply_DeliveredToSendersTaskAddressOnce(t *testing.T) {
	s, from, a, _, b := deliveryFixture(t)
	ctx := context.Background()
	m, err := s.SendMessage(ctx, "@gen", from, "q", "b", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.ReplyToMessage(ctx, m.ID, domain.Sender{Human: "lucas"}, "", "do it", false)
	if err != nil {
		t.Fatal(err)
	}
	if orig, _ := s.GetMessage(ctx, m.ID); orig.ReplyID != r.ID {
		t.Errorf("original reply id = %q, want %q", orig.ReplyID, r.ID)
	}
	got, err := s.ReadMailbox(ctx, a)
	if err != nil || len(got) != 1 {
		t.Fatalf("read own address = %+v, %v", got, err)
	}
	if got[0].Thread != m.Thread || got[0].Body != "do it" || got[0].Sender.Human != "lucas" || got[0].Address != a {
		t.Errorf("delivered = %+v", got[0])
	}
	if again, _ := s.ReadMailbox(ctx, a); len(again) != 0 {
		t.Errorf("second read = %+v, want none", again)
	}
	if other, _ := s.ReadMailbox(ctx, b); len(other) != 0 {
		t.Errorf("another task saw %+v", other)
	}
}

func TestHumanAnswer_DeliveredToSendersTaskAddressWithAnswers(t *testing.T) {
	s, from, a, _, b := deliveryFixture(t)
	ctx := context.Background()
	q, err := s.SendMessage(ctx, "@qa", from, "ask", "", true, qaBatch())
	if err != nil {
		t.Fatal(err)
	}
	answers := []domain.Answer{
		{ID: q.Questions.Questions[0].ID, Prompt: "A?", Selected: []string{"x"}, Other: "or this", Text: "because zebra", Author: "lucas"},
		{ID: q.Questions.Questions[1].ID, Prompt: "B?", Selected: []string{}, Text: "plain", Author: "lucas"},
	}
	done, err := s.AnswerMessage(ctx, q.ID, answers)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadMailbox(ctx, a)
	if err != nil || len(got) != 1 {
		t.Fatalf("read own address = %+v, %v", got, err)
	}
	if got[0].Thread != q.Thread || !reflect.DeepEqual(got[0].Answers, done.Answers) || got[0].Sender.Human != "lucas" {
		t.Errorf("delivered = %+v, want answers %+v", got[0], done.Answers)
	}
	if again, _ := s.ReadMailbox(ctx, a); len(again) != 0 {
		t.Errorf("second read = %+v", again)
	}
	if other, _ := s.ReadMailbox(ctx, b); len(other) != 0 {
		t.Errorf("another task saw %+v", other)
	}
	// answering is still the reply; the answers are recorded once, on the question
	reqs, _ := s.ListUnansweredRequests(ctx)
	for _, r := range reqs {
		if r.ID == q.ID {
			t.Error("answered question still awaits a reply")
		}
	}
	for _, box := range []string{"qa", domain.AgentsMailbox} {
		msgs, _ := s.ListMessages(ctx, box)
		n := len(domain.SearchMail(msgs, "zebra"))
		want := 0
		if box == "qa" {
			want = 1
		}
		if n != want {
			t.Errorf("search in %s found %d hits, want %d", box, n, want)
		}
	}
}

func TestReplyAndAnswer_ToHumanSentMessageDeliverNothingExtra(t *testing.T) {
	s := qaStore(t)
	ctx := context.Background()
	h := domain.Sender{Human: "lucas"}
	g, _ := s.SendMessage(ctx, "@gen", h, "hi", "b", true, nil)
	if _, err := s.ReplyToMessage(ctx, g.ID, domain.Sender{Human: "sam"}, "", "re", false); err != nil {
		t.Fatal(err)
	}
	q, _ := s.SendMessage(ctx, "@qa", h, "ask", "", true, qaBatch())
	if _, err := s.AnswerMessage(ctx, q.ID, []domain.Answer{
		{ID: q.Questions.Questions[0].ID, Prompt: "A?", Text: "t"}, {ID: q.Questions.Questions[1].ID, Prompt: "B?", Text: "u"}}); err != nil {
		t.Fatal(err)
	}
	for box, want := range map[string]int{domain.AgentsMailbox: 0, "gen": 2, "qa": 1} {
		if msgs, _ := s.ListMessages(ctx, box); len(msgs) != want {
			t.Errorf("%s holds %d messages, want %d", box, len(msgs), want)
		}
	}
}

func TestHumanReply_ExpectsReply_ListedOnce(t *testing.T) {
	s, from, a, _, _ := deliveryFixture(t)
	ctx := context.Background()
	m, err := s.SendMessage(ctx, "@gen", from, "q", "b", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReplyToMessage(ctx, m.ID, domain.Sender{Human: "lucas"}, "", "and you?", true); err != nil {
		t.Fatal(err)
	}
	reqs, err := s.ListUnansweredRequests(ctx)
	if err != nil || len(reqs) != 1 {
		t.Fatalf("unanswered = %+v, %v; want exactly one", reqs, err)
	}
	got, err := s.ReadMailbox(ctx, a)
	if err != nil || len(got) != 1 || !got[0].ExpectsReply {
		t.Fatalf("step read = %+v, %v; want the copy still expecting a reply", got, err)
	}
	if reqs[0].ID != got[0].ID {
		t.Errorf("listed %q, want the delivered copy %q the step can answer", reqs[0].ID, got[0].ID)
	}
}
