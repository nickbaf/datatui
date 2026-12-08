package parse

import (
	"testing"
	"time"
)

// Regression tests for common plain-text log formats.

func TestKlogHeader(t *testing.T) {
	arrival := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		line string
		want Level
		time time.Time
		msg  string
	}{
		{"E0102 15:04:05.000000    1234 main.go:12] klog error", LevelError, time.Date(2024, 1, 2, 15, 4, 5, 0, time.UTC), "klog error"},
		{"W1215 15:04:05.123456       1 reflector.go:324] watch failed", LevelWarn, time.Date(2024, 12, 15, 15, 4, 5, 123456000, time.UTC), "watch failed"},
		{"I0102 15:04:05.000000 1234 main.go:12] started", LevelInfo, time.Date(2024, 1, 2, 15, 4, 5, 0, time.UTC), "started"},
		{"F0102 15:04:05.000000 1 main.go:1] dying", LevelFatal, time.Date(2024, 1, 2, 15, 4, 5, 0, time.UTC), "dying"},
		// klog behind a CRI prefix.
		{"2024-01-02T15:04:05.5Z stderr F E0102 15:04:05.000000 1 x.go:3] boom", LevelError, time.Date(2024, 1, 2, 15, 4, 5, 5e8, time.UTC), "boom"},
	} {
		e := Parse(c.line, "", arrival)
		if e.Level != c.want || !e.HasTime || !e.Time.Equal(c.time) || e.Msg != c.msg {
			t.Errorf("%q: Level=%v HasTime=%v Time=%v Msg=%q", c.line, e.Level, e.HasTime, e.Time, e.Msg)
		}
		checkEntry(t, c.line, e)
	}
	// Look-alikes are left alone.
	for _, line := range []string{"E0102 is an error code", "I1301 15:04:05.000000 1 x.go:1] bad month", "X0102 15:04:05.000000 1 x.go:1] bad letter"} {
		if e := Parse(line, "", arrival); e.HasTime || e.Msg != line {
			t.Errorf("%q: HasTime=%v Msg=%q", line, e.HasTime, e.Msg)
		}
	}
}

func TestZapConsoleTabTimestamp(t *testing.T) {
	arr := time.Unix(1, 0)
	for _, c := range []struct {
		line, msg string
		lvl       Level
	}{
		{"2024-01-02T15:04:05.000Z\tWARN\tzap warn", "zap warn", LevelWarn},
		{"2024-01-02T15:04:05.000Z\tINFO\tlogger/x.go:12\tzap dev message\t{\"k\":1}", "logger/x.go:12\tzap dev message", LevelInfo},
	} {
		e := Parse(c.line, "", arr)
		if !e.HasTime || e.Time.Year() != 2024 || e.Msg != c.msg || e.Level != c.lvl {
			t.Errorf("%q: HasTime=%v Time=%v Level=%v Msg=%q", c.line, e.HasTime, e.Time, e.Level, e.Msg)
		}
		checkEntry(t, c.line, e)
	}
}

func TestPythonBasicConfigLevel(t *testing.T) {
	cases := []struct {
		in, msg string
		want    Level
	}{
		{"WARNING:root:python basic msg", "root:python basic msg", LevelWarn},
		{"ERROR:myapp.db:connection refused", "myapp.db:connection refused", LevelError},
		{"[2024-01-02 15:04:05] local.ERROR: laravel msg", "laravel msg", LevelError},
		// Not levels: lower-case prefixes and dotted names in prose.
		{"error:handler failed", "error:handler failed", LevelNone},
		{"calling log.error now", "calling log.error now", LevelNone},
		{"see http://example.com", "see http://example.com", LevelNone},
	}
	for _, c := range cases {
		e := Parse(c.in, "", time.Now())
		if e.Level != c.want || e.Msg != c.msg {
			t.Errorf("Parse(%q): Level=%v Msg=%q, want %v %q", c.in, e.Level, e.Msg, c.want, c.msg)
		}
	}
}

func TestCRIPlainStreamPrefix(t *testing.T) {
	cases := []struct {
		in, msg string
		lvl     Level
	}{
		{"2024-01-02T15:04:05.123456789Z stdout F plain message from app", "plain message from app", LevelNone},
		{"2024-01-02T15:04:05.123456789Z stderr F ERROR boom", "boom", LevelError},
		{"2024-01-02T15:04:05.123456789Z stdout P partial line", "partial line", LevelNone},
		// Without the CRI prefix this line parses as LevelError.
		{"2024-01-02T15:04:05.123456789Z stdout F [main] worker pool ERROR boom", "[main] worker pool ERROR boom", LevelError},
		// Only the CRI shape is stripped: a timestamp then the word "stdout".
		{"2024-01-02T15:04:05Z stdout closed", "stdout closed", LevelNone},
		{"stdout F no timestamp", "stdout F no timestamp", LevelNone},
	}
	for _, c := range cases {
		e := Parse(c.in, "", time.Time{})
		if e.Msg != c.msg || e.Level != c.lvl {
			t.Errorf("%q: msg=%q level=%v, want %q %v", c.in, e.Msg, e.Level, c.msg, c.lvl)
		}
	}
}

func TestAccessLogTimeAndApacheLevel(t *testing.T) {
	arr := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	want := time.Date(2024, 1, 2, 15, 4, 5, 0, time.UTC)
	for _, line := range []string{
		`127.0.0.1 - - [02/Jan/2024:15:04:05 +0000] "GET /x HTTP/1.1" 500 12 "-" "curl"`,
		`2001:db8::1 - frank [02/Jan/2024:17:04:05 +0200] "POST /login HTTP/2.0" 200 5`,
	} {
		e := Parse(line, "", arr)
		if !e.HasTime || !e.Time.Equal(want) || e.Msg != line {
			t.Errorf("access log %q: HasTime=%v Time=%v Msg=%q, want %v", line, e.HasTime, e.Time, e.Msg, want)
		}
	}
	if e := Parse(`127.0.0.1 - - [not a time] "GET /x"`, "", arr); e.HasTime {
		t.Errorf("bogus bracket parsed as time: %v", e.Time)
	}
	e2 := Parse("[Tue Jan 02 15:04:05.123456 2024] [core:error] [pid 1] apache err", "", arr)
	if e2.Level != LevelError || e2.Msg != "[pid 1] apache err" {
		t.Errorf("apache error log: Level=%v Msg=%q, want LevelError", e2.Level, e2.Msg)
	}
	if e3 := Parse("[Tue Jan 02 15:04:05.123456 2024] [ssl:warn] [pid 1] w", "", arr); e3.Level != LevelWarn {
		t.Errorf("apache ssl:warn: Level=%v", e3.Level)
	}
}
