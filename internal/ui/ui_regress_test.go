package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/nickbaf/datatui/internal/parse"
	"github.com/nickbaf/datatui/internal/query"
)

// Regression tests for bugs found while hardening the UI.

func TestWheelScrollsFocusedPanes(t *testing.T) {
	h := newDirect(t, 140, 30, 0, "")
	var lines []string
	for i := 0; i < 400; i++ {
		// Many distinct shapes so the patterns list is long.
		// Different token counts never cluster together.
		lines = append(lines, jsonLine(i, "info", "shape"+strings.Repeat(" tok", i%60), fmt.Sprintf(`,"k%02d":"v"`, i%40)))
	}
	h.feedSettle("", lines...)
	h.settle()

	// Patterns: the wheel scrolls (and drags the selection along).
	h.press("p")
	if len(h.m.patRows) < 40 {
		t.Fatalf("pattern rows %d", len(h.m.patRows))
	}
	h.m.View()
	l := h.m.layout()
	h.wheel(l.tableX+20, l.mainY+5, true)
	h.m.View()
	if h.m.patTop != 3 || h.m.patSel != 3 {
		t.Fatalf("pattern wheel: top %d sel %d", h.m.patTop, h.m.patSel)
	}
	h.wheel(l.tableX+20, l.mainY+5, false)
	h.m.View()
	if h.m.patTop != 0 {
		t.Fatalf("pattern wheel up: top %d", h.m.patTop)
	}
	for i := 0; i < 100; i++ {
		h.wheel(l.tableX+20, l.mainY+5, true)
	}
	checkView(t, h.m, "pattern wheel bottom")
	if want := len(h.m.patRows) - h.m.tableRows(); h.m.patTop != want {
		t.Fatalf("pattern wheel clamp: top %d want %d", h.m.patTop, want)
	}
	h.press("p")

	// Sidebar focused: the wheel still scrolls it.
	h.press("h")
	if h.m.focus != focusSidebar {
		t.Fatal("focus")
	}
	h.m.View()
	h.wheel(3, l.mainY+3, true)
	h.wheel(3, l.mainY+3, true)
	h.m.View()
	if h.m.sideScroll != 6 {
		t.Fatalf("focused sidebar wheel: scroll %d", h.m.sideScroll)
	}
	// Keyboard still brings the selection back into view.
	h.press("j")
	h.m.View()
	if h.m.sideSel < h.m.sideScroll || h.m.sideSel >= h.m.sideScroll+l.mainH {
		t.Fatalf("selection %d not visible (scroll %d)", h.m.sideSel, h.m.sideScroll)
	}

	// Detail focused: same.
	h.press("enter")
	h.m.focus = focusTable
	h.press("enter")
	h.press("l")
	if h.m.focus != focusDetail {
		t.Fatalf("detail focus %d", h.m.focus)
	}
	h.send(tea.WindowSizeMsg{Width: 140, Height: 12}) // detail longer than the pane
	h.m.View()
	l = h.m.layout()
	h.wheel(l.detailX+5, l.mainY+3, true)
	h.m.View()
	if h.m.detailScroll == 0 {
		t.Fatal("focused detail wheel did not scroll")
	}
}

func TestStaleZonesAreIgnored(t *testing.T) {
	h := fixture(t, 140, 40)
	h.press("p")
	h.m.View()
	z := h.zonesOf(zPatRow)[2]
	// The list shrinks between drawing and clicking.
	h.m.patRows = h.m.patRows[:1]
	_, c := h.m.Update(tea.MouseClickMsg{X: z.x, Y: z.y, Button: tea.MouseRight})
	h.run(c)
	if h.m.menu != nil {
		t.Fatal("menu opened for a row that no longer exists")
	}
	// Table rows that vanished.
	h.press("p")
	h.m.View()
	rz := h.zonesOf(zTableRow)
	last := rz[len(rz)-1]
	h.m.matches = h.m.matches[:3]
	_, c = h.m.Update(tea.MouseClickMsg{X: last.x + 20, Y: last.y, Button: tea.MouseLeft})
	h.run(c)
	checkBounds(t, h.m, "after stale row click")
}

func TestExportDoesNotOverwrite(t *testing.T) {
	h := fixture(t, 120, 30)
	for i := 0; i < 3; i++ {
		h.press("ctrl+s")
	}
	files, _ := filepath.Glob(filepath.Join(h.m.exportDir, "datatui-*.log"))
	if len(files) != 3 {
		t.Fatalf("three exports in one second should make three files, got %v", files)
	}
	for _, f := range files {
		b, _ := os.ReadFile(f)
		if strings.Count(string(b), "\n") != 302 {
			t.Fatalf("%s has %d lines", f, strings.Count(string(b), "\n"))
		}
	}
}

func TestFocusFollowsVisiblePanes(t *testing.T) {
	h := fixture(t, 140, 40)
	h.press("enter")
	h.press("l")
	if h.m.focus != focusDetail {
		t.Fatal("focus detail")
	}
	h.press("p") // detail is not shown in the patterns view
	if h.m.focus != focusTable {
		t.Fatalf("focus %d in patterns view", h.m.focus)
	}
	h.press("p")
	h.press("h")
	h.send(tea.WindowSizeMsg{Width: 65, Height: 30}) // sidebar no longer fits
	if h.m.focus != focusTable {
		t.Fatalf("focus %d on a sidebar that is not drawn", h.m.focus)
	}
	h.send(tea.WindowSizeMsg{Width: 140, Height: 40})
	h.press("h")
	h.press("ctrl+p")
	h.typeText("hide sidebar")
	h.press("enter")
	if h.m.showSidebar {
		t.Fatal("palette did not hide the sidebar")
	}
	if h.m.focus != focusTable {
		t.Fatal("palette hiding the sidebar left focus on it")
	}
}

func TestTopStaysValidWhenRowsChange(t *testing.T) {
	h := fixture(t, 120, 40)
	h.press("G")
	h.press("H") // hiding the histogram gives the table more rows
	checkBounds(t, h.m, "hist hidden")
	h.press("H")
	checkBounds(t, h.m, "hist shown")
	h.send(tea.WindowSizeMsg{Width: 120, Height: 12})
	checkBounds(t, h.m, "shrunk")
	h.send(tea.WindowSizeMsg{Width: 120, Height: 60})
	checkBounds(t, h.m, "grown")
	r := h.m.cursor - h.m.top
	if r < 0 || r >= h.m.tableRows() {
		t.Fatal("cursor row not visible")
	}
}

func TestSidebarWidthFromBiggerTerminal(t *testing.T) {
	h := fixture(t, 300, 60)
	sp := h.mustZone(zSidebarSplit, "")
	h.drag(sp.x, sp.y, 149, sp.y)
	if h.m.sidebarW != 150 {
		t.Fatalf("sidebarW %d", h.m.sidebarW)
	}
	h.send(tea.WindowSizeMsg{Width: 80, Height: 24})
	checkView(t, h.m, "80 wide after wide sidebar")
	h.press("p")
	checkView(t, h.m, "patterns")
}

func TestNarrowSidebarLevelBars(t *testing.T) {
	h := fixture(t, 140, 40)
	h.m.sidebarW = 16
	checkView(t, h.m, "narrow sidebar")
}

func TestPaletteFindsByID(t *testing.T) {
	h := fixture(t, 120, 30)
	h.press("ctrl+p")
	h.typeText("export")
	if acts := h.m.paletteMatches(); len(acts) != 1 || acts[0].id != "export" {
		t.Fatalf("matches %v", acts)
	}
}

func TestMenuFitsShortTerminal(t *testing.T) {
	h := fixture(t, 100, 9)
	h.press("G")
	l := h.m.layout()
	h.single(l.tableX+60, l.mainY+1, true)
	if h.m.menu == nil {
		t.Fatal("no menu")
	}
	checkView(t, h.m, "menu on 9 rows")
	// The selection can move to items that do not fit and back.
	for i := 0; i < len(h.m.menu.items); i++ {
		h.press("down")
		checkView(t, h.m, "menu down")
		found := false
		for _, z := range h.zonesOf(zMenuItem) {
			if z.i == h.m.menu.sel {
				found = true
			}
		}
		if !found {
			t.Fatalf("selected menu item %d not drawn", h.m.menu.sel)
		}
	}
	h.press("esc")
	h.press("?")
	checkView(t, h.m, "help on 9 rows")
	h.press("x")
	h.press("ctrl+p")
	checkView(t, h.m, "palette on 9 rows")
	h.press("esc")
	h.press("/")
	h.typeText("l")
	checkView(t, h.m, "suggestions on 9 rows")
}

// Field filters built from keys with spaces or operator characters must
// parse back to that key and still match the line they came from.
func TestFieldTermQuotesOddKeys(t *testing.T) {
	cases := []struct{ key, line string }{
		{"a:b", `{"a:b":"x y","msg":"m"}`},
		{"user id", `{"user id":"42","msg":"m"}`},
		{"-dash", `{"-dash":"v","msg":"m"}`},
		{"/slash", `{"/slash":"v","msg":"m"}`},
		{"x>y", `{"x>y":"v","msg":"m"}`},
		{`q"k`, `{"q\"k":"v","msg":"m"}`},
		{"has", `{"has":"v","msg":"m"}`},
	}
	for _, c := range cases {
		e := parse.Parse(c.line, "s", time.Now())
		val, ok := e.Get(c.key)
		if !ok {
			t.Fatalf("%s: field missing", c.key)
		}
		for _, neg := range []bool{false, true} {
			term := fieldTerm(c.key, val, neg)
			q, err := query.Parse(term)
			if err != nil || len(q.Terms) != 1 || q.Terms[0].Key != c.key {
				t.Fatalf("%s: term %q parsed badly: err=%v q=%+v", c.key, term, err, q)
			}
			if q.Match(e) == neg {
				t.Errorf("%s: term %q match=%v", c.key, term, !neg)
			}
		}
	}
}
