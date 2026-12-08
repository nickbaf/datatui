package patterns

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"
)

var t0 = time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)

// matches reports whether the cluster template covers the message tokens.
func matches(c *Cluster, toks []string) bool {
	if len(c.Tokens) != len(toks) {
		return false
	}
	for i, tk := range c.Tokens {
		if tk != wildcard && tk != toks[i] {
			return false
		}
	}
	return true
}

func TestEmptyAndWhitespaceMessages(t *testing.T) {
	m := NewMiner(0.5)
	a := m.Add("", t0, 1)
	b := m.Add("   \t\n ", t0, 2)
	c := m.Add("", t0, 3)
	if a != b || b != c {
		t.Fatalf("empty messages should share a cluster: %d %d %d", a, b, c)
	}
	if m.Len() != 1 || m.Templates()[a] != "" {
		t.Fatalf("templates %q", m.Templates())
	}
	top := m.Top()
	if len(top) != 1 || top[0].Count != 3 || top[0].MaxLevel != 3 {
		t.Fatalf("top %+v", top)
	}
}

func TestSingleToken(t *testing.T) {
	m := NewMiner(0.5)
	hello := m.Add("hello", t0, 0)
	if m.Add("hello", t0, 0) != hello {
		t.Fatal("same word should merge")
	}
	if m.Add("world", t0, 0) == hello {
		t.Fatal("different single words must not merge")
	}
	n1 := m.Add("42", t0, 0)
	n2 := m.Add("0x1f", t0, 0)
	if n1 != n2 || m.Templates()[n1] != "<*>" {
		t.Fatalf("numbers should merge into <*>: %d %d %q", n1, n2, m.Templates()[n1])
	}
	if m.Add("v1", t0, 0) == n1 {
		t.Fatal("v1 is a word, not a number")
	}
}

func TestAllNumberMessages(t *testing.T) {
	m := NewMiner(0.9)
	a := m.Add("1 2 3", t0, 0)
	b := m.Add("4 5 6", t0, 0)
	c := m.Add("10.0.0.1 2024-01-01 99ms", t0, 0)
	if a != b || b != c {
		t.Fatalf("all-number messages of equal length should merge: %d %d %d", a, b, c)
	}
	if got := m.Templates()[a]; got != "<*> <*> <*>" {
		t.Fatalf("template %q", got)
	}
	if m.Add("1 2", t0, 0) == a {
		t.Fatal("different token counts must not merge")
	}
}

func TestLongMessagesTruncatedTo40Tokens(t *testing.T) {
	m := NewMiner(0.5)
	words := make([]string, 60)
	for i := range words {
		words[i] = fmt.Sprintf("w%c", 'a'+i%26)
	}
	base := strings.Join(words, " ")
	a := m.Add(base, t0, 0)
	words[50] = "different"
	b := m.Add(strings.Join(words, " "), t0, 0)
	if a != b {
		t.Fatal("difference after token 40 should be ignored")
	}
	if n := len(strings.Fields(m.Templates()[a])); n != 40 {
		t.Fatalf("template has %d tokens, want 40", n)
	}
	// A 40-token message and a 60-token message with the same prefix
	// tokenize identically.
	if m.Add(strings.Join(words[:40], " "), t0, 0) != a {
		t.Fatal("40-token prefix should match the truncated cluster")
	}
}

func TestThresholdBoundaries(t *testing.T) {
	// 4 tokens, 2 shared non-variable tokens after the first -> sim 0.5.
	m := NewMiner(0.5)
	a := m.Add("job alpha beta gamma", t0, 0)
	b := m.Add("job alpha beta delta", t0, 0) // sim 3/4
	if a != b {
		t.Fatal("3/4 similar should merge at 0.5")
	}
	m = NewMiner(1.0)
	a = m.Add("job alpha beta gamma", t0, 0)
	if m.Add("job alpha beta delta", t0, 0) == a {
		t.Fatal("sim 1.0 should need an exact match")
	}
	if m.Add("job alpha beta gamma", t0, 0) != a {
		t.Fatal("exact repeat should match at sim 1.0")
	}
	m = NewMiner(0)
	a = m.Add("job a b c", t0, 0)
	if m.Add("job x y z", t0, 0) != a {
		t.Fatal("sim 0 merges everything with the same key")
	}
}

// Regression: a threshold above 1 used to make identical messages create a
// new cluster on every Add.
func TestThresholdClamped(t *testing.T) {
	for _, sim := range []float64{84.5, 1.0001, -1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		m := NewMiner(sim)
		a := m.Add("same message here", t0, 0)
		if m.Add("same message here", t0, 0) != a || m.Len() != 1 {
			t.Fatalf("sim %v: identical messages did not merge", sim)
		}
	}
}

func TestSimilarity(t *testing.T) {
	cases := []struct {
		a, b []string
		want float64
	}{
		{nil, nil, 1},
		{[]string{wildcard, wildcard}, []string{"x", "y"}, 0},
		{[]string{wildcard, wildcard}, []string{wildcard, wildcard}, 1},
		{[]string{"a", wildcard}, []string{"a", "y"}, 0.5},
		{[]string{"a", "b"}, []string{"a", "c"}, 0.5},
		{[]string{"a", "b"}, []string{"c", "d"}, 0},
	}
	for _, c := range cases {
		if got := similarity(c.a, c.b); got != c.want {
			t.Errorf("similarity(%v,%v) = %v want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestGroupSaturation(t *testing.T) {
	m := NewMiner(0.9)
	m.maxPer = 3
	ids := map[int]bool{}
	for _, w := range []string{"alpha", "bravo", "charlie"} {
		ids[m.Add("svc "+w+" ready now", t0, 0)] = true
	}
	if len(ids) != 3 || m.Len() != 3 {
		t.Fatalf("want 3 clusters, got %d", m.Len())
	}
	// The group is full: a fourth distinct message joins an existing cluster.
	id := m.Add("svc delta ready now", t0, 0)
	if !ids[id] || m.Len() != 3 {
		t.Fatalf("saturated group created a new cluster (id %d, len %d)", id, m.Len())
	}
	if got := m.Templates()[id]; got != "svc <*> ready now" {
		t.Fatalf("merged template %q", got)
	}
	// A different group (different first token) is not affected.
	if m.Add("db delta ready now", t0, 0) == id || m.Len() != 4 {
		t.Fatal("other groups should still get new clusters")
	}
	// Once generalised, the merged cluster absorbs all similar messages.
	for i := 0; i < 50; i++ {
		if got := m.Add(fmt.Sprintf("svc x%c ready now", 'a'+i%26), t0, 0); got != id {
			t.Fatalf("message %d went to %d, want %d", i, got, id)
		}
	}
	if m.Len() != 4 {
		t.Fatalf("len %d", m.Len())
	}
}

func TestDefaultMaxPerBoundsClusters(t *testing.T) {
	m := NewMiner(0.9)
	for i := 0; i < 1000; i++ {
		// Every message has a unique second word, same key.
		m.Add(fmt.Sprintf("evt %s done", strings.Repeat(string(rune('a'+i%26)), 1+i/26)), t0, 0)
	}
	if m.Len() > m.maxPer {
		t.Fatalf("%d clusters for one group, cap %d", m.Len(), m.maxPer)
	}
}

func TestIDsStableAndTimes(t *testing.T) {
	m := NewMiner(0.5)
	first := m.Add("user 1 logged in", t0.Add(time.Second), 3)
	m.Add("disk full on node", t0, 5)
	again := m.Add("user 2 logged in", t0, 4)
	later := m.Add("user 3 logged in", t0.Add(time.Minute), 2)
	if first != again || first != later {
		t.Fatal("ids changed")
	}
	if first != 0 {
		t.Fatalf("first id %d", first)
	}
	for _, s := range m.Top() {
		if s.ID == first {
			if s.Count != 3 || !s.First.Equal(t0.Add(time.Second)) || !s.Last.Equal(t0.Add(time.Minute)) || s.MaxLevel != 4 {
				t.Fatalf("snapshot %+v", s)
			}
		}
	}
	tpl := m.Templates()
	for _, s := range m.Top() {
		if tpl[s.ID] != s.Template {
			t.Fatalf("Templates()[%d]=%q, Top says %q", s.ID, tpl[s.ID], s.Template)
		}
	}
}

func TestTopDeterministicOrder(t *testing.T) {
	m := NewMiner(0.5)
	for i := 0; i < 20; i++ {
		m.Add(fmt.Sprintf("word%c alpha", 'a'+i), t0, 0)
	}
	m.Add("wordt alpha", t0, 0)
	top := m.Top()
	if top[0].Template != "wordt alpha" {
		t.Fatalf("top[0] = %q", top[0].Template)
	}
	for i := 2; i < len(top); i++ {
		if top[i].ID < top[i-1].ID {
			t.Fatalf("ties not ordered by id: %d before %d", top[i-1].ID, top[i].ID)
		}
	}
}

func TestTokenizeUnicode(t *testing.T) {
	for tok, keep := range map[string]bool{
		"v1": true, "http2": true, "é1": true, "日本1": true,
		"abc12": false, "1abc": false, "abcdefg1": false, "42": false, "٣": false,
	} {
		got := tokenize(tok)
		if (got[0] == tok) != keep {
			t.Errorf("tokenize(%q) = %q, keep=%v", tok, got, keep)
		}
	}
}

func TestConcurrentAdd(t *testing.T) {
	m := NewMiner(0.5)
	var wg sync.WaitGroup
	const g, per = 8, 500
	for w := 0; w < g; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < per; i++ {
				switch i % 3 {
				case 0:
					m.Add(fmt.Sprintf("user %d logged in from 10.0.0.%d", i, w), t0, uint8(w%6))
				case 1:
					m.Add(fmt.Sprintf("cache miss key%d", w), t0, 2)
				default:
					m.Add("health ok", t0, 1)
				}
				if i%50 == 0 {
					_ = m.Top()
					_ = m.Templates()
					_ = m.Len()
				}
			}
		}(w)
	}
	wg.Wait()
	total := 0
	for _, s := range m.Top() {
		total += s.Count
	}
	if total != g*per {
		t.Fatalf("counts sum to %d, want %d", total, g*per)
	}
	if m.Len() > 20 {
		t.Fatalf("too many clusters: %d", m.Len())
	}
}

func FuzzAdd(f *testing.F) {
	for _, seed := range [][2]string{
		{"", ""},
		{"user 1 logged in", "user 2 logged in"},
		{"<*> <*>", "a b"},
		{"1 2 3", "x y z"},
		{"é1 日本1 \xff\xfe", "\x00 \t\n"},
		{strings.Repeat("tok ", 50), strings.Repeat("tok ", 41) + "zzz"},
		{"single", "single"},
		{"GET /api/v1/users/42 200 12ms", "GET /api/v1/users/7 404 3ms"},
	} {
		f.Add(seed[0], seed[1], 0.5)
	}
	f.Add("a b c", "a x c", 0.0)
	f.Add("a b c", "a x c", 1.0)
	f.Add("a b c", "a x c", -3.0)
	f.Fuzz(func(t *testing.T, a, b string, sim float64) {
		m := NewMiner(sim)
		m.maxPer = 2
		msgs := []string{a, b, a + " " + b, b, a}
		ids := make([]int, len(msgs))
		for i, msg := range msgs {
			ids[i] = m.Add(msg, t0, uint8(i))
			if ids[i] < 0 || ids[i] >= m.Len() {
				t.Fatalf("id %d out of range (len %d)", ids[i], m.Len())
			}
			if c := m.all[ids[i]]; !matches(c, tokenize(msg)) {
				t.Fatalf("template %q does not cover %q", c.Template(), msg)
			}
		}
		if m.Len() > len(msgs) {
			t.Fatalf("%d clusters from %d adds", m.Len(), len(msgs))
		}
		// The first message's cluster is the oldest in its group and
		// always covers it, so re-adding it keeps its id.
		if ids[4] != ids[0] {
			t.Fatalf("re-adding %q gave %d, first got %d", a, ids[4], ids[0])
		}
		total := 0
		for i, s := range m.Top() {
			total += s.Count
			if i > 0 && s.Count > m.Top()[i-1].Count {
				t.Fatal("Top not sorted")
			}
		}
		if total != len(msgs) {
			t.Fatalf("counts sum %d", total)
		}
		if len(m.Templates()) != m.Len() {
			t.Fatal("Templates length mismatch")
		}
	})
}
