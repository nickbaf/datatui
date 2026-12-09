//go:build !windows

package e2e

import (
	"fmt"
	"strings"
	"testing"
)

// Long lines scroll sideways with the keys and a sideways wheel, and the
// fixed columns stay in place.
func TestHorizontalScroll(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	for i := 0; i < 5; i++ {
		fmt.Fprintf(&b, `{"ts":"2026-01-02T10:00:0%dZ","level":"info","msg":"start of line %d %s TAILMARK%d"}`+"\n", i, i, strings.Repeat("filler ", 60), i)
	}
	p := writeFile(t, "long.log", b.String())
	tm := start(t, startOpts{}, p)
	s := tm.waitText(uiTimeout, "start of line 4")
	if strings.Contains(s, "TAILMARK") || strings.Contains(s, "‹") {
		t.Fatalf("end of line visible before scrolling:\n%s", s)
	}
	// shift+right (CSI 1;2C) and > scroll right; the end comes into view.
	tm.send("\x1b[1;2C")
	tm.waitText(uiTimeout, "‹")
	for i := 0; i < 30; i++ {
		tm.send(">")
	}
	s = tm.waitText(uiTimeout, "TAILMARK4", "‹")
	if strings.Contains(s, "start of line") {
		t.Errorf("start of line still visible at the end:\n%s", s)
	}
	if !strings.Contains(s, " INF ") {
		t.Errorf("level column scrolled away:\n%s", s)
	}
	// 0 goes back to the start.
	tm.send("0")
	tm.waitScreen("back at the start", uiTimeout, func(s string) bool {
		return strings.Contains(s, "start of line 4") && !strings.Contains(s, "TAILMARK")
	})
	// A sideways wheel (SGR button 67 = right) over the table scrolls too.
	for i := 0; i < 5; i++ {
		tm.send("\x1b[<67;80;10M")
	}
	tm.waitText(uiTimeout, "‹")
	tm.send("q")
	if code := tm.wait(exitTimeout); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	tm.assertRestored()
}
