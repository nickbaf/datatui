package parse

import (
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func TestParseJSON(t *testing.T) {
	e := Parse(`{"ts":"2024-05-01T10:00:00.123Z","level":"WARN","msg":"disk \"almost\" full","host":"a","disk":{"used":91,"dev":"sda"},"tags":["x","y"],"empty":{}}`, "pod-1", now)
	if e.Format != FormatJSON {
		t.Fatalf("format = %v", e.Format)
	}
	if !e.HasTime || e.Time.Format(time.RFC3339Nano) != "2024-05-01T10:00:00.123Z" {
		t.Errorf("time = %v", e.Time)
	}
	if e.Level != LevelWarn {
		t.Errorf("level = %v", e.Level)
	}
	if e.Msg != `disk "almost" full` {
		t.Errorf("msg = %q", e.Msg)
	}
	got := map[string]string{}
	var order []string
	for _, f := range e.Fields() {
		got[f.Key] = f.Value
		order = append(order, f.Key)
	}
	want := map[string]string{"host": "a", "disk.used": "91", "disk.dev": "sda", "tags": `["x","y"]`, "empty": "{}"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("field %s = %q, want %q", k, got[k], v)
		}
	}
	if strings.Join(order, ",") != "host,disk.used,disk.dev,tags,empty" {
		t.Errorf("order = %v", order)
	}
	if _, ok := got["ts"]; ok {
		t.Errorf("time key should not repeat as a field")
	}
	if v, ok := e.Get("disk.dev"); !ok || v != "sda" {
		t.Errorf("Get nested = %q %v", v, ok)
	}
	if e.Source != "pod-1" {
		t.Errorf("source = %q", e.Source)
	}
}

func TestParseVariants(t *testing.T) {
	cases := []struct {
		line   string
		format Format
		level  Level
		msg    string
		time   bool
	}{
		{`level=error msg="db down" retry=3`, FormatLogfmt, LevelError, "db down", false},
		{`2024-05-01 10:00:00.123 [ERROR] something broke`, FormatPlain, LevelError, "something broke", true},
		{`2024-05-01T10:00:00Z INFO started`, FormatPlain, LevelInfo, "started", true},
		{`just some text`, FormatPlain, LevelNone, "just some text", false},
		{`2024-05-01T10:00:00.5Z stdout F {"severity":"critical","message":"boom"}`, FormatJSON, LevelFatal, "boom", true},
		{`{"time":1714557600,"lvl":30,"event":"pino style"}`, FormatJSON, LevelInfo, "pino style", true},
		{`{"broken": `, FormatPlain, LevelNone, `{"broken": `, false},
		{`a=b`, FormatPlain, LevelNone, "a=b", false},
	}
	for _, c := range cases {
		e := Parse(c.line, "", now)
		if e.Format != c.format || e.Level != c.level || e.Msg != c.msg || e.HasTime != c.time {
			t.Errorf("%s\n  got format=%v level=%v msg=%q time=%v", c.line, e.Format, e.Level, e.Msg, e.HasTime)
		}
	}
}

func TestEpochTimes(t *testing.T) {
	for _, v := range []string{"1714557600", "1714557600000", "1714557600000000", "1714557600000000000", "1714557600.5"} {
		tm, ok := parseTime(v)
		if !ok || tm.Unix() != 1714557600 {
			t.Errorf("%s → %v %v", v, tm, ok)
		}
	}
}

func BenchmarkParseJSON(b *testing.B) {
	line := `{"latency_ms":129,"level":"info","method":"GET","msg":"request completed","path":"/login","pod":"worker-7d9f8c6b5-bky","service":"worker","status":204,"trace_id":"964e811e4fe91118","ts":"2026-12-08T17:01:40.642771Z","user_id":440}`
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		Parse(line, "", now)
	}
}

func BenchmarkParsePlain(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		Parse("2024-05-01 10:00:00.123 [ERROR] something broke in the worker pool", "", now)
	}
}

func BenchmarkParsePlainNoTime(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		Parse("just some text without a timestamp or level in it", "", now)
	}
}

func BenchmarkParseLogfmt(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		Parse(`ts=2026-12-08T17:01:40.642771Z level=info msg="request completed" method=GET path=/login status=204 latency_ms=129`, "", now)
	}
}

func BenchmarkEachFieldNested(b *testing.B) {
	e := Parse(`{"level":"info","msg":"x","http":{"method":"GET","path":"/a","status":200},"k8s":{"pod":{"name":"api-1","ns":"default"}}}`, "", now)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		e.EachField(func(string, string) bool { return true })
	}
}

func BenchmarkGetField(b *testing.B) {
	e := Parse(`{"latency_ms":129,"level":"info","method":"GET","msg":"request completed","path":"/login","pod":"worker-7d9f8c6b5-bky","service":"worker","status":204,"trace_id":"964e811e4fe91118","ts":"2026-12-08T17:01:40.642771Z","user_id":440}`, "", now)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		e.Get("user_id")
	}
}
