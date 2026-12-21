// Command cloche-sidecar is the whole program of the network sidecar: an
// allowlisting HTTP CONNECT proxy and a few fixed TCP forwards. It relays HTTPS
// as an opaque tunnel (it never reads the bytes) and writes one JSON line per
// CONNECT to its standard output: host, port, allowed or refused, and the time.
// With --dns-listen it is also (or, with an empty --listen, only) a DNS
// forwarder that logs each name asked for as a JSON line. It sends nothing
// anywhere else: DNS queries go to the resolvers it was given.
package main

import (
	"context"
	"crypto/x509"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/swordsmanluke/cloche/internal/adapters/egress"
)

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "cloche-sidecar:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("cloche-sidecar", flag.ContinueOnError)
	listen := fs.String("listen", ":3128", "CONNECT proxy listen address")
	caDir := fs.String("ca-dir", "", "extra CA certificates the daemon mounted read-only (a directory or one bundle file)")
	dnsListen := fs.String("dns-listen", "", "DNS forwarder listen address; with an empty --listen the sidecar is only the forwarder")
	var dnsUp multiFlag
	fs.Var(&dnsUp, "dns-upstream", "upstream resolver host:port (repeatable; default: the nameservers of /etc/resolv.conf)")
	var allow, fwd multiFlag
	fs.Var(&allow, "allow", "allowed host[:port] for CONNECT (repeatable)")
	fs.Var(&fwd, "forward", "TCP forward listen=target (repeatable)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dnsListen != "" {
		ups := []string(dnsUp)
		if len(ups) == 0 {
			conf, _ := os.ReadFile("/etc/resolv.conf")
			ups = egress.ParseResolvConf(string(conf))
		}
		f := &egress.DNSForwarder{Upstreams: ups, Sink: &egress.JSONLookupSink{W: os.Stdout}}
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
		defer stop()
		fmt.Printf("cloche-sidecar: DNS forwarder on %s to %d upstream resolver(s)\n", *dnsListen, len(ups))
		if *listen == "" {
			return f.Serve(ctx, *dnsListen)
		}
		go f.Serve(ctx, *dnsListen)
	}
	rules, err := egress.ParseRules(strings.Join(allow, ","))
	if err != nil {
		return err
	}
	if *caDir != "" {
		fmt.Printf("cloche-sidecar: %d extra CA certificate(s) mounted from %s (tunnels are not decrypted, so they are not used to read traffic)\n", countCAs(*caDir), *caDir)
	}
	p := &egress.Proxy{Rules: rules, Sink: &egress.JSONSink{W: os.Stdout}}
	for _, f := range fwd {
		l, t, ok := strings.Cut(f, "=")
		if !ok || l == "" || t == "" {
			return fmt.Errorf("invalid --forward %q: want listen=target", f)
		}
		p.Forwards = append(p.Forwards, egress.Forward{Listen: l, Target: t})
	}
	fmt.Printf("cloche-sidecar: listening on %s, %d allowed destination(s), %d forward(s)\n", *listen, len(rules), len(p.Forwards))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	return p.Serve(ctx, *listen)
}

// countCAs counts the certificates in path: a directory of PEM files, or one
// bundle file.
func countCAs(path string) int {
	paths := []string{path}
	if st, err := os.Stat(path); err == nil && st.IsDir() {
		paths, _ = filepath.Glob(filepath.Join(path, "*"))
	}
	pool := x509.NewCertPool()
	n := 0
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err == nil && pool.AppendCertsFromPEM(data) {
			n += strings.Count(string(data), "BEGIN CERTIFICATE")
		}
	}
	return n
}
