package egress

// What the network sidecar records, and nothing else.
//
// This file and egress.go are built into the sidecar image, which the daemon
// refuses to start if either differs from the checksums compiled into it. Both
// must stay standard-library only.

import (
	"encoding/json"
	"io"
	"sync"
	"time"
)

// Decision outcomes.
const (
	DecisionAllowed = "allowed"
	DecisionRefused = "refused"
)

// Decision is the whole record of one CONNECT request: where it was going,
// whether it was let through, and when. The proxy relays HTTPS as an opaque
// tunnel and never reads the bytes inside it, so there is nothing else to
// record: no URL, path, header, body, client address or byte count. A test pins
// this field list.
type Decision struct {
	Host     string    `json:"host"`
	Port     string    `json:"port"`
	Decision string    `json:"decision"` // DecisionAllowed or DecisionRefused
	Time     time.Time `json:"time"`
}

// Lookup is the whole record of one DNS lookup made by a recording project's
// container: the name asked for. No client address, no answer. A test pins
// this field list.
type Lookup struct {
	Name string    `json:"name"`
	Time time.Time `json:"time"`
}

// Sink receives each decision as it is made.
type Sink interface {
	Record(Decision)
}

// JSONSink writes each decision as one JSON line, the format the daemon
// reads back from the sidecar's log.
type JSONSink struct {
	mu sync.Mutex
	W  io.Writer
}

func (s *JSONSink) Record(d Decision) {
	line, err := json.Marshal(d)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.W.Write(append(line, '\n'))
}

// JSONLookupSink writes each lookup as one JSON line.
type JSONLookupSink struct {
	mu sync.Mutex
	W  io.Writer
}

func (s *JSONLookupSink) Record(l Lookup) {
	line, err := json.Marshal(l)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.W.Write(append(line, '\n'))
}
