package docker

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/swordsmanluke/cloche/internal/ports"
)

var credentialKeyRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// loadCredentialEnv reads every *.env file directly under dir (not
// subdirectories) in sorted filename order and returns their variables as
// KEY=VALUE pairs. A variable set in several files keeps the value of the
// last file. Lines are dotenv: KEY=VALUE, optional "export " prefix, matching
// surrounding quotes stripped, blank lines and # comments skipped. A missing
// dir is not an error. Errors name the file and line, never the line's text.
// Nothing is cached: each call reads the files as they are now.
func loadCredentialEnv(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading credentials dir %s: %w", dir, err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".env") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	var order []string
	vals := map[string]string{}
	for _, name := range names {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("opening credentials file %s: %w", name, err)
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for n := 1; sc.Scan(); n++ {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
			k, v, ok := strings.Cut(line, "=")
			k = strings.TrimSpace(k)
			if !ok || !credentialKeyRE.MatchString(k) {
				f.Close()
				return nil, fmt.Errorf("credentials file %s line %d: not a KEY=VALUE line", name, n)
			}
			v = strings.TrimSpace(v)
			if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
				v = v[1 : len(v)-1]
			}
			if _, seen := vals[k]; !seen {
				order = append(order, k)
			}
			vals[k] = v
		}
		err = sc.Err()
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("reading credentials file %s: %w", name, err)
		}
	}
	out := make([]string, 0, len(order))
	for _, k := range order {
		out = append(out, k+"="+vals[k])
	}
	return out, nil
}

// credentialEnvFile loads the project's .cloche/credentials/*.env from the
// live project dir and writes the variables to a 0600 temp file for
// `docker create --env-file`, so the values stay off the host's process list.
// It returns an empty path when there is nothing to pass. The caller must call
// cleanup (never nil) once docker create has returned. Env-file values are the
// lowest layer: docker lets any -e of the same name override them.
func credentialEnvFile(cfg ports.ContainerConfig) (path string, cleanup func(), err error) {
	cleanup = func() {}
	root := runsMountRoot(cfg)
	if root == "" {
		return "", cleanup, nil
	}
	vars, err := loadCredentialEnv(filepath.Join(root, ".cloche", "credentials"))
	if err != nil || len(vars) == 0 {
		return "", cleanup, err
	}
	f, err := os.CreateTemp("", "cloche-env-*")
	if err != nil {
		return "", cleanup, fmt.Errorf("creating credentials env file: %w", err)
	}
	cleanup = func() { os.Remove(f.Name()) }
	if _, err := f.WriteString(strings.Join(vars, "\n") + "\n"); err != nil {
		f.Close()
		cleanup()
		return "", func() {}, fmt.Errorf("writing credentials env file: %w", err)
	}
	if err := f.Close(); err != nil {
		cleanup()
		return "", func() {}, fmt.Errorf("writing credentials env file: %w", err)
	}
	return f.Name(), cleanup, nil
}
