package query

import (
	"testing"
	"time"

	"github.com/nickbaf/datatui/internal/parse"
)

func mustQuery(t *testing.T, s string) *Query {
	t.Helper()
	q, err := Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// has:msg / has:time must not be true for every line: arrival time and an
// empty message do not count.
func TestHasMsgTimeAbsent(t *testing.T) {
	e := parse.Parse(`{"a":1,"b":2}`, "", time.Now())
	if e.Msg != "" || e.HasTime {
		t.Fatalf("precondition: Msg=%q HasTime=%v", e.Msg, e.HasTime)
	}
	for _, q := range []string{"has:msg", "has:message", "has:time"} {
		if mustQuery(t, q).Match(e) {
			t.Errorf("%s matched a line with no message/time", q)
		}
	}
	// Lines that do have them still match, including an empty message field.
	for line, qs := range map[string][]string{
		`{"ts":"2024-01-02T15:00:00Z","msg":"hi"}`: {"has:msg", "has:message", "has:time"},
		`{"msg":""}`:      {"has:msg"},
		`plain text line`: {"has:msg"},
	} {
		e := parse.Parse(line, "", time.Now())
		for _, q := range qs {
			if !mustQuery(t, q).Match(e) {
				t.Errorf("%s should match %s", q, line)
			}
		}
	}
}

// A zoneless time in a line and a zoneless time filter must mean the same
// instant, and the table (which shows local time) must show the written time.
func TestZonelessFilterMatchesWrittenTime(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip(err)
	}
	old := time.Local
	time.Local = loc
	defer func() { time.Local = old }()
	e := parse.Parse(`{"level":"info","ts":"2024-01-02 15:00:00","msg":"x"}`, "", time.Now())
	if got := e.Time.Local().Format("15:04:05"); got != "15:00:00" {
		t.Errorf("shown as %s, want the written 15:00:00", got)
	}
	for q, want := range map[string]bool{
		"time>=2024-01-02T14:30:00":   true,
		`time>="2024-01-02 15:00:00"`: true,
		"time>2024-01-02T15:30:00":    false,
		"time<2024-01-02T15:00:01":    true,
	} {
		if mustQuery(t, q).Match(e) != want {
			t.Errorf("%s on a line written as 15:00: want %v (entry %v)", q, want, e.Time)
		}
	}
	// A line with an explicit zone keeps it.
	z := parse.Parse(`{"ts":"2024-01-02T15:00:00Z","msg":"x"}`, "", time.Now())
	if !z.Time.Equal(time.Date(2024, 1, 2, 15, 0, 0, 0, time.UTC)) {
		t.Errorf("zoned time changed: %v", z.Time)
	}
}
