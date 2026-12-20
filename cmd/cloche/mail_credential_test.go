package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/mailid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

func outgoingVia(t *testing.T, env map[string]string, proof func() string) metadata.MD {
	t.Helper()
	var got metadata.MD
	inv := func(ctx context.Context, _ string, _, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
		got, _ = metadata.FromOutgoingContext(ctx)
		return nil
	}
	ic := mailIdentityInterceptor(func(k string) string { return env[k] }, proof)
	if err := ic(context.Background(), "/m", nil, nil, nil, inv); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestInterceptor_HumanProofWithoutRunID(t *testing.T) {
	md := outgoingVia(t, nil, func() string { return "proof" })
	if v := md.Get(mailid.HumanKey); len(v) != 1 || v[0] != "proof" {
		t.Fatalf("human proof = %v", v)
	}
}

func TestInterceptor_RunCredentialNeverReadsKey(t *testing.T) {
	env := map[string]string{"CLOCHE_RUN_ID": "r1", "CLOCHE_STEP": "s", mailid.SecretEnv: "sec"}
	md := outgoingVia(t, env, func() string { t.Fatal("key read in a step"); return "" })
	if v := md.Get(mailid.RunKey); len(v) != 1 || v[0] != "r1" {
		t.Fatalf("run id = %v", v)
	}
	if v := md.Get(mailid.SecretKey); len(v) != 1 || v[0] != "sec" {
		t.Fatalf("secret = %v", v)
	}
	if len(md.Get(mailid.HumanKey)) != 0 {
		t.Fatal("step sent human proof")
	}
}

func TestInterceptor_KeepsExistingCredential(t *testing.T) {
	var got metadata.MD
	inv := func(ctx context.Context, _ string, _, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
		got, _ = metadata.FromOutgoingContext(ctx)
		return nil
	}
	ctx := mailid.OutgoingHuman(context.Background(), "mine")
	ic := mailIdentityInterceptor(func(string) string { return "" }, func() string { return "other" })
	if err := ic(ctx, "/m", nil, nil, nil, inv); err != nil {
		t.Fatal(err)
	}
	if v := got.Get(mailid.HumanKey); len(v) != 1 || v[0] != "mine" {
		t.Fatalf("human = %v", v)
	}
}

// The cloche helpers dial the daemon themselves; with only the mail key on
// disk they must authenticate as the human.
func TestMailHelpersAuthenticateAgainstDaemon(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLOCHE_RUN_ID", "")
	keyPath := config.MailKeyPath()
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, []byte(string(integrationMailKey)), 0o600); err != nil {
		t.Fatal(err)
	}
	c, addr := newMailDaemonAddr(t)
	t.Setenv("CLOCHE_ADDR", addr)

	if err := createMailbox("proj"); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := createMailbox("proj"); err != errMailboxExists {
		t.Fatalf("second create = %v, want errMailboxExists", err)
	}
	name, typ, err := lookupMailboxFunc("proj")
	if err != nil || name != "proj" || typ != "general" {
		t.Fatalf("lookup = %q %q %v", name, typ, err)
	}
	known, ok := knownMailboxNamesFunc()
	if !ok || !known["proj"] {
		t.Fatalf("known = %v %v", known, ok)
	}
	if mailboxLookupFunc() == nil {
		t.Fatal("validate's mailbox lookup is nil")
	}

	mail(t, c, "send", "@proj", "--subject", "hi", "--body", "b")
	conn, err := dialDaemon()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var out bytes.Buffer
	printUnreadMail(context.Background(), pb.NewClocheServiceClient(conn), &out)
	mustContain(t, "status mail", out.String(), "Unread mail:", "proj: 1")
}

// main() builds its own daemon connection; run the real main() in a child
// process (status) and check the mail credential reaches the daemon.
func TestMainStatusShowsUnreadMail(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	keyPath := config.MailKeyPath()
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, []byte(string(integrationMailKey)), 0o600); err != nil {
		t.Fatal(err)
	}
	c, addr := newMailDaemonAddr(t)
	t.Setenv("CLOCHE_RUN_ID", "")
	t.Setenv("CLOCHE_ADDR", addr)
	if err := createMailbox("proj"); err != nil {
		t.Fatalf("create: %v", err)
	}
	mail(t, c, "send", "@proj", "--subject", "hi", "--body", "b")

	cmd := exec.Command(os.Args[0], "status")
	cmd.Env = append(os.Environ(), "CLOCHE_TEST_RUN_MAIN=1", "CLOCHE_ADDR="+addr, "HOME="+home, "CLOCHE_RUN_ID=")
	out, _ := cmd.CombinedOutput()
	mustContain(t, "cloche status", string(out), "Unread mail:", "proj: 1")
}

func streamOutgoing(t *testing.T, ctx context.Context, env map[string]string, proof func() string) metadata.MD {
	t.Helper()
	var got metadata.MD
	st := func(ctx context.Context, _ *grpc.StreamDesc, _ *grpc.ClientConn, _ string, _ ...grpc.CallOption) (grpc.ClientStream, error) {
		got, _ = metadata.FromOutgoingContext(ctx)
		return nil, nil
	}
	ic := mailIdentityStreamInterceptor(func(k string) string { return env[k] }, proof)
	if _, err := ic(ctx, &grpc.StreamDesc{}, nil, "/m", st); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestStreamInterceptor_HumanProofWithoutRunID(t *testing.T) {
	md := streamOutgoing(t, context.Background(), nil, func() string { return "proof" })
	if v := md.Get(mailid.HumanKey); len(v) != 1 || v[0] != "proof" {
		t.Fatalf("human proof = %v", v)
	}
}

func TestStreamInterceptor_RunCredentialNeverReadsKey(t *testing.T) {
	env := map[string]string{"CLOCHE_RUN_ID": "r1", "CLOCHE_STEP": "s", mailid.SecretEnv: "sec"}
	md := streamOutgoing(t, context.Background(), env, func() string { t.Fatal("key read in a step"); return "" })
	if v := md.Get(mailid.RunKey); len(v) != 1 || v[0] != "r1" {
		t.Fatalf("run id = %v", v)
	}
}

func TestStreamInterceptor_KeepsExistingCredentialAndOtherMetadata(t *testing.T) {
	ctx := metadata.AppendToOutgoingContext(mailid.OutgoingHuman(context.Background(), "mine"), "x-other", "v")
	md := streamOutgoing(t, ctx, nil, func() string { return "other" })
	if v := md.Get(mailid.HumanKey); len(v) != 1 || v[0] != "mine" {
		t.Fatalf("human = %v", v)
	}
	if v := md.Get("x-other"); len(v) != 1 || v[0] != "v" {
		t.Fatalf("other = %v", v)
	}
}
