package mailid

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/grpc/metadata"
)

func TestRunSecretsDifferPerRunAndVerify(t *testing.T) {
	k := Key("k1")
	a, b := k.RunSecret("run-1"), k.RunSecret("run-2")
	if a == "" || b == "" || a == b {
		t.Fatalf("secrets %q %q", a, b)
	}
	if !k.VerifyRun("run-1", a) || k.VerifyRun("run-2", a) || k.VerifyRun("run-1", "") || k.VerifyRun("run-1", b) {
		t.Fatal("verify")
	}
	if Key("k2").VerifyRun("run-1", a) {
		t.Fatal("other key verified")
	}
	if k.VerifyRun("run-1", k.HumanProof()) || k.VerifyHuman(a) {
		t.Fatal("human proof and run secret are interchangeable")
	}
	if !k.VerifyHuman(k.HumanProof()) || k.VerifyHuman("") {
		t.Fatal("human verify")
	}
}

func TestEmptyKeyVerifiesNothing(t *testing.T) {
	var k Key
	if k.VerifyHuman("") || k.VerifyRun("r", "") || k.RunSecret("r") != "" {
		t.Fatal("empty key accepted")
	}
}

func TestLoadOrCreateKeyPersists(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "mail-key")
	k1, err := LoadOrCreateKey(p)
	if err != nil || len(k1) == 0 {
		t.Fatal(k1, err)
	}
	k2, _ := LoadOrCreateKey(p)
	if string(k1) != string(k2) {
		t.Fatal("key changed")
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
}

func TestRunEnvIssuesSecretPerRun(t *testing.T) {
	SetProcessKey(Key("k"))
	defer SetProcessKey(Key(nil))
	e1, e2 := RunEnv("run-1"), RunEnv("run-2")
	if len(e1) != 1 || len(e2) != 1 || e1[0] == e2[0] || e1[0] != SecretEnv+"="+Key("k").RunSecret("run-1") {
		t.Fatalf("%v %v", e1, e2)
	}
	SetProcessKey(Key(nil))
	if RunEnv("run-1") != nil {
		t.Fatal("secret issued without a key")
	}
}

func TestIdentify(t *testing.T) {
	human := func() string { return "proof" }
	cases := []struct {
		name                       string
		run, step, secret          string
		wantRun, wantSecret, wantH string
	}{
		{"step", "r1", "b", "s", "r1", "s", ""},
		{"step without secret sends none", "r1", "", "", "r1", "", ""},
		{"host human", "", "", "", "", "", "proof"},
	}
	for _, c := range cases {
		ctx := Identify(context.Background(), c.run, c.step, c.secret, human)
		md, _ := metadata.FromOutgoingContext(ctx)
		get := func(k string) string {
			if v := md.Get(k); len(v) > 0 {
				return v[0]
			}
			return ""
		}
		if get(RunKey) != c.wantRun || get(SecretKey) != c.wantSecret || get(HumanKey) != c.wantH {
			t.Errorf("%s: %v", c.name, md)
		}
	}
	// A step never reads the human proof.
	Identify(context.Background(), "r1", "", "s", func() string { t.Error("human proof read inside a step"); return "" })
}
