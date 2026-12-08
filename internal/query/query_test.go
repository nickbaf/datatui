package query

import (
	"testing"
	"time"

	"github.com/nickbaf/datatui/internal/parse"
)

func TestMatch(t *testing.T) {
	at := time.Date(2026, 1, 2, 10, 30, 0, 0, time.Local)
	e := parse.Parse(`{"ts":"`+at.Format(time.RFC3339)+`","level":"error","msg":"Connection timeout to db","user_id":42,"latency_ms":731,"path":"/api/v1/users","pod":"api-canary-1"}`, "api-1", at)
	cases := []struct {
		q    string
		want bool
	}{
		{"", true},
		{"timeout", true},
		{"TIMEOUT", true},
		{`"connection timeout"`, true},
		{`"timeout connection"`, false},
		{"/time.?out/", true},
		{"/Time/", false}, // upper case = case-sensitive
		{"level:error", true},
		{"level:err", true},
		{"level:warn,error", true},
		{"level:info", false},
		{"level>=warn", true},
		{"level<warn", false},
		{"user_id=42", true},
		{"user_id=4", false},
		{"user_id:4", true},
		{"latency_ms>500", true},
		{"latency_ms<=500", false},
		{"path:/^\\/api/", true},
		{"-pod:canary", false},
		{"-pod:stable", true},
		{"has:user_id", true},
		{"has:nope", false},
		{"-has:nope", true},
		{"source:api-1", true},
		{"msg:connection level:error user_id=42", true},
		{"msg:connection level:info", false},
		{"time>=2026-01-02T10:00:00", true},
		{"time>=2026-01-02T11:00:00", false},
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

func TestParseErrors(t *testing.T) {
	for _, q := range []string{"/(/", "level>=loud", "time>yesterday"} {
		if _, err := Parse(q); err == nil {
			t.Errorf("%q: expected an error", q)
		}
	}
}

func TestTokenize(t *testing.T) {
	got := tokenize(`a:b "c d" /e f/ -g:"h i" path:/x y/`)
	want := []string{"a:b", `"c d"`, "/e f/", `-g:"h i"`, "path:/x y/"}
	if len(got) != len(want) {
		t.Fatalf("got %q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("token %d = %q, want %q", i, got[i], want[i])
		}
	}
}
