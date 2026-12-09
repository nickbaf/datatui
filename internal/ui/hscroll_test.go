package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// longLine is a JSON line whose message column runs far past any terminal:
// a message of numbered words, then many fields.
func longLine(i int) string {
	var msg strings.Builder
	for k := 0; k < 60; k++ {
		fmt.Fprintf(&msg, "w%03d ", k)
	}
	var extra strings.Builder
	for k := 0; k < 20; k++ {
		fmt.Fprintf(&extra, `,"field%02d":"value%02d"`, k, k)
	}
	return jsonLine(i, "info", msg.String()+"END", extra.String())
}

// hscrollFixture is a table of long lines with no sidebar and no detail.
func hscrollFixture(t *testing.T, w, h int, lines ...string) *harness {
	t.Helper()
	hs := newDirect(t, w, h, 0, "")
	hs.feed("", lines...)
	hs.settle()
	hs.m.showSidebar, hs.m.showDetail = false, false
	hs.m.columns, hs.m.colsTouched, hs.m.colsUser = nil, true, true
	hs.m.follow = false
	return hs
}

// rowText is the stripped text of table row r (0 = first data row).
func (h *harness) rowText(r int) string {
	l := h.m.layout()
	return strings.Split(h.screen(), "\n")[l.mainY+1+r]
}

// msgCell is the stripped message column of table row r.
func (h *harness) msgCell(r int) string {
	l := h.m.layout()
	cols := h.m.tableCols(l.tableW)
	c := cols[len(cols)-1]
	row := h.rowText(r)
	x := l.tableX + 1 + c.x
	return ansi.Cut(row, x, x+h.m.msgViewWidth(cols, h.m.tableRows()))
}

func TestHScrollKeys(t *testing.T) {
	h := hscrollFixture(t, 100, 20, longLine(0), longLine(1))
	before := h.rowText(0)
	if !strings.Contains(h.msgCell(0), "w000") || !strings.HasSuffix(h.msgCell(0), "›") {
		t.Fatalf("start of line not shown with a › marker:\n%q", h.msgCell(0))
	}
	if strings.HasPrefix(h.msgCell(0), "‹") {
		t.Fatalf("‹ shown at the start: %q", h.msgCell(0))
	}
	step := h.m.hscrollStep()
	h.press("shift+right")
	if h.m.hoff != step {
		t.Fatalf("offset %d after shift+right, want %d", h.m.hoff, step)
	}
	after := h.rowText(0)
	// The fixed columns stay; the message moved by exactly step cells.
	l := h.m.layout()
	cols := h.m.tableCols(l.tableW)
	x := 1 + cols[len(cols)-1].x
	if ansi.Cut(before, 0, x) != ansi.Cut(after, 0, x) {
		t.Fatalf("fixed columns moved:\n%q\n%q", before, after)
	}
	cell := h.msgCell(0)
	if !strings.HasPrefix(cell, "‹") {
		t.Fatalf("no ‹ after scrolling: %q", cell)
	}
	if got, want := ansi.Cut(cell, 1, 20), ansi.Cut(before, x+step+1, x+step+20); got != want {
		t.Fatalf("scrolled text %q, want %q", got, want)
	}
	if hdr := strings.Split(h.screen(), "\n")[l.mainY]; !strings.Contains(hdr, fmt.Sprintf("‹ scrolled %d", step)) {
		t.Fatalf("header does not say it is scrolled: %q", hdr)
	}
	h.press(">")
	if h.m.hoff != 2*step {
		t.Fatalf("offset %d after >, want %d", h.m.hoff, 2*step)
	}
	h.press("<")
	h.press("shift+left")
	if h.m.hoff != 0 {
		t.Fatalf("offset %d after scrolling back", h.m.hoff)
	}
	h.press("shift+left") // cannot go below 0
	if h.m.hoff != 0 || h.m.hscroll != 0 {
		t.Fatalf("offset went negative: %d", h.m.hscroll)
	}
	h.press(">")
	h.press(">")
	h.press("0")
	if h.m.hoff != 0 || h.rowText(0) != before {
		t.Fatalf("0 did not go back to the start:\n%s", h.rowText(0))
	}
	// left/right and h/l still move focus, they do not scroll.
	h.m.showDetail = true
	h.press("right")
	if h.m.focus != focusDetail || h.m.hoff != 0 {
		t.Fatalf("right: focus %d offset %d", h.m.focus, h.m.hoff)
	}
	// The scroll keys work from the detail pane too.
	h.press(">")
	if h.m.hoff == 0 {
		t.Fatalf("> did nothing with the detail pane focused")
	}
	h.press("h")
	if h.m.focus != focusTable {
		t.Fatalf("h did not move focus back: %d", h.m.focus)
	}
	checkView(t, h.m, "after keys")
}

func TestHScrollClampsToLongestVisibleLine(t *testing.T) {
	short := jsonLine(0, "info", "short", "")
	h := hscrollFixture(t, 100, 20, short, longLine(1), short)
	for i := 0; i < 200; i++ {
		h.press(">")
	}
	l := h.m.layout()
	cols := h.m.tableCols(l.tableW)
	vw := h.m.msgViewWidth(cols, h.m.tableRows())
	lines, _ := h.m.msgLines(cols, h.m.tableRows(), 0, false)
	want := lines[1].width - vw
	if h.m.hoff != want || h.m.hscroll != want {
		t.Fatalf("offset %d/%d, want %d (longest line end at the right edge)", h.m.hscroll, h.m.hoff, want)
	}
	cell := h.msgCell(1)
	if !strings.HasSuffix(strings.TrimRight(cell, " "), "field19=value19") || strings.HasSuffix(cell, "›") {
		t.Fatalf("end of the long line not at the right edge: %q", cell)
	}
	if strings.TrimSpace(strings.TrimPrefix(h.msgCell(0), "‹")) != "" {
		t.Fatalf("short line shows text when scrolled past it: %q", h.msgCell(0))
	}
	// One more step does nothing; one step back moves.
	h.press(">")
	if h.m.hoff != want {
		t.Fatalf("scrolled past the end: %d", h.m.hoff)
	}
	h.press("<")
	if h.m.hoff != want-h.m.hscrollStep() {
		t.Fatalf("< from the end: %d", h.m.hoff)
	}
	h.press("0")

	// A wider terminal clamps the drawn offset; the asked one is kept and
	// comes back when the terminal shrinks again.
	for i := 0; i < 200; i++ {
		h.press(">")
	}
	asked := h.m.hscroll
	h.send(tea.WindowSizeMsg{Width: 200, Height: 20})
	checkView(t, h.m, "wider")
	if h.m.hoff >= asked {
		t.Fatalf("wider terminal did not clamp: %d >= %d", h.m.hoff, asked)
	}
	cell = h.msgCell(1)
	if !strings.HasSuffix(strings.TrimRight(cell, " "), "field19=value19") {
		t.Fatalf("end of line not at the right edge after widening: %q", cell)
	}
	// Scrolling left from there starts from what is drawn, not from the
	// offset asked earlier.
	drawn := h.m.hoff
	h.press("<")
	if h.m.hoff != drawn-h.m.hscrollStep() {
		t.Fatalf("< after widening: %d, want %d", h.m.hoff, drawn-h.m.hscrollStep())
	}
	h.send(tea.WindowSizeMsg{Width: 100, Height: 20})
	checkView(t, h.m, "narrower")

	// Only short lines in view: nothing to scroll, no markers.
	h2 := hscrollFixture(t, 100, 20, short, short)
	h2.press(">")
	if h2.m.hoff != 0 || strings.ContainsAny(h2.msgCell(0), "‹›") {
		t.Fatalf("short lines scrolled: %d %q", h2.m.hoff, h2.msgCell(0))
	}
}

func TestHScrollNewRowsReclamp(t *testing.T) {
	h := hscrollFixture(t, 100, 8, longLine(0))
	h.m.follow = true
	for i := 0; i < 5; i++ {
		h.press(">")
	}
	asked := h.m.hoff
	if asked == 0 {
		t.Fatal("did not scroll")
	}
	// Short lines push the long one off the screen: nothing to scroll.
	for i := 0; i < 20; i++ {
		h.feed("", jsonLine(i, "info", "tiny", ""))
	}
	h.settle()
	h.m.View()
	if h.m.hoff != 0 {
		t.Fatalf("drawn offset %d with only short lines in view", h.m.hoff)
	}
	checkView(t, h.m, "short rows")
	// A long line comes back into view: the offset asked for returns.
	h.feed("", longLine(30))
	h.settle()
	h.m.View()
	if h.m.hoff != asked {
		t.Fatalf("drawn offset %d after a long line came back, want %d", h.m.hoff, asked)
	}
}

func TestHScrollWheel(t *testing.T) {
	h := hscrollFixture(t, 100, 20, longLine(0), longLine(1))
	l := h.m.layout()
	x, y := l.tableX+40, l.mainY+2
	h.send(tea.MouseWheelMsg{X: x, Y: y, Button: tea.MouseWheelRight})
	if h.m.hoff != wheelHStep {
		t.Fatalf("wheel right: offset %d", h.m.hoff)
	}
	top, cursor := h.m.top, h.m.cursor
	h.send(tea.MouseWheelMsg{X: x, Y: y, Button: tea.MouseWheelDown, Mod: tea.ModShift})
	if h.m.hoff != 2*wheelHStep || h.m.top != top || h.m.cursor != cursor {
		t.Fatalf("shift+wheel down: offset %d top %d cursor %d", h.m.hoff, h.m.top, h.m.cursor)
	}
	h.send(tea.MouseWheelMsg{X: x, Y: y, Button: tea.MouseWheelUp, Mod: tea.ModShift})
	h.send(tea.MouseWheelMsg{X: x, Y: y, Button: tea.MouseWheelLeft})
	if h.m.hoff != 0 {
		t.Fatalf("wheel back: offset %d", h.m.hoff)
	}
	h.send(tea.MouseWheelMsg{X: x, Y: y, Button: tea.MouseWheelLeft})
	if h.m.hoff != 0 || h.m.top != top {
		t.Fatalf("wheel left at 0: offset %d top %d", h.m.hoff, h.m.top)
	}
	// Sideways over the sidebar does not scroll the table, nor anything
	// up or down.
	h.m.showSidebar = true
	side := h.m.sideScroll
	h.send(tea.MouseWheelMsg{X: 2, Y: y, Button: tea.MouseWheelRight})
	if h.m.hoff != 0 || h.m.sideScroll != side {
		t.Fatalf("sideways over the sidebar: offset %d side %d", h.m.hoff, h.m.sideScroll)
	}
	// In the patterns view a sideways swipe is ignored.
	h.press("p")
	h.send(tea.MouseWheelMsg{X: x, Y: y, Button: tea.MouseWheelLeft})
	if h.m.patTop != 0 || h.m.hoff != 0 {
		t.Fatalf("patterns view moved: patTop %d", h.m.patTop)
	}
	checkView(t, h.m, "patterns")
}

func TestHScrollWideCharacters(t *testing.T) {
	cjk := strings.Repeat("日本語のログ", 30)
	emoji := strings.Repeat("🚀a👨‍👩‍👧b", 30)
	lines := []string{
		jsonLine(0, "info", cjk, `,"名前":"値🙂"`),
		jsonLine(1, "info", emoji, ""),
		jsonLine(2, "info", "x"+cjk, ""), // odd: wide characters straddle the edges
		jsonLine(3, "info", "é"+strings.Repeat("é", 300), ""),
		jsonLine(4, "info", strings.Repeat("1️", 200), ""),
	}
	for _, w := range []int{61, 80, 97, 120} {
		h := hscrollFixture(t, w, 14, lines...)
		for i := 0; i < 40; i++ {
			key := ">"
			if i%7 == 6 {
				key = "<"
			}
			if i%3 == 0 {
				h.send(tea.MouseWheelMsg{X: w - 5, Y: 5, Button: tea.MouseWheelRight})
			} else {
				h.press(key)
			}
			checkView(t, h.m, fmt.Sprintf("w=%d step %d off %d", w, i, h.m.hoff))
			exactWidth(t, h.m, fmt.Sprintf("w=%d step %d", w, i))
			for r := 0; r < len(lines); r++ {
				if cw := ansi.StringWidth(h.msgCell(r)); cw != h.m.msgViewWidth(h.m.tableCols(h.m.layout().tableW), h.m.tableRows()) {
					t.Fatalf("w=%d row %d message cell is %d cells: %q", w, r, cw, h.msgCell(r))
				}
			}
		}
	}
}

func TestRenderMsgWindowWide(t *testing.T) {
	ml := msgLine{text: "ab日本cd", msgEnd: 8}
	ml.width = textWidth(ml.text)
	cases := []struct {
		off, w int
		want   string
	}{
		{0, 8, "ab日本cd"},
		{0, 5, "ab日›"},  // 本 is under the marker
		{0, 4, "ab ›"},  // 日 does not fit before the marker
		{1, 7, "‹日本cd"}, // b is under the marker
		{2, 6, "‹ 本cd"}, // the right half of 日 is blank
		{3, 5, "‹本cd"},
		{4, 4, "‹ cd"},
		{0, 2, "ab"}, // too narrow for markers
		{0, 0, ""},
	}
	for _, c := range cases {
		got := ansi.Strip(renderMsgWindow(ml, c.off, c.w, sText, nil, nil))
		if got != c.want || ansi.StringWidth(got) != c.w {
			t.Errorf("off %d w %d: %q, want %q", c.off, c.w, got, c.want)
		}
	}
}

func TestHScrollHighlightsFollowText(t *testing.T) {
	msg := strings.Repeat("filler ", 30) + "NEEDLE" + strings.Repeat(" more", 30)
	h := hscrollFixture(t, 90, 12, jsonLine(0, "info", msg, `,"k":"needle2"`))
	h.m.filter.text = []rune("needle")
	h.send(keyMsg("/"))
	h.press("enter")
	h.settle()
	if len(h.m.matches) != 1 {
		t.Fatalf("matches %d", len(h.m.matches))
	}
	seen := 0
	for i := 0; i < 80; i++ {
		v := h.m.View().Content
		l := h.m.layout()
		row := strings.Split(v, "\n")[l.mainY+1]
		plain := ansi.Strip(row)
		// Every highlighted run covers part of "needle" in the text, and
		// every visible part of the match is highlighted.
		marked := highlighted(row)
		lower := strings.ToLower(plain)
		for _, mk := range marked {
			if !strings.Contains("needle", strings.ToLower(mk.text)) && !strings.Contains("needle2", strings.ToLower(mk.text)) {
				t.Fatalf("off %d: %q highlighted in %q", h.m.hoff, mk.text, plain)
			}
		}
		if j := strings.Index(lower, "needle"); j >= 0 && len(marked) == 0 {
			t.Fatalf("off %d: needle visible but not highlighted: %q", h.m.hoff, plain)
		}
		seen += len(marked)
		h.send(tea.MouseWheelMsg{X: 60, Y: l.mainY + 1, Button: tea.MouseWheelRight})
	}
	if seen == 0 {
		t.Fatal("no match was ever highlighted while scrolling")
	}
	// Part of a match at the left edge stays marked.
	h.press("0")
	ml, _ := h.m.msgLines(h.m.tableCols(h.m.layout().tableW), h.m.tableRows(), 0, false)
	at := strings.Index(ml[0].text, "NEEDLE")
	h.m.hscroll = at + 2 // "‹" covers 'E', so "DLE" shows
	row := strings.Split(h.m.View().Content, "\n")[h.m.layout().mainY+1]
	marked := highlighted(row)
	if len(marked) == 0 || marked[0].text != "EDLE" && marked[0].text != "DLE" {
		t.Fatalf("cut match not highlighted: %+v in %q", marked, ansi.Strip(row))
	}
}

type mark struct{ text string }

// highlighted returns the runs of row drawn in the match style.
func highlighted(row string) []mark {
	on := sMatch.Render("X")
	pre := on[:strings.Index(on, "X")]
	var out []mark
	for {
		i := strings.Index(row, pre)
		if i < 0 {
			return out
		}
		row = row[i+len(pre):]
		j := strings.Index(row, "\x1b[")
		if j < 0 {
			j = len(row)
		}
		out = append(out, mark{row[:j]})
		row = row[j:]
	}
}

func TestHScrollRightClickField(t *testing.T) {
	h := hscrollFixture(t, 100, 20, longLine(0), longLine(1))
	// Scroll until field07 is in view, then right-click on its value.
	var x int
	l := h.m.layout()
	y := l.mainY + 2 // second row
	found := false
	for i := 0; i < 100 && !found; i++ {
		h.press(">")
		row := h.rowText(1)
		if j := strings.Index(row, "field07=value07"); j >= 0 {
			x = ansi.StringWidth(row[:j]) + len("field07=v")
			found = true
		}
	}
	if !found {
		t.Fatal("field07 never came into view")
	}
	if h.m.hoff == 0 {
		t.Fatal("not scrolled")
	}
	h.single(x, y, true)
	if h.m.menu == nil || h.m.menu.title != "field07" {
		t.Fatalf("menu %+v, want field07", h.m.menu)
	}
	if h.m.cursor != 1 {
		t.Fatalf("cursor %d, want the clicked row", h.m.cursor)
	}
	if !strings.Contains(h.m.menu.items[0].label, "value07") {
		t.Fatalf("menu item %q", h.m.menu.items[0].label)
	}
	// Run "Only field07 = value07".
	h.m.menu.sel = 0
	h.key("enter")
	h.settle()
	if !strings.Contains(h.m.filter.String(), "field07=value07") {
		t.Fatalf("filter %q", h.m.filter.String())
	}
	// A right-click on the message part opens the message menu.
	h.press("0")
	h.single(l.tableX+1+h.m.tableCols(l.tableW)[2].x+3, y-1, true)
	if h.m.menu == nil || h.m.menu.title != "msg" {
		t.Fatalf("menu %+v, want msg", h.m.menu)
	}
	h.m.menu = nil
	// m (keyboard) still opens the message menu, whatever is at the edge.
	h.press(">")
	h.press("m")
	if h.m.menu == nil || h.m.menu.title != "msg" {
		t.Fatalf("m opened %+v", h.m.menu)
	}
	h.m.menu = nil
	// y copies the whole raw line, however far it is scrolled.
	clip, ok := h.collect(keyMsg("y"))
	if !ok || clip != h.m.selected().Raw {
		t.Fatalf("y copied %q", clip)
	}
}

func TestHScrollFramesFit(t *testing.T) {
	lines := []string{longLine(0), longLine(1), jsonLine(2, "error", strings.Repeat("日本🚀", 200), `,"user":"ü"`), jsonLine(3, "info", "short", "")}
	for _, sz := range [][2]int{{1, 1}, {10, 3}, {29, 7}, {30, 8}, {40, 10}, {61, 17}, {71, 16}, {80, 24}, {120, 40}, {300, 60}} {
		h := hscrollFixture(t, sz[0], sz[1], lines...)
		for _, side := range []bool{false, true} {
			h.m.showSidebar, h.m.showDetail = side, side
			for i := 0; i < 12; i++ {
				h.press(">")
				checkView(t, h.m, fmt.Sprintf("%v side %v step %d", sz, side, i))
				if sz[0] >= minWidth && sz[1] >= minHeight {
					exactWidth(t, h.m, fmt.Sprintf("%v side %v step %d", sz, side, i))
				}
			}
			h.press("0")
		}
		h.send(tea.WindowSizeMsg{Width: sz[0] / 2, Height: sz[1]})
		checkView(t, h.m, fmt.Sprintf("%v shrunk", sz))
	}
}
