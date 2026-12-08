package source

import (
	"strings"
	"sync"
	"testing"
	"time"
)

// recSink records everything it is sent and is safe for concurrent use.
type recSink struct {
	mu     sync.Mutex
	lines  []Line
	events []Event
}

func (s *recSink) Line(l Line) {
	s.mu.Lock()
	s.lines = append(s.lines, l)
	s.mu.Unlock()
}

func (s *recSink) Event(e Event) {
	s.mu.Lock()
	s.events = append(s.events, e)
	s.mu.Unlock()
}

func (s *recSink) Lines() []Line {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Line(nil), s.lines...)
}

func (s *recSink) Texts() []string {
	var out []string
	for _, l := range s.Lines() {
		out = append(out, l.Text)
	}
	return out
}

func (s *recSink) Events() []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Event(nil), s.events...)
}

func (s *recSink) hasEvent(sub string) bool {
	for _, e := range s.Events() {
		if strings.Contains(e.Text, sub) {
			return true
		}
	}
	return false
}

// waitFor polls cond until it holds or the deadline passes.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
