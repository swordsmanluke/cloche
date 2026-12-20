package main

import (
	"context"
	"sync"

	"github.com/swordsmanluke/cloche/internal/mailid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

// lazyHumanProof returns a function that reads the mail key at keyPath on
// first use and memoizes the human proof ("" when the key cannot be read). A
// step never calls it, so a step never touches the key file.
func lazyHumanProof(keyPath func() string) func() string {
	var once sync.Once
	var proof string
	return func() string {
		once.Do(func() {
			if k, err := mailid.LoadKey(keyPath()); err == nil {
				proof = k.HumanProof()
			}
		})
		return proof
	}
}

// mailIdentityInterceptor attaches the caller's mail credential to every RPC:
// the run credential inside a workflow step (CLOCHE_RUN_ID set), the human
// proof otherwise. Credentials already on the context are left alone, and any
// other outgoing metadata is kept.
func mailIdentityInterceptor(getenv func(string) string, humanProof func() string) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		existing, _ := metadata.FromOutgoingContext(ctx)
		if len(existing.Get(mailid.RunKey)) == 0 && len(existing.Get(mailid.HumanKey)) == 0 {
			id := mailid.Identify(context.Background(), getenv("CLOCHE_RUN_ID"), getenv("CLOCHE_STEP"), getenv(mailid.SecretEnv), humanProof)
			if md, ok := metadata.FromOutgoingContext(id); ok {
				for k, vs := range md {
					ctx = metadata.AppendToOutgoingContext(ctx, flatten(k, vs)...)
				}
			}
		}
		return invoker(ctx, method, req, reply, cc, opts...)
	}
}

func flatten(k string, vs []string) []string {
	out := make([]string, 0, 2*len(vs))
	for _, v := range vs {
		out = append(out, k, v)
	}
	return out
}
