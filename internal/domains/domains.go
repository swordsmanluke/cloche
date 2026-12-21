// Package domains is the record of the host names a project's containers asked
// to reach, kept only when the project has turned recording on
// ([network] record_domains = true), and the conversion of that record into a
// network_allow line.
//
// What is kept is a host name, the project and workflow, first and last seen, a
// count and, for a restricted container, allowed or refused. Never a URL, path,
// query string, address or payload. A test pins the Observation and Row fields.
package domains

import (
	"net"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Decision is what the egress sidecar did with a restricted container's
// request. Lookups of an unrestricted container have none.
type Decision string

const (
	None    Decision = ""
	Allowed Decision = "allowed"
	Refused Decision = "refused"
)

// Observation is one request for a host: all that is handed to a Recorder.
type Observation struct {
	Project  string
	Workflow string
	Host     string
	Decision Decision
}

// Row is a host as stored: the observations of one project and workflow for
// one host and decision, folded together.
type Row struct {
	Project   string
	Workflow  string
	Host      string
	Decision  Decision
	FirstSeen time.Time
	LastSeen  time.Time
	Count     int
}

// Recorder takes observations. It has no error return: recording is an aid and
// must never fail a run, so an implementation logs what goes wrong.
type Recorder interface {
	Record(Observation)
}

// StoreRecorder is the Recorder over the daemon's database. It writes only for
// a project whose switch is on, and normalises the host on the way in; what it
// cannot normalise is dropped.
type StoreRecorder struct {
	Store   Store
	Enabled func(project string) bool
	Logf    func(format string, args ...any)
}

func (r *StoreRecorder) Record(o Observation) {
	if r.Enabled == nil || !r.Enabled(o.Project) {
		return
	}
	host, ok := NormalizeHost(o.Host)
	if !ok {
		return
	}
	o.Host = host
	if err := r.Store.ObserveDomain(o); err != nil && r.Logf != nil {
		r.Logf("recording domain %s for %s: %v", host, o.Project, err)
	}
}

// Store is the daemon's database side of the record.
type Store interface {
	ObserveDomain(o Observation) error
	ListDomains(project string) ([]Row, error)
	ClearDomains(project string) error
}

// NormalizeHost reduces what a lookup or a CONNECT carried to a bare lower-case
// host name: a port, a trailing dot and case are dropped. It reports false for
// anything that is not a plain name: an address, or text with a path, query,
// credentials or anything else a host name cannot hold.
func NormalizeHost(s string) (string, bool) {
	h := strings.TrimSpace(s)
	if h == "" || strings.ContainsAny(h, "/?#@\\ \t\r\n") {
		return "", false
	}
	if host, port, err := net.SplitHostPort(h); err == nil {
		if _, perr := strconv.ParseUint(port, 10, 16); perr != nil {
			return "", false
		}
		h = host
	}
	h = strings.ToLower(strings.TrimSuffix(h, "."))
	if h == "" || len(h) > 253 || net.ParseIP(strings.Trim(h, "[]")) != nil {
		return "", false
	}
	for _, label := range strings.Split(h, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
				return "", false
			}
		}
	}
	return h, true
}

// HostsFor lists, sorted and without repeats, the hosts requested by one
// workflow's runs. Refused hosts are included: they were requested.
func HostsFor(rows []Row, workflow string) []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range rows {
		if r.Workflow == workflow && !seen[r.Host] {
			seen[r.Host] = true
			out = append(out, r.Host)
		}
	}
	sort.Strings(out)
	return out
}

// NoHostsLine is printed instead of an allow list when nothing was requested:
// an empty network_allow list would not restrict anything, and a list of
// nothing useful would block everything.
const NoHostsLine = "# no hosts recorded for this workflow: nothing to put in network_allow"

// NetworkAllowLine is the line to put in a workflow's container block:
// network_allow = ["a.example.com", "b.example.com"]. The hosts are sorted and
// de-duplicated. Each one gets only the form NormalizeHost accepts, so quoting
// cannot break out of the string.
func NetworkAllowLine(hosts []string) string {
	seen := map[string]bool{}
	var quoted []string
	var names []string
	for _, h := range hosts {
		n, ok := NormalizeHost(h)
		if !ok || seen[n] {
			continue
		}
		seen[n] = true
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		quoted = append(quoted, strconv.Quote(n))
	}
	if len(quoted) == 0 {
		return NoHostsLine
	}
	return "network_allow = [" + strings.Join(quoted, ", ") + "]"
}
