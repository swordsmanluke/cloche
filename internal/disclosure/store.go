package disclosure

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// FileStore keeps the last notice hash of each project in a JSON file.
type FileStore struct {
	Path string
	mu   sync.Mutex
}

func (f *FileStore) load() map[string]string {
	m := map[string]string{}
	if data, err := os.ReadFile(f.Path); err == nil {
		_ = json.Unmarshal(data, &m)
	}
	return m
}

func (f *FileStore) Last(project string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.load()[project]
}

func (f *FileStore) Set(project, hash string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.load()
	m[project] = hash
	data, _ := json.MarshalIndent(m, "", "  ") // a map[string]string always marshals
	// Best effort: if the write fails the notice is merely shown again next run.
	_ = os.MkdirAll(filepath.Dir(f.Path), 0o755)
	_ = os.WriteFile(f.Path, data, 0o644)
}
