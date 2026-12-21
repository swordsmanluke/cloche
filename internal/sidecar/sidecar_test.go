package sidecar

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The checksums compiled into the daemon are those of the files in the source
// tree. After a deliberate change run `go generate ./internal/sidecar`.
func TestCompiledSumsMatchTheFiles(t *testing.T) {
	files := Files()
	got := map[string]string{}
	for p, data := range files {
		got[p] = Sum(data)
	}
	assert.Equal(t, got, Expected(), "run: go generate ./internal/sidecar")
	assert.Equal(t, Paths(), sortedKeys(got))
}

func sortedKeys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

// The real files, read from the source tree, verify against the compiled-in
// table, and every file the Dockerfile COPYs is in the table.
func TestRealFilesVerify(t *testing.T) {
	fsys := fstest.MapFS{}
	for p, data := range Files() {
		fsys[p] = &fstest.MapFile{Data: data}
	}
	assert.Empty(t, VerifyInputs(fsys, Expected()))
	for _, src := range DockerfileSources(Files()["Dockerfile"]) {
		assert.Contains(t, Expected(), src, "COPY source %s is not pinned", src)
	}
	assert.NotEmpty(t, DockerfileSources(Files()["Dockerfile"]))
}

// The Dockerfile is small and pulls nothing but a digest-pinned base.
func TestDockerfilePinsEverythingItPulls(t *testing.T) {
	df := string(Files()["Dockerfile"])
	digest := regexp.MustCompile(`@sha256:[0-9a-f]{64}`)
	froms := 0
	for _, line := range strings.Split(df, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		switch strings.ToUpper(f[0]) {
		case "FROM":
			froms++
			assert.True(t, f[1] == "scratch" || digest.MatchString(f[1]), "FROM %s is not pinned by digest", f[1])
		case "ADD":
			t.Errorf("ADD is not allowed: %s", line)
		case "RUN":
			for _, bad := range []string{"curl", "wget", "apt", "apk", "go get", "go install", "git clone", "pip"} {
				assert.NotContains(t, line, bad, "RUN must not fetch anything")
			}
		}
	}
	assert.Equal(t, 2, froms)
	assert.Contains(t, df, "FROM scratch")
}

func oneByteOff(data []byte) []byte {
	out := append([]byte{}, data...)
	out[len(out)/2] ^= 1
	return out
}

func memFS() fstest.MapFS {
	fsys := fstest.MapFS{}
	for p, data := range Files() {
		fsys[p] = &fstest.MapFile{Data: append([]byte{}, data...)}
	}
	return fsys
}

// One changed byte in any file is a mismatch naming the file and both sums.
func TestVerifyInputs_OneByteChangeNamesFileAndBothSums(t *testing.T) {
	for p, data := range Files() {
		fsys := memFS()
		fsys[p] = &fstest.MapFile{Data: oneByteOff(data)}
		ms := VerifyInputs(fsys, Expected())
		require.Len(t, ms, 1, p)
		msg := Mismatches(ms).Error()
		assert.Contains(t, msg, p)
		assert.Contains(t, msg, Expected()[p])
		assert.Contains(t, msg, Sum(oneByteOff(data)))
	}
}

func TestVerifyInputs_MissingAndExtraFiles(t *testing.T) {
	fsys := memFS()
	delete(fsys, "main.go")
	ms := VerifyInputs(fsys, Expected())
	require.Len(t, ms, 1)
	assert.Equal(t, "main.go", ms[0].Path)
	assert.Contains(t, ms[0].Error(), Expected()["main.go"])

	// A COPY of a file nobody pinned.
	fsys = memFS()
	df := string(Files()["Dockerfile"]) + "\nCOPY extra.sh /extra.sh\n"
	fsys["Dockerfile"] = &fstest.MapFile{Data: []byte(df)}
	fsys["extra.sh"] = &fstest.MapFile{Data: []byte("x")}
	var paths []string
	for _, m := range VerifyInputs(fsys, Expected()) {
		paths = append(paths, m.Path)
	}
	assert.Contains(t, paths, "Dockerfile")
	assert.Contains(t, paths, "extra.sh")

	// A stray file in the context that is not COPYd is refused too.
	fsys = memFS()
	fsys["stray.txt"] = &fstest.MapFile{Data: []byte("x")}
	ms = VerifyInputs(fsys, Expected())
	require.Len(t, ms, 1)
	assert.Equal(t, "stray.txt", ms[0].Path)
}

func goodInfo() ImageInfo {
	return ImageInfo{ID: "sha256:abc", Labels: Labels(Expected())}
}

func TestVerifyImage(t *testing.T) {
	require.NoError(t, VerifyImage(goodInfo(), Expected(), "sha256:abc"))

	wrong := goodInfo()
	wrong.Labels[LabelPrefix+"main.go"] = strings.Repeat("0", 64)
	err := VerifyImage(wrong, Expected(), "sha256:abc")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "main.go")
	assert.Contains(t, err.Error(), Expected()["main.go"])

	missing := goodInfo()
	delete(missing.Labels, LabelPrefix+"Dockerfile")
	err = VerifyImage(missing, Expected(), "sha256:abc")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Dockerfile")

	err = VerifyImage(goodInfo(), Expected(), "sha256:def")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "image id")
	assert.Contains(t, err.Error(), "sha256:abc")
	assert.Contains(t, err.Error(), "sha256:def")

	assert.Error(t, VerifyImage(goodInfo(), Expected(), ""), "an image the daemon did not record is refused")
}

// fakeDocker answers image inspect (not found until built) and logs calls.
type fakeDocker struct {
	calls  []string
	built  bool
	id     string
	labels map[string]string
}

func (f *fakeDocker) run(ctx context.Context, args ...string) (string, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	switch args[0] {
	case "build":
		f.built = true
		f.labels = map[string]string{}
		for i, a := range args {
			if a == "--label" {
				k, v, _ := strings.Cut(args[i+1], "=")
				f.labels[k] = v
			}
		}
		return "", nil
	case "image":
		if !f.built {
			return "", fmt.Errorf("no such image")
		}
		lb := "{"
		first := true
		for k, v := range f.labels {
			if !first {
				lb += ","
			}
			first = false
			lb += fmt.Sprintf("%q:%q", k, v)
		}
		lb += "}"
		return fmt.Sprintf(`[{"Id":%q,"Config":{"Labels":%s}}]`, f.id, lb), nil
	}
	return "", nil
}

func (f *fakeDocker) saw(prefix string) bool {
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func TestEnsure_BuildsWithLabelsThenReusesTheRecordedImage(t *testing.T) {
	root := t.TempDir()
	f := &fakeDocker{id: "sha256:img1"}
	img, err := Ensure(context.Background(), f.run, root, Expected())
	require.NoError(t, err)
	assert.Equal(t, "sha256:img1", img.ID)
	assert.True(t, f.saw("build "))
	for p, s := range Expected() {
		assert.Equal(t, s, f.labels[LabelPrefix+p], "build sets the checksum labels")
	}
	// The context is on disk, readable.
	_, err = os.Stat(filepath.Join(img.Dir, "Dockerfile"))
	require.NoError(t, err)

	// Second time: no build.
	f.calls = nil
	_, err = Ensure(context.Background(), f.run, root, Expected())
	require.NoError(t, err)
	assert.False(t, f.saw("build "))

	// The image was swapped for another under the same tag: refused.
	f.id = "sha256:evil"
	_, err = Ensure(context.Background(), f.run, root, Expected())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "image id")
}

// A tampered file on disk: nothing is built or started, the error names it.
func TestEnsure_TamperedFileRunsNoDocker(t *testing.T) {
	root := t.TempDir()
	dir := Dir(root)
	require.NoError(t, WriteMissing(dir))
	df := filepath.Join(dir, "Dockerfile")
	data, _ := os.ReadFile(df)
	require.NoError(t, os.WriteFile(df, append(data, '#'), 0o644))

	f := &fakeDocker{id: "x"}
	_, err := Ensure(context.Background(), f.run, root, Expected())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Dockerfile")
	assert.Contains(t, err.Error(), Expected()["Dockerfile"])
	assert.Contains(t, err.Error(), Sum(append(data, '#')))
	assert.Empty(t, f.calls, "no docker command at all")

	// WriteMissing does not heal it.
	require.NoError(t, WriteMissing(dir))
	after, _ := os.ReadFile(df)
	assert.Equal(t, append(data, '#'), after)
}

// There is no way to skip the check: Ensure and VerifyInputs take no option,
// and the daemon has no flag or config key for it.
func TestNoWayToSkipTheCheck(t *testing.T) {
	ty := reflect.TypeOf(Ensure)
	assert.Equal(t, 4, ty.NumIn(), "Ensure(ctx, docker, root, expected) has no skip parameter")
	assert.Equal(t, 2, reflect.TypeOf(VerifyInputs).NumIn())
	out, err := exec_gitGrep(t)
	require.NoError(t, err)
	assert.Empty(t, out, "no skip/insecure/no-verify option for the sidecar check")
}

// lockedDocker wraps fakeDocker with a mutex and a slow build.
type lockedDocker struct {
	mu sync.Mutex
	f  *fakeDocker
}

func (l *lockedDocker) run(ctx context.Context, args ...string) (string, error) {
	if args[0] == "build" {
		time.Sleep(100 * time.Millisecond)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.f.run(ctx, args...)
}

func (l *lockedDocker) builds() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, c := range l.f.calls {
		if strings.HasPrefix(c, "build ") {
			n++
		}
	}
	return n
}

func TestEnsure_ConcurrentFirstRunsBuildOnceAndBothSucceed(t *testing.T) {
	root := t.TempDir()
	d := &lockedDocker{f: &fakeDocker{id: "sha256:img1"}}
	var wg sync.WaitGroup
	imgs := make([]*Image, 2)
	errs := make([]error, 2)
	for i := range imgs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			imgs[i], errs[i] = Ensure(context.Background(), d.run, root, Expected())
		}()
	}
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	assert.Equal(t, imgs[0].ID, imgs[1].ID)
	assert.Equal(t, 1, d.builds())

	img, err := Ensure(context.Background(), d.run, root, Expected())
	require.NoError(t, err)
	assert.Equal(t, 1, d.builds())
	rec, err := os.ReadFile(filepath.Join(root, "image-id-"+filepath.Base(img.Dir)))
	require.NoError(t, err)
	assert.Equal(t, "sha256:img1", strings.TrimSpace(string(rec)))
}

func TestEnsure_HoldsAFileLockUnderRoot(t *testing.T) {
	root := t.TempDir()
	f, err := os.OpenFile(LockFile(root), os.O_CREATE|os.O_RDWR, 0o644)
	require.NoError(t, err)
	defer f.Close()
	require.NoError(t, syscall.Flock(int(f.Fd()), syscall.LOCK_EX))

	d := &lockedDocker{f: &fakeDocker{id: "sha256:img1"}}
	done := make(chan error, 1)
	go func() {
		_, err := Ensure(context.Background(), d.run, root, Expected())
		done <- err
	}()
	select {
	case <-done:
		t.Fatal("Ensure finished while the lock was held")
	case <-time.After(200 * time.Millisecond):
	}
	assert.Equal(t, 0, d.builds())
	require.NoError(t, syscall.Flock(int(f.Fd()), syscall.LOCK_UN))
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("Ensure did not proceed after release")
	}
	assert.Equal(t, 1, d.builds())

	// Cancellation while waiting.
	require.NoError(t, syscall.Flock(int(f.Fd()), syscall.LOCK_EX))
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err = Ensure(ctx, d.run, root, Expected())
	require.Error(t, err)
}

func TestBuiltInMatchesCompiledChecksums(t *testing.T) {
	for _, r := range Check(BuiltIn(), Expected()) {
		if !r.OK {
			t.Errorf("%s: want %s, got %s", r.Path, r.Want, r.Got)
		}
	}
}
