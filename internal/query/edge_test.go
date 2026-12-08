package query

import (
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/nickbaf/datatui/internal/parse"
)

func TestTokenizeEdges(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"", nil},
		{"   ", nil},
		{"  a   b  ", []string{"a", "b"}},
		{"-", []string{"-"}},
		{"- a", []string{"-", "a"}},
		{`"a b`, []string{`"a b`}},                  // unbalanced quote eats the rest
		{`a "b c`, []string{"a", `"b c`}},           // ... only from where it starts
		{`"a\"b c" d`, []string{`"a\"b c"`, "d"}},   // escaped quote stays inside
		{`"a\\" b`, []string{`"a\\"`, "b"}},         // escaped backslash closes
		{"/a b", []string{"/a b"}},                  // unbalanced regex eats the rest
		{`/a\/b c/ d`, []string{`/a\/b c/`, "d"}},   // escaped slash stays inside
		{"-/a b/ c", []string{"-/a b/", "c"}},       // negated regex
		{"k:/a b/ c", []string{"k:/a b/", "c"}},     // field regex
		{"-k:/a b/", []string{"-k:/a b/"}},          // negated field regex
		{"a/b c", []string{"a/b", "c"}},             // slash mid-word is literal
		{"k=/a b/", []string{"k=/a", "b/"}},         // '=' never starts a regex
		{`/a"b/ c`, []string{`/a"b/`, "c"}},         // quote inside regex is literal
		{`"a/b c" d`, []string{`"a/b c"`, "d"}},     // slash inside quotes is literal
		{`k:"a b",c d`, []string{`k:"a b",c`, "d"}}, // quote mid-token
		{"a\tb", []string{"a\tb"}},                  // only spaces separate
		{"error.type=X  y", []string{"error.type=X", "y"}},
	}
	for _, c := range cases {
		if got := tokenize(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("tokenize(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestParseTermShapes(t *testing.T) {
	cases := []struct {
		in     string
		neg    bool
		key    string
		op     Op
		values []string
	}{
		{"error", false, "", OpText, []string{"error"}},
		{"ERROR", false, "", OpText, []string{"error"}},
		{"-error", true, "", OpText, []string{"error"}},
		{"-", false, "", OpText, []string{""}},
		{"--", false, "", OpText, []string{""}},
		{`""`, false, "", OpText, []string{""}},
		{`-""`, false, "", OpText, []string{""}},
		{`"abc`, false, "", OpText, []string{"abc"}},
		{`"a\"b`, false, "", OpText, []string{`a"b`}},
		{`"C:\path"`, false, "", OpText, []string{`c:\path`}},
		{":a", false, "", OpText, []string{":a"}},
		{"=a", false, "", OpText, []string{"=a"}},
		{">5", false, "", OpText, []string{">5"}},
		{"/a", false, "", OpText, []string{"/a"}},
		{"-/", true, "", OpText, []string{"/"}},
		{"error.type=Timeout", false, "error.type", OpEquals, []string{"Timeout"}},
		{"error.type:Timeout", false, "error.type", OpContains, []string{"timeout"}},
		{"k=a,b", false, "k", OpEquals, []string{"a", "b"}},
		{"k=,a,,b,", false, "k", OpEquals, []string{"a", "b"}},
		{"k=,", false, "k", OpEquals, []string{""}},
		{"k=", false, "k", OpEquals, []string{""}},
		{`k="a,b"`, false, "k", OpEquals, []string{"a,b"}},
		{"k:A,B", false, "k", OpContains, []string{"a", "b"}},
		{"k:", false, "k", OpContains, []string{""}},
		{"level:err,W,loud", false, "level", OpContains, []string{"error", "warn", "loud"}},
		{"lvl:e", false, "lvl", OpContains, []string{"error"}},
		{"a:b:c", false, "a", OpContains, []string{"b:c"}},
		{"a>b:c", false, "a", OpGT, []string{"b:c"}},
		{"a:b>c", false, "a", OpContains, []string{"b>c"}},
		{"n>=5", false, "n", OpGE, []string{"5"}},
		{"n<=5", false, "n", OpLE, []string{"5"}},
		{"n<5", false, "n", OpLT, []string{"5"}},
		{"n>5", false, "n", OpGT, []string{"5"}},
		{`has:"a b"`, false, "a b", OpHas, nil},
		{"-has:x", true, "x", OpHas, nil},
	}
	for _, c := range cases {
		q, err := Parse(c.in)
		if err != nil {
			t.Errorf("Parse(%q): %v", c.in, err)
			continue
		}
		if len(q.Terms) != 1 {
			t.Errorf("Parse(%q): %d terms", c.in, len(q.Terms))
			continue
		}
		tm := q.Terms[0]
		if tm.Neg != c.neg || tm.Key != c.key || tm.Op != c.op || !reflect.DeepEqual(tm.Values, c.values) {
			t.Errorf("Parse(%q) = neg=%v key=%q op=%d values=%q; want neg=%v key=%q op=%d values=%q",
				c.in, tm.Neg, tm.Key, tm.Op, tm.Values, c.neg, c.key, c.op, c.values)
		}
		if tm.Raw != c.in {
			t.Errorf("Parse(%q).Raw = %q", c.in, tm.Raw)
		}
	}
}

func TestParseErrorsEdges(t *testing.T) {
	for _, q := range []string{
		"/(/", "-/(/", "/[/", "k:/(/", "-k:/*/", "/a\\/",
		"level>=loud", "level<", "lvl>x", "level>=",
		"time>yesterday", "time>", "time<25:00", "time>=2026-13-01", `time>"2026-01-02"x`,
		"ok /(/", // error in a later term
	} {
		q2, err := Parse(q)
		if err == nil {
			t.Errorf("%q: expected an error", q)
		}
		if q2 == nil {
			t.Errorf("%q: nil query on error", q)
		}
	}
}

func testEntry() *parse.Entry {
	at := time.Date(2026, 1, 2, 10, 30, 0, 0, time.Local)
	return parse.Parse(`{"ts":"`+at.Format(time.RFC3339)+`","level":"error","msg":"Connection timeout to db","user_id":42,"latency_ms":731,"path":"/api/v1/users","error":{"type":"Timeout","code":504},"city":"ÄRHUS","word":"straße"}`, "api-1", at)
}

func TestMatchEdges(t *testing.T) {
	e := testEntry()
	cases := []struct {
		q    string
		want bool
	}{
		// incomplete input matches like the finished term would, or everything
		{"-", true},
		{"--", true},
		{`""`, true},
		{`-""`, true},
		{`"`, true},
		{`-"`, true},
		{`"connection tim`, true},
		{`-"connection tim`, false},
		{`"nope`, false},
		// nested keys with dots
		{"error.type=Timeout", true},
		{"error.type=timeout", false}, // = is exact and case-sensitive
		{"error.type:timeout", true},  // : is case-insensitive
		{"error.type:TIME", true},
		{"error.code>500", true},
		{"error.code>=504", true},
		{"error.code>504", false},
		{"has:error.type", true},
		{`has:"error.type"`, true},
		{"has:error", false}, // objects are flattened; only leaves exist
		{"has:", false},
		{"-has:", true},
		// comparisons against non-numeric
		{"latency_ms>abc", false}, // "731" < "abc" as strings
		{"latency_ms<abc", true},
		{"msg>5", false}, // numeric term, non-numeric field
		{"msg<5", false},
		{"msg<=5", false},
		{"missing>1", false},
		{"missing<1", false},
		{"latency_ms>nan", false},
		{"latency_ms<nan", false},
		{"latency_ms>=nan", false},
		{"latency_ms<=NaN", false},
		{"latency_ms<inf", true},
		{"latency_ms>-inf", true},
		{"latency_ms>7.31e2", false},
		{"latency_ms>=7.31e2", true},
		// comma lists
		{"level:info,,error", true},
		{"level:,", true},
		{"level:", true},
		{"level:info,debug", false},
		{"user_id=41,42", true},
		{"user_id=,42,", true},
		{"user_id=41,", false},
		{"user_id=", false},
		{"-user_id=41,43", true},
		// unicode case folding
		{"ärhus", true},
		{"city:ärhus", true},
		{"city:ÄR", true},
		{"STRASSE", false}, // ß does not expand
		{"STRAßE", true},
		{"word:STRAßE", true},
		{"word=straße", true},
		// smart case
		{"/timeout/", true},
		{"/TIMEOUT/", false},
		{"/Connection/", true},
		{`/\Wconnection/`, true}, // \W is an escape, not an upper-case letter
		{`/\Dconnection/`, true},
		{`/\Sonnection/`, true},
		{`/\p{Lu}ONNECTION/`, false}, // literal upper case → case-sensitive
		{`/\p{Lu}onnection/`, true},
		{`/\x43onnection/`, true},
		{`/(?i)TIMEOUT/`, true},
		{"msg:/^connection/", true},
		{"msg:/^Connection/", true},
		{"msg:/^CONNECTION/", false},
		{"/ärhus/", true},
		{"/ÄRHUS/", true},
		{"/Ärhus/", false},
		// regex slashes
		{`path:/^\/api\/v1/`, true},
		{`/"path":"\/api/`, true},
		{"path:/x", false}, // unbalanced: literal contains "/x"
		{"path:/api", true},
		{"//", true},
		{"-//", false},
		// time field as text/regex
		{"time:/2026-01-02/", true},
		{"time:2026-01-02", true},
		{"-time:/1999/", true},
		// source
		{"source=api-1", true},
		{"src:API", true},
	}
	for _, c := range cases {
		q, err := Parse(c.q)
		if err != nil {
			t.Errorf("%q: %v", c.q, err)
			continue
		}
		if got := q.Match(e); got != c.want {
			t.Errorf("%q → %v, want %v", c.q, got, c.want)
		}
	}
}

func TestLevelComparisons(t *testing.T) {
	levels := []string{"trace", "debug", "info", "warn", "error", "fatal"}
	at := time.Date(2026, 1, 2, 10, 30, 0, 0, time.UTC)
	for ei, el := range levels {
		e := parse.Parse(`{"level":"`+el+`","msg":"x"}`, "s", at)
		if e.Level != parse.Level(ei+1) {
			t.Fatalf("entry level %q parsed as %v", el, e.Level)
		}
		for qi, ql := range levels {
			for _, key := range []string{"level", "lvl"} {
				for _, c := range []struct {
					op   string
					want bool
				}{
					{">", ei > qi}, {">=", ei >= qi}, {"<", ei < qi}, {"<=", ei <= qi},
				} {
					// Short spellings must compare the same as long ones.
					for _, spelled := range []string{ql, parse.Level(qi + 1).Short()} {
						s := key + c.op + spelled
						q, err := Parse(s)
						if err != nil {
							t.Fatalf("%q: %v", s, err)
						}
						if got := q.Match(e); got != c.want {
							t.Errorf("entry %s: %q → %v, want %v", el, s, got, c.want)
						}
					}
				}
			}
		}
	}
	// A line without a level is neither above nor below anything.
	none := parse.Parse("just text", "s", at)
	for _, s := range []string{"level>=trace", "level<=fatal", "level<fatal", "level>trace", "level:info", "level=info", "has:level"} {
		q, err := Parse(s)
		if err != nil {
			t.Fatal(err)
		}
		if q.Match(none) {
			t.Errorf("%q matched a line without a level", s)
		}
	}
}

func TestTimeLayouts(t *testing.T) {
	at := time.Date(2026, 1, 2, 10, 30, 0, 0, time.Local)
	e := parse.Parse(`{"ts":"`+at.Format(time.RFC3339Nano)+`","msg":"x"}`, "s", at)
	if !e.Time.Equal(at) {
		t.Fatalf("entry time %v, want %v", e.Time, at)
	}
	before, after := at.Add(-time.Minute), at.Add(time.Minute)
	layouts := []struct {
		name string
		fmt  func(time.Time) string
	}{
		{"RFC3339", func(t time.Time) string { return t.Format(time.RFC3339) }},
		{"RFC3339 UTC", func(t time.Time) string { return t.UTC().Format(time.RFC3339) }},
		{"RFC3339Nano", func(t time.Time) string { return t.Add(time.Millisecond).Format(time.RFC3339Nano) }},
		{"local T", func(t time.Time) string { return t.Format("2006-01-02T15:04:05") }},
		{"local space quoted", func(t time.Time) string { return strconv.Quote(t.Format("2006-01-02 15:04:05")) }},
	}
	for _, l := range layouts {
		for _, c := range []struct {
			op   string
			at   time.Time
			want bool
		}{
			{">=", before, true}, {">", before, true}, {"<", before, false}, {"<=", before, false},
			{">=", after, false}, {">", after, false}, {"<", after, true}, {"<=", after, true},
		} {
			s := "time" + c.op + l.fmt(c.at)
			q, err := Parse(s)
			if err != nil {
				t.Errorf("%s: %q: %v", l.name, s, err)
				continue
			}
			if got := q.Match(e); got != c.want {
				t.Errorf("%s: %q → %v, want %v", l.name, s, got, c.want)
			}
		}
	}
	for s, want := range map[string]bool{
		"time>=2026-01-02": true, "time<2026-01-02": false, "time>=2026-01-03": false,
		"time<2026-01-03": true, "time=" + at.Format(time.RFC3339Nano): true,
	} {
		q, err := Parse(s)
		if err != nil {
			t.Errorf("%q: %v", s, err)
			continue
		}
		if got := q.Match(e); got != want {
			t.Errorf("%q → %v, want %v", s, got, want)
		}
	}

	// Clock-only layouts mean today.
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 10, 30, 0, 0, time.Local)
	te := parse.Parse(`{"ts":"`+today.Format(time.RFC3339)+`","msg":"x"}`, "s", today)
	for s, want := range map[string]bool{
		"time>=10:00": true, "time>=10:31": false, "time>10:29:59": true,
		"time<10:30:01": true, "time<=10:29": false, "time<10:00": false,
	} {
		q, err := Parse(s)
		if err != nil {
			t.Errorf("%q: %v", s, err)
			continue
		}
		if got := q.Match(te); got != want {
			t.Errorf("%q → %v, want %v", s, got, want)
		}
	}
}

func TestHighlights(t *testing.T) {
	q, err := Parse(`Error "DB Timeout" -skip /re(gex)?/ -/neg/ k:v k=v has:x "" - n>5 k:/fieldre/`)
	if err != nil {
		t.Fatal(err)
	}
	words, res := q.Highlights()
	if want := []string{"error", "db timeout"}; !reflect.DeepEqual(words, want) {
		t.Errorf("words = %q, want %q", words, want)
	}
	if len(res) != 1 || res[0].String() != "(?i)re(gex)?" {
		t.Errorf("regexes = %v", res)
	}
	var nilQ *Query
	if w, r := nilQ.Highlights(); w != nil || r != nil {
		t.Error("nil query highlights")
	}
	if !nilQ.Empty() || !nilQ.Match(testEntry()) {
		t.Error("nil query should be empty and match everything")
	}
	empty, _ := Parse("   ")
	if !empty.Empty() {
		t.Error("blank query should be empty")
	}
	if w, r := empty.Highlights(); len(w) != 0 || len(r) != 0 {
		t.Error("blank query has highlights")
	}
}

func TestQuote(t *testing.T) {
	cases := map[string]string{
		"":      `""`,
		"abc":   "abc",
		"a b":   `"a b"`,
		"a,b":   `"a,b"`,
		"a:b":   `"a:b"`,
		"a=b":   `"a=b"`,
		"a<b":   `"a<b"`,
		"a>b":   `"a>b"`,
		`a"b`:   `"a\"b"`,
		"-a":    `"-a"`,
		"/a":    `"/a"`,
		"a/b":   "a/b",
		"a\tb":  `"a\tb"`,
		"日本":    "日本",
		`a\b`:   `a\b`,
		"42":    "42",
		"-3.5":  `"-3.5"`,
		"a.b.c": "a.b.c",
	}
	for in, want := range cases {
		if got := Quote(in); got != want {
			t.Errorf("Quote(%q) = %s, want %s", in, got, want)
		}
	}
	if got := Join([]string{"a", Quote("b c")}); got != `a "b c"` {
		t.Errorf("Join = %q", got)
	}
}

func TestContainsFold(t *testing.T) {
	cases := []struct {
		hay, needle string
		want        bool
	}{
		{"", "", true},
		{"abc", "", true},
		{"", "a", false},
		{"ABC", "abc", true},
		{"xABCx", "bc", true},
		{"ab", "abc", false},
		{"ÄBC", "äbc", true},
		{"x\u212Ay", "k", true}, // Kelvin sign folds to k
		{"\xffABC", "abc", true},
		{"\xff", "\xff", true},
		{"Ünïcödé", "ünï", true},
		{"ünï", "üni", false},
	}
	for _, c := range cases {
		if got := containsFold(c.hay, c.needle); got != c.want {
			t.Errorf("containsFold(%q, %q) = %v, want %v", c.hay, c.needle, got, c.want)
		}
	}
}
