package parse

import (
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// withRoles sets preferred role keys for one test and restores the built-in
// detection afterwards. Tests that use it must not run in parallel.
func withRoles(t testing.TB, level, tim, msg []string) {
	t.Helper()
	SetRoleKeys(level, tim, msg)
	t.Cleanup(func() { SetRoleKeys(nil, nil, nil) })
}

func hasField(e *Entry, key string) bool {
	for _, f := range e.Fields() {
		if f.Key == key {
			return true
		}
	}
	return false
}

func TestRoleLevel(t *testing.T) {
	line := `{"ts":"2024-05-01T10:00:00Z","sev":"E","msg":"boom","user":7}`
	if e := Parse(line, "", now); e.Level != LevelNone || !hasField(e, "sev") {
		t.Fatalf("without roles: level %v, fields %v", e.Level, e.Fields())
	}
	withRoles(t, []string{"sev"}, nil, nil)
	e := Parse(line, "", now)
	if e.Level != LevelError {
		t.Fatalf("level = %v, want error", e.Level)
	}
	if hasField(e, "sev") {
		t.Errorf("sev still a field: %v", e.Fields())
	}
	if _, ok := e.Get("sev"); ok {
		t.Errorf("Get(sev) should be hidden")
	}
	if v, _ := e.Get("level"); v != "error" {
		t.Errorf("Get(level) = %q", v)
	}
	if k := e.RoleKey(RoleLevel); k != "sev" {
		t.Errorf("RoleKey(level) = %q", k)
	}
	if k := e.RoleKey(RoleTime); k != "ts" {
		t.Errorf("RoleKey(time) = %q", k)
	}
	checkEntry(t, line, e)

	// A value that is not a level stays an ordinary field.
	e = Parse(`{"sev":"banana","msg":"x"}`, "", now)
	if e.Level != LevelNone || !hasField(e, "sev") {
		t.Errorf("unrecognised custom level: level %v fields %v", e.Level, e.Fields())
	}
	if v, ok := e.Get("sev"); !ok || v != "banana" {
		t.Errorf("Get(sev) = %q %v", v, ok)
	}
	// ...and the built-in key is still used then.
	e = Parse(`{"sev":"banana","level":"warn","msg":"x"}`, "", now)
	if e.Level != LevelWarn || !hasField(e, "sev") || hasField(e, "level") {
		t.Errorf("fallback: level %v fields %v", e.Level, e.Fields())
	}
	// The preferred key wins over a built-in one, wherever it is.
	e = Parse(`{"level":"info","sev":"fatal","msg":"x"}`, "", now)
	if e.Level != LevelFatal || hasField(e, "sev") || !hasField(e, "level") {
		t.Errorf("preference: level %v fields %v", e.Level, e.Fields())
	}
	if v, ok := e.Get("level"); !ok || v != "fatal" {
		t.Errorf("Get(level) = %q %v", v, ok)
	}
}

func TestRoleTime(t *testing.T) {
	utcLocal(t)
	line := `{"when":"2024-05-01T10:00:00Z","msg":"x"}`
	if e := Parse(line, "", now); e.HasTime {
		t.Fatalf("time found without a role")
	}
	withRoles(t, nil, []string{"when"}, nil)
	e := Parse(line, "", now)
	want := time.Date(2024, 5, 1, 10, 0, 0, 0, time.UTC)
	if !e.HasTime || !e.Time.Equal(want) {
		t.Fatalf("time = %v %v", e.Time, e.HasTime)
	}
	if hasField(e, "when") {
		t.Errorf("when still a field")
	}
	// Preferred over the built-in key.
	e = Parse(`{"ts":"2020-01-01T00:00:00Z","when":"2024-05-01T10:00:00Z"}`, "", now)
	if !e.Time.Equal(want) || hasField(e, "when") || !hasField(e, "ts") {
		t.Errorf("preference: time %v fields %v", e.Time, e.Fields())
	}
	// Not a time: stays a field, the built-in key is used.
	e = Parse(`{"when":"soon","ts":"2024-05-01T10:00:00Z"}`, "", now)
	if !e.Time.Equal(want) || !hasField(e, "when") {
		t.Errorf("fallback: time %v fields %v", e.Time, e.Fields())
	}
	// Logfmt too.
	e = Parse(`when=1714557600 level=info msg=hi`, "", now)
	if !e.HasTime || e.Time.Unix() != 1714557600 || hasField(e, "when") {
		t.Errorf("logfmt time %v fields %v", e.Time, e.Fields())
	}
}

func TestRoleMsg(t *testing.T) {
	withRoles(t, nil, nil, []string{"text2"})
	e := Parse(`{"msg":"generic","text2":"the real one","n":1}`, "", now)
	if e.Msg != "the real one" {
		t.Fatalf("msg = %q", e.Msg)
	}
	if hasField(e, "text2") || !hasField(e, "msg") {
		t.Errorf("fields %v", e.Fields())
	}
	if v, ok := e.Get("msg"); !ok || v != "the real one" {
		t.Errorf("Get(msg) = %q %v", v, ok)
	}
	if k := e.RoleKey(RoleMsg); k != "text2" {
		t.Errorf("RoleKey(msg) = %q", k)
	}
	// An empty message is still the message.
	e = Parse(`level=info text2="" other=1`, "", now)
	if e.Msg != "" || hasField(e, "text2") {
		t.Errorf("logfmt msg %q fields %v", e.Msg, e.Fields())
	}
	if _, ok := e.Get("msg"); !ok {
		t.Errorf("has:msg with an empty custom message")
	}
}

func TestRoleNestedAndCase(t *testing.T) {
	withRoles(t, []string{"log.SEV"}, []string{"Meta.When"}, []string{"payload.text"})
	line := `{"log":{"sev":"warning","other":1},"meta":{"when":"2024-05-01T10:00:00Z"},"payload":{"text":"hello"},"Level":"debug"}`
	e := Parse(line, "", now)
	if e.Level != LevelWarn || !e.HasTime || e.Msg != "hello" {
		t.Fatalf("level %v time %v msg %q", e.Level, e.HasTime, e.Msg)
	}
	got := e.Fields()
	want := []Field{{"log.other", "1"}, {"Level", "debug"}}
	if !slices.Equal(got, want) {
		t.Errorf("fields %q, want %q", got, want)
	}
	if k := e.RoleKey(RoleLevel); k != "log.sev" {
		t.Errorf("RoleKey = %q", k)
	}
	// Every spelling of the key is hidden, the same as built-in keys.
	e = Parse(`{"LOG":{"Sev":"error"},"log.sev":"x"}`, "", now)
	if e.Level != LevelError || hasField(e, "LOG.Sev") || hasField(e, "log.sev") {
		t.Errorf("case: level %v fields %v", e.Level, e.Fields())
	}
	checkEntry(t, line, e)
}

func TestRoleOrderAndConflicts(t *testing.T) {
	// Earlier preferred keys win; a key named for two roles keeps the first
	// (level, time, message); naming a built-in key of another role moves it.
	withRoles(t, []string{"a", "b", "A"}, []string{"level", "b"}, []string{"  ", "c"})
	l, tm, m := RoleKeys()
	if !slices.Equal(l, []string{"a", "b"}) || !slices.Equal(tm, []string{"level"}) || !slices.Equal(m, []string{"c"}) {
		t.Fatalf("RoleKeys = %q %q %q", l, tm, m)
	}
	e := Parse(`{"b":"info","a":"error","level":"2024-05-01T10:00:00Z","c":"msg here","msg":"other"}`, "", now)
	if e.Level != LevelError || !e.HasTime || e.Msg != "msg here" {
		t.Fatalf("level %v time %v msg %q", e.Level, e.HasTime, e.Msg)
	}
	if got := e.Fields(); !slices.Equal(got, []Field{{"b", "info"}, {"msg", "other"}}) {
		t.Errorf("fields %q", got)
	}
	if !IsRoleKey(RoleLevel, "A") || IsRoleKey(RoleTime, "a") || !IsRoleKey(RoleTime, "LEVEL") {
		t.Errorf("IsRoleKey")
	}
}

func TestRoleLongKey(t *testing.T) {
	long := strings.Repeat("k", 80)
	withRoles(t, []string{strings.ToUpper(long)}, nil, nil)
	e := Parse(`{"`+long+`":"warn","msg":"x"}`, "", now)
	if e.Level != LevelWarn || hasField(e, long) {
		t.Fatalf("long key: level %v fields %v", e.Level, e.Fields())
	}
}

func TestRoleResetAndReparse(t *testing.T) {
	line := `{"sev":"E","msg":"x"}`
	old := Parse(line, "src", now)
	old.Seq = 42
	withRoles(t, []string{"sev"}, nil, nil)
	if old.RolesCurrent() {
		t.Errorf("old entry reports current roles")
	}
	// The old entry is untouched and still hides nothing.
	if old.Level != LevelNone || !hasField(old, "sev") {
		t.Errorf("old entry changed: %v %v", old.Level, old.Fields())
	}
	n := old.Reparse()
	if n == old || n.Seq != 42 || n.Level != LevelError || n.Source != "src" || !n.RolesCurrent() {
		t.Errorf("reparse: %+v", n)
	}
	if !n.Time.Equal(now) {
		t.Errorf("reparse lost the arrival time: %v", n.Time)
	}
	SetRoleKeys(nil, nil, nil)
	if l, tm, m := RoleKeys(); l != nil || tm != nil || m != nil {
		t.Errorf("reset: %q %q %q", l, tm, m)
	}
	if e := Parse(line, "", now); e.Level != LevelNone || !e.RolesCurrent() {
		t.Errorf("after reset level %v", e.Level)
	}
	// n was parsed with the custom table and keeps hiding sev.
	if hasField(n, "sev") {
		t.Errorf("entry lost its table: %v", n.Fields())
	}
}

// Many distinct role changes cycle through the table ring without breaking
// the current table.
func TestRoleTableRing(t *testing.T) {
	withRoles(t, nil, nil, nil)
	for i := 0; i < 600; i++ {
		k := "k" + strings.Repeat("x", i%300)
		SetRoleKeys([]string{k, "lvl" + string(rune('a'+i%26))}, nil, nil)
		e := Parse(`{"`+k+`":"warn"}`, "", now)
		if e.Level != LevelWarn || hasField(e, k) {
			t.Fatalf("iteration %d: level %v", i, e.Level)
		}
	}
}

func TestRoleAllocs(t *testing.T) {
	withRoles(t, []string{"sev", "log.severity_with_a_rather_long_name_here"}, []string{"when"}, []string{"text2"})
	line := `{"latency_ms":129,"sev":"info","method":"GET","text2":"request completed","path":"/login","status":204,"when":"2026-12-08T17:01:40.642771Z","user_id":440}`
	e := Parse(line, "", now)
	if e.Level != LevelInfo || e.Msg != "request completed" || !e.HasTime {
		t.Fatalf("parse: %v %q %v", e.Level, e.Msg, e.HasTime)
	}
	if n := testing.AllocsPerRun(200, func() { e.Get("user_id") }); n != 0 {
		t.Errorf("Get allocates %v", n)
	}
	if n := testing.AllocsPerRun(200, func() { e.Get("sev") }); n != 0 {
		t.Errorf("Get(consumed) allocates %v", n)
	}
	if n := testing.AllocsPerRun(200, func() { Parse(line, "", now) }); n > 2 {
		t.Errorf("Parse allocates %v", n)
	}
}

// SetRoleKeys may run while other goroutines parse and read entries.
func TestRoleConcurrent(t *testing.T) {
	t.Cleanup(func() { SetRoleKeys(nil, nil, nil) })
	line := `{"sev":"E","lvl2":"warn","msg":"x","a":1}`
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				e := Parse(line, "", now)
				_ = e.Fields()
				_, _ = e.Get("sev")
				switch e.Level {
				case LevelNone, LevelError, LevelWarn:
				default:
					t.Errorf("level %v", e.Level)
					return
				}
			}
		}()
	}
	for i := 0; i < 300; i++ {
		switch i % 3 {
		case 0:
			SetRoleKeys([]string{"sev"}, nil, nil)
		case 1:
			SetRoleKeys([]string{"lvl2"}, nil, nil)
		default:
			SetRoleKeys(nil, nil, nil)
		}
	}
	close(stop)
	wg.Wait()
}
