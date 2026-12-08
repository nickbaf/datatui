package ui

// Regression tests for confirmed UI bugs; each failed before its fix.

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nickbaf/datatui/internal/parse"
	"github.com/nickbaf/datatui/internal/source"
)

func noPanic(t *testing.T) {
	t.Helper()
	if r := recover(); r != nil {
		t.Fatalf("panic: %v", r)
	}
}

// The miner generalises templates in place; the UI must pick that up.
func TestRegressStaleTemplates(t *testing.T) {
	h := newDirect(t, 160, 40, 0, "")
	h.feedSettle("a", `{"msg":"user alice logged in from web"}`)
	h.feedSettle("a", `{"msg":"user bob logged in from web"}`, `{"msg":"user carol logged in from web"}`)
	if len(h.m.patRows) == 0 {
		t.Fatal("no pattern rows")
	}
	for _, r := range h.m.patRows {
		if strings.Contains(r.tmpl, "alice") {
			t.Fatalf("stale %q vs %q", r.tmpl, h.m.miner.Templates()[r.id])
		}
	}
}

// A histogram drag whose release was lost must not zoom on the next click.
func TestRegressStuckHistDrag(t *testing.T) {
	h := fixture(t, 140, 40)
	hz := h.mustZone(zHist, "")
	h.send(tea.MouseClickMsg{X: hz.x + 5, Y: hz.y, Button: tea.MouseLeft})
	h.send(tea.MouseMotionMsg{X: hz.x + 40, Y: hz.y, Button: tea.MouseLeft})
	h.send(tea.MouseMotionMsg{X: 80, Y: 20}) // pointer back, no button held
	rz := h.zonesOf(zTableRow)
	h.m.lastClick = time.Time{}
	h.click(rz[3].x+40, rz[3].y, false)
	h.settle()
	if strings.Contains(h.m.applied, "time>") {
		t.Fatalf("clicking a row applied a zoom: %q", h.m.applied)
	}
	// Even without the button-less motion, a new press resets the drag.
	h.send(tea.MouseClickMsg{X: hz.x + 5, Y: hz.y, Button: tea.MouseLeft})
	h.send(tea.MouseMotionMsg{X: hz.x + 40, Y: hz.y, Button: tea.MouseLeft})
	h.m.lastClick = time.Time{}
	h.click(rz[3].x+40, rz[3].y, false)
	h.settle()
	if strings.Contains(h.m.applied, "time>") {
		t.Fatalf("clicking a row after a stuck drag applied a zoom: %q", h.m.applied)
	}
}

func TestRegressStuckSplitDrag(t *testing.T) {
	h := fixture(t, 160, 40)
	sp := h.mustZone(zSidebarSplit, "")
	h.send(tea.MouseClickMsg{X: sp.x, Y: sp.y, Button: tea.MouseLeft})
	h.send(tea.MouseMotionMsg{X: sp.x + 1, Y: sp.y, Button: tea.MouseLeft})
	before := h.m.sidebarW
	h.send(tea.MouseMotionMsg{X: 60, Y: 20}) // release lost; plain hover
	if h.m.sidebarW != before {
		t.Fatalf("button-less hover resized sidebar: %d -> %d", before, h.m.sidebarW)
	}
	if h.m.hoverRow < 0 {
		t.Fatal("hover not tracked after the stuck drag ended")
	}
	h.press("enter")
	dz := h.mustZone(zDetailSplit, "")
	h.send(tea.MouseClickMsg{X: dz.x, Y: dz.y, Button: tea.MouseLeft})
	h.send(tea.MouseMotionMsg{X: dz.x - 1, Y: dz.y, Button: tea.MouseLeft})
	before = h.m.detailW
	h.send(tea.MouseMotionMsg{X: 70, Y: 20})
	if h.m.detailW != before {
		t.Fatalf("button-less hover resized detail: %d -> %d", before, h.m.detailW)
	}
}

// The first click opens the field menu under the pointer; the second click
// of a double click must still filter on the value.
func TestRegressDetailDoubleClick(t *testing.T) {
	h := fixture(t, 160, 40)
	h.press("G")
	y := h.rowY(t, "slow request")
	h.single(80, y, false)
	fields := h.m.detailFields()
	var z0 zone
	for _, z := range h.zonesOf(zDetailField) {
		if fields[z.i].Key == "msg" {
			z0 = z
		}
	}
	h.m.lastClick = time.Time{}
	h.click(z0.x, z0.y, false)
	if h.m.menu == nil {
		t.Fatal("single click did not open the field menu")
	}
	h.click(z0.x, z0.y, false)
	if h.m.applied == "" || h.m.menu != nil {
		t.Fatalf("double click did not filter: applied=%q menu=%v", h.m.applied, h.m.menu != nil)
	}
	// Near the bottom-right edge the menu shifts and an item can sit under
	// the pointer; the double click must still filter, not run that item.
	h = fixture(t, 160, 40)
	h.press("G")
	h.single(80, h.rowY(t, "slow request"), false)
	h.m.lastClick = time.Time{}
	fz := h.zonesOf(zDetailField)
	last := fz[len(fz)-1]
	x := last.x + last.w - 1
	h.click(x, last.y, false)
	h.click(x, last.y, false)
	f := h.m.detailFields()[last.i]
	h.filterIs(t, fieldTerm(f.Key, f.Value, false))
}

// Two quick clicks on different panes on the same line are not a double.
func TestRegressCrossZoneDoubleClick(t *testing.T) {
	h := fixture(t, 140, 50)
	src := h.mustZone(zSidebarSource, fixtureSources[0])
	if z := h.m.hit(80, src.y); z == nil || z.kind != zTableRow {
		t.Fatalf("no table row at y=%d: %+v", src.y, z)
	}
	h.m.lastClick = time.Time{}
	h.click(80, src.y, false)    // table row
	h.click(src.x, src.y, false) // different pane, same line
	h.settle()
	if !h.m.hiddenSrc[fixtureSources[0]] || h.m.hiddenSrc["worker"] {
		t.Fatalf("expected %s hidden (toggle), got %v", fixtureSources[0], h.m.hiddenSrc)
	}
	// A triple click is a double click and a single one.
	h.m.lastClick = time.Time{}
	a, b, c := h.m.registerClick("x", 1), h.m.registerClick("x", 1), h.m.registerClick("x", 1)
	if a || !b || c {
		t.Fatal("triple click counted as two doubles")
	}
}

func TestRegressPatSelFollowsPattern(t *testing.T) {
	h := newDirect(t, 120, 30, 0, "")
	var a, b []string
	for i := 0; i < 30; i++ {
		a = append(a, "alpha happened")
	}
	for i := 0; i < 20; i++ {
		b = append(b, "beta took place now")
	}
	h.feedSettle("", a...)
	h.feedSettle("", b...)
	h.press("p")
	h.settle()
	h.press("j")
	before := h.m.patRows[h.m.patSel].tmpl
	if before != "beta took place now" {
		t.Fatalf("setup: selected %q rows=%v", before, h.m.patRows)
	}
	var more []string
	for i := 0; i < 50; i++ {
		more = append(more, "beta took place now")
	}
	h.feedSettle("", more...)
	if after := h.m.patRows[h.m.patSel].tmpl; after != before {
		t.Fatalf("selection jumped from %q to %q", before, after)
	}
}

func TestRegressSideSelFollowsItem(t *testing.T) {
	h := fixture(t, 140, 40)
	h.m.focus = focusSidebar
	for i, it := range h.m.buildSidebar() {
		if it.kind == zSidebarLevel && it.key == "warn" {
			h.m.sideSel = i
		}
	}
	h.feedSettle("newpod", `{"level":"info","msg":"hello from new pod"}`)
	h.settle()
	got := h.m.buildSidebar()[h.m.sideSel]
	if got.kind != zSidebarLevel || got.key != "warn" {
		t.Fatalf("selection moved: was warn level row, now %+v", got)
	}
	h.press("enter")
	h.settle()
	if string(h.m.filter.text) != "level:warn" {
		t.Fatalf("enter on 'warn' gave filter %q", string(h.m.filter.text))
	}
}

func TestRegressPickerDoubleClickNamespace(t *testing.T) {
	f := defaultCluster()
	ph := newPickerHarness(t, f, &Picker{Kind: "k8s", K8s: &source.K8s{Context: "prod"}}, 90, 24)
	if ph.p().step != stepNamespace {
		t.Fatalf("step %d", ph.p().step)
	}
	var z zone
	for _, zz := range ph.zonesOf(zPickerItem) {
		if zz.i == 2 { // "payments"
			z = zz
		}
	}
	ph.clickZone(z, false) // first click of a double click: opens payments
	ph.clickZone(z, false) // second click, same row, well within 400ms
	if len(ph.started) != 0 {
		t.Fatalf("double-clicking a namespace started tailing: %v", ph.started[0].(*source.K8s).Pods)
	}
	if ph.p().step != stepPods || countChosen(ph.p()) > 1 {
		t.Fatalf("step %d chosen %v", ph.p().step, ph.p().chosen)
	}
}

func countChosen(p *Picker) int {
	n := 0
	for _, on := range p.chosen {
		if on {
			n++
		}
	}
	return n
}

func TestRegressInvalidFilterNotSilent(t *testing.T) {
	h := fixture(t, 120, 30)
	h.press("/")
	h.typeText("level:error /[a/")
	h.press("enter")
	h.settle()
	if h.m.qErr == "" {
		t.Fatal("no parse error")
	}
	if h.m.focus != focusFilter || !strings.Contains(h.screen(), "⚠") || !h.m.toastErr {
		t.Fatalf("invalid filter rejected silently: focus=%v toast=%q", h.m.focus, h.m.toast)
	}
	// Clicking away keeps the old query and still says why.
	h.m.toast = ""
	h.single(70, 20, false)
	if h.m.applied != "" || !h.m.toastErr || !strings.Contains(h.m.toast, "not applied") {
		t.Fatalf("click away: applied %q toast %q", h.m.applied, h.m.toast)
	}
	if !strings.Contains(strings.Split(h.screen(), "\n")[h.m.layout().filterY], "⚠") {
		t.Fatal("unfocused filter bar does not flag the rejected text")
	}
}

func TestRegressLongFilterScrolls(t *testing.T) {
	for _, w := range []int{60, 80} {
		h := newDirect(t, w, 30, 1000, "")
		h.feedSettle("a", jsonLine(1, "info", "hello", ""))
		h.press("/")
		long := strings.Repeat("abcdefgh ", 12)
		h.typeText(long + "XYZ")
		if string(h.m.filter.text) != long+"XYZ" {
			t.Fatalf("filter text = %q", string(h.m.filter.text))
		}
		row := strings.Split(h.screen(), "\n")[h.m.layout().filterY]
		if !strings.Contains(row, "XYZ") {
			t.Fatalf("w=%d typed tail not visible; filter row = %q", w, row)
		}
		checkView(t, h.m, "long filter")
		// Clicking on the visible 'Y' puts the cursor on it.
		z := h.mustZone(zFilterInput, "")
		x := strings.Index(row, "XYZ") + 1 // ASCII row after the 1-cell ⌕
		x = ansi.StringWidth(row[:x])
		h.send(tea.MouseClickMsg{X: x, Y: z.y, Button: tea.MouseLeft})
		h.send(tea.MouseReleaseMsg{X: x, Y: z.y, Button: tea.MouseLeft})
		if want := len([]rune(long)) + 1; h.m.filter.pos != want {
			t.Fatalf("w=%d click on 'Y' set pos=%d, want %d", w, h.m.filter.pos, want)
		}
		// Home scrolls back to the start.
		h.press("home")
		row = strings.Split(h.screen(), "\n")[h.m.layout().filterY]
		if !strings.HasPrefix(strings.TrimLeft(row, " ⌕"), "abcdefgh") {
			t.Fatalf("home: filter row = %q", row)
		}
	}
}

// Wide characters take two cells: the popup and clicks must use cells.
func TestRegressFilterWideRunes(t *testing.T) {
	h := newDirect(t, 120, 30, 0, "")
	h.feedSettle("app", `{"city":"東京","level":"info","msg":"hello"}`)
	h.press("/")
	h.typeText("city=東京東京東京 le")
	h.m.View()
	if len(h.m.suggest) == 0 {
		t.Fatalf("no suggestions")
	}
	z := h.mustZone(zFilterInput, "")
	want := z.x + 18 // "city=" + 6 wide runes + space
	if got := h.m.renderSuggest(h.m.layout()).GetX(); got != want {
		t.Errorf("popup x=%d, word starts at cell %d", got, want)
	}
	h.send(tea.MouseClickMsg{X: want, Y: z.y, Button: tea.MouseLeft})
	h.send(tea.MouseReleaseMsg{X: want, Y: z.y, Button: tea.MouseLeft})
	if h.m.filter.pos != 12 {
		t.Errorf("click on 'l' set pos=%d, want 12", h.m.filter.pos)
	}
}

func TestRegressTopBarZonesNarrow(t *testing.T) {
	h := newDirect(t, 44, 30, 1000, "")
	h.m.title = "k8s prod/payments"
	h.feedSettle("", jsonLine(1, "info", "hello", ""))
	top := []rune(ansi.Strip(strings.Split(h.m.View().Content, "\n")[0]))
	for _, kind := range []zoneKind{zHelp, zLive, zModeTab} {
		for _, z := range h.zonesOf(kind) {
			if z.x+z.w > len(top) || strings.TrimSpace(string(top[z.x:z.x+z.w])) == "" {
				t.Fatalf("zone %d at x=%d w=%d covers nothing drawn: %q", kind, z.x, z.w, string(top))
			}
		}
	}
	z := h.mustZone(zHelp, "")
	if covered := string(top[z.x : z.x+z.w]); !strings.Contains(covered, "?") {
		t.Fatalf("top=%q help zone covers %q", string(top), covered)
	}
	tab := h.zonesOf(zModeTab)[1]
	h.clickZone(tab, false)
	if h.m.help || h.m.mode != modePatterns {
		t.Fatalf("clicking the Patterns tab: help=%v mode=%v", h.m.help, h.m.mode)
	}
	// Narrower still: the right side is left out, with no zones.
	h.m.mode = modeLogs
	h.send(tea.WindowSizeMsg{Width: 32, Height: 30})
	top = []rune(ansi.Strip(strings.Split(h.m.View().Content, "\n")[0]))
	for _, z := range h.zonesOf(zHelp) {
		if !strings.Contains(string(top[z.x:z.x+z.w]), "?") {
			t.Fatalf("w=32: help zone over %q", string(top))
		}
	}
}

func TestRegressKeycapNoPanic(t *testing.T) {
	defer noPanic(t)
	if got := fitPlain("a1️⃣bcd", 3); ansi.StringWidth(got) != 3 {
		t.Fatalf("fitPlain width %d", ansi.StringWidth(got))
	}
	if got := padStyled("a1️⃣bcd", 3, nil); ansi.StringWidth(got) != 3 {
		t.Fatalf("padStyled width %d", ansi.StringWidth(got))
	}
	if got := short("1️⃣2️⃣3️⃣4️⃣5️⃣", 5); ansi.StringWidth(got) > 5 {
		t.Fatalf("short width %d: %q", ansi.StringWidth(got), got)
	}
	h := newDirect(t, 120, 30, 0, "")
	h.feed("a", "keycap #️⃣ end", `{"level":"info","msg":"build 1`+"️⃣"+` done"}`)
	h.settle()
	checkView(t, h.m, "keycap")
}

func TestRegressZoomWholeRangeKeepsLast(t *testing.T) {
	h := newDirect(t, 120, 30, 0, "")
	var lines []string
	for i := 0; i < 11; i++ {
		ms := i * 6000
		if i == 10 {
			ms = 59999
		}
		lines = append(lines, fmt.Sprintf(`{"ts":"2026-01-02T10:00:%02d.%03dZ","level":"info","msg":"line %d"}`, ms/1000, ms%1000, i))
	}
	h.feedSettle("t", lines...)
	if len(h.m.matches) != 11 {
		t.Fatalf("pre %d", len(h.m.matches))
	}
	z := h.mustZone(zHist, "")
	h.drag(z.x, z.y, z.x+z.w-1, z.y)
	h.settle()
	if len(h.m.matches) != 11 {
		t.Fatalf("whole-range zoom %q kept %d of 11", h.m.applied, len(h.m.matches))
	}
	// Only the last bar, with nanosecond timestamps.
	h = newDirect(t, 120, 30, 0, "")
	h.feedSettle("t",
		`{"ts":"2026-01-02T10:00:00.000000000Z","msg":"a"}`,
		`{"ts":"2026-01-02T10:00:00.000300100Z","msg":"b"}`,
		`{"ts":"2026-01-02T10:00:00.000300150Z","msg":"c"}`)
	z = h.mustZone(zHist, "")
	h.drag(z.x+z.w-2, z.y, z.x+z.w-1, z.y)
	h.settle()
	if len(h.m.matches) < 2 {
		t.Fatalf("last-bar zoom %q kept %d", h.m.applied, len(h.m.matches))
	}
}

func histSum(hs histogram) int {
	n := 0
	for _, c := range hs.total {
		n += c
	}
	return n
}

func TestRegressHistZeroAndFarTimes(t *testing.T) {
	for _, odd := range []string{"0001-01-01T00:00:00Z", "9999-12-31T23:59:59Z"} {
		for _, first := range []bool{false, true} {
			h := newDirect(t, 120, 30, 0, "")
			var lines []string
			for i := 0; i < 20; i++ {
				lines = append(lines, fmt.Sprintf(`{"ts":"2026-01-02T10:00:%02dZ","msg":"real %d"}`, i*3, i))
			}
			oddLine := fmt.Sprintf(`{"ts":%q,"msg":"odd"}`, odd)
			if first {
				lines = append([]string{oddLine}, lines...)
			} else {
				lines = append(lines, oddLine)
			}
			h.feedSettle("", lines...)
			hist := h.m.stats.hist
			if s := h.screen(); strings.Contains(s, "waiting for logs") {
				t.Fatalf("%s first=%v: 'waiting for logs' with 21 lines loaded (from=%v)", odd, first, hist.from)
			}
			if got := hist.from.Add(hist.step * time.Duration(len(hist.total))); got.Before(hist.to) {
				t.Fatalf("%s: bars end at %v before the axis end %v (step %v)", odd, got, hist.to, hist.step)
			}
			if hist.from.Year() != 2026 {
				t.Fatalf("%s: axis starts at %v", odd, hist.from)
			}
			if odd[0] == '9' && histSum(hist) != 21 {
				t.Fatalf("far future: histogram counts %d of 21", histSum(hist))
			}
		}
	}
}

func TestRegressHistTinySpan(t *testing.T) {
	h := newDirect(t, 120, 30, 0, "")
	h.feedSettle("x",
		`{"ts":"2026-01-02T10:00:00.000000000Z","msg":"a"}`,
		`{"ts":"2026-01-02T10:00:00.000000100Z","msg":"b"}`,
		`{"ts":"2026-01-02T10:00:00.000000150Z","msg":"c"}`)
	v := h.m.st.Snapshot()
	seqs := []int{v.First, v.First + 1, v.First + 2}
	msg := runStats(0, v, seqs, 118, time.Time{}, time.Time{})().(statsMsg)
	if sum := histSum(msg.hist); sum != 3 {
		t.Fatalf("histogram total = %d, want 3 (step %v)", sum, msg.hist.step)
	}
	// An explicit range narrower than the data (as when estimated from a
	// sample) still counts every line.
	from := v.At(v.First).Time
	msg = runStats(0, v, seqs, 118, from, from.Add(50))().(statsMsg)
	if sum := histSum(msg.hist); sum != 3 {
		t.Fatalf("narrow range: histogram total = %d, want 3", sum)
	}
}

func TestRegressBidiControlsDropped(t *testing.T) {
	if got := sanitize("x\u202eevil\u202c"); got != "xevil" {
		t.Errorf("sanitize kept bidi controls: %q", got)
	}
	for _, r := range "\u061c\u200e\u200f\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069" {
		if !isControl(r) {
			t.Errorf("%U not treated as control", r)
		}
	}
	h := newDirect(t, 100, 20, 0, "")
	h.feedSettle("a", "user=\u202enimda\u202c login ok")
	if strings.ContainsAny(h.m.View().Content, "\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069\u200e\u200f\u061c") {
		t.Errorf("bidi control characters reached rendered view")
	}
}

func TestRegressScrollbarRowWidth(t *testing.T) {
	h := newDirect(t, 100, 20, 0, "")
	var ls []string
	for i := 0; i < 40; i++ {
		ls = append(ls, "thumbs \U0001F3FD up "+strings.Repeat("x", 200))
	}
	h.feedSettle("", ls...)
	for i, l := range strings.Split(h.m.View().Content, "\n") {
		if w := ansi.StringWidth(l); w != 100 {
			t.Errorf("line %d width %d, want 100", i, w)
		}
	}
}

func TestRegressHighlightCaseFoldOffsets(t *testing.T) {
	out := highlight("ȺȺK ok", sText, nil, []string{"k"}, nil)
	if !utf8.ValidString(out) {
		t.Fatalf("highlight produced invalid UTF-8: %q", out)
	}
	if got := ansi.Strip(out); got != "ȺȺK ok" {
		t.Fatalf("text changed: %q", got)
	}
	// The match is on the real "k" of "ok".
	if !strings.Contains(out, sMatch.Render("k")) {
		t.Fatalf("match not highlighted: %q", out)
	}
	h := newDirect(t, 120, 30, 0, "k")
	h.feedSettle("a", "ȺȺK ok")
	for i, l := range strings.Split(h.m.View().Content, "\n") {
		if !utf8.ValidString(l) {
			t.Fatalf("line %d invalid UTF-8: %q", i, l)
		}
	}
}

func TestRegressTickMatchBounded(t *testing.T) {
	old := tickMatchBudget
	tickMatchBudget = time.Millisecond
	t.Cleanup(func() { tickMatchBudget = old })
	h := newDirect(t, 160, 50, 0, `"connection reset" level>=info`)
	h.settle()
	words := strings.Repeat("alpha beta gamma delta epsilon ", 15)
	es := make([]*parse.Entry, 50_000)
	want := 0
	for i := range es {
		msg := "request done"
		if i%10 == 0 {
			msg, want = "connection reset by peer", want+1
		}
		l := fmt.Sprintf(`{"ts":"2026-01-02T10:00:00Z","level":"info","msg":"%s %d %s","svc":"api"}`, msg, i, words)
		es[i] = parse.Parse(l, "s", feedBase)
	}
	h.m.st.Append(es)
	t0 := time.Now()
	h.m.onTick()
	took := time.Since(t0)
	if end := h.m.st.Snapshot().End; h.m.scanned >= end {
		t.Fatalf("one tick matched all %d new lines (%v): not bounded by time", end, took)
	}
	for i := 0; i < 10_000 && h.m.scanned < h.m.st.Snapshot().End; i++ {
		h.m.onTick()
	}
	if len(h.m.matches) != want {
		t.Fatalf("caught up with %d matches, want %d", len(h.m.matches), want)
	}
}

func TestRegressStatsNotRecomputedWhileIdle(t *testing.T) {
	var lines []string
	for i := 0; i < 50; i++ {
		lines = append(lines, fmt.Sprintf(`{"level":"info","msg":"hello %d","user":"u%d"}`, i, i%5))
	}
	h := newHarness(t, 120, 40, lines, "")
	runs := 0
	for i := 0; i < 5; i++ {
		before := h.m.statsAt
		h.m.statsAt = time.Now().Add(-time.Second) // as if 1s of idle passed
		_, c := h.m.Update(tickMsg(time.Now()))
		h.run(c)
		if h.m.statsAt.After(before) && h.m.statsAt.After(time.Now().Add(-500*time.Millisecond)) {
			runs++
		}
	}
	if runs > 0 {
		t.Fatalf("stats recomputed %d/5 idle ticks with no new data and no filter change", runs)
	}
	// New data, a resize or a new filter still refresh them.
	h.feedSettle("", `{"level":"warn","msg":"new"}`)
	if h.m.stats.levels[parse.LevelWarn] != 1 {
		t.Fatalf("stats not refreshed after new data: %v", h.m.stats.levels)
	}
	h.send(tea.WindowSizeMsg{Width: 100, Height: 40})
	h.settle()
	if len(h.m.stats.hist.total) != h.m.histWidth() {
		t.Fatalf("stats not refreshed after resize: %d bars", len(h.m.stats.hist.total))
	}
}
