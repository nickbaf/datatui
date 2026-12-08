package patterns

import (
	"fmt"
	"testing"
	"time"
)

func TestClusters(t *testing.T) {
	m := NewMiner(0.5)
	now := time.Now()
	for i := 0; i < 100; i++ {
		m.Add(fmt.Sprintf("user %d logged in from 10.0.0.%d", i, i%7), now, 3)
		m.Add(fmt.Sprintf("connection to db-%d failed: timeout after %dms", i%3, 1000+i), now, 5)
		m.Add("health check ok", now, 3)
	}
	top := m.Top()
	if len(top) != 3 {
		for _, c := range top {
			t.Logf("%d %s", c.Count, c.Template)
		}
		t.Fatalf("got %d clusters, want 3", len(top))
	}
	want := map[string]bool{
		"user <*> logged in from <*>":                 true,
		"connection to <*> failed: timeout after <*>": true,
		"health check ok":                             true,
	}
	for _, c := range top {
		if !want[c.Template] || c.Count != 100 {
			t.Errorf("unexpected cluster %q ×%d", c.Template, c.Count)
		}
	}
}

func TestWordsDiffer(t *testing.T) {
	m := NewMiner(0.5)
	now := time.Now()
	a := m.Add("cache hit for key user", now, 3)
	b := m.Add("cache miss for key user", now, 3)
	if a != b {
		t.Errorf("one differing word should merge")
	}
	c := m.Add("payment declined by provider today", now, 5)
	if c == a {
		t.Errorf("different messages should not merge")
	}
}
