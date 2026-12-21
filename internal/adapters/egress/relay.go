package egress

import (
	"bufio"
	"encoding/json"
	"io"
	"strings"
)

// Relay reads the sidecar's log (JSON lines, one Decision each) and calls fn
// for every decision, until r ends. Lines that are not a decision (the
// sidecar's own start-up messages) are passed to other, when it is not nil.
func Relay(r io.Reader, fn func(Decision), other func(line string)) error {
	return RelayEvents(r, fn, nil, other)
}

// RelayEvents is Relay for a sidecar that also logs DNS lookups: each lookup
// line (a name and a time) goes to lookup when it is not nil.
func RelayEvents(r io.Reader, fn func(Decision), lookup func(Lookup), other func(line string)) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "{") {
			var d Decision
			if json.Unmarshal([]byte(line), &d) == nil && d.Host != "" && d.Decision != "" {
				if fn != nil {
					fn(d)
				}
				continue
			}
			var l Lookup
			if json.Unmarshal([]byte(line), &l) == nil && l.Name != "" {
				if lookup != nil {
					lookup(l)
				}
				continue
			}
		}
		if other != nil {
			other(line)
		}
	}
	return sc.Err()
}
