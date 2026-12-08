package query

import (
	"encoding/json"
	"math/rand"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nickbaf/datatui/internal/parse"
)

var fuzzAt = time.Date(2026, 1, 2, 10, 30, 0, 0, time.UTC)

// fuzzEntries is a varied set of lines every query is matched against.
func fuzzEntries() []*parse.Entry {
	lines := []string{
		`{"ts":"2026-01-02T10:30:00Z","level":"error","msg":"Connection timeout to db","user_id":42,"latency_ms":731,"path":"/api/v1/users","error":{"type":"Timeout","code":504}}`,
		`{"level":"info","msg":"ok","tags":["a","b"],"n":null,"f":1.5e3,"esc":"a\"b\\c\u00e9\n"}`,
		`{"msg":"no level","nested":{"deep":{"k":"v"}},"empty":""}`,
		`{"bad json`,
		`ts=2026-01-02T10:30:00Z level=warn msg="slow request" latency_ms=1200 path=/x user="Ann Lee"`,
		`level=debug msg="quoted \"inner\" text" k=`,
		`2026-01-02 10:30:00 ERROR something failed: code=7`,
		`plain text line with ÄÖÜ ünïcödé and K (kelvin)`,
		``,
		`   `,
		"\x00\xff\xfe invalid utf8",
		`nan=NaN inf=+Inf neg=-3 hex=0x10`,
	}
	out := make([]*parse.Entry, 0, len(lines))
	for i, l := range lines {
		out = append(out, parse.Parse(l, "src-"+strconv.Itoa(i), fuzzAt))
	}
	return out
}

var querySeeds = []string{
	"", " ", "-", "--", "\"", `""`, `-""`, `"abc`, `"a\"b"`, `"a\`, `\`,
	"/", "//", "-/", "-//", "/(/", "/a\\/b/", `/a"b/`, "/[/", "/\\", `/\pL+/`,
	"a:", ":", ":a", "=", "=a", ">", ">=", "<", "<=5", "a>", "a>=", "a<=",
	"level:", "level:,", "level:,,err,", "level>=warn", "level<trace", "level>loud",
	"lvl<=info", "level=error", "time>=2026-01-02", "time<10:00", "time>x",
	`time>="2026-01-02 10:00:00"`, "time:/2026/", "time=2026", "has:", "has:\"a b\"",
	"-has:error.type", "error.type=Timeout", "error.code>500", "latency_ms>abc",
	"nan>=1", "x>=nan", "f>1e3", "path:/^\\/api/", "path:/x", "-path:/x/",
	"user=\"Ann Lee\"", "user:ann,bob", "user:\"ann,lee\"", "msg:\"slow", `k=""`,
	"ÄÖÜ", "ünï", "K", "/ÄÖ/", "\x00", "\xff", "a b c", "a\tb", "  a   b  ",
	"-level:info -msg:ok -/time/", "a:b:c=d>e", "\"unterminated phrase with spaces",
	"/unterminated regex with spaces", "key:/unterminated",
}

func FuzzQueryParse(f *testing.F) {
	for _, s := range querySeeds {
		f.Add(s)
	}
	entries := fuzzEntries()
	f.Fuzz(func(t *testing.T, s string) {
		q, err := Parse(s)
		if q == nil {
			t.Fatalf("Parse(%q) returned nil query (err=%v)", s, err)
		}
		if err != nil {
			return
		}
		q.Highlights()
		q.Empty()
		for _, term := range q.Terms {
			if term.Raw == "" {
				t.Fatalf("Parse(%q): empty token", s)
			}
		}
		for _, e := range entries {
			q.Match(e)
		}
		// Negating a single term inverts its result.
		for _, term := range q.Terms {
			if term.Neg || isNoop(term) {
				continue
			}
			nq, err := Parse("-" + term.Raw)
			if err != nil || len(nq.Terms) != 1 || !nq.Terms[0].Neg {
				t.Fatalf("negating %q: %v %+v", term.Raw, err, nq)
			}
			pos := &Query{Terms: []Term{term}}
			for _, e := range entries {
				if pos.Match(e) == nq.Match(e) {
					t.Fatalf("%q and its negation agree on %q", term.Raw, e.Raw)
				}
			}
		}
	})
}

func isNoop(t Term) bool { return t.Op == OpText && t.Values[0] == "" }

// TestTokenizeSeeds checks tokenizer invariants on the fuzz seeds: no empty
// tokens, no token starting with a space, and no bytes lost except the
// separating spaces.
func TestTokenizeSeeds(t *testing.T) {
	for _, s := range querySeeds {
		toks := tokenize(s)
		n := 0
		for _, tok := range toks {
			if tok == "" || tok[0] == ' ' {
				t.Errorf("tokenize(%q) produced %q", s, tok)
			}
			n += len(tok)
		}
		if want := len(s) - strings.Count(s, " "); n > len(s) || n < want {
			t.Errorf("tokenize(%q) kept %d bytes of %d (non-space %d)", s, n, len(s), want)
		}
	}
}

// checkRoundTrip verifies that key=Quote(v) matches an entry whose field
// "k" holds exactly v, and does not match neighbours of v.
func checkRoundTrip(t *testing.T, v string) {
	t.Helper()
	jv, _ := json.Marshal(v) // replaces invalid UTF-8 with U+FFFD
	jsonE := parse.Parse(`{"msg":"m","k":`+string(jv)+`}`, "s", fuzzAt)
	logfmtE := parse.Parse(`msg=m k=`+strconv.Quote(v), "s", fuzzAt)
	for _, e := range []*parse.Entry{jsonE, logfmtE} {
		got, ok := e.Get("k")
		if !ok {
			t.Fatalf("entry %q has no field k", e.Raw)
		}
		if utf8.ValidString(v) && got != v {
			// Not a query bug; skip and let the parse package own it.
			t.Skipf("parse: Get(k)=%q, want %q (line %q)", got, v, e.Raw)
		}
		for _, op := range []string{"=", ":"} {
			term := "k" + op + Quote(got)
			q, err := Parse(term)
			if err != nil {
				t.Fatalf("Parse(%q): %v", term, err)
			}
			if len(q.Terms) != 1 {
				t.Fatalf("Parse(%q) gave %d terms", term, len(q.Terms))
			}
			if !q.Match(e) {
				t.Fatalf("%q does not match field value %q (line %q)", term, got, e.Raw)
			}
			// Also as part of a larger query.
			q2, err := Parse("msg:m " + term + " has:k")
			if err != nil || len(q2.Terms) != 3 || !q2.Match(e) {
				t.Fatalf("%q inside a query: err=%v terms=%d", term, err, len(q2.Terms))
			}
			if op == "=" {
				if q.Terms[0].Values[0] != got || len(q.Terms[0].Values) != 1 {
					t.Fatalf("%q parsed to values %q, want [%q]", term, q.Terms[0].Values, got)
				}
				for _, other := range []string{got + "x", "x" + got} {
					oq, _ := Parse("k=" + Quote(other))
					if oq.Match(e) {
						t.Fatalf("k=%s matched %q", Quote(other), got)
					}
				}
			}
		}
	}
	// As free text against a plain line containing v.
	if utf8.ValidString(v) && !strings.ContainsAny(v, "\r\n") {
		plain := parse.Parse("before "+v+" after", "s", fuzzAt)
		q, err := Parse(Quote(v))
		if err != nil || len(q.Terms) != 1 || !q.Match(plain) {
			t.Fatalf("text %s does not match %q: err=%v", Quote(v), plain.Raw, err)
		}
	}
}

var valueSeeds = []string{
	"", " ", "a", "A b", "a b c", `"`, `""`, `a"b`, `\`, `a\`, `\"`, `\\"`,
	",", "a,b", ",a,", ":", "a:b", "=", "a=b", "<", ">", ">=5", "-", "-a", "--",
	"/", "/a", "/a/", "a/b", "a/", "//", "\t", "a\tb", "\n", "\x00", "é", "Ä",
	"日本語 テキスト", "emoji 😀", "\u2028", "<script>&", "has:x", "level:error",
	`C:\path\to`, `\d+`, "NaN", "1e3", "'single'", "`back`", "\u00a0nbsp",
	"trailing space ", " leading", "multi  space", `"quoted"`, "\x7f", "\xff",
}

func FuzzQuoteRoundTrip(f *testing.F) {
	for _, v := range valueSeeds {
		f.Add(v)
	}
	f.Fuzz(checkRoundTrip)
}

// TestQuoteRoundTripRandom covers many random values deterministically.
func TestQuoteRoundTripRandom(t *testing.T) {
	alphabet := []rune(` "\,:=<>/-_.aZ09é日😀` + "\t\n\x00")
	r := rand.New(rand.NewSource(1))
	for i := 0; i < 2000; i++ {
		n := r.Intn(8)
		var b strings.Builder
		for j := 0; j < n; j++ {
			b.WriteRune(alphabet[r.Intn(len(alphabet))])
		}
		v := b.String()
		t.Run(strconv.Quote(v), func(t *testing.T) { checkRoundTrip(t, v) })
	}
}

// checkKeyRoundTrip: a term built as QuoteKey(key) + "=" + Quote(val), the way
// the UI builds field filters, parses back to exactly that key and matches a
// line that has that field.
func checkKeyRoundTrip(t *testing.T, k string) {
	if k == "" || !utf8.ValidString(k) {
		return
	}
	kj, _ := json.Marshal(k)
	e := parse.Parse(`{"other":1,`+string(kj)+`:"v w"}`, "s", fuzzAt)
	if got, ok := e.Get(k); !ok || got != "v w" {
		return // a special or consumed key (level, msg, ts, ...)
	}
	for _, op := range []string{"=", ":"} {
		term := QuoteKey(k) + op + Quote("v w")
		q, err := Parse(term)
		if err != nil || len(q.Terms) != 1 {
			t.Fatalf("%s: err=%v terms=%d", term, err, len(q.Terms))
		}
		if q.Terms[0].Key != k {
			t.Fatalf("%s parsed to key %q, want %q", term, q.Terms[0].Key, k)
		}
		if !q.Match(e) {
			t.Fatalf("%s does not match %q", term, e.Raw)
		}
	}
}

var keySeeds = []string{
	"a", "a:b", "a b", "a=b", "a<b", "a>b", `a"b`, "-a", "/a", "a/b", `a\b`,
	"has", "日本", "😀 key", "a,b", " lead", "trail ", "x>=1",
}

func FuzzQuoteKeyRoundTrip(f *testing.F) {
	for _, k := range keySeeds {
		f.Add(k)
	}
	f.Fuzz(checkKeyRoundTrip)
}

func TestQuoteKeyRoundTripRandom(t *testing.T) {
	alphabet := []rune(` "\,:=<>/-_aZ09é😀`)
	r := rand.New(rand.NewSource(2))
	for i := 0; i < 2000; i++ {
		n := 1 + r.Intn(6)
		var b strings.Builder
		for j := 0; j < n; j++ {
			b.WriteRune(alphabet[r.Intn(len(alphabet))])
		}
		k := b.String()
		t.Run(strconv.Quote(k), func(t *testing.T) { checkKeyRoundTrip(t, k) })
	}
}
