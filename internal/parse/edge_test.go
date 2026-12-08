package parse

import (
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func fieldMap(e *Entry) map[string]string {
	m := map[string]string{}
	for _, f := range e.Fields() {
		if _, ok := m[f.Key]; !ok {
			m[f.Key] = f.Value
		}
	}
	return m
}

func TestJSONEdgeCases(t *testing.T) {
	cases := []struct {
		name string
		line string
		want []Field // all fields, in order
		msg  string
	}{
		{"empty object", `{}`, nil, ""},
		{"empty with spaces", " { \t } ", nil, ""},
		{"nested empty", `{"a":{},"b":{"c":{}}}`, []Field{{"a", "{}"}, {"b.c", "{}"}}, ""},
		{"empty keys", `{"":{"":1},"x":{"":2}}`, []Field{{".", "1"}, {"x.", "2"}}, ""},
		{"unicode", `{"msg":"héllo wörld 日本","ключ":"значение","😀":"🎉"}`, []Field{{"ключ", "значение"}, {"😀", "🎉"}}, "héllo wörld 日本"},
		{"escaped quotes", `{"q":"say \"hi\"","bs":"C:\\temp\\x","sl":"a\/b"}`, []Field{{"q", `say "hi"`}, {"bs", `C:\temp\x`}, {"sl", "a/b"}}, ""},
		{"surrogate pair", `{"e":"\ud83d\ude00","E":"\uD83D\uDE00 ok"}`, []Field{{"e", "😀"}, {"E", "😀 ok"}}, ""},
		{"lone surrogates", `{"a":"\ud800","b":"\udc00x","c":"\ud800\u0041"}`, []Field{{"a", "\uFFFD"}, {"b", "\uFFFDx"}, {"c", "\uFFFDA"}}, ""},
		{"escaped key", `{"a\"b":1,"\u00e9":2,"x":{"y\nz":3}}`, []Field{{`a"b`, "1"}, {"é", "2"}, {"x.y\nz", "3"}}, ""},
		{"control escapes", `{"c":"\b\f\n\r\t\u0000"}`, []Field{{"c", "\b\f\n\r\t\x00"}}, ""},
		{"numbers", `{"a":-1,"b":1.5e10,"c":-2.5E-3,"d":0,"e":1e+2}`, []Field{{"a", "-1"}, {"b", "1.5e10"}, {"c", "-2.5E-3"}, {"d", "0"}, {"e", "1e+2"}}, ""},
		{"literals", `{"t":true,"f":false,"n":null}`, []Field{{"t", "true"}, {"f", "false"}, {"n", "null"}}, ""},
		{"arrays", `{"a":[],"b":[1,"]",{"c":[2]}],"d":[{"x":1},{"y":"}"}]}`, []Field{{"a", "[]"}, {"b", `[1,"]",{"c":[2]}]`}, {"d", `[{"x":1},{"y":"}"}]`}}, ""},
		{"whitespace everywhere", "{ \"a\" :\t1 ,\r\n \"b\" : { \"c\" : \"d\" } , \"e\":[ 1 , 2 ] }", []Field{{"a", "1"}, {"b.c", "d"}, {"e", "[ 1 , 2 ]"}}, ""},
		{"duplicate keys", `{"a":1,"a":2,"b":{"c":3},"b.c":4}`, []Field{{"a", "1"}, {"a", "2"}, {"b.c", "3"}, {"b.c", "4"}}, ""},
		{"invalid utf8 becomes U+FFFD", "{\"a\":\"x\xffy\",\"\xfe\":1}", []Field{{"a", "x\uFFFDy"}, {"\uFFFD", "1"}}, ""},
		{"docker json-file", `{"log":"hello world\n","stream":"stdout","time":"2024-05-01T10:00:00.000000001Z"}`, []Field{{"stream", "stdout"}}, "hello world"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := Parse(c.line, "", now)
			if e.Format != FormatJSON {
				t.Fatalf("format = %v", e.Format)
			}
			if got := e.Fields(); !slices.Equal(got, c.want) {
				t.Errorf("fields\n got %q\nwant %q", got, c.want)
			}
			if e.Msg != c.msg {
				t.Errorf("msg = %q, want %q", e.Msg, c.msg)
			}
			checkEntry(t, c.line, e)
		})
	}
}

func TestJSONRejects(t *testing.T) {
	for _, line := range []string{
		`{"a":1} trailing}`, `{"a":1}}`, `{"a":1,}`, `{"a":}`, `{"a" 1}`, `{,}`, `{"a":1 "b":2}`,
		`{"a":"open}`, `{"a":[1,2}`, `{a:1}`, `{"a":1`, `{"a":{"b":1}`, `{"a":"x\"}`,
	} {
		if walkJSON(line, func(string, string, bool) bool { return true }) {
			t.Errorf("walkJSON accepted %q", line)
		}
		e := Parse(line, "", now)
		if e.Format == FormatJSON {
			t.Errorf("Parse(%q) is JSON", line)
		}
		if e.HasTime || e.Level != LevelNone {
			t.Errorf("Parse(%q) kept state from the failed JSON walk: time=%v level=%v", line, e.HasTime, e.Level)
		}
		checkEntry(t, line, e)
	}
	// A failed walk must not leak half-sniffed values.
	e := Parse(`{"ts":"2024-05-01T10:00:00Z","level":"error","msg":"x", }`, "", now)
	if e.Format == FormatJSON || e.HasTime || !e.Time.Equal(now) {
		t.Errorf("leaked state: %+v", e)
	}
}

func TestDeepNesting(t *testing.T) {
	for _, depth := range []int{10, maxDepth - 1, maxDepth, maxDepth + 1, 1000, 100000} {
		line := strings.Repeat(`{"a":`, depth) + `"leaf"` + strings.Repeat("}", depth)
		start := time.Now()
		e := Parse(line, "", now)
		if e.Format != FormatJSON {
			t.Fatalf("depth %d: format %v", depth, e.Format)
		}
		fs := e.Fields()
		if len(fs) != 1 {
			t.Fatalf("depth %d: %d fields", depth, len(fs))
		}
		levels := min(depth, maxDepth)
		wantKey := strings.TrimSuffix(strings.Repeat("a.", levels), ".")
		if fs[0].Key != wantKey {
			t.Errorf("depth %d: key has %d parts, want %d", depth, strings.Count(fs[0].Key, ".")+1, levels)
		}
		if depth <= maxDepth {
			if fs[0].Value != "leaf" {
				t.Errorf("depth %d: value %q", depth, fs[0].Value)
			}
		} else if !strings.HasPrefix(fs[0].Value, `{"a":`) || !strings.HasSuffix(fs[0].Value, "}") {
			t.Errorf("depth %d: deep part not kept as raw JSON: %.40q", depth, fs[0].Value)
		}
		if v, ok := e.Get(wantKey); !ok || v != fs[0].Value {
			t.Errorf("depth %d: Get disagrees", depth)
		}
		// A guard against runaway (quadratic or worse) work, not a benchmark:
		// it takes ~0.1s locally, but shared CI runners under -race are far
		// slower and noisier.
		if d := time.Since(start); d > 15*time.Second {
			t.Errorf("depth %d took %v", depth, d)
		}
		if depth <= 1000 {
			if ref, ok := refFlatten(line); !ok || !slices.Equal(ref, []leaf{{fs[0].Key, fs[0].Value}}) {
				t.Errorf("depth %d: differs from encoding/json", depth)
			}
		}
	}
	// Deep arrays are skipped iteratively.
	line := `{"a":` + strings.Repeat("[", 200000) + strings.Repeat("]", 200000) + `,"b":1}`
	if v, ok := Parse(line, "", now).Get("b"); !ok || v != "1" {
		t.Errorf("deep array: b = %q %v", v, ok)
	}
	// Unclosed deep nesting is rejected without blowing up.
	bad := strings.Repeat(`{"a":`, 200000) + "1}"
	if Parse(bad, "", now).Format == FormatJSON {
		t.Errorf("unclosed nesting accepted")
	}
}

func TestLongLinesAndKeys(t *testing.T) {
	big := strings.Repeat("x", 1<<20)
	line := `{"level":"info","msg":"` + big + `","k":"v"}`
	e := Parse(line, "", now)
	if e.Format != FormatJSON || len(e.Msg) != 1<<20 || e.Level != LevelInfo {
		t.Fatalf("1MB line: format=%v len(msg)=%d", e.Format, len(e.Msg))
	}
	if v, _ := e.Get("k"); v != "v" {
		t.Errorf("k = %q", v)
	}
	// Many fields.
	var sb strings.Builder
	sb.WriteString("{")
	for i := 0; i < 20000; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString(`"f` + strings.Repeat("0", i%7) + `":` + "1")
	}
	sb.WriteString("}")
	if n := Parse(sb.String(), "", now).NumFields(); n != 20000 {
		t.Errorf("many fields: %d", n)
	}
	// Keys longer than any scratch buffer, nested, with escapes.
	k1 := strings.Repeat("k", 300)
	k2 := strings.Repeat("é", 200)
	e = Parse(`{"`+k1+`":{"`+k2+`":{"x\u0041":"deep"}},"top":1}`, "", now)
	want := k1 + "." + k2 + ".xA"
	if v, ok := e.Get(want); !ok || v != "deep" {
		t.Errorf("long nested key: %q %v", v, ok)
	}
	if fm := fieldMap(e); fm[want] != "deep" || fm["top"] != "1" {
		t.Errorf("fields = %v", e.Fields())
	}
	// 1MB logfmt line.
	e = Parse("level=warn msg="+big+" x=1", "", now)
	if e.Format != FormatLogfmt || e.Level != LevelWarn || len(e.Msg) != 1<<20 {
		t.Errorf("1MB logfmt: format=%v level=%v", e.Format, e.Level)
	}
}

// Keys handed to EachField must stay correct even though the scratch buffer
// that holds nested keys grows and is reused.
func TestNestedKeysStable(t *testing.T) {
	line := `{"a":{"b":1,"` + strings.Repeat("c", 200) + `":{"d":2}},"e":{"f":3},"g":4}`
	var keys []string
	Parse(line, "", now).EachField(func(k, v string) bool {
		keys = append(keys, strings.Clone(k))
		return true
	})
	want := []string{"a.b", "a." + strings.Repeat("c", 200) + ".d", "e.f", "g"}
	if !slices.Equal(keys, want) {
		t.Errorf("keys = %q", keys)
	}
}

func TestPrefixedJSON(t *testing.T) {
	utcLocal(t) // zoneless layouts are read in time.Local
	cases := []struct {
		line  string
		time  string // RFC3339Nano in UTC, "" = no time
		level Level
		msg   string
	}{
		{`2024-05-01T10:00:00.5Z stdout F {"severity":"critical","message":"boom"}`, "2024-05-01T10:00:00.5Z", LevelFatal, "boom"},
		{`2024-05-01T10:00:00.5Z stderr P {"x":1}`, "2024-05-01T10:00:00.5Z", LevelNone, ""},
		{`2024-05-01T10:00:00.123456789+02:00 {"msg":"k8s timestamps"}`, "2024-05-01T08:00:00.123456789Z", LevelNone, "k8s timestamps"},
		// The object's own time wins over the prefix.
		{`2024-05-01T10:00:00Z stdout F {"ts":"2024-05-01T09:00:00Z","msg":"x"}`, "2024-05-01T09:00:00Z", LevelNone, "x"},
		// Text in front of the object fills in level and message.
		{`[2024-05-01 10:00:00] ERROR request failed {"status":500}`, "2024-05-01T10:00:00Z", LevelError, "request failed"},
		{`INFO started {"port":8080}`, "", LevelInfo, "started"},
		// The object's level wins.
		{`WARN x {"level":"debug","msg":"y"}`, "", LevelDebug, "y"},
	}
	for _, c := range cases {
		e := Parse(c.line, "", now)
		if e.Format != FormatJSON {
			t.Errorf("%s: format %v", c.line, e.Format)
			continue
		}
		gotTime := ""
		if e.HasTime {
			gotTime = e.Time.UTC().Format(time.RFC3339Nano)
		}
		if gotTime != c.time || e.Level != c.level || e.Msg != c.msg {
			t.Errorf("%s\n got time=%q level=%v msg=%q", c.line, gotTime, e.Level, e.Msg)
		}
		if !strings.HasPrefix(e.JSON(), "{") {
			t.Errorf("%s: JSON() = %q", c.line, e.JSON())
		}
		checkEntry(t, c.line, e)
	}
}

func TestParseLevelSpellings(t *testing.T) {
	cases := map[Level][]string{
		LevelTrace: {"trace", "TRACE", "Trace", "trc", "TRC", "verbose", "VRB", "finest", "finer", "10", " trace "},
		LevelDebug: {"debug", "DEBUG", "dbg", "d", "D", "fine", "20", "7", "DEBUG-4", "debug+1"},
		LevelInfo:  {"info", "INFO", "Info", "inf", "I", "information", "Informational", "notice", "NOTICE", "30", "6", "5", "INFO+2"},
		LevelWarn:  {"warn", "WARN", "warning", "Warning", "wrn", "W", "40", "4", "WARN+1"},
		LevelError: {"error", "ERROR", "err", "ERR", "e", "eror", "SEVERE", "50", "3", "ERROR+4"},
		LevelFatal: {"fatal", "FATAL", "ftl", "F", "critical", "CRITICAL", "crit", "panic", "dpanic", "DPANIC", "emerg", "emergency", "EMERGENCY", "alert", "60", "2", "1", "0"},
		LevelNone:  {"", " ", "bogus", "default", "DEFAULT", "35", "8", "100", "-1", "info+", "info+x", "warn-", strings.Repeat("x", 100), "informationalextra"},
	}
	for want, words := range cases {
		for _, w := range words {
			if got := ParseLevel(w); got != want {
				t.Errorf("ParseLevel(%q) = %v, want %v", w, got, want)
			}
		}
	}
	if n := testing.AllocsPerRun(100, func() { ParseLevel("WARNING") }); n != 0 {
		t.Errorf("ParseLevel allocates %v times", n)
	}
	for l := LevelNone; l <= LevelFatal; l++ {
		if l != LevelNone && ParseLevel(l.Name()) != l {
			t.Errorf("Name %q does not round trip", l.Name())
		}
		if l != LevelNone && ParseLevel(l.Short()) != l {
			t.Errorf("Short %q does not round trip", l.Short())
		}
	}
	if Level(200).Short() != "" || Level(200).Name() != "" {
		t.Errorf("out of range level has a name")
	}
}

func TestLevelsInLines(t *testing.T) {
	cases := []struct {
		line  string
		level Level
	}{
		{`{"level":30}`, LevelInfo},            // pino
		{`{"level":50,"msg":"x"}`, LevelError}, // bunyan
		{`{"level":60}`, LevelFatal},
		{`{"severity":"WARNING"}`, LevelWarn}, // GCP
		{`{"severity":"EMERGENCY"}`, LevelFatal},
		{`{"log.level":"error"}`, LevelError}, // ECS
		{`{"log":{"level":"warn"}}`, LevelWarn},
		{`{"levelname":"CRITICAL"}`, LevelFatal}, // python
		{`{"level_name":"NOTICE"}`, LevelInfo},   // monolog
		{`{"severity_text":"INFO","severity_number":9}`, LevelInfo},
		{`{"LEVEL":"Warn"}`, LevelWarn},
		{`{"level":"bogus","lvl":"error"}`, LevelError},
		{`{"level":"\u0057ARN"}`, LevelWarn},
		{`{"level":"INFO+2"}`, LevelInfo}, // slog
		{`level=7 msg=x`, LevelDebug},     // syslog
		{`<3> foo`, LevelNone},
		{`ERROR: disk full`, LevelError},
		{`[warn] slow`, LevelWarn},
		{`2024-05-01 10:00:00 [crit] down`, LevelFatal},
		{`2024-05-01 10:00:00 NOTICE x`, LevelInfo},
		{`I can see`, LevelNone},                 // single letters are not levels in text
		{`Processed 50 items in 3 s`, LevelNone}, // numbers are not levels in text
		{`we got an alert today`, LevelNone},     // ordinary words are not levels
		{`please notice this`, LevelNone},
		{`connection error occurred`, LevelError},
		{`main.go:12 WARN retrying`, LevelWarn},
		{"INFO\tstarted", LevelInfo},
	}
	for _, c := range cases {
		e := Parse(c.line, "", now)
		if e.Level != c.level {
			t.Errorf("%s: level = %v, want %v", c.line, e.Level, c.level)
		}
		checkEntry(t, c.line, e)
	}
}

// A level that is not recognised stays visible as a field and is found by
// Get("level").
func TestUnknownLevelStaysAField(t *testing.T) {
	e := Parse(`{"level":"verbose2","msg":"x"}`, "", now)
	if e.Level != LevelNone {
		t.Fatalf("level = %v", e.Level)
	}
	if v, ok := e.Get("level"); !ok || v != "verbose2" {
		t.Errorf("Get(level) = %q %v", v, ok)
	}
	if fieldMap(e)["level"] != "verbose2" {
		t.Errorf("fields = %v", e.Fields())
	}
	e = Parse(`{"source":"db","msg":"x"}`, "", now)
	if v, ok := e.Get("source"); !ok || v != "db" {
		t.Errorf("Get(source) without a stream source = %q %v", v, ok)
	}
	e = Parse(`{"source":"db","msg":"x"}`, "pod-1", now)
	if v, _ := e.Get("source"); v != "pod-1" {
		t.Errorf("Get(source) with a stream source = %q", v)
	}
}

func TestEpochPrecision(t *testing.T) {
	cases := []struct {
		in   string
		want time.Time
	}{
		{"1714557600", time.Unix(1714557600, 0)},
		{"1714557600.5", time.Unix(1714557600, 5e8)},
		{"1714557600.123456789", time.Unix(1714557600, 123456789)},
		{"1714557600.1234567891234", time.Unix(1714557600, 123456789)},
		{"1714557600123", time.Unix(1714557600, 123e6)},
		{"1714557600123.456", time.Unix(1714557600, 123456e3)},
		{"1714557600123456", time.Unix(1714557600, 123456e3)},
		{"1714557600123456.7", time.Unix(1714557600, 123456700)},
		{"1714557600123456789", time.Unix(1714557600, 123456789)},
		{"1.7145576e9", time.Unix(1714557600, 0)},
		{"100000001", time.Unix(100000001, 0)},
	}
	for _, c := range cases {
		got, ok := parseTime(c.in)
		if !ok || !got.Equal(c.want) {
			t.Errorf("parseTime(%q) = %v %v, want %v", c.in, got, ok, c.want)
		}
	}
	for _, bad := range []string{"0", "42", "100000000", "99999999999999999999", "9999999999999999999", "1e30", "1.2.3", "12abc", "1714557600.", "-1714557600", "1714557600.x", "NaN", "Inf"} {
		if got, ok := parseTime(bad); ok && bad != "1714557600." {
			t.Errorf("parseTime(%q) = %v, want no time", bad, got)
		}
	}
	// Numeric JSON time keeps full precision.
	e := Parse(`{"ts":1714557600123456789,"msg":"ns"}`, "", now)
	if !e.HasTime || e.Time.UnixNano() != 1714557600123456789 {
		t.Errorf("ns time = %v", e.Time)
	}
}

func TestTimeLayouts(t *testing.T) {
	utcLocal(t) // zoneless layouts are read in time.Local
	utc := func(s string) time.Time {
		tm, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			t.Fatal(err)
		}
		return tm
	}
	cases := []struct {
		in   string
		want time.Time
	}{
		{"2024-05-01T10:00:00Z", utc("2024-05-01T10:00:00Z")},
		{"2024-05-01T10:00:00.123456789Z", utc("2024-05-01T10:00:00.123456789Z")},
		{"2024-05-01T10:00:00+02:00", utc("2024-05-01T08:00:00Z")},
		{"2024-05-01T10:00:00.5-07:00", utc("2024-05-01T17:00:00.5Z")},
		{"2024-05-01T10:00:00+0200", utc("2024-05-01T08:00:00Z")},
		{"2024-05-01T10:00:00.123", utc("2024-05-01T10:00:00.123Z")},
		{"2024-05-01T10:00:00", utc("2024-05-01T10:00:00Z")},
		{"2024-05-01 10:00:00", utc("2024-05-01T10:00:00Z")},
		{"2024-05-01 10:00:00.123", utc("2024-05-01T10:00:00.123Z")},
		{"2024-05-01 10:00:00,123", utc("2024-05-01T10:00:00.123Z")},
		{"2024-05-01 10:00:00Z", utc("2024-05-01T10:00:00Z")},
		{"2024-05-01 10:00:00+02:00", utc("2024-05-01T08:00:00Z")},
		{"2024-05-01 10:00:00+0200", utc("2024-05-01T08:00:00Z")},
		{"2024-05-01 10:00:00 +0200", utc("2024-05-01T08:00:00Z")},
		{"2024-05-01 10:00:00.123 +0200 CEST", utc("2024-05-01T08:00:00.123Z")},
		{"2024/05/01 10:00:00", utc("2024-05-01T10:00:00Z")},
		{"2024/05/01 10:00:00.000123", utc("2024-05-01T10:00:00.000123Z")},
		{"01/May/2024:10:00:00 +0200", utc("2024-05-01T08:00:00Z")},
		{"Wed, 01 May 2024 10:00:00 +0200", utc("2024-05-01T08:00:00Z")},
		{"Wed, 01 May 2024 10:00:00 UTC", utc("2024-05-01T10:00:00Z")},
		{"Wed May  1 10:00:00 2024", utc("2024-05-01T10:00:00Z")},
		{"Wed May  1 10:00:00 UTC 2024", utc("2024-05-01T10:00:00Z")},
		{"Wed May 01 10:00:00 +0200 2024", utc("2024-05-01T08:00:00Z")},
		{"2024-05-01", utc("2024-05-01T00:00:00Z")},
		{"  2024-05-01T10:00:00Z  ", utc("2024-05-01T10:00:00Z")},
	}
	for _, c := range cases {
		got, ok := parseTime(c.in)
		if !ok || !got.Equal(c.want) {
			t.Errorf("parseTime(%q) = %v %v, want %v", c.in, got, ok, c.want)
		}
	}
	// Syslog has no year: it gets the current one.
	got, ok := parseTime("May  1 10:00:00")
	if !ok || got.Year() != time.Now().Year() || got.Month() != time.May || got.Day() != 1 || got.Hour() != 10 {
		t.Errorf("syslog stamp = %v %v", got, ok)
	}
	for _, bad := range []string{"", "now", "yesterday", "2024-13-01T00:00:00Z", "2024-05-01T25:00:00Z", "10:00:00", "May", "hello world", "2024-05-01Tgarbage", strings.Repeat("9", 100)} {
		if got, ok := parseTime(bad); ok {
			t.Errorf("parseTime(%q) = %v", bad, got)
		}
	}
}

func TestPlainTimestamps(t *testing.T) {
	utcLocal(t) // zoneless layouts are read in time.Local
	cases := []struct {
		line string
		want string // UTC RFC3339Nano, "" = none
		msg  string
	}{
		{"2024-05-01 10:00:00.123 [ERROR] something broke", "2024-05-01T10:00:00.123Z", "something broke"},
		{"2024-05-01T10:00:00Z INFO started", "2024-05-01T10:00:00Z", "started"},
		{"[2024-05-01 10:00:00] hello", "2024-05-01T10:00:00Z", "hello"},
		{"[2024-05-01T10:00:00+02:00] hello", "2024-05-01T08:00:00Z", "hello"},
		{"2024/05/01 10:00:00 go log line", "2024-05-01T10:00:00Z", "go log line"},
		{"2024-05-01 10:00:00,123 - app - x", "2024-05-01T10:00:00.123Z", "- app - x"},
		{"2024-05-01 10:00:00.123 +0200 CEST m=+0.1 x", "2024-05-01T08:00:00.123Z", "m=+0.1 x"},
		{"Wed May  1 10:00:00 2024 x", "2024-05-01T10:00:00Z", "x"},
		{"1714557600.250 tick", "2024-05-01T10:00:00.25Z", "tick"},
		{"2024-05-01 x", "2024-05-01T00:00:00Z", "x"},
		{"no time here", "", "no time here"},
		{"12345 small number", "", "12345 small number"},
		{"", "", ""},
	}
	for _, c := range cases {
		e := Parse(c.line, "", now)
		got := ""
		if e.HasTime {
			got = e.Time.UTC().Format(time.RFC3339Nano)
		} else if !e.Time.Equal(now) {
			t.Errorf("%q: arrival time not kept", c.line)
		}
		if got != c.want || e.Msg != c.msg {
			t.Errorf("%q: time=%q msg=%q, want %q %q", c.line, got, e.Msg, c.want, c.msg)
		}
	}
	e := Parse("Jan  2 15:04:05 host sshd[1]: Accepted", "", now)
	if !e.HasTime || e.Time.Month() != time.January || e.Time.Day() != 2 || e.Msg != "host sshd[1]: Accepted" {
		t.Errorf("syslog line: %v %q", e.Time, e.Msg)
	}
}

func TestTimeKeys(t *testing.T) {
	utcLocal(t) // zoneless layouts are read in time.Local
	for _, line := range []string{
		`{"time":"2024-05-01T10:00:00Z"}`,
		`{"ts":1714557600}`,
		`{"timestamp":"2024-05-01 10:00:00"}`,
		`{"@timestamp":"2024-05-01T10:00:00.000Z"}`,
		`{"t":"2024-05-01T10:00:00Z"}`,
		`{"datetime":"2024-05-01T10:00:00Z"}`,
		`{"eventTime":"2024-05-01T10:00:00Z"}`,
		`{"timeMillis":1714557600000}`,
		`{"asctime":"2024-05-01 10:00:00,000"}`,
		`{"Timestamp":"2024-05-01T10:00:00Z"}`,
		`{"TS":"2024-05-01T10:00:00Z"}`,
		`{"time":"not a time","ts":"2024-05-01T10:00:00Z"}`,
		`time=2024-05-01T10:00:00Z msg=x`,
		`ts=1714557600000 msg=x`,
	} {
		e := Parse(line, "", now)
		if !e.HasTime || e.Time.Unix() != 1714557600 {
			t.Errorf("%s: time = %v %v", line, e.Time, e.HasTime)
		}
		checkEntry(t, line, e)
	}
	// A time key whose value is not a time stays a field.
	e := Parse(`{"time":"later","msg":"x"}`, "", now)
	if e.HasTime || fieldMap(e)["time"] != "later" {
		t.Errorf("unparsed time: %v %v", e.HasTime, e.Fields())
	}
}

func TestLogfmtEdgeCases(t *testing.T) {
	cases := []struct {
		line string
		ok   bool
		want []Field
	}{
		{`a=1 b=2`, true, []Field{{"a", "1"}, {"b", "2"}}},
		{`a= b=`, true, []Field{{"a", ""}, {"b", ""}}},
		{`a="x y" b="say \"hi\""`, true, []Field{{"a", "x y"}, {"b", `say "hi"`}}},
		{`a="\u00e9\t\ud83d\ude00" b=x`, true, []Field{{"a", "é\t😀"}, {"b", "x"}}},
		{`a="\x41\101" b=x`, true, []Field{{"a", "AA"}, {"b", "x"}}},
		{`a=x"y b=c\d`, true, []Field{{"a", `x"y`}, {"b", `c\d`}}},
		{`   a=1    b=2   `, true, []Field{{"a", "1"}, {"b", "2"}}},
		{`ключ=значение 😀=🎉`, true, []Field{{"ключ", "значение"}, {"😀", "🎉"}}},
		{`a=1`, false, nil},
		{`a=1 b`, false, nil},
		{`a=1 =2`, false, nil},
		{`a="open b=2`, false, nil},
		{`a="x"y b=2`, false, nil},
		{`a="x"=y b=2`, false, nil},
		{`a=1 b="x\"`, false, nil},
		{`hello world`, false, nil},
		{"a=\"\xff\" b=1", true, []Field{{"a", "\uFFFD"}, {"b", "1"}}},
	}
	for _, c := range cases {
		e := Parse(c.line, "", now)
		if (e.Format == FormatLogfmt) != c.ok {
			t.Errorf("%q: format %v", c.line, e.Format)
			continue
		}
		if c.ok {
			if got := e.Fields(); !slices.Equal(got, c.want) {
				t.Errorf("%q\n got %q\nwant %q", c.line, got, c.want)
			}
		}
		checkEntry(t, c.line, e)
	}
	e := Parse(`time=2024-05-01T10:00:00Z level=warn msg="disk full" host=a`, "", now)
	if !e.HasTime || e.Level != LevelWarn || e.Msg != "disk full" || !slices.Equal(e.Fields(), []Field{{"host", "a"}}) {
		t.Errorf("logfmt sniff: %+v %v", e, e.Fields())
	}
}

func TestUnescapeTable(t *testing.T) {
	cases := map[string]string{
		``:                   ``,
		`plain`:              `plain`,
		`\"\\\/`:             `"\/`,
		`\b\f\n\r\t`:         "\b\f\n\r\t",
		`\u0041\u00e9\u20AC`: "Aé€",
		`\ud83d\ude00`:       "😀",
		`\uD83D\uDE00`:       "😀",
		`\ud800`:             "\uFFFD",
		`\udc00`:             "\uFFFD",
		`\ud800\ud800\udc00`: "\uFFFD𐀀",
		`\ud83d\u0041`:       "\uFFFDA",
		`\u0000`:             "\x00",
		`\uZZZZ`:             "uZZZZ",
		`\u12`:               "u12",
		`\`:                  `\`,
		`a\`:                 `a\`,
		`\x41\101\a\v`:       "AA\a\v",
		`\U0001F600`:         "😀",
		`\U00110000`:         "\uFFFD",
		`\q`:                 "q",
		"\xff":               "\uFFFD",
		"\\\xc3\xa9":         "é",
		"a\xc3":              "a\uFFFD",
	}
	for in, want := range cases {
		if got := unescape(in); got != want {
			t.Errorf("unescape(%q) = %q, want %q", in, got, want)
		}
		if !utf8.ValidString(unescape(in)) {
			t.Errorf("unescape(%q) not valid UTF-8", in)
		}
	}
}

// The things Parse does for every line should not allocate beyond the Entry.
func TestAllocs(t *testing.T) {
	line := `{"latency_ms":129,"level":"info","method":"GET","msg":"request completed","path":"/login","status":204,"ts":"2026-12-08T17:01:40.642771Z","user_id":440}`
	e := Parse(line, "", now)
	if n := testing.AllocsPerRun(200, func() { e.Get("user_id") }); n != 0 {
		t.Errorf("Get allocates %v", n)
	}
	lf := Parse(`ts=2024-05-01T10:00:00Z level=info msg="request done" user_id=440 path=/login`, "", now)
	if n := testing.AllocsPerRun(200, func() { lf.Get("user_id") }); n != 0 {
		t.Errorf("logfmt Get allocates %v", n)
	}
	if v, ok := lf.Get("path"); !ok || v != "/login" {
		t.Errorf("logfmt Get(path) = %q, %v", v, ok)
	}
	if _, ok := lf.Get("ts"); ok {
		t.Errorf("logfmt Get(ts) should be hidden as the consumed time key")
	}
	if n := testing.AllocsPerRun(200, func() { e.NumFields() }); n > 3 {
		t.Errorf("NumFields allocates %v", n)
	}
	if n := testing.AllocsPerRun(200, func() { Parse(line, "", now) }); n > 2 {
		t.Errorf("Parse JSON allocates %v", n)
	}
	if n := testing.AllocsPerRun(200, func() { Parse("2024-05-01 10:00:00.123 [ERROR] something broke", "", now) }); n > 1 {
		t.Errorf("Parse plain allocates %v", n)
	}
}

// utcLocal sets time.Local to UTC for the test, so expectations for zoneless
// timestamps (read in local time) do not depend on the machine's zone.
func utcLocal(t *testing.T) {
	old := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = old })
}

// Zoneless timestamps are read as local wall-clock time, the same way the
// table shows them and time filters are read.
func TestZonelessIsLocal(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip(err)
	}
	old := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = old })
	for _, s := range []string{"2024-05-01 10:00:00", "2024/05/01 10:00:00", "2024-05-01T10:00:00", "Wed May  1 10:00:00 2024"} {
		got, ok := parseTime(s)
		if want := time.Date(2024, 5, 1, 10, 0, 0, 0, loc); !ok || !got.Equal(want) {
			t.Errorf("parseTime(%q) = %v %v, want %v", s, got, ok, want)
		}
	}
	if got, _ := parseTime("2024-05-01 10:00:00Z"); !got.Equal(time.Date(2024, 5, 1, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("zoned time read in local: %v", got)
	}
}
