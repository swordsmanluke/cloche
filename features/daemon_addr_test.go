package features_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// unreachableDaemonAddr is where every cloche, clo and cloche-agent binary a
// test runs dials unless the test points it at its own daemon. Port 1 on the
// loopback is never listening, so a stray `cloche init` cannot register a
// project or create a mailbox on the developer's live daemon.
const unreachableDaemonAddr = "127.0.0.1:1"

// withDaemonAddr returns env with CLOCHE_ADDR set to unreachableDaemonAddr,
// unless env already names an address. Use it for every explicit environment
// handed to a binary (an env that does not start from os.Environ()).
func withDaemonAddr(env []string) []string {
	for _, kv := range env {
		if strings.HasPrefix(kv, "CLOCHE_ADDR=") {
			return env
		}
	}
	return append(env, "CLOCHE_ADDR="+unreachableDaemonAddr)
}

// isolateDaemonAddr makes this process's own environment unreachable-by-default
// so commands that inherit it (cmd.Env nil, or built from os.Environ()) never
// reach the default daemon address. A test that wants a daemon appends its own
// CLOCHE_ADDR after os.Environ(); the last entry wins.
func isolateDaemonAddr() {
	os.Setenv("CLOCHE_ADDR", unreachableDaemonAddr)
}

func TestDaemonAddrIsolated(t *testing.T) {
	if got := os.Getenv("CLOCHE_ADDR"); got != unreachableDaemonAddr {
		t.Fatalf("CLOCHE_ADDR = %q, want %q (TestMain must call isolateDaemonAddr)", got, unreachableDaemonAddr)
	}
	if env := withDaemonAddr([]string{"A=1"}); env[len(env)-1] != "CLOCHE_ADDR="+unreachableDaemonAddr {
		t.Errorf("withDaemonAddr did not add the address: %v", env)
	}
	own := []string{"CLOCHE_ADDR=10.0.0.1:9"}
	if env := withDaemonAddr(own); len(env) != 1 || env[0] != own[0] {
		t.Errorf("withDaemonAddr overrode a test's own address: %v", env)
	}
}

// TestNoExplicitEnvWithoutDaemonAddr is the guard: every place a test file
// sets the Env of a command (an `x.Env = ...` assignment or an `Env:` field in
// a literal) must derive it from os.Environ() or route it through
// withDaemonAddr, directly or through a helper or variable defined in the
// package, so a new test cannot silently fall back to the default daemon
// address. It reads the files with filepath.Glob and fails if it cannot.
func TestNoExplicitEnvWithoutDaemonAddr(t *testing.T) {
	names, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatalf("glob test files: %v", err)
	}
	if len(names) == 0 {
		t.Fatal("no *_test.go files found: the guard cannot check anything")
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, n := range names {
		f, err := parser.ParseFile(fset, n, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", n, err)
		}
		files = append(files, f)
	}
	for _, p := range envSitesWithoutDaemonAddr(fset, files, "daemon_addr_test.go") {
		t.Error(p)
	}
}

// TestEnvGuardDetectsUnsafeSites proves the guard flags what it must and
// accepts the derivations it allows.
func TestEnvGuardDetectsUnsafeSites(t *testing.T) {
	check := func(src string) []string {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "x_test.go", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		return envSitesWithoutDaemonAddr(fset, []*ast.File{f}, "")
	}
	bad := map[string]string{
		"assign":       `package p; func f() { cmd.Env = []string{"PATH=x"} }`,
		"field":        `package p; func f() { _ = &exec.Cmd{Env: []string{"A=1"}} }`,
		"tuple":        `package p; func f() { cmd.Dir, cmd.Env = d, env }`,
		"var":          `package p; func f() { env := []string{"A=1"}; cmd.Env = env }`,
		"helper":       `package p; func h() []string { return nil }; func f() { cmd.Env = h() }`,
		"mention only": `package p; var _ = "CLOCHE_ADDR"; func f() { cmd.Env = []string{"PATH=x"} }`,
	}
	for name, src := range bad {
		if len(check(src)) == 0 {
			t.Errorf("%s: guard accepted an unsafe Env site", name)
		}
	}
	good := map[string]string{
		"helper":  `package p; func f() { cmd.Env = withDaemonAddr([]string{"A=1"}) }`,
		"environ": `package p; func f() { cmd.Env = append(os.Environ(), "A=1") }`,
		"field":   `package p; func f() { _ = &exec.Cmd{Env: withDaemonAddr(nil)} }`,
		"var":     `package p; func f() { env := withDaemonAddr(nil); cmd.Env = env }`,
		"method":  `package p; func (w *W) env() []string { return withDaemonAddr(nil) }; func f() { cmd.Env = w.env("x") }`,
	}
	for name, src := range good {
		if p := check(src); len(p) != 0 {
			t.Errorf("%s: guard rejected a safe Env site: %v", name, p)
		}
	}
}

// envSitesWithoutDaemonAddr lists every Env assignment or `Env:` field in
// files whose value is not derived from os.Environ() or withDaemonAddr.
// skipFile names a file (base name) that is not checked.
func envSitesWithoutDaemonAddr(fset *token.FileSet, files []*ast.File, skipFile string) []string {
	funcs := map[string][]ast.Node{}   // func/method name -> bodies
	assigns := map[string][]ast.Expr{} // identifier or field name -> assigned values
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.FuncDecl:
				if x.Body != nil {
					funcs[x.Name.Name] = append(funcs[x.Name.Name], x.Body)
				}
			case *ast.AssignStmt:
				if len(x.Lhs) == len(x.Rhs) {
					for i, l := range x.Lhs {
						assigns[exprName(l)] = append(assigns[exprName(l)], x.Rhs[i])
					}
				}
			case *ast.ValueSpec:
				if len(x.Names) == len(x.Values) {
					for i, id := range x.Names {
						assigns[id.Name] = append(assigns[id.Name], x.Values[i])
					}
				}
			}
			return true
		})
	}
	var derived func(n ast.Node, seen map[string]bool) bool
	derived = func(n ast.Node, seen map[string]bool) bool {
		ok := false
		ast.Inspect(n, func(m ast.Node) bool {
			if ok {
				return false
			}
			switch x := m.(type) {
			case *ast.CallExpr:
				name := exprName(x.Fun)
				if name == "withDaemonAddr" || name == "Environ" {
					ok = true
					return false
				}
				if name != "" && !seen["f:"+name] {
					seen["f:"+name] = true
					for _, b := range funcs[name] {
						if derived(b, seen) {
							ok = true
						}
					}
				}
			case *ast.Ident:
				if !seen["v:"+x.Name] {
					seen["v:"+x.Name] = true
					for _, e := range assigns[x.Name] {
						if derived(e, seen) {
							ok = true
						}
					}
				}
			}
			return !ok
		})
		return ok
	}
	var problems []string
	report := func(pos token.Pos, v ast.Expr) {
		if !derived(v, map[string]bool{}) {
			problems = append(problems, fset.Position(pos).String()+
				": command Env is not derived from os.Environ() or withDaemonAddr(...)")
		}
	}
	for _, f := range files {
		if skipFile != "" && filepath.Base(fset.Position(f.Pos()).Filename) == skipFile {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.AssignStmt:
				if len(x.Lhs) == len(x.Rhs) {
					for i, l := range x.Lhs {
						if sel, ok := l.(*ast.SelectorExpr); ok && sel.Sel.Name == "Env" {
							report(l.Pos(), x.Rhs[i])
						}
					}
				}
			case *ast.KeyValueExpr:
				if id, ok := x.Key.(*ast.Ident); ok && id.Name == "Env" {
					report(x.Pos(), x.Value)
				}
			}
			return true
		})
	}
	return problems
}

// exprName is the trailing identifier of an identifier, selector or call.
func exprName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return x.Sel.Name
	}
	return ""
}
