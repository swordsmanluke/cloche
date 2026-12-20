package features_test

import (
	"fmt"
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
	fset := token.NewFileSet()
	// Each directory is its own package: identifiers and helpers resolve
	// within it only.
	for _, pattern := range []string{"*_test.go", "../cmd/cloche/*_test.go", "../test/integration/*_test.go"} {
		names, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatalf("glob %s: %v", pattern, err)
		}
		if len(names) == 0 {
			t.Fatalf("no files match %s: the guard cannot check anything", pattern)
		}
		var files []*ast.File
		for _, n := range names {
			f, err := parser.ParseFile(fset, n, nil, parser.ParseComments)
			if err != nil {
				t.Fatalf("parse %s: %v", n, err)
			}
			files = append(files, f)
		}
		for _, p := range envSitesWithoutDaemonAddr(fset, files, "daemon_addr_test.go") {
			t.Error(p)
		}
	}
}

// TestEnvGuardDetectsUnsafeSites proves the guard flags what it must and
// accepts the derivations it allows.
func TestEnvGuardDetectsUnsafeSites(t *testing.T) {
	check := func(src string) []string {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "x_test.go", src, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		return envSitesWithoutDaemonAddr(fset, []*ast.File{f}, "")
	}
	bad := map[string]string{
		"assign":           `package p; func f() { cmd.Env = []string{"PATH=x"} }`,
		"field":            `package p; func f() { _ = &exec.Cmd{Env: []string{"A=1"}} }`,
		"tuple":            `package p; func f() { cmd.Dir, cmd.Env = d, env }`,
		"var":              `package p; func f() { env := []string{"A=1"}; cmd.Env = env }`,
		"helper":           `package p; func h() []string { return nil }; func f() { cmd.Env = h() }`,
		"other func var":   `package p; func a() { env := withDaemonAddr(nil); _ = env }; func b() { env := []string{"A=1"}; cmd.Env = env }`,
		"other func field": `package p; func a() { x.Env = os.Environ() }; func b() { env := []string{"A=1"}; cmd.Env = env }`,
		"mention only":     `package p; var _ = "CLOCHE_ADDR"; func f() { cmd.Env = []string{"PATH=x"} }`,
	}
	for name, src := range bad {
		if len(check(src)) == 0 {
			t.Errorf("%s: guard accepted an unsafe Env site", name)
		}
	}
	good := map[string]string{
		"helper":    `package p; func f() { cmd.Env = withDaemonAddr([]string{"A=1"}) }`,
		"environ":   `package p; func f() { cmd.Env = append(os.Environ(), "A=1") }`,
		"field":     `package p; func f() { _ = &exec.Cmd{Env: withDaemonAddr(nil)} }`,
		"var":       `package p; func f() { env := withDaemonAddr(nil); cmd.Env = env }`,
		"annotated": "package p\nfunc f() {\n\t// daemon-addr:ok asserts on an empty env\n\tcmd.Env = []string{}\n}",
		"method":    `package p; func (w *W) env() []string { return withDaemonAddr(nil) }; func f() { cmd.Env = w.env("x") }`,
	}
	for name, src := range good {
		if p := check(src); len(p) != 0 {
			t.Errorf("%s: guard rejected a safe Env site: %v", name, p)
		}
	}
}

// daemonAddrOKMarker annotates an Env site that is deliberately not derived
// from os.Environ() or withDaemonAddr (for example a test that asserts on an
// empty environment). It goes on the site's line or the line above, followed
// by the reason.
const daemonAddrOKMarker = "daemon-addr:ok"

// envSitesWithoutDaemonAddr lists every Env assignment or `Env:` field in
// files whose value is not derived from os.Environ() or withDaemonAddr, or
// annotated with daemonAddrOKMarker. Identifiers resolve only within the
// enclosing top-level function (and package-level vars); a helper is looked
// up by name only when it is called, and then resolves in its own scope.
// skipFile names a file (base name) that is not checked.
func envSitesWithoutDaemonAddr(fset *token.FileSet, files []*ast.File, skipFile string) []string {
	type scope map[string][]ast.Expr // identifier or field name -> assigned values
	funcs := map[string][]*ast.FuncDecl{}
	scopes := map[ast.Node]scope{} // *ast.FuncDecl, or nil key for package level
	pkg := scope{}
	add := func(s scope, name string, v ast.Expr) { s[name] = append(s[name], v) }
	collect := func(s scope, root ast.Node) {
		ast.Inspect(root, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.AssignStmt:
				if len(x.Lhs) == len(x.Rhs) {
					for i, l := range x.Lhs {
						add(s, exprName(l), x.Rhs[i])
					}
				}
			case *ast.ValueSpec:
				if len(x.Names) == len(x.Values) {
					for i, id := range x.Names {
						add(s, id.Name, x.Values[i])
					}
				}
			}
			return true
		})
	}
	for _, f := range files {
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok {
				funcs[fd.Name.Name] = append(funcs[fd.Name.Name], fd)
				if fd.Body != nil {
					s := scope{}
					collect(s, fd.Body)
					scopes[fd] = s
				}
			} else {
				collect(pkg, d)
			}
		}
	}
	var derived func(n ast.Node, cur *ast.FuncDecl, seen map[string]bool) bool
	derived = func(n ast.Node, cur *ast.FuncDecl, seen map[string]bool) bool {
		ok := false
		key := func(kind, name string) string {
			return fmt.Sprintf("%s:%p:%s", kind, cur, name)
		}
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
					for _, fd := range funcs[name] {
						if fd.Body != nil && derived(fd.Body, fd, seen) {
							ok = true
						}
					}
				}
			case *ast.Ident:
				if !seen[key("v", x.Name)] {
					seen[key("v", x.Name)] = true
					for _, e := range scopes[cur][x.Name] {
						if derived(e, cur, seen) {
							ok = true
						}
					}
					if cur != nil {
						for _, e := range pkg[x.Name] {
							if derived(e, nil, seen) {
								ok = true
							}
						}
					}
				}
			}
			return !ok
		})
		return ok
	}
	var problems []string
	for _, f := range files {
		if skipFile != "" && filepath.Base(fset.Position(f.Pos()).Filename) == skipFile {
			continue
		}
		annotated := map[int]bool{}
		for _, cg := range f.Comments {
			for _, c := range cg.List {
				if strings.Contains(c.Text, daemonAddrOKMarker) {
					line := fset.Position(c.Pos()).Line
					annotated[line], annotated[line+1] = true, true
				}
			}
		}
		check := func(cur *ast.FuncDecl, n ast.Node) {
			ast.Inspect(n, func(n ast.Node) bool {
				report := func(pos token.Pos, v ast.Expr) {
					if annotated[fset.Position(pos).Line] || derived(v, cur, map[string]bool{}) {
						return
					}
					problems = append(problems, fset.Position(pos).String()+
						": command Env is not derived from os.Environ() or withDaemonAddr(...)")
				}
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
		for _, d := range f.Decls {
			fd, _ := d.(*ast.FuncDecl)
			check(fd, d)
		}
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
