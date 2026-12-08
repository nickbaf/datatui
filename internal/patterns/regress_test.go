package patterns

import (
	"fmt"
	"testing"
	"time"
)

// A template that has degraded to mostly wildcards must not keep absorbing
// unrelated messages that happen to share the first word and length.
func TestWildcardsDoNotCauseOvermerge(t *testing.T) {
	m := NewMiner(0.5)
	now := time.Now()
	a := m.Add("request GET /a done", now, 0)
	b := m.Add("request POST /b done", now, 0)
	if a != b {
		t.Fatalf("2/4 matching tokens should merge at 0.5")
	}
	if c := m.Add("request failed: timeout retrying", now, 0); c == a {
		t.Fatalf("unrelated message merged into %q", m.Templates()[a])
	}
	if d := m.Add("request cancelled by user", now, 0); d == a {
		t.Fatalf("unrelated message merged into %q", m.Templates()[a])
	}
	if e := m.Add("request PUT /c done", now, 0); e != a {
		t.Fatalf("matching message did not join %q", m.Templates()[a])
	}
	// Pre-masked variables still match a wildcard.
	x := m.Add("user 42 logged in from 10.0.0.1", now, 0)
	if y := m.Add("user 7 logged in from 10.0.0.9", now, 0); x != y {
		t.Fatalf("masked variables split the cluster")
	}
}

// The total number of clusters is capped; extra distinct messages go to an
// overflow cluster instead of growing memory without bound.
func TestClusterCountCapped(t *testing.T) {
	m := NewMiner(0.5)
	m.maxAll = 50
	now := time.Now()
	for i := 0; i < 500; i++ {
		m.Add(fmt.Sprintf("w%c%c tail", 'a'+i%26, 'a'+i/26), now, 0)
	}
	if n := m.Len(); n > 51 {
		t.Fatalf("%d clusters, want at most 51", n)
	}
	total := 0
	for _, s := range m.Top() {
		total += s.Count
	}
	if total != 500 {
		t.Fatalf("counted %d messages, want 500", total)
	}
}

// Long tokens are clipped so one cluster cannot hold a huge token.
func TestLongTokensClipped(t *testing.T) {
	m := NewMiner(0.5)
	long := make([]byte, 10000)
	for i := range long {
		long[i] = 'x'
	}
	id := m.Add("start "+string(long), time.Now(), 0)
	if n := len(m.Templates()[id]); n > 6+maxTokenLen {
		t.Fatalf("template is %d bytes", n)
	}
}
