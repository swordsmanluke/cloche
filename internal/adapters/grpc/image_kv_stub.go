package grpc

// fakeUnsetImageKV is the KV lookup production passes to
// resolveImageTemplate in this layer: it reports every key as unset, so a
// templated container { image } fails closed with the unset-key error before
// any container starts.
//
// TODO(wrapped_cloche-9v3.2): replace every use with a lookup into the run's
// real KV store (hostKVReader in internal/host/executor.go, the reader host
// prompt templates use). Uses: NewDaemonExecutor (DaemonExecutor.imageKV),
// the resume pre-start in resumeContainerRunWithPool, and launchAndTrack
// (both in server.go).
func fakeUnsetImageKV(string) (string, bool) { return "", false }
