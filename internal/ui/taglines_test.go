package ui

import (
	"strings"
	"testing"
)

func TestPickTaglineIsOneOfThem(t *testing.T) {
	seen := map[string]bool{}
	for range 500 {
		got := pickTagline()
		inner := strings.TrimSuffix(strings.TrimPrefix(got, "~ "), " ~")
		ok := false
		for _, tl := range Taglines {
			ok = ok || tl == inner
		}
		if !ok {
			t.Fatalf("unexpected tagline %q", got)
		}
		seen[inner] = true
	}
	if len(seen) != len(Taglines) {
		t.Errorf("only %d of %d taglines picked in 500 tries", len(seen), len(Taglines))
	}
}
