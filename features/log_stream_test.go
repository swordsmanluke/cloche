package features_test

import (
	"context"

	grpclib "google.golang.org/grpc"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
)

// logStream collects what StreamLogs (the handler behind `cloche logs`) sends.
type logStream struct {
	grpclib.ServerStream
	entries []*pb.LogEntry
}

func (l *logStream) Send(e *pb.LogEntry) error { l.entries = append(l.entries, e); return nil }
func (l *logStream) Context() context.Context  { return context.Background() }
