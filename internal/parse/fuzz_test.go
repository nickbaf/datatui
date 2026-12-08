package parse

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// leaf is one flattened key/value pair.
type leaf struct{ K, V string }

// refFlatten flattens a JSON object the way walkJSON is specified to, but
// using encoding/json: nested objects become dotted keys (up to maxDepth),
// empty nested objects become "{}", strings are decoded, and every other
// value (numbers, true/false/null, arrays, objects past maxDepth) is kept as
// its raw text. Order and duplicate keys are preserved.
func refFlatten(line string) ([]leaf, bool) {
	dec := json.NewDecoder(strings.NewReader(line))
	dec.UseNumber()
	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return nil, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, false // more than one value
	}
	if len(raw) == 0 || raw[0] != '{' {
		return nil, false
	}
	out := []leaf{}
	if err := refObject(raw, "", 1, &out); err != nil {
		return nil, false
	}
	return out, true
}

func refObject(raw []byte, prefix string, depth int, out *[]leaf) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if _, err := dec.Token(); err != nil { // {
		return err
	}
	n := 0
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return err
		}
		k := kt.(string)
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return err
		}
		n++
		full := k
		if depth > 1 {
			full = prefix + "." + k
		}
		switch {
		case v[0] == '{' && depth < maxDepth:
			if err := refObject(v, full, depth+1, out); err != nil {
				return err
			}
		case v[0] == '"':
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				return err
			}
			*out = append(*out, leaf{full, s})
		default:
			*out = append(*out, leaf{full, string(v)})
		}
	}
	if n == 0 && depth > 1 {
		*out = append(*out, leaf{prefix, "{}"})
	}
	return nil
}

// ourLeaves walks s with walkJSON and decodes strings.
func ourLeaves(s string) ([]leaf, bool) {
	out := []leaf{}
	ok := walkJSON(s, func(k, v string, esc bool) bool {
		if esc {
			v = unescape(v)
		}
		out = append(out, leaf{strings.Clone(k), v})
		return true
	})
	return out, ok
}

func isReserved(e *Entry, k string) bool {
	switch k {
	case "level", "lvl":
		return e.Level != LevelNone
	case "msg", "message", "time":
		return true
	case "source", "src":
		return e.Source != ""
	}
	return false
}

// checkEntry checks the invariants every parsed entry must hold.
func checkEntry(t *testing.T, line string, e *Entry) {
	t.Helper()
	if e.Level > LevelFatal || e.Format > FormatLogfmt {
		t.Fatalf("bad level/format %d/%d for %q", e.Level, e.Format, line)
	}
	if js := e.JSON(); js != "" {
		if e.Format != FormatJSON || !strings.HasSuffix(e.Raw, js) || js[0] != '{' {
			t.Fatalf("JSON() = %q for %q", js, line)
		}
	}
	fields := e.Fields()
	if n := e.NumFields(); n != len(fields) {
		t.Fatalf("NumFields = %d, len(Fields) = %d for %q", n, len(fields), line)
	}
	// EachField stops when asked to.
	for stop := 0; stop < len(fields) && stop < 8; stop++ {
		calls := 0
		e.EachField(func(k, v string) bool {
			if k != fields[calls].Key || v != fields[calls].Value {
				t.Fatalf("EachField #%d = %q=%q, Fields has %q=%q (%q)", calls, k, v, fields[calls].Key, fields[calls].Value, line)
			}
			calls++
			return calls <= stop
		})
		if calls != stop+1 {
			t.Fatalf("EachField stopping at %d made %d calls for %q", stop, calls, line)
		}
	}
	// Get agrees with the first occurrence of every key in Fields.
	seen := map[string]bool{}
	for _, f := range fields {
		if seen[f.Key] {
			continue
		}
		seen[f.Key] = true
		if isReserved(e, f.Key) {
			continue
		}
		v, ok := e.Get(f.Key)
		if !ok || v != f.Value {
			t.Fatalf("Get(%q) = %q,%v; Fields has %q (%q)", f.Key, v, ok, f.Value, line)
		}
	}
	// Get(msg) reports the message only when the line has one (has:msg).
	if v, ok := e.Get("msg"); ok != (e.Msg != "" || e.mk >= 0) || (ok && v != e.Msg) {
		t.Fatalf("Get(msg) = %q,%v; Msg = %q", v, ok, e.Msg)
	}
	// Get(time) is the parsed timestamp, or else a plain field named "time"
	// whose value is not a timestamp (like an unrecognised level).
	timeField := false
	for _, f := range e.Fields() {
		if f.Key == "time" {
			timeField = true
		}
	}
	if _, ok := e.Get("time"); ok != (e.HasTime || timeField) {
		t.Fatalf("Get(time) ok=%v; HasTime = %v, time field = %v (%q)", ok, e.HasTime, timeField, line)
	}
	if e.Level != LevelNone {
		if v, _ := e.Get("level"); v != e.Level.Name() {
			t.Fatalf("Get(level) = %q; Level = %v", v, e.Level)
		}
	}
}

var parseSeeds = []string{
	``,
	`{}`,
	`{ }`,
	` {"a":1} `,
	`{"a":{}}`,
	`{"a":{"b":{}}}`,
	`{"":{"":1}}`,
	`{"a":{"b":{"c":"d"}},"a.b.c":"e"}`,
	`{"ts":"2024-05-01T10:00:00.123Z","level":"WARN","msg":"disk \"almost\" full","host":"a","disk":{"used":91,"dev":"sda"},"tags":["x","y"],"empty":{}}`,
	`{"msg":"a","msg":"b","Msg":"c"}`,
	`{"level":"bogus","Level":"warn"}`,
	`{"emoji":"😀","k😀":"v","esc":"\ud83d\ude00","lone":"\ud800","bs":"a\\b\/c\"d"}`,
	`{"n":-1.5e+10,"z":0,"t":true,"f":false,"nil":null}`,
	`{"arr":[{"a":1},{"b":[2,3]}],"s":"]}"}`,
	"{\"a\"\t:\r\n1 ,\"b\" : \"c\" }",
	`{"a":1} trailing`,
	`{"a":1}}`,
	`{"a":1,}`,
	`{"a":}`,
	`{"a" 1}`,
	`{"a":"unterminated}`,
	`{"a":[1,2}`,
	`{"a":"\u00"}`,
	"{\"bad\":\"\xff\xfe\"}",
	"{\"\xff\":1}",
	`2024-05-01T10:00:00.5Z stdout F {"severity":"critical","message":"boom"}`,
	`2024-05-01T10:00:00.5Z stderr P {"x":1}`,
	`[2024-05-01 10:00:00] ERROR request failed {"status":500}`,
	`level=error msg="db down" retry=3`,
	`a=1 b="x \"y\" z" c=`,
	`a="x"y b=2`,
	`a=1 =2`,
	`time=1714557600 level=30 msg=hi`,
	`2024-05-01 10:00:00.123 [ERROR] something broke`,
	`Jan  2 15:04:05 host sshd[1]: Accepted`,
	`just some text`,
	`Processed 50 items in 3s`,
	`{"time":1714557600,"lvl":30,"event":"pino style"}`,
	`{"log":"hello\n","stream":"stdout","time":"2024-05-01T10:00:00.000000001Z"}`,
	`{"ts":"99999999999999999999999","level":"7"}`,
}

func FuzzParse(f *testing.F) {
	for _, s := range parseSeeds {
		f.Add(s)
	}
	f.Add(strings.Repeat(`{"a":`, 200) + "1" + strings.Repeat("}", 200))
	f.Add(`{"` + strings.Repeat("k", 300) + `":{"` + strings.Repeat("j", 300) + `":1}}`)
	f.Fuzz(func(t *testing.T, line string) {
		e := Parse(line, "src", now)
		checkEntry(t, line, e)
		e2 := Parse(line, "", now)
		checkEntry(t, line, e2)

		ref, valid := refFlatten(line)
		ours, ok := ourLeaves(line)
		if !valid {
			return
		}
		if !ok {
			t.Fatalf("encoding/json accepts %q but walkJSON does not", line)
		}
		if !slices.Equal(ours, ref) {
			t.Fatalf("leaves differ for %q\n ours %q\n  ref %q", line, ours, ref)
		}
		if e.Format != FormatJSON {
			t.Fatalf("valid JSON object %q parsed as format %d", line, e.Format)
		}
		var want []Field
		for _, l := range ref {
			if !e.consumed(l.K) {
				want = append(want, Field{l.K, l.V})
			}
		}
		if got := e.Fields(); !slices.Equal(got, want) {
			t.Fatalf("Fields(%q)\n got %q\nwant %q", line, got, want)
		}
		if e.mk >= 0 {
			// Msg is the first leaf whose key is the message key.
			for _, l := range ref {
				if k, i := tableAt(e.rv).classify(l.K); k == keyMsg && i == e.mk {
					if e.Msg != strings.TrimRight(l.V, "\r\n") {
						t.Fatalf("Msg = %q, want %q (%q)", e.Msg, l.V, line)
					}
					break
				}
			}
		}
		// Consumed keys are not reachable through Get.
		for _, l := range ref {
			if e.consumed(l.K) && !isReserved(e, l.K) {
				if v, ok := e.Get(l.K); ok {
					t.Fatalf("Get(%q) = %q for a consumed key (%q)", l.K, v, line)
				}
			}
		}
	})
}

func FuzzLogfmt(f *testing.F) {
	for _, s := range parseSeeds {
		f.Add(s)
	}
	f.Add(`a=1 b=2`)
	f.Add(`k="\u00e9\t\x41\101" k2=v`)
	f.Add(`  a=1   b=2  `)
	f.Add(`a=1 b="unterminated`)
	f.Add(`a=1 b="x\"`)
	f.Fuzz(func(t *testing.T, line string) {
		var pairs []leaf
		ok := walkLogfmt(line, func(k, v string, esc bool) bool {
			if esc {
				v = unescape(v)
			}
			pairs = append(pairs, leaf{k, v})
			return true
		})
		if ok != walkLogfmt(line, nil) {
			t.Fatalf("walkLogfmt with and without fn disagree on %q", line)
		}
		// Early stop always reports success and stops.
		calls := 0
		walkLogfmt(line, func(string, string, bool) bool { calls++; return false })
		if calls > 1 {
			t.Fatalf("walk did not stop: %d calls", calls)
		}
		if !ok {
			return
		}
		if len(pairs) < 2 {
			t.Fatalf("accepted %q with %d pairs", line, len(pairs))
		}
		// Re-encode and walk again: the same pairs come back.
		var sb strings.Builder
		for i, p := range pairs {
			if p.K == "" || strings.ContainsAny(p.K, " =") {
				t.Fatalf("bad key %q from %q", p.K, line)
			}
			if i > 0 {
				sb.WriteByte(' ')
			}
			sb.WriteString(p.K)
			sb.WriteByte('=')
			if strings.ContainsAny(p.V, " \"\\") || !utf8.ValidString(p.V) {
				if !utf8.ValidString(p.V) {
					// Only unquoted values keep raw bytes; they need no quotes.
					sb.WriteString(p.V)
					continue
				}
				q, _ := json.Marshal(p.V)
				sb.Write(q)
			} else {
				sb.WriteString(p.V)
			}
		}
		var again []leaf
		walkLogfmt(sb.String(), func(k, v string, esc bool) bool {
			if esc {
				v = unescape(v)
			}
			again = append(again, leaf{k, v})
			return true
		})
		if !slices.Equal(pairs, again) {
			t.Fatalf("round trip of %q via %q:\n got %q\nwant %q", line, sb.String(), again, pairs)
		}

		e := Parse(line, "", now)
		checkEntry(t, line, e)
		if e.Format == FormatLogfmt {
			var want []Field
			for _, p := range pairs {
				if !e.consumed(p.K) {
					want = append(want, Field{p.K, p.V})
				}
			}
			if strings.TrimLeft(line, " \t") == line && !strings.HasSuffix(line, "\n") && !strings.HasSuffix(line, "\r") {
				if got := e.Fields(); !slices.Equal(got, want) {
					t.Fatalf("Fields(%q)\n got %q\nwant %q", line, got, want)
				}
			}
		}
	})
}

// FuzzLogfmtBuild builds lines from arbitrary keys and values and checks
// they are read back exactly.
func FuzzLogfmtBuild(f *testing.F) {
	f.Add("a", "1", "msg", "hello world")
	f.Add("k", `quote " and \ backslash`, "emoji😀", "😀 x")
	f.Add("e", "", "t", "\t\n")
	f.Fuzz(func(t *testing.T, k1, v1, k2, v2 string) {
		for _, k := range []string{k1, k2} {
			if k == "" || strings.ContainsAny(k, " =") {
				return
			}
		}
		if !utf8.ValidString(v1) || !utf8.ValidString(v2) {
			return
		}
		enc := func(v string) string {
			b, _ := json.Marshal(v)
			return string(b)
		}
		line := k1 + "=" + enc(v1) + " " + k2 + "=" + enc(v2)
		var got []leaf
		if !walkLogfmt(line, func(k, v string, esc bool) bool {
			if esc {
				v = unescape(v)
			}
			got = append(got, leaf{k, v})
			return true
		}) {
			t.Fatalf("rejected %q", line)
		}
		want := []leaf{{k1, v1}, {k2, v2}}
		if !slices.Equal(got, want) {
			t.Fatalf("%q\n got %q\nwant %q", line, got, want)
		}
	})
}

func FuzzUnescape(f *testing.F) {
	for _, s := range []string{
		``, `plain`, `a\"b`, `\\`, `\/`, `\b\f\n\r\t`, `\u0041`, `\u00e9`, `\u20AC`,
		`\ud83d\ude00`, `\ud800`, `\udc00`, `\ud800\u0041`, `\ud800\ud800\udc00`,
		`\u0000`, `\uZZZZ`, `\u12`, `\`, `a\`, `\x41`, `\101`, `\U0001F600`, `\a\v`,
		`\q`, "\xff", "é\\é", "\\\xc3\xa9", `\U00110000`, `\377`,
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, body string) {
		got := unescape(body)
		if !utf8.ValidString(got) {
			t.Fatalf("unescape(%q) = %q is not valid UTF-8", body, got)
		}
		if !strings.Contains(body, `\`) && utf8.ValidString(body) && got != body {
			t.Fatalf("unescape(%q) = %q changed a string without escapes", body, got)
		}
		quoted := `"` + body + `"`
		if !json.Valid([]byte(quoted)) {
			return
		}
		var want string
		if err := json.Unmarshal([]byte(quoted), &want); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("unescape(%q) = %q, encoding/json says %q", body, got, want)
		}
		if u, err := strconv.Unquote(quoted); err == nil && utf8.ValidString(body) && u != got {
			t.Fatalf("unescape(%q) = %q, strconv.Unquote says %q", body, got, u)
		}
		// The walker flags exactly the strings that need decoding.
		w := jwalker{s: quoted}
		v, esc, ok := w.str()
		if !ok || v != body {
			t.Fatalf("str(%q) = %q,%v", quoted, v, ok)
		}
		if !esc && got != body {
			t.Fatalf("str(%q) did not flag a string that needs decoding", quoted)
		}
	})
}

// FuzzTime checks the time readers never panic and stay in bounds.
func FuzzTime(f *testing.F) {
	for _, s := range []string{
		"1714557600", "1714557600.123456789", "1714557600123456789", "1e9", "1.7e9", "9e18", "99999999999999999999",
		"2024-05-01T10:00:00Z", "2024-05-01 10:00:00,123 +0200 CEST", "[2024-05-01 10:00:00] x", "Jan  2 15:04:05 h",
		"Wed May  1 10:00:00 UTC 2024", "01/May/2024:10:00:00 +0200", "2024-05-01", "", " ", "[", "[]", "] [",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if tm, ok := parseTime(s); ok && tm.IsZero() {
			t.Fatalf("parseTime(%q) ok with zero time", s)
		}
		if _, n, ok := leadingTime(s); ok && (n <= 0 || n > len(s)) {
			t.Fatalf("leadingTime(%q) used %d bytes", s, n)
		}
		e := Parse(s, "", now)
		if !e.HasTime && !e.Time.Equal(now) {
			t.Fatalf("%q: no time but Time = %v", s, e.Time)
		}
	})
}

// FuzzJSONBuild builds objects from arbitrary keys and values with
// encoding/json, so every escape it can produce is checked through Parse.
func FuzzJSONBuild(f *testing.F) {
	f.Add("msg", "hello \"world\"", "k.k", "😀 <>&", uint8(2), true)
	f.Add("", "", "", "", uint8(0), false)
	f.Add("level", "WARN", "time", "2024-05-01T10:00:00Z", uint8(70), true)
	f.Add("a", "\xff\x00\x1f", "\xed\xa0\x80", "b", uint8(1), true)
	f.Fuzz(func(t *testing.T, k1, v1, k2, v2 string, depth uint8, html bool) {
		var inner any = map[string]any{k2: v2, "n": json.Number("-1.5e3"), "a": []any{v1, nil, true}}
		for i := 0; i < int(depth)%80; i++ {
			inner = map[string]any{k2: inner}
		}
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(html)
		if err := enc.Encode(map[string]any{k1: v1, k2: inner}); err != nil {
			t.Skip()
		}
		line := strings.TrimRight(buf.String(), "\n")
		ref, ok := refFlatten(line)
		if !ok {
			t.Fatalf("reference rejects %q", line)
		}
		ours, ok := ourLeaves(line)
		if !ok || !slices.Equal(ours, ref) {
			t.Fatalf("leaves differ for %q\n ours %q\n  ref %q", line, ours, ref)
		}
		e := Parse(line, "", now)
		if e.Format != FormatJSON {
			t.Fatalf("not JSON: %q", line)
		}
		checkEntry(t, line, e)
		for _, l := range ref {
			if !utf8.ValidString(l.V) {
				t.Fatalf("invalid UTF-8 value %q", l.V)
			}
		}
	})
}

// FuzzParseRoles parses with random preferred role keys and checks the same
// invariants as FuzzParse, plus that a preferred key supplies its role.
func FuzzParseRoles(f *testing.F) {
	f.Add(`{"sev":"E","when":"2024-05-01T10:00:00Z","text2":"hi","msg":"x"}`, "sev", "when", "text2")
	f.Add(`{"log":{"sev":"warn"},"level":"info"}`, "LOG.Sev", "", "")
	f.Add(`sev=error when=1714557600 text2="a b" msg=x`, "sev", "when", "text2")
	f.Add(`{"level":"2024-05-01T10:00:00Z","ts":"info"}`, "ts", "level", "msg")
	f.Add(`{"a":"1","a":"error"}`, "a", "a", "a")
	for _, s := range parseSeeds {
		f.Add(s, "level", "time", "message")
	}
	f.Fuzz(func(t *testing.T, line, lk, tk, mk string) {
		SetRoleKeys([]string{lk}, []string{tk}, []string{mk})
		defer SetRoleKeys(nil, nil, nil)
		e := Parse(line, "src", now)
		checkEntry(t, line, e)
		ref, valid := refFlatten(line)
		if !valid || e.Format != FormatJSON {
			return
		}
		var want []Field
		for _, l := range ref {
			if !e.consumed(l.K) {
				want = append(want, Field{l.K, l.V})
			}
		}
		if got := e.Fields(); !slices.Equal(got, want) {
			t.Fatalf("Fields(%q)\n got %q\nwant %q", line, got, want)
		}
		// A preferred level key with a recognisable value sets the level
		// from its first such occurrence. (Keys are taken in the order
		// level, time, message, so the level key is never shadowed.)
		lkey := strings.TrimSpace(lk)
		if lkey == "" {
			return
		}
		for _, l := range ref {
			if !equalFoldASCII(l.K, lkey) {
				continue
			}
			if lv := ParseLevel(l.V); lv != LevelNone {
				if e.Level != lv {
					t.Fatalf("level %v, want %v from %q (%q)", e.Level, lv, l.K, line)
				}
				if v, ok := e.Get(l.K); ok && !isReserved(e, l.K) {
					t.Fatalf("preferred level key %q still readable as %q", l.K, v)
				}
				break
			}
		}
	})
}
