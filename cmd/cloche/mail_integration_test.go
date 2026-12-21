package main

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	grpcadapter "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/mailid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

var integrationMailKey = mailid.Key("integration-key")

// newMailDaemon runs a real gRPC server over the real sqlite store, in process.
func newMailDaemon(t *testing.T) pb.ClocheServiceClient {
	t.Helper()
	c, _ := newMailDaemonAddr(t)
	return c
}

// newMailDaemonAddr is newMailDaemon that also listens on loopback, returning
// the address for CLOCHE_ADDR so code that dials for itself reaches it.
func newMailDaemonAddr(t *testing.T) (pb.ClocheServiceClient, string) {
	t.Helper()
	return newMailDaemonAddrOpts(t)
}

// newMailDaemonAddrOpts dials with extra options, e.g. the identity interceptors.
func newMailDaemonAddrOpts(t *testing.T, dialOpts ...grpc.DialOption) (pb.ClocheServiceClient, string) {
	t.Helper()
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	srv := grpcadapter.NewClocheServer(store, nil)
	srv.SetMailStore(store)
	srv.SetMailKey(integrationMailKey)
	srv.SetMailAttachmentDir(filepath.Join(t.TempDir(), "mail-attachments"))

	lis := bufconn.Listen(1 << 20)
	gs := grpc.NewServer()
	pb.RegisterClocheServiceServer(gs, srv)
	go gs.Serve(lis)
	t.Cleanup(gs.Stop)
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go gs.Serve(tcp)

	conn, err := grpc.NewClient("passthrough:///bufnet", append([]grpc.DialOption{
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials())}, dialOpts...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return pb.NewClocheServiceClient(conn), tcp.Addr().String()
}

func mail(t *testing.T, c pb.ClocheServiceClient, args ...string) string {
	t.Helper()
	var out strings.Builder
	if err := mailCommand(mailid.OutgoingHuman(context.Background(), integrationMailKey.HumanProof()), c, args, strings.NewReader(""), &out, "lucas"); err != nil {
		t.Fatalf("mail %v: %v", args, err)
	}
	return out.String()
}

func mustContain(t *testing.T, step, out string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(out, w) {
			t.Errorf("%s: output missing %q:\n%s", step, w, out)
		}
	}
}

func TestMailAgainstDaemon_Sequence(t *testing.T) {
	c := newMailDaemon(t)

	mustContain(t, "create", mail(t, c, "create", "ops", "--address", "@ops", "--address", "@oncall"), "ops")
	mustContain(t, "boxes", mail(t, c, "boxes"), "ops", "general", "@ops", "@oncall")
	mustContain(t, "empty list", mail(t, c, "list", "ops"), "no messages")

	mail(t, c, "send", "@ops", "--subject", "first", "--body", "body one")
	mail(t, c, "send", "@oncall", "--subject", "second", "--body", "body two", "--expects-reply")
	list := mail(t, c, "list", "ops")
	mustContain(t, "list", list, "first", "second", "lucas", "unread")

	// list did not mark anything read: check still returns both.
	check1 := mail(t, c, "check", "ops")
	mustContain(t, "check 1", check1, "first", "body one", "second", "body two")
	if strings.Index(check1, "first") > strings.Index(check1, "second") {
		t.Errorf("check not oldest first:\n%s", check1)
	}

	// Twice in a row returns the messages once.
	check2 := mail(t, c, "check", "ops")
	mustContain(t, "check 2", check2, "no new mail")
	if strings.Contains(check2, "body one") || strings.Contains(check2, "first") {
		t.Errorf("second check repeated messages:\n%s", check2)
	}
	mustContain(t, "list after check", mail(t, c, "list", "ops"), "read")

	id := firstID(t, mail(t, c, "list", "ops"))
	mustContain(t, "show", mail(t, c, "show", id), "first", "body one", "lucas")

	mustContain(t, "reply", mail(t, c, "reply", id, "--body", "answer"), "sent")
	mustContain(t, "show replied", mail(t, c, "show", id), "Reply:")

	// unread puts a message back.
	mustContain(t, "unread", mail(t, c, "unread", id), id)
	check3 := mail(t, c, "check", "ops")
	mustContain(t, "check 3", check3, "first", "body one")
	if strings.Contains(check3, "body two") {
		t.Errorf("check 3 repeated another message:\n%s", check3)
	}

	mustContain(t, "delete", mail(t, c, "delete", id), id)
	var out strings.Builder
	if err := mailCommand(mailid.OutgoingHuman(context.Background(), integrationMailKey.HumanProof()), c, []string{"show", id}, strings.NewReader(""), &out, "lucas"); err == nil {
		t.Error("show after delete: no error")
	}
}

// firstID returns the id in the first row of a "list" output.
func firstID(t *testing.T, list string) string {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(list), "\n")
	if len(lines) < 2 {
		t.Fatalf("list has no rows:\n%s", list)
	}
	return strings.Fields(lines[1])[0]
}

// TestMailAgainstDaemon_StepAccess runs a step's mail commands against a real
// daemon: the workflow's mail block is read from the project's files and the
// run is looked up in the store.
func TestMailAgainstDaemon_StepAccess(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	srv := grpcadapter.NewClocheServer(store, nil)
	srv.SetMailStore(store)
	srv.SetMailKey(integrationMailKey)
	lis := bufconn.Listen(1 << 20)
	gs := grpc.NewServer()
	pb.RegisterClocheServiceServer(gs, srv)
	go gs.Serve(lis)
	t.Cleanup(gs.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	c := pb.NewClocheServiceClient(conn)

	projectDir := filepath.Join(t.TempDir(), "proj")
	os.MkdirAll(filepath.Join(projectDir, ".cloche"), 0o755)
	os.WriteFile(filepath.Join(projectDir, ".cloche", "dev.cloche"), []byte(`workflow dev {
  mail {
    send = ["x"]
  }
  step build {
    run = "true"
    results = [done]
  }
  build:done -> done
}
`), 0o644)
	if err := store.CreateRun(context.Background(), &domain.Run{ID: "run-1", WorkflowName: "dev", State: domain.RunStateRunning,
		ActiveSteps: []string{"build"}, ProjectDir: projectDir, TaskID: "task-1"}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"proj", "x", "y"} {
		mail(t, c, "create", n)
	}
	mail(t, c, "send", "@proj", "--subject", "for the project", "--body", "hello")

	stepMail := func(args ...string) (string, error) {
		var out strings.Builder
		ctx := mailid.Outgoing(context.Background(), "run-1", "", integrationMailKey.RunSecret("run-1"))
		err := mailCommand(ctx, c, args, strings.NewReader(""), &out, "step")
		return out.String(), err
	}

	if _, err := stepMail("send", "@x", "--subject", "s", "--body", "b"); err != nil {
		t.Fatal(err)
	}
	msgs, _ := store.ListMessages(context.Background(), "x")
	// the sender carries the task's daemon-minted address
	if len(msgs) != 1 || !domain.IsTaskAddress(msgs[0].Sender.Address) {
		t.Fatalf("stored = %+v", msgs)
	}
	if want := (domain.Sender{Project: "proj", Task: "task-1", Run: "run-1", Step: "build", Address: msgs[0].Sender.Address}); msgs[0].Sender != want {
		t.Fatalf("stored sender = %+v, want %+v", msgs[0].Sender, want)
	}
	_, err = stepMail("send", "@y", "--subject", "s", "--body", "b")
	if err == nil || !strings.Contains(err.Error(), "mail block") {
		t.Fatalf("send to unlisted: %v", err)
	}
	out, err := stepMail("check", "proj")
	if err != nil || !strings.Contains(out, "for the project") {
		t.Fatalf("check project: %q, %v", out, err)
	}
	if _, err := stepMail("check", "y"); err == nil || !strings.Contains(err.Error(), "mail block") {
		t.Fatalf("check unlisted: %v", err)
	}
}

func TestMailAgainstDaemon_AttachmentOutlivesRunDir(t *testing.T) {
	c := newMailDaemon(t)
	mail(t, c, "create", "ops", "--address", "@ops")

	run := t.TempDir()
	payload := bytes.Repeat([]byte("log line\n"), 1<<19) // ~4.5 MB: more than one gRPC message default
	os.WriteFile(filepath.Join(run, "result.log"), payload, 0o644)
	out := mail(t, c, "send", "@ops", "--subject", "done", "--body", "see log", "--attach", filepath.Join(run, "result.log"))
	id := strings.Fields(out)[1]
	if err := os.RemoveAll(run); err != nil {
		t.Fatal(err)
	}

	mustContain(t, "show", mail(t, c, "show", id), "result.log", "bytes")
	dst := filepath.Join(t.TempDir(), "copy.log")
	mail(t, c, "show", id, "--attachment", "result.log", "--out", dst)
	if got, _ := os.ReadFile(dst); !bytes.Equal(got, payload) {
		t.Errorf("retrieved %d bytes, want %d identical", len(got), len(payload))
	}
}

func TestMailAgainstDaemon_UnsafeAttachmentRefused(t *testing.T) {
	c := newMailDaemon(t)
	mail(t, c, "create", "ops", "--address", "@ops")
	run := t.TempDir()
	target := filepath.Join(run, "real.txt")
	os.WriteFile(target, []byte("x"), 0o644)
	link := filepath.Join(run, "sneaky.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Skip(err)
	}
	var out strings.Builder
	err := mailCommand(mailid.OutgoingHuman(context.Background(), integrationMailKey.HumanProof()), c, []string{"send", "@ops", "--subject", "s", "--body", "b", "--attach", target, "--attach", link},
		strings.NewReader(""), &out, "lucas")
	if err == nil || !strings.Contains(err.Error(), "sneaky.txt") {
		t.Fatalf("want an error naming sneaky.txt, got %v", err)
	}
	mustContain(t, "list", mail(t, c, "list", "ops"), "no messages")
}

// A spoofed call over a real connection is refused: no credential, a run id
// alone, and another run's secret; the right secret and the human proof pass.
func TestMailDaemon_RefusesSpoofedCallers(t *testing.T) {
	c := newMailDaemon(t)
	mail(t, c, "create", "secret")
	send := func(ctx context.Context) error {
		_, err := c.SendMail(ctx, &pb.SendMailRequest{Address: "@secret", Subject: "s", Sender: &pb.MailSender{Human: "x"}})
		return err
	}
	bg := context.Background()
	for name, ctx := range map[string]context.Context{
		"no metadata":      bg,
		"run id only":      mailid.Outgoing(bg, "run-1", "", ""),
		"other run secret": mailid.Outgoing(bg, "run-1", "", integrationMailKey.RunSecret("run-2")),
		"bad human proof":  mailid.OutgoingHuman(bg, "nope"),
	} {
		if status.Code(send(ctx)) != codes.Unauthenticated {
			t.Errorf("%s: not refused", name)
		}
	}
	if err := send(mailid.OutgoingHuman(bg, integrationMailKey.HumanProof())); err != nil {
		t.Fatalf("human: %v", err)
	}
}

func TestMailAgainstDaemon_AttachmentDownloadNeedsCredential(t *testing.T) {
	c := newMailDaemon(t)
	mail(t, c, "create", "ops", "--address", "@ops")
	src := filepath.Join(t.TempDir(), "r.log")
	if err := os.WriteFile(src, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	id := strings.Fields(mail(t, c, "send", "@ops", "--subject", "d", "--body", "b", "--attach", src))[1]

	dst := filepath.Join(t.TempDir(), "copy.log")
	var out strings.Builder
	err := mailCommand(context.Background(), c, []string{"show", id, "--attachment", "r.log", "--out", dst}, strings.NewReader(""), &out, "lucas")
	if err == nil {
		t.Fatal("download without a credential succeeded")
	}
	if _, serr := os.Stat(dst); serr == nil {
		t.Error("a file was left behind")
	}
}

func TestMailAgainstDaemon_AttachmentDownloadWithInterceptors(t *testing.T) {
	proof := func() string { return integrationMailKey.HumanProof() }
	getenv := func(string) string { return "" }
	c, _ := newMailDaemonAddrOpts(t,
		grpc.WithChainUnaryInterceptor(mailIdentityInterceptor(getenv, proof)),
		grpc.WithChainStreamInterceptor(mailIdentityStreamInterceptor(getenv, proof)))
	mail(t, c, "create", "ops", "--address", "@ops")
	src := filepath.Join(t.TempDir(), "r.log")
	if err := os.WriteFile(src, []byte("the bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	id := strings.Fields(mail(t, c, "send", "@ops", "--subject", "d", "--body", "b", "--attach", src))[1]

	dst := filepath.Join(t.TempDir(), "copy.log")
	var out strings.Builder
	if err := mailCommand(context.Background(), c, []string{"show", id, "--attachment", "r.log", "--out", dst}, strings.NewReader(""), &out, "lucas"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != "the bytes" {
		t.Fatalf("downloaded %q, %v", got, err)
	}
}
