// Package mailid carries a caller's identity from its mail commands (clo mail,
// and cloche mail on the host) to the daemon as gRPC metadata, and checks it
// there.
//
// Two proofs exist, both derived from one daemon-held Key that lives in a
// 0600 file on the host and is never given to a container:
//
//   - a run secret, HMAC(key, run id), handed to each run's steps in
//     CLOCHE_RUN_SECRET. A request naming run X is accepted only with X's
//     secret, so a step cannot speak for another run.
//   - a human proof, HMAC(key, "human"), which cloche sends from the host
//     when it is not inside a step. A request with neither proof is refused.
package mailid

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"google.golang.org/grpc/metadata"
)

const (
	RunKey    = "x-cloche-run-id"
	StepKey   = "x-cloche-step"
	SecretKey = "x-cloche-run-secret"
	HumanKey  = "x-cloche-human"

	// SecretEnv is the environment variable carrying a run's secret.
	SecretEnv = "CLOCHE_RUN_SECRET"
)

// Key is the daemon's mail signing key. The zero value verifies nothing.
type Key []byte

func (k Key) mac(msg string) string {
	m := hmac.New(sha256.New, k)
	m.Write([]byte(msg))
	return hex.EncodeToString(m.Sum(nil))
}

// RunSecret is the secret of run runID. Empty for an empty key or run id.
func (k Key) RunSecret(runID string) string {
	if len(k) == 0 || runID == "" {
		return ""
	}
	return k.mac("run:" + runID)
}

// HumanProof is what a host-side human caller presents.
func (k Key) HumanProof() string {
	if len(k) == 0 {
		return ""
	}
	return k.mac("human")
}

func equal(want, got string) bool {
	return want != "" && subtle.ConstantTimeCompare([]byte(want), []byte(got)) == 1
}

// VerifyRun reports whether secret is runID's secret, in constant time.
func (k Key) VerifyRun(runID, secret string) bool { return equal(k.RunSecret(runID), secret) }

// VerifyHuman reports whether proof is the human proof, in constant time.
func (k Key) VerifyHuman(proof string) bool { return equal(k.HumanProof(), proof) }

// LoadOrCreateKey reads the key file at path, creating it (0600, random) when
// absent.
func LoadOrCreateKey(path string) (Key, error) {
	if data, err := os.ReadFile(path); err == nil {
		k := strings.TrimSpace(string(data))
		if k == "" {
			return nil, fmt.Errorf("mail key %s is empty", path)
		}
		return Key(k), nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	enc := hex.EncodeToString(raw)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) { // lost a race with another starter
			return LoadOrCreateKey(path)
		}
		return nil, err
	}
	defer f.Close()
	if _, err := f.WriteString(enc + "\n"); err != nil {
		return nil, err
	}
	return Key(enc), nil
}

// LoadKey reads an existing key file (the human CLI never creates one).
func LoadKey(path string) (Key, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	k := strings.TrimSpace(string(data))
	if k == "" {
		return nil, fmt.Errorf("mail key %s is empty", path)
	}
	return Key(k), nil
}

var processKey atomic.Value // Key

// SetProcessKey installs the key the daemon process uses to issue run secrets
// to the steps it starts.
func SetProcessKey(k Key) { processKey.Store(k) }

// RunEnv is the environment entry giving a step of runID its secret; nil when
// no key is installed.
func RunEnv(runID string) []string {
	k, _ := processKey.Load().(Key)
	if s := k.RunSecret(runID); s != "" {
		return []string{SecretEnv + "=" + s}
	}
	return nil
}

// Outgoing returns ctx with a step's identity attached. An empty runID leaves
// ctx alone. Without a secret the daemon will refuse the call.
func Outgoing(ctx context.Context, runID, step, secret string) context.Context {
	if runID == "" {
		return ctx
	}
	md := metadata.Pairs(RunKey, runID)
	if secret != "" {
		md.Append(SecretKey, secret)
	}
	if step != "" {
		md.Append(StepKey, step)
	}
	return metadata.NewOutgoingContext(ctx, md)
}

// OutgoingHuman returns ctx carrying the human proof.
func OutgoingHuman(ctx context.Context, proof string) context.Context {
	if proof == "" {
		return ctx
	}
	return metadata.NewOutgoingContext(ctx, metadata.Pairs(HumanKey, proof))
}

// Identify builds the outgoing context for a command: a step (runID set)
// presents its run secret; anything else presents the human proof, which is
// read lazily so a step never touches the key file.
func Identify(ctx context.Context, runID, step, secret string, humanProof func() string) context.Context {
	if runID != "" {
		return Outgoing(ctx, runID, step, secret)
	}
	if humanProof == nil {
		return ctx
	}
	return OutgoingHuman(ctx, humanProof())
}
