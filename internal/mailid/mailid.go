// Package mailid carries a step's identity from its mail commands (clo mail,
// and cloche mail inside a host step) to the daemon as gRPC metadata. Only
// the run id and an optional step hint travel; the daemon looks up the rest.
package mailid

import (
	"context"

	"google.golang.org/grpc/metadata"
)

const (
	RunKey  = "x-cloche-run-id"
	StepKey = "x-cloche-step"
)

// Outgoing returns ctx with the run identity attached. An empty runID leaves
// ctx alone: the caller is a human.
func Outgoing(ctx context.Context, runID, step string) context.Context {
	if runID == "" {
		return ctx
	}
	md := metadata.Pairs(RunKey, runID)
	if step != "" {
		md.Append(StepKey, step)
	}
	return metadata.NewOutgoingContext(ctx, md)
}
