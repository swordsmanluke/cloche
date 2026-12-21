// Package disclosure is the plain-words account of what the network sidecar is
// doing for a run, in one place: the notice printed by `cloche validate` and at
// the first run after a change, the marker `cloche status` and the web pages
// show, and the list the network panel renders.
//
// Everything here is pure: the same State gives the same text everywhere.
package disclosure

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// Anchor is the SAFETY.md section every notice points to.
const Anchor = "SAFETY.md#network-sidecars"

// State is what turns the sidecar on, and what is attached to it.
type State struct {
	// NetworkAllow is the workflow's network_allow list.
	NetworkAllow []string
	// Recording is the project's domain recording switch.
	Recording bool
	// CAPath and CASource are the daemon's CA customisation (a directory or
	// bundle of certificates) and the config file it came from.
	CAPath   string
	CASource string
}

// Plan says whether a sidecar exists at all. Nothing is set up unless the
// workflow lists allowed hosts or the project has turned recording on; it is
// the only gate, and it takes no per-person acknowledgement.
type Plan struct {
	Needed    bool
	Egress    bool
	Recording bool
}

// PlanFor is the plan for a workflow's network_allow and a project's
// recording switch.
func PlanFor(s State) Plan {
	p := Plan{Egress: len(cleanHosts(s.NetworkAllow)) > 0, Recording: s.Recording}
	p.Needed = p.Egress || p.Recording
	return p
}

func cleanHosts(in []string) []string {
	var out []string
	for _, h := range in {
		if h = strings.TrimSpace(h); h != "" && h != "*" {
			out = append(out, h)
		}
	}
	return out
}

// Item is one disclosure.
type Item struct {
	Kind  string // "allowlist", "recording" or "ca"
	Lines []string
}

// Disclosures lists what is in force. Empty when nothing is: a CA customisation
// alone sets nothing up, since no sidecar exists without an allow list or
// recording, so it is not listed either.
func Disclosures(s State) []Item {
	p := PlanFor(s)
	if !p.Needed {
		return nil
	}
	var out []Item
	if p.Egress {
		hosts := cleanHosts(s.NetworkAllow)
		out = append(out, Item{Kind: "allowlist", Lines: []string{
			fmt.Sprintf("network_allow is set (%s): the container sits on an internal network whose only exit is a sidecar container that relays just those hosts and the daemon.", strings.Join(hosts, ", ")),
			"The sidecar relays HTTPS as an opaque tunnel and records only host, port, allowed or refused, and the time. It does not read the traffic.",
		}})
	}
	if p.Recording {
		out = append(out, Item{Kind: "recording", Lines: []string{
			"Domain recording is on for this project: the names the project's containers look up are recorded (the name and the time, nothing else).",
			"This is daemon-wide for the project and applies to everyone who runs it; nothing is sent anywhere.",
		}})
	}
	if s.CAPath != "" {
		out = append(out, Item{Kind: "ca", Lines: []string{
			fmt.Sprintf("Extra CA certificates are mounted read-only from %s in the sidecar and in the agent container, which is pointed at them (SSL_CERT_DIR for a directory, SSL_CERT_FILE and NODE_EXTRA_CA_CERTS for a bundle file; set in %s).", s.CAPath, orUnknown(s.CASource)),
			"SSL_CERT_DIR and SSL_CERT_FILE replace the agent container's default trust store, so ca_path must be a complete bundle or directory that includes the public roots, or HTTPS to public sites fails verification.",
			"NODE_EXTRA_CA_CERTS is set only when ca_path is a bundle file, and it adds to Node's trust store; Node gets no extra CA when ca_path is a directory. A CA-only bundle file still works for Node but other clients fail verification.",
			"Cloche never adds a CA itself; this one comes from the daemon's own config and cannot be set from a project or by an agent.",
		}})
	}
	return out
}

func orUnknown(s string) string {
	if s == "" {
		return "the daemon's config"
	}
	return s
}

// Notice is the two or three lines printed by `cloche validate` and at the
// first run after a change. Empty when no sidecar is set up.
func Notice(s State) string {
	p := PlanFor(s)
	if !p.Needed {
		return ""
	}
	var what []string
	if p.Egress {
		what = append(what, "allow-list (network_allow)")
	}
	if p.Recording {
		what = append(what, "domain recording")
	}
	l1 := "Network sidecar: this sets up a separate sidecar container and internal network for the run (" + strings.Join(what, " and ") + ")."
	l2 := "It records only host, port, allowed/refused and time (HTTPS is relayed unread), or the names looked up; nothing leaves this machine."
	if s.CAPath != "" {
		l2 += " Extra CA certificates are mounted read-only from " + s.CAPath + " in the sidecar and in the agent container."
	}
	return l1 + "\n" + l2 + "\nDetails and how to verify it: " + Anchor + "\n"
}

// Marker is the one-line plain marker of `cloche status` and the web pages.
// Empty when no sidecar is set up.
func Marker(s State) string {
	p := PlanFor(s)
	if !p.Needed {
		return ""
	}
	var parts []string
	if p.Egress {
		parts = append(parts, fmt.Sprintf("allow-list of %d host(s)", len(cleanHosts(s.NetworkAllow))))
	}
	if p.Recording {
		parts = append(parts, "domain recording")
	}
	if s.CAPath != "" {
		parts = append(parts, "custom CA")
	}
	return "network sidecar: " + strings.Join(parts, ", ")
}

// Hash identifies the disclosed state, so that a notice is shown again after
// the state changes and not before. Empty when nothing is set up.
func Hash(s State) string {
	if !PlanFor(s).Needed {
		return ""
	}
	hosts := cleanHosts(s.NetworkAllow)
	sort.Strings(hosts)
	sum := sha256.Sum256([]byte(fmt.Sprintf("%v|%v|%s", hosts, s.Recording, s.CAPath)))
	return hex.EncodeToString(sum[:8])
}

// NeedsNotice reports whether the run's notice is to be shown: something is
// set up, and it is not what the last notice for this project showed.
func NeedsNotice(prev, cur string) bool { return cur != "" && cur != prev }

// NoticeStore remembers, per project, the Hash of the last notice shown. It
// has no acknowledgement: showing the notice is all there is.
type NoticeStore interface {
	Last(project string) string
	Set(project, hash string)
}

// NoticeOnce returns the notice for a run of project when it is due, and
// remembers that it was shown.
func NoticeOnce(store NoticeStore, project string, s State) (string, bool) {
	cur := Hash(s)
	if !NeedsNotice(store.Last(project), cur) {
		return "", false
	}
	store.Set(project, cur)
	return Notice(s), true
}
