package ui

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nickbaf/datatui/internal/parse"
)

// sweep clicks (left and right) every few cells and presses every bound key,
// checking the view after each step.
func sweep(t *testing.T, h *harness, cols int) {
	t.Helper()
	rowStep := 1
	if raceEnabled {
		cols, rowStep = cols/4, 4 // the race detector makes each render ~10x slower
	}
	step := h.m.w / cols
	if step < 1 {
		step = 1
	}
	m := h.m
	checkView(t, m, "sweep start") // records zones
	for y := 0; y < m.h; y += rowStep {
		for x := y % step; x < m.w; x += step {
			b := tea.MouseLeft
			if (x/step+y)%3 == 0 {
				b = tea.MouseRight
			}
			m.lastClick = time.Time{}
			for _, msg := range []tea.Msg{tea.MouseClickMsg{X: x, Y: y, Button: b}, tea.MouseReleaseMsg{X: x, Y: y, Button: b}} {
				_, c := m.Update(msg)
				h.run(c)
			}
			checkView(t, m, fmt.Sprintf("click %d,%d %v", x, y, b))
			if m.menu != nil || m.palette != nil || m.help || m.quitting {
				// Close whatever opened so the next click hits the base screen.
				m.menu, m.palette, m.help, m.quitting = nil, nil, false, false
				checkView(t, m, "closed")
			}
		}
	}
	for _, k := range boundKeys {
		h.press(k)
		checkView(t, m, "key "+k)
		m.quitting = false
	}
	h.press("esc")
	h.press("esc")
}

// exactWidth asserts every line fills the terminal exactly (so columns and
// borders line up even with wide characters).
func exactWidth(t *testing.T, m *Model, ctx string) {
	t.Helper()
	for i, l := range strings.Split(m.View().Content, "\n") {
		if w := ansi.StringWidth(l); w != m.w {
			t.Fatalf("%s: line %d is %d cells, want %d: %q", ctx, i, w, m.w, ansi.Strip(l))
		}
	}
}

func TestEmptyStore(t *testing.T) {
	h := newDirect(t, 120, 30, 0, "")
	h.settle()
	if s := h.screen(); !strings.Contains(s, "no logs yet") || !strings.Contains(s, "waiting for logs") {
		t.Fatalf("empty screen:\n%s", s)
	}
	exactWidth(t, h.m, "empty")
	h.press("e")
	if !strings.Contains(h.screen(), "no more warnings/errors") {
		t.Fatal("e on empty")
	}
	h.press("enter")
	if !strings.Contains(h.screen(), "nothing selected") {
		t.Fatalf("detail on empty:\n%s", h.screen())
	}
	h.press("ctrl+s")
	if !strings.Contains(h.screen(), "saved 0 lines") {
		t.Fatalf("export on empty:\n%s", h.screen())
	}
	sweep(t, h, 8)
	h.press("p")
	if !strings.Contains(h.screen(), "0 message shapes") {
		t.Fatalf("patterns on empty:\n%s", h.screen())
	}
	sweep(t, h, 8)
	// A filter on an empty store says it is waiting, not "nothing matches".
	h.run(h.m.setFilterText("level:error"))
	h.settle()
	h.m.mode = modeLogs
	if !strings.Contains(h.screen(), "no logs yet") {
		t.Fatalf("filtered empty:\n%s", h.screen())
	}
	h.feedSettle("", "hello world")
	if !strings.Contains(h.screen(), "nothing matches the filter") {
		t.Fatalf("no match screen:\n%s", h.screen())
	}
}

func TestPlainTextOnly(t *testing.T) {
	h := newDirect(t, 120, 30, 0, "")
	var lines []string
	for i := 0; i < 60; i++ {
		// (No numbers among the first words: plain-text level sniffing would
		// read "50" as a level.)
		lines = append(lines, fmt.Sprintf("plain text line, no structure, item %d", i))
	}
	h.feedSettle("", lines...)
	s := h.screen()
	if strings.Contains(s, "FIELDS") || strings.Contains(s, "LEVELS") || strings.Contains(s, "SOURCES") {
		t.Fatalf("plain text should have no sidebar sections:\n%s", s)
	}
	if len(h.m.columns) != 0 {
		t.Fatalf("columns %v", h.m.columns)
	}
	h.press("enter")
	s = h.screen()
	if !strings.Contains(s, " RAW") || strings.Contains(s, "RAW JSON") || !strings.Contains(s, "(arrival)") {
		t.Fatalf("detail for plain text:\n%s", s)
	}
	exactWidth(t, h.m, "plain")
	h.press("p")
	if !strings.Contains(h.screen(), "plain text line, no structure, item <*>") {
		t.Fatalf("pattern:\n%s", h.screen())
	}
	h.press("p")
	sweep(t, h, 8)
}

var nastyInputs = []string{
	"clear screen \x1b[2J\x1b[H then text",
	"title \x1b]0;pwned\x07 and hyperlink \x1b]8;;http://evil\x1b\\click\x1b]8;;\x1b\\ done",
	"c1 csi \u009b2J and dcs \x1bPq#0;2;0;0;0\x1b\\ end",
	"bell\x07 backspace\x08 del\x7f nul\x00 vt\v ff\f cr\r tab\tend",
	"invalid utf8 \xff\xfe\x9b2J end",
	`{"level":"error","msg":"json \u001b[2J clear \u001b]0;pwned\u0007 osc","k\u001b[31m":"v\u001b[5m","tab":"a\tb"}`,
	"level=warn msg=\"logfmt \x1b[2J\" key=\x1b[31mred",
	"\x1b[31mred\x1b[0m \x1b[1;32mgreen\x1b[0m colored app log",
}

func TestSanitizedOutput(t *testing.T) {
	h := newDirect(t, 140, 40, 0, "")
	for i, l := range nastyInputs {
		h.feed(fmt.Sprintf("src\x1b[2J%d", i%2), l)
	}
	h.settle()
	h.settle()
	checkView(t, h.m, "table")
	if s := h.screen(); strings.Contains(s, "pwned") || strings.Contains(s, "evil") {
		t.Fatalf("OSC payload leaked:\n%s", s)
	}
	if !strings.Contains(h.screen(), "red green colored app log") {
		t.Fatalf("colored log should show its text:\n%s", h.screen())
	}
	h.press("enter")
	h.press("g")
	for i := range nastyInputs {
		checkView(t, h.m, fmt.Sprintf("detail of line %d", i))
		h.m.focus = focusDetail
		for k := 0; k < 12; k++ {
			h.press("j")
			checkView(t, h.m, fmt.Sprintf("detail field %d of line %d", k, i))
		}
		h.m.focus = focusTable
		h.press("j")
	}
	// Expand every field in the sidebar.
	for _, f := range h.m.stats.fields {
		h.m.expanded[f.Key] = true
	}
	checkView(t, h.m, "expanded")
	// Menus and chips built from nasty values.
	for _, z := range h.zonesOf(zSidebarValue) {
		h.singleZone(z, true)
		checkView(t, h.m, "value menu "+z.val)
		h.press("1")
		h.settle()
		checkView(t, h.m, "chip "+z.val)
		h.press("C")
		h.settle()
	}
	for _, z := range h.zonesOf(zDetailField) {
		h.singleZone(z, false)
		checkView(t, h.m, "field menu")
		h.press("esc")
	}
	h.press("p")
	checkView(t, h.m, "patterns")
	h.press("p")
	// Pasting control characters into the filter.
	h.press("/")
	h.send(tea.PasteMsg{Content: "a\x1b[2Jb\tc\nd\u009b"})
	if got := h.m.filter.String(); strings.ContainsAny(got, "\x1b\t\n\u009b") {
		t.Fatalf("paste kept controls: %q", got)
	}
	checkView(t, h.m, "paste")
	// Even if the text gets there another way it is not printed raw.
	h.m.filter.Set("x\x1b[2Jy")
	checkView(t, h.m, "raw filter text")
	// Toasts and the title.
	h.m.title = "ctx\x1b[2J › ns"
	h.m.flash("err \x1b]0;pwned\x07", true)
	checkView(t, h.m, "toast")
	sweep(t, h, 8)
}

func TestSanitize(t *testing.T) {
	cases := map[string]string{
		"plain":                    "plain",
		"a\tb\nc\rd":               "a b c d",
		"x\x1b[31mred\x1b[0m":      "xred",
		"t\x1b]0;title\x07end":     "tend",
		"nul\x00del\x7fbell\x07":   "nuldelbell",
		"c1\u009bx":                "c1x",
		"bad\xffutf8":              "bad�utf8",
		"日本語 🚀":                    "日本語 🚀",
		"":                         "",
		"\x1b":                     "",
		"\x1b[":                    "",
		"keep © and ° and é and ü": "keep © and ° and é and ü",
	}
	for in, want := range cases {
		if got := sanitize(in); got != want {
			t.Errorf("sanitize(%q) = %q, want %q", in, got, want)
		}
	}
	// Clean strings are returned without copying.
	s := strings.Repeat("abc", 100)
	if got := sanitize(s); got != s {
		t.Fatal("clean string changed")
	}
}

func FuzzFitPlain(f *testing.F) {
	for _, s := range nastyInputs {
		f.Add(s, 20)
	}
	f.Add("日本語のログ🚀👨\u200d👩\u200d👧", 7)
	f.Add(strings.Repeat("x", 5000), 3)
	f.Add("", 0)
	f.Fuzz(func(t *testing.T, s string, w int) {
		if w < 0 || w > 500 {
			return
		}
		out := fitPlain(s, w)
		if got := ansi.StringWidth(out); got != w {
			t.Fatalf("fitPlain(%q, %d) width %d", s, w, got)
		}
		// Cells are glued together: the result must not merge with neighbours.
		if got := ansi.StringWidth("a" + out + "b"); got != w+2 {
			t.Fatalf("fitPlain(%q, %d) merges with neighbours: width %d", s, w, got)
		}
		for _, r := range out {
			if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
				t.Fatalf("fitPlain(%q) kept control %U", s, r)
			}
		}
		if sh := short(s, w); ansi.StringWidth(sh) > w {
			t.Fatalf("short(%q, %d) too wide", s, w)
		}
	})
}

func TestWideCharacters(t *testing.T) {
	h := newDirect(t, 140, 40, 0, "")
	lines := []string{
		jsonLine(1, "info", "日本語のログメッセージです。とても長いメッセージ。", `,"名前":"山田太郎","city":"東京"`),
		jsonLine(2, "warn", "emoji 🚀🔥💥 and family 👨\u200d👩\u200d👧\u200d👦 and flags 🇯🇵🇬🇷", `,"mood":"😀😃😄","city":"Αθήνα"`),
		jsonLine(3, "error", "mixed 中文 English 한국어 العربية", `,"city":"서울"`),
		"combining é ä zero\u200bwidth",
	}
	srcs := []string{"日本-pod", "🚀-rocket", "plain"}
	for i := 0; i < 60; i++ {
		h.feed(srcs[i%3], lines[i%len(lines)])
	}
	h.settle()
	h.settle()
	h.m.columns, h.m.colsTouched = []string{"city", "名前"}, true
	for _, f := range h.m.stats.fields {
		h.m.expanded[f.Key] = true
	}
	h.press("enter")
	for _, w := range []int{140, 101, 77, 61, 45, 33} {
		h.send(tea.WindowSizeMsg{Width: w, Height: 30})
		checkView(t, h.m, fmt.Sprintf("w=%d", w))
		exactWidth(t, h.m, fmt.Sprintf("w=%d", w))
		h.press("p")
		exactWidth(t, h.m, fmt.Sprintf("patterns w=%d", w))
		h.press("p")
	}
	h.send(tea.WindowSizeMsg{Width: 140, Height: 40})
	h.press("/")
	h.typeText("city=東京 日本")
	exactWidth(t, h.m, "wide filter text")
	h.press("enter")
	h.settle()
	exactWidth(t, h.m, "wide chips")
	if len(h.m.matches) == 0 {
		t.Fatal("wide filter matched nothing")
	}
	sweep(t, h, 8)
}

func TestHugeLine(t *testing.T) {
	h := newDirect(t, 140, 40, 0, "")
	big := strings.Repeat("abcdefghij", 10_000) // 100KB
	h.feed("", "start "+big)
	h.feed("", jsonLine(1, "info", "big json "+big, `,"blob":"`+big+`"`))
	h.feed("", jsonLine(2, "info", strings.Repeat("日本🚀", 20_000), ""))
	h.settle()
	h.press("enter")
	start := time.Now()
	for i := 0; i < 3; i++ {
		h.press("g")
		for k := 0; k < 3; k++ {
			checkView(t, h.m, fmt.Sprintf("huge %d", k))
			if k < 2 && !strings.Contains(h.screen(), "Y copies all") {
				t.Fatalf("detail should say the line is cut:\n%s", h.screen())
			}
			h.press("j")
		}
	}
	limit := 2 * time.Second
	if raceEnabled {
		limit = 10 * time.Second
	}
	if el := time.Since(start); el > limit {
		t.Fatalf("rendering huge lines took %v", el)
	}
	exactWidth(t, h.m, "huge")
	// Copy still gets the whole line.
	h.press("g")
	clip, ok := h.collect(keyMsg("y"))
	if !ok || len(clip) != len("start ")+len(big) {
		t.Fatalf("copied %d bytes", len(clip))
	}
}

func TestManySources(t *testing.T) {
	h := newDirect(t, 140, 40, 0, "")
	for i := 0; i < 1000; i++ {
		h.feed(fmt.Sprintf("namespace/very-long-deployment-name-%03d-7d9f8c6b5-abcde", i%500), jsonLine(i, "info", fmt.Sprintf("hello %d", i), ""))
	}
	h.settle()
	h.settle()
	if n := len(h.m.storeStats.Sources); n != 500 {
		t.Fatalf("sources %d", n)
	}
	for _, c := range h.m.tableCols(h.m.layout().tableW) {
		if c.key == "source" && c.w > 22 {
			t.Fatalf("source column %d wide", c.w)
		}
	}
	exactWidth(t, h.m, "500 sources")
	l := h.m.layout()
	for i := 0; i < 400; i++ {
		before := h.m.sideScroll
		h.wheel(2, l.mainY+3, true)
		if i > 0 && h.m.sideScroll == before {
			break
		}
	}
	checkView(t, h.m, "sidebar scrolled")
	items := h.m.sidebarItems()
	if h.m.sideScroll != len(items)-l.mainH {
		t.Fatalf("sideScroll %d, want %d", h.m.sideScroll, len(items)-l.mainH)
	}
	// Keyboard solo on the last source.
	h.press("h")
	for i := 0; i < 600; i++ {
		h.press("j")
	}
	h.m.sideSel = 500 // last source (index 0 is the header)
	it := h.m.sidebarItems()[h.m.sideSel]
	if it.kind != zSidebarSource {
		t.Fatalf("item %+v", it)
	}
	h.press("s")
	h.settle()
	if len(h.m.matches) != 2 || countTrueS(h.m.hiddenSrc) != 499 {
		t.Fatalf("solo: matches %d hidden %d", len(h.m.matches), countTrueS(h.m.hiddenSrc))
	}
	checkView(t, h.m, "solo")
	if !strings.Contains(h.screen(), "499 sources hidden") {
		t.Fatal("chip")
	}
	sweep(t, h, 8)
}

func TestManyFields(t *testing.T) {
	h := newDirect(t, 140, 40, 0, "")
	for i := 0; i < 100; i++ {
		var b strings.Builder
		for k := 0; k < 300; k++ {
			fmt.Fprintf(&b, `,"field_%03d":"v%d"`, k, (i+k)%3)
		}
		h.feed("", jsonLine(i, "info", "wide event", b.String()))
	}
	h.settle()
	h.settle()
	if n := len(h.m.stats.fields); n < 300 {
		t.Fatalf("fields %d", n)
	}
	if len(h.m.columns) > 4 {
		t.Fatalf("auto columns %v", h.m.columns)
	}
	exactWidth(t, h.m, "300 fields")
	h.press("enter")
	h.press("l")
	if h.m.focus != focusDetail {
		t.Fatal("l should focus detail")
	}
	for i := 0; i < 400; i++ {
		h.press("j")
		if i%37 == 0 {
			found := false
			for _, z := range h.zonesOf(zDetailField) {
				if z.i == h.m.detailSel {
					found = true
				}
			}
			if !found {
				t.Fatalf("selected field %d not on screen", h.m.detailSel)
			}
		}
	}
	if h.m.detailSel != len(h.m.detailFields())-1 {
		t.Fatalf("detailSel %d", h.m.detailSel)
	}
	checkView(t, h.m, "detail bottom")
	// Toggle a deep field as a column from the detail pane.
	h.press("c")
	if !h.m.hasColumn("field_299") {
		t.Fatalf("columns %v", h.m.columns)
	}
	exactWidth(t, h.m, "with column")
	h.press("h")
	h.press("h")
	if h.m.focus != focusSidebar {
		t.Fatalf("focus %d", h.m.focus)
	}
	for i := 0; i < 320; i++ {
		h.press("j")
	}
	h.press("l") // expand
	checkView(t, h.m, "sidebar bottom expanded")
	sweep(t, h, 8)
}

// cheapLines makes quick-to-parse lines for eviction tests.
func cheapLines(from, n int) []string {
	out := make([]string, n)
	for i := range out {
		lvl := "info"
		if (from+i)%97 == 0 {
			lvl = "error"
		}
		out[i] = fmt.Sprintf("level=%s msg=\"tick %d\"", lvl, from+i)
	}
	return out
}

func TestEvictionWhileScrolled(t *testing.T) {
	h := newDirect(t, 120, 30, 100, "")
	n := 0
	feed := func(k int) {
		h.feed("", cheapLines(n, k)...)
		n += k
		h.settle()
	}
	feed(60_000)
	// Scroll to the very top and open the detail pane.
	h.press("g")
	h.press("enter")
	h.press("j")
	h.press("j")
	if h.m.follow || h.m.cursor != 2 {
		t.Fatalf("cursor %d", h.m.cursor)
	}
	feed(10_000) // the first chunk is evicted
	v := h.m.st.Snapshot()
	if v.First == 0 {
		t.Fatal("expected eviction")
	}
	checkView(t, h.m, "after eviction")
	if len(h.m.matches) == 0 || h.m.matches[0] < v.First {
		t.Fatalf("matches still reference evicted rows: first %d, matches[0] %d", v.First, h.m.matches[0])
	}
	if e := h.m.selected(); e == nil {
		t.Fatal("selection points at an evicted row")
	}
	if len(h.m.matches) != v.End-v.First {
		t.Fatalf("matches %d, live rows %d", len(h.m.matches), v.End-v.First)
	}
	if !strings.Contains(h.screen(), "oldest dropped") {
		t.Fatalf("status should mention dropped lines:\n%s", h.screen())
	}
	// Filtered and scrolled to the middle, then evict again.
	h.run(h.m.setFilterText("level:error"))
	h.settle()
	h.m.cursor, h.m.follow = len(h.m.matches)/2, false
	h.m.clampScroll()
	prev := h.m.matches[h.m.cursor]
	feed(66_000)
	v = h.m.st.Snapshot()
	checkView(t, h.m, "filtered eviction")
	for _, s := range h.m.matches {
		if s < v.First {
			t.Fatalf("evicted seq %d kept (first %d)", s, v.First)
		}
	}
	if prev >= v.First && h.m.matches[h.m.cursor] != prev {
		t.Fatalf("selection moved from %d to %d", prev, h.m.matches[h.m.cursor])
	}
	h.press("e")
	h.press("E")
	h.press("p")
	checkView(t, h.m, "patterns after eviction")
}

// TestEvictionProperty interleaves big feeds that evict with random input.
func TestEvictionProperty(t *testing.T) {
	seeds := 3
	events := 120
	if raceEnabled {
		events = 50
	}
	for seed := int64(1); seed <= int64(seeds); seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewSource(seed))
			h := newDirect(t, 100, 30, 500, "")
			m := h.m
			n := 0
			for i := 0; i < events; i++ {
				var msg tea.Msg
				switch p := r.Intn(100); {
				case p < 10:
					k := 5000 + r.Intn(30000)
					h.feed("", cheapLines(n, k)...)
					n += k
					continue
				case p < 40:
					msg = randKey(r)
				case p < 60:
					for _, mm := range randMouse(r, m.w, m.h) {
						_, c := m.Update(mm)
						h.run(c)
					}
					checkView(t, m, "mouse")
					continue
				case p < 65:
					sz := sizes[r.Intn(len(sizes))]
					msg = tea.WindowSizeMsg{Width: sz[0], Height: sz[1]}
				default:
					m.statsAt = time.Time{}
					msg = tickMsg(time.Now())
				}
				_, c := m.Update(msg)
				h.run(c)
				m.quitting = false
				checkView(t, m, fmt.Sprintf("seed %d event %d %s", seed, i, describe(msg)))
				v := m.st.Snapshot()
				if !m.filtering && len(m.matches) > 0 && m.matches[0] < v.First {
					// Allowed only until the next tick trims them.
					m.statsAt = time.Time{}
					h.send(tickMsg(time.Now()))
					if m.matches[0] < v.First {
						t.Fatalf("evicted rows still listed after a tick")
					}
				}
				if e := m.selected(); len(m.matches) > 0 && e == nil && !m.filtering {
					t.Fatalf("seed %d event %d: selected row %d is gone", seed, i, m.cursor)
				}
			}
		})
	}
}

func TestTinyTerminals(t *testing.T) {
	h := fixture(t, 120, 40)
	for _, sz := range [][2]int{{1, 1}, {2, 2}, {10, 3}, {29, 7}, {30, 8}, {31, 9}, {40, 10}, {20, 5}} {
		h.send(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		checkView(t, h.m, fmt.Sprint(sz))
		exactWidth(t, h.m, fmt.Sprint(sz))
		if sz[0] < minWidth || sz[1] < minHeight {
			if sz[1] > 1 && !strings.Contains(h.screen(), "too small") && sz[0] >= 18 {
				t.Fatalf("%v: no notice:\n%s", sz, h.screen())
			}
		}
		for _, k := range []string{"?", "ctrl+p", "enter", "p", "/", "x"} {
			h.press(k)
			checkView(t, h.m, fmt.Sprintf("%v key %s", sz, k))
			h.m.quitting = false
		}
		h.press("esc")
		h.press("esc")
		h.press("esc")
		xs := 1
		if raceEnabled {
			xs = 3
		}
		for y := 0; y < sz[1]; y++ {
			for x := y % xs; x < sz[0]; x += xs {
				h.single(x, y, y%2 == 0)
				checkView(t, h.m, fmt.Sprintf("%v click %d,%d", sz, x, y))
				h.m.menu = nil
			}
		}
	}
	// Back to a normal size: everything still works.
	h.send(tea.WindowSizeMsg{Width: 120, Height: 40})
	checkView(t, h.m, "restored")
	_ = parse.LevelInfo
}
