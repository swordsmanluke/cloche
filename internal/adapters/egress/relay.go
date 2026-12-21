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
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var d Decision
		if strings.HasPrefix(line, "{") && json.Unmarshal([]byte(line), &d) == nil && d.Host != "" && d.Decision != "" {
			fn(d)
		} else if other != nil {
			other(line)
		}
	}
	return sc.Err()
}
