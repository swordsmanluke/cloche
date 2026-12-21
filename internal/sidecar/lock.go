package sidecar

import (
	"context"
	"os"
	"path/filepath"
	"time"
)

// LockFile is the file under the sidecar root that Ensure holds (flock) while
// it checks, builds and records the image, so that concurrent runs and
// `cloche network build` never race on the image and its id record.
func LockFile(root string) string { return filepath.Join(root, "ensure.lock") }

// inProcess serialises Ensure calls within this process. A channel rather than
// a sync.Mutex so that waiting honours ctx.
var inProcess = make(chan struct{}, 1)

// lock takes the in-process slot and the file lock; the returned func releases both.
func lock(ctx context.Context, root string) (func(), error) {
	select {
	case inProcess <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		<-inProcess
		return nil, err
	}
	f, err := os.OpenFile(LockFile(root), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		<-inProcess
		return nil, err
	}
	for {
		held, err := tryFlock(f)
		if err == nil && held {
			break
		}
		if err != nil {
			f.Close()
			<-inProcess
			return nil, err
		}
		select {
		case <-ctx.Done():
			f.Close()
			<-inProcess
			return nil, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
	return func() {
		// Closing the file drops the flock anyway, so errors here are harmless.
		funlock(f)
		f.Close()
		<-inProcess
	}, nil
}

// writeFileAtomic writes via a temp file and rename.
func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
