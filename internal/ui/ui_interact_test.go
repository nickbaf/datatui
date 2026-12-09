package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/nickbaf/datatui/internal/config"
	"github.com/nickbaf/datatui/internal/parse"
	"github.com/nickbaf/datatui/internal/source"
)

var fixtureSources = []string{"api-7d9f8c6b5-x2x9z", "worker"}

// fixture is a model holding sampleLines from two sources.
func fixture(t *testing.T, w, h int) *harness {
	t.Helper()
	hs := newDirect(t, w, h, 0, "")
	for i, l := range sampleLines() {
		hs.feed(fixtureSources[i%2], l)
	}
	hs.settle()
	hs.settle()
	if len(hs.m.matches) != 302 {
		t.Fatalf("fixture matches = %d", len(hs.m.matches))
	}
	return hs
}

// single clicks without being taken for the second half of a double click.
func (h *harness) single(x, y int, right bool) {
	h.m.lastClick = time.Time{}
	h.click(x, y, right)
	h.m.lastClick = time.Time{}
}

func (h *harness) singleZone(z zone, right bool) { h.single(z.x, z.y, right) }

// collect runs msg through Update and executes the resulting commands,
// returning the clipboard text if one of them sets it.
func (h *harness) collect(msg tea.Msg) (clip string, ok bool) {
	if _, isMouse := msg.(tea.MouseMsg); isMouse {
		h.m.View()
	}
	_, c := h.m.Update(msg)
	var walk func(c tea.Cmd)
	walk = func(c tea.Cmd) {
		if c == nil {
			return
		}
		res := c()
		switch mm := res.(type) {
		case tea.BatchMsg:
			for _, c := range mm {
				walk(c)
			}
		case nil, tickMsg:
		default:
			if fmt.Sprintf("%T", res) == "tea.setClipboardMsg" {
				clip, ok = fmt.Sprint(res), true
				return
			}
			h.send(res)
		}
	}
	walk(c)
	return clip, ok
}

func (h *harness) filterIs(t *testing.T, want string) {
	t.Helper()
	h.settle()
	if got := h.m.filter.String(); got != want {
		t.Fatalf("filter = %q, want %q", got, want)
	}
	if h.m.applied != want {
		t.Fatalf("applied = %q, want %q", h.m.applied, want)
	}
}

// countWhere counts fixture lines matching fn.
func (h *harness) countWhere(fn func(e *parse.Entry) bool) int {
	v := h.m.st.Snapshot()
	n := 0
	for s := v.First; s < v.End; s++ {
		if fn(v.At(s)) {
			n++
		}
	}
	return n
}

func TestStatusBarHints(t *testing.T) {
	h := fixture(t, 160, 40)
	hints := h.zonesOf(zStatusHint)
	var ids []string
	for _, z := range hints {
		ids = append(ids, z.key)
		if z.y != 39 {
			t.Fatalf("hint %q on row %d", z.key, z.y)
		}
	}
	if strings.Join(ids, ",") != "filter,patterns,follow,nexterr,help" {
		t.Fatalf("hints %v", ids)
	}
	click := func(id string) { h.singleZone(h.mustZone(zStatusHint, id), false) }

	click("filter")
	if h.m.focus != focusFilter {
		t.Fatalf("filter hint: focus %d", h.m.focus)
	}
	h.press("esc")
	click("patterns")
	if h.m.mode != modePatterns {
		t.Fatal("patterns hint did not switch mode")
	}
	click("patterns")
	if h.m.mode != modeLogs {
		t.Fatal("patterns hint did not switch back")
	}
	click("follow")
	if h.m.follow {
		t.Fatal("follow hint did not pause")
	}
	h.press("g")
	click("nexterr")
	if e := h.m.selected(); e == nil || e.Level < parse.LevelWarn || h.m.cursor == 0 {
		t.Fatalf("nexterr: cursor %d entry %+v", h.m.cursor, e)
	}
	click("help")
	if !h.m.help || !strings.Contains(h.screen(), "datatui — help") {
		t.Fatal("help hint")
	}
	h.press("x") // any key closes
	if h.m.help {
		t.Fatal("help did not close")
	}
}

func TestPaletteActions(t *testing.T) {
	type check func(t *testing.T, h *harness, clip string, copied bool)
	cases := map[string]struct {
		setup func(h *harness)
		check check
	}{
		"filter": {check: func(t *testing.T, h *harness, _ string, _ bool) {
			if h.m.focus != focusFilter {
				t.Fatal("not focused")
			}
		}},
		"follow": {check: func(t *testing.T, h *harness, _ string, _ bool) {
			if h.m.follow {
				t.Fatal("still following")
			}
		}},
		"patterns": {check: func(t *testing.T, h *harness, _ string, _ bool) {
			if h.m.mode != modePatterns || h.m.focus != focusTable {
				t.Fatalf("mode %d focus %d", h.m.mode, h.m.focus)
			}
		}},
		"detail": {check: func(t *testing.T, h *harness, _ string, _ bool) {
			if !h.m.showDetail || !strings.Contains(h.screen(), "DETAIL") {
				t.Fatal("detail not shown")
			}
		}},
		"sidebar": {setup: func(h *harness) { h.press("h") }, check: func(t *testing.T, h *harness, _ string, _ bool) {
			if h.m.showSidebar || strings.Contains(h.screen(), "LEVELS") {
				t.Fatal("sidebar still shown")
			}
			if h.m.focus != focusTable {
				t.Fatalf("focus left on hidden sidebar: %d", h.m.focus)
			}
		}},
		"hist": {check: func(t *testing.T, h *harness, _ string, _ bool) {
			if h.m.showHist || h.m.layout().histH != 0 {
				t.Fatal("histogram still shown")
			}
		}},
		"nexterr": {setup: func(h *harness) { h.press("g") }, check: func(t *testing.T, h *harness, _ string, _ bool) {
			if e := h.m.selected(); e == nil || e.Level < parse.LevelWarn || h.m.cursor == 0 {
				t.Fatalf("cursor %d", h.m.cursor)
			}
		}},
		"preverr": {check: func(t *testing.T, h *harness, _ string, _ bool) {
			e := h.m.selected()
			if e == nil || e.Level < parse.LevelWarn || h.m.cursor >= 301 || h.m.follow {
				t.Fatalf("cursor %d", h.m.cursor)
			}
		}},
		"errors": {check: func(t *testing.T, h *harness, _ string, _ bool) {
			h.filterIs(t, "level>=warn")
			want := h.countWhere(func(e *parse.Entry) bool { return e.Level >= parse.LevelWarn })
			if len(h.m.matches) != want || want != 62 {
				t.Fatalf("matches %d want %d", len(h.m.matches), want)
			}
		}},
		"zoomreset": {setup: func(h *harness) {
			h.run(h.m.setFilterText("level:error time>=2026-01-02T10:00:00 time<=2026-01-02T10:01:00"))
			h.settle()
		}, check: func(t *testing.T, h *harness, _ string, _ bool) {
			h.filterIs(t, "level:error")
		}},
		"clear": {setup: func(h *harness) {
			h.run(h.m.setFilterText("level:error"))
			h.m.hiddenSrc["worker"] = true
			h.settle()
		}, check: func(t *testing.T, h *harness, _ string, _ bool) {
			h.filterIs(t, "")
			if len(h.m.matches) != 302 || len(h.m.hiddenSrc) != 0 {
				t.Fatalf("matches %d hidden %v", len(h.m.matches), h.m.hiddenSrc)
			}
		}},
		"export": {check: func(t *testing.T, h *harness, _ string, _ bool) {
			files, _ := filepath.Glob(filepath.Join(h.m.exportDir, "datatui-*.log"))
			if len(files) != 1 {
				t.Fatalf("export files %v", files)
			}
		}},
		"copy": {check: func(t *testing.T, h *harness, clip string, copied bool) {
			if !copied || clip != h.m.selected().Raw {
				t.Fatalf("clipboard %q ok=%v", clip, copied)
			}
		}},
		"scrollright": {setup: func(h *harness) { h.feedSettle("", longLine(0)); h.press("G") }, check: func(t *testing.T, h *harness, _ string, _ bool) {
			if h.m.hoff != h.m.hscrollStep() {
				t.Fatalf("offset %d, want %d", h.m.hoff, h.m.hscrollStep())
			}
		}},
		"scrollleft": {setup: func(h *harness) {
			h.feedSettle("", longLine(0))
			h.press("G")
			h.press(">")
			h.press(">")
		}, check: func(t *testing.T, h *harness, _ string, _ bool) {
			if h.m.hoff != h.m.hscrollStep() {
				t.Fatalf("offset %d, want %d", h.m.hoff, h.m.hscrollStep())
			}
		}},
		"scrollstart": {setup: func(h *harness) {
			h.feedSettle("", longLine(0))
			h.press("G")
			h.press(">")
			if h.m.hoff == 0 {
				h.t.Fatal("setup did not scroll")
			}
		}, check: func(t *testing.T, h *harness, _ string, _ bool) {
			if h.m.hoff != 0 || h.m.hscroll != 0 {
				t.Fatalf("offset %d", h.m.hoff)
			}
		}},
		"cols": {setup: func(h *harness) { h.m.columns, h.m.colsTouched = []string{"path"}, true }, check: func(t *testing.T, h *harness, _ string, _ bool) {
			if len(h.m.columns) == 0 || h.m.hasColumn("path") && len(h.m.columns) == 1 {
				t.Fatalf("columns %v", h.m.columns)
			}
		}},
		"nocols": {check: func(t *testing.T, h *harness, _ string, _ bool) {
			if len(h.m.columns) != 0 || !h.m.colsTouched {
				t.Fatalf("columns %v", h.m.columns)
			}
		}},
		"roles": {setup: func(h *harness) {
			parse.SetRoleKeys([]string{"service"}, nil, nil)
			h.t.Cleanup(func() { parse.SetRoleKeys(nil, nil, nil) })
		}, check: func(t *testing.T, h *harness, _ string, _ bool) {
			if l, tm, ms := parse.RoleKeys(); len(l)+len(tm)+len(ms) != 0 {
				t.Fatalf("roles not reset: %q %q %q", l, tm, ms)
			}
			if h.m.reparsing || !strings.Contains(h.m.toast, "automatic") {
				t.Fatalf("reparsing %v toast %q", h.m.reparsing, h.m.toast)
			}
		}},
		"favorite": {setup: func(h *harness) {
			h.m.opts.ConfigPath = filepath.Join(h.t.TempDir(), "config.json")
			h.m.started = []source.Source{source.File{Path: "/var/log/app.log"}}
		}, check: func(t *testing.T, h *harness, _ string, _ bool) {
			if h.m.prompt == nil || h.m.prompt.in.String() != "app.log" {
				t.Fatalf("prompt %+v", h.m.prompt)
			}
		}},
		"favorites": {setup: func(h *harness) {
			h.m.favs = []config.Favorite{{Name: "api", Kind: config.KindFiles, Paths: []string{"/a.log"}}}
		}, check: func(t *testing.T, h *harness, _ string, _ bool) {
			if h.m.menu == nil || len(h.m.menu.items) != 1 || !strings.Contains(h.m.menu.items[0].label, "@api") {
				t.Fatalf("menu %+v", h.m.menu)
			}
		}},
		"help": {check: func(t *testing.T, h *harness, _ string, _ bool) {
			if !h.m.help {
				t.Fatal("no help")
			}
		}},
		"quit": {check: func(t *testing.T, h *harness, _ string, _ bool) {
			if !h.m.quitting {
				t.Fatal("not quitting")
			}
		}},
	}
	h0 := fixture(t, 140, 40)
	for i, a := range h0.m.actions() {
		c, ok := cases[a.id]
		if !ok {
			t.Fatalf("action %q has no test", a.id)
		}
		for _, how := range []string{"key", "click"} {
			t.Run(a.id+"/"+how, func(t *testing.T) {
				h := fixture(t, 140, 40)
				if c.setup != nil {
					c.setup(h)
				}
				h.press("ctrl+p")
				if h.m.palette == nil {
					t.Fatal("palette closed")
				}
				var clip string
				var copied bool
				if how == "key" {
					for k := 0; k < i; k++ {
						h.press("down")
					}
					if h.m.palette.sel != i {
						t.Fatalf("sel %d want %d", h.m.palette.sel, i)
					}
					clip, copied = h.collect(keyMsg("enter"))
				} else {
					var target *zone
					for _, z := range h.zonesOf(zPaletteItem) {
						if z.i == i {
							z := z
							target = &z
						}
					}
					if target == nil {
						// Scrolled out of the 14-row window: move there first.
						for k := 0; k < i; k++ {
							h.press("down")
						}
						for _, z := range h.zonesOf(zPaletteItem) {
							if z.i == i {
								z := z
								target = &z
							}
						}
					}
					if target == nil {
						t.Fatalf("palette item %d not on screen", i)
					}
					h.m.View()
					clip, copied = h.collect(tea.MouseClickMsg{X: target.x + 2, Y: target.y, Button: tea.MouseLeft})
				}
				if h.m.palette != nil {
					t.Fatal("palette still open")
				}
				h.settle()
				c.check(t, h, clip, copied)
				checkView(t, h.m, a.id)
			})
		}
	}
}

func TestPaletteFuzzyAndKeys(t *testing.T) {
	h := fixture(t, 140, 40)
	h.press(":")
	h.typeText("exprt")
	acts := h.m.paletteMatches()
	if len(acts) != 1 || acts[0].id != "export" {
		t.Fatalf("fuzzy matches %v", acts)
	}
	h.typeText("zzz")
	if len(h.m.paletteMatches()) != 0 {
		t.Fatal("expected no matches")
	}
	h.press("enter") // nothing selected: just closes
	if h.m.palette != nil {
		t.Fatal("enter with no match should close")
	}
	h.press("ctrl+p")
	h.press("up")
	if h.m.palette.sel != 0 {
		t.Fatalf("sel %d", h.m.palette.sel)
	}
	for i := 0; i < 40; i++ {
		h.press("down")
	}
	if h.m.palette.sel != len(h.m.actions())-1 {
		t.Fatalf("sel %d", h.m.palette.sel)
	}
	if !strings.Contains(h.screen(), "Quit") {
		t.Fatalf("selected item scrolled out of view:\n%s", h.screen())
	}
	h.single(0, 39, false) // outside closes
	if h.m.palette != nil {
		t.Fatal("click outside should close palette")
	}
}

// openRowMenu right-clicks the row showing text, in the given column.
func (h *harness) rowY(t *testing.T, text string) int {
	t.Helper()
	_, y, ok := h.find(text)
	if !ok {
		t.Fatalf("%q not on screen:\n%s", text, h.screen())
	}
	return y
}

func menuLabels(m *Model) []string {
	var out []string
	if m.menu == nil {
		return nil
	}
	for _, it := range m.menu.items {
		out = append(out, it.label)
	}
	return out
}

func TestCellMenu(t *testing.T) {
	newH := func(t *testing.T) (*harness, int, *parse.Entry) {
		h := fixture(t, 140, 40)
		h.press("G")
		y := h.rowY(t, "slow request")
		msgX := h.m.layout().tableX + 1
		for _, c := range h.m.tableCols(h.m.layout().tableW) {
			if c.key == "msg" {
				msgX += c.x + 2
			}
		}
		h.single(msgX, y, true)
		if h.m.menu == nil {
			t.Fatalf("menu did not open")
		}
		return h, msgX, h.m.selected()
	}
	h, _, e := newH(t)
	want := []string{
		"Only  msg = " + short(e.Msg, 30), "Hide  msg = " + short(e.Msg, 30), "Copy value",
		"Only this message pattern", "Hide this message pattern", "Copy whole line",
	}
	if got := menuLabels(h.m); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("labels %q", got)
	}
	if h.m.showDetail {
		t.Fatal("right click should not open detail")
	}
	checkView(t, h.m, "cell menu")

	for i := range want {
		t.Run(want[i], func(t *testing.T) {
			h, _, e := newH(t)
			var clip string
			var copied bool
			if i%2 == 0 {
				clip, copied = h.collect(keyMsg(fmt.Sprint(i + 1)))
			} else {
				var z zone
				for _, mz := range h.zonesOf(zMenuItem) {
					if mz.i == i {
						z = mz
					}
				}
				clip, copied = h.collect(tea.MouseClickMsg{X: z.x + 3, Y: z.y, Button: tea.MouseLeft})
			}
			if h.m.menu != nil {
				t.Fatal("menu still open")
			}
			h.settle()
			switch i {
			case 0:
				h.filterIs(t, fieldTerm("msg", e.Msg, false))
				for _, s := range h.m.matches {
					if h.m.st.Snapshot().At(s).Msg != e.Msg {
						t.Fatal("non-matching line shown")
					}
				}
			case 1:
				h.filterIs(t, fieldTerm("msg", e.Msg, true))
				if len(h.m.matches) != 302-h.countWhere(func(x *parse.Entry) bool { return x.Msg == e.Msg }) {
					t.Fatalf("hide matches %d", len(h.m.matches))
				}
			case 2:
				if !copied || clip != e.Msg {
					t.Fatalf("copy value %q", clip)
				}
			case 3:
				if !h.m.onlyPat[e.Pattern] || len(h.m.matches) != h.countWhere(func(x *parse.Entry) bool { return x.Pattern == e.Pattern }) {
					t.Fatalf("only pattern: %d matches", len(h.m.matches))
				}
				if !strings.Contains(h.screen(), "pattern: slow request took <*>") {
					t.Fatalf("pattern chip missing:\n%s", h.screen())
				}
			case 4:
				if !h.m.hiddenPat[e.Pattern] || len(h.m.matches) != 302-h.countWhere(func(x *parse.Entry) bool { return x.Pattern == e.Pattern }) {
					t.Fatalf("hide pattern: %d matches", len(h.m.matches))
				}
				if !strings.Contains(h.screen(), "1 pattern hidden") {
					t.Fatalf("hidden chip missing")
				}
			case 5:
				if !copied || clip != e.Raw {
					t.Fatalf("copy line %q", clip)
				}
			}
		})
	}
}

func TestCellMenuOnColumn(t *testing.T) {
	h := fixture(t, 160, 40)
	h.m.columns, h.m.colsTouched = []string{"service"}, true
	h.press("G")
	y := h.rowY(t, "slow request")
	l := h.m.layout()
	x := -1
	for _, c := range h.m.tableCols(l.tableW) {
		if c.key == "service" {
			x = l.tableX + 1 + c.x + 1
		}
	}
	h.single(x, y, true)
	e := h.m.selected()
	svc, _ := e.Get("service")
	got := menuLabels(h.m)
	want := []string{"Only  service = " + svc, "Hide  service = " + svc, "Remove column", "Only lines that have service", "Use as level", "Use as time", "Use as message", "Copy value", "Only this message pattern", "Hide this message pattern", "Copy whole line"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("labels %q", got)
	}
	h.press("3")
	if h.m.hasColumn("service") {
		t.Fatal("remove column")
	}
	h.single(x, y, true) // now the msg column is under the mouse
	h.press("esc")
	if h.m.menu != nil {
		t.Fatal("esc should close")
	}
	h.m.columns = []string{"service"}
	h.single(x, y, true)
	h.press("4")
	h.filterIs(t, "has:service")
}

func TestSidebar(t *testing.T) {
	h := fixture(t, 140, 50)
	s := h.screen()
	for _, want := range []string{"SOURCES", "api·x2x9z", "worker", "LEVELS", "FIELDS", "service"} {
		if !strings.Contains(s, want) {
			t.Fatalf("sidebar missing %q:\n%s", want, s)
		}
	}
	// Expand a field, values appear; click one → filter.
	f := h.mustZone(zSidebarField, "service")
	h.singleZone(f, false)
	if !h.m.expanded["service"] {
		t.Fatal("field did not expand")
	}
	vals := h.zonesOf(zSidebarValue)
	if len(vals) != 3 {
		t.Fatalf("values %d", len(vals))
	}
	h.singleZone(vals[0], false)
	h.filterIs(t, "service="+vals[0].val)
	if len(h.m.matches) == 0 || len(h.m.matches) == 302 {
		t.Fatalf("value filter matches %d", len(h.m.matches))
	}
	// Collapse.
	h.singleZone(h.mustZone(zSidebarField, "service"), false)
	if h.m.expanded["service"] || len(h.zonesOf(zSidebarValue)) != 0 {
		t.Fatal("did not collapse")
	}
	// Column square toggles the column, both ways.
	h.m.columns, h.m.colsTouched = nil, true
	sq := h.mustZone(zSidebarColumn, "path")
	h.singleZone(sq, false)
	if !h.m.hasColumn("path") {
		t.Fatal("square did not add column")
	}
	if _, ok := h.zoneOf(zTableHeader, "path"); !ok {
		t.Fatal("PATH header not rendered")
	}
	h.singleZone(h.mustZone(zSidebarColumn, "path"), false)
	if h.m.hasColumn("path") {
		t.Fatal("square did not remove column")
	}
	// Level click filters on it.
	h.press("C")
	h.singleZone(h.mustZone(zSidebarLevel, "error"), false)
	h.filterIs(t, "level:error")
	if len(h.m.matches) != 31 {
		t.Fatalf("level matches %d", len(h.m.matches))
	}
	h.press("C")
	h.settle()
	// Source click hides it; double click solos.
	h.singleZone(h.mustZone(zSidebarSource, "worker"), false)
	h.settle()
	if !h.m.hiddenSrc["worker"] || len(h.m.matches) != 151 {
		t.Fatalf("hide source: %v %d", h.m.hiddenSrc, len(h.m.matches))
	}
	if !strings.Contains(h.screen(), "1 source hidden") {
		t.Fatal("source chip missing")
	}
	z := h.mustZone(zSidebarSource, "worker")
	h.m.lastClick = time.Time{}
	h.click(z.x, z.y, false) // shows again
	h.click(z.x, z.y, false) // double click → solo
	h.settle()
	if h.m.hiddenSrc["worker"] || !h.m.hiddenSrc[fixtureSources[0]] {
		t.Fatalf("solo: %v", h.m.hiddenSrc)
	}
	// Keyboard: focus sidebar and walk it.
	h.press("C")
	h.settle()
	h.press("h")
	if h.m.focus != focusSidebar {
		t.Fatal("h should focus sidebar")
	}
	for i := 0; i < 200; i++ {
		h.press("j")
	}
	items := h.m.sidebarItems()
	if h.m.sideSel != len(items)-1 {
		t.Fatalf("sideSel %d of %d", h.m.sideSel, len(items))
	}
	checkView(t, h.m, "sidebar bottom")
	h.press("[")
	if h.m.showSidebar || h.m.focus != focusTable {
		t.Fatalf("hiding the sidebar must move focus: %d", h.m.focus)
	}
}

func TestSidebarMenus(t *testing.T) {
	h := fixture(t, 140, 50)
	h.singleZone(h.mustZone(zSidebarSource, "worker"), true)
	if got := menuLabels(h.m); strings.Join(got, "|") != "Show / hide|Solo (hide all others)|Show all sources" {
		t.Fatalf("source menu %q", got)
	}
	h.press("2")
	h.settle()
	if !h.m.hiddenSrc[fixtureSources[0]] || h.m.hiddenSrc["worker"] {
		t.Fatalf("solo %v", h.m.hiddenSrc)
	}
	h.singleZone(h.mustZone(zSidebarSource, "worker"), true)
	h.press("1")
	h.settle()
	if !h.m.hiddenSrc["worker"] {
		t.Fatalf("toggle %v", h.m.hiddenSrc)
	}
	h.singleZone(h.mustZone(zSidebarSource, "worker"), true)
	h.press("3")
	h.settle()
	if countTrueS(h.m.hiddenSrc) != 0 || len(h.m.matches) != 302 {
		t.Fatalf("show all %v", h.m.hiddenSrc)
	}

	h.singleZone(h.mustZone(zSidebarLevel, "warn"), true)
	if got := menuLabels(h.m); strings.Join(got, "|") != "Only  level = warn|Hide  level = warn|Copy value" {
		t.Fatalf("level menu %q", got)
	}
	h.press("2")
	h.filterIs(t, "-level:warn")
	h.press("C")

	h.singleZone(h.mustZone(zSidebarField, "path"), true)
	lbls := menuLabels(h.m)
	if len(lbls) != 6 || lbls[1] != "Only lines that have path" || lbls[2] != "Only lines without path" || lbls[3] != "Use as level" {
		t.Fatalf("field menu %q", lbls)
	}
	h.press("3")
	h.filterIs(t, "-has:path")
	if _, ok := h.zoneOf(zSidebarField, "path"); ok {
		t.Fatal("path should be gone from the fields of lines without it")
	}
	h.run(h.m.setFilterText("level:warn -has:path"))
	h.settle()
	h.run(h.m.setFilterText("level:warn"))
	h.settle()
	h.singleZone(h.mustZone(zSidebarField, "path"), true)
	h.press("2")
	h.filterIs(t, "level:warn has:path")
	h.singleZone(h.mustZone(zSidebarField, "path"), true)
	h.press("3") // replaces the opposite polarity
	h.filterIs(t, "level:warn -has:path")
	h.press("C")
	h.settle()
	h.singleZone(h.mustZone(zSidebarField, "path"), true)
	wasCol := h.m.hasColumn("path")
	h.press("1")
	if h.m.hasColumn("path") == wasCol {
		t.Fatal("column toggle from field menu")
	}

	h.press("C")
	h.m.expanded["service"] = true
	v := h.zonesOf(zSidebarValue)[1]
	h.singleZone(v, true)
	clip, ok := h.collect(keyMsg(fmt.Sprint(len(h.m.menu.items))))
	if !ok || clip != v.val {
		t.Fatalf("copy value %q", clip)
	}
	h.singleZone(v, true)
	h.press("1")
	h.filterIs(t, "service="+v.val)
}

func TestPatternMenuAndView(t *testing.T) {
	h := fixture(t, 140, 40)
	h.press("p")
	if !strings.Contains(h.screen(), "PATTERNS") {
		t.Fatal("patterns view")
	}
	rows := h.zonesOf(zPatRow)
	if len(rows) < 3 {
		t.Fatalf("pattern rows %d", len(rows))
	}
	p1 := h.m.patRows[1]
	h.singleZone(rows[1], true)
	if got := menuLabels(h.m); strings.Join(got, "|") != "Show only these lines|Hide as noise|Copy template" {
		t.Fatalf("pattern menu %q", got)
	}
	clip, ok := h.collect(keyMsg("3"))
	if !ok || clip != p1.tmpl {
		t.Fatalf("copy template %q", clip)
	}
	h.singleZone(rows[1], true)
	h.press("2")
	h.settle()
	if !h.m.hiddenPat[p1.id] {
		t.Fatal("hide")
	}
	// Hidden patterns stay listed so they can be restored.
	var idx int
	for i, r := range h.m.patRows {
		if r.id == p1.id {
			idx = i
		}
	}
	h.singleZone(h.zonesOf(zPatRow)[idx], true)
	if menuLabels(h.m)[1] != "Show again" {
		t.Fatalf("labels %q", menuLabels(h.m))
	}
	h.press("2")
	h.settle()
	if h.m.hiddenPat[p1.id] {
		t.Fatal("show again")
	}
	// ⊘ button toggles too.
	h.singleZone(h.zonesOf(zPatHide)[0], false)
	h.settle()
	if !h.m.hiddenPat[h.m.patRows[len(h.m.patRows)-1].id] && countTrue(h.m.hiddenPat) != 1 {
		t.Fatal("hide button")
	}
	// Show only via menu goes back to logs.
	h.singleZone(h.zonesOf(zPatRow)[0], true)
	id := h.m.patRows[0].id
	h.press("1")
	h.settle()
	if h.m.mode != modeLogs || !h.m.onlyPat[id] {
		t.Fatalf("only: mode %d", h.m.mode)
	}
	// Esc drops the only-pattern filter.
	h.press("esc")
	h.settle()
	if len(h.m.onlyPat) != 0 {
		t.Fatal("esc should clear only-pattern")
	}
	// Mode tabs.
	h.singleZone(h.zonesOf(zModeTab)[1], false)
	if h.m.mode != modePatterns {
		t.Fatal("tab click")
	}
	h.singleZone(h.zonesOf(zModeTab)[0], false)
	if h.m.mode != modeLogs {
		t.Fatal("tab click back")
	}
}

func TestChips(t *testing.T) {
	h := fixture(t, 160, 40)
	h.press("/")
	h.typeText("level:error -service=svc1 timeout")
	h.press("enter")
	h.filterIs(t, "level:error -service=svc1 timeout")
	chips := h.zonesOf(zChip)
	if len(chips) != 3 {
		t.Fatalf("chips %d:\n%s", len(chips), h.screen())
	}
	// Clicking a chip flips include/exclude.
	h.singleZone(chips[0], false)
	h.filterIs(t, "-level:error -service=svc1 timeout")
	h.singleZone(h.zonesOf(zChip)[1], false)
	h.filterIs(t, "-level:error service=svc1 timeout")
	// × removes.
	h.singleZone(h.zonesOf(zChipRemove)[2], false)
	h.filterIs(t, "-level:error service=svc1")
	want := h.countWhere(func(e *parse.Entry) bool {
		s, _ := e.Get("service")
		return e.Level != parse.LevelError && s == "svc1"
	})
	if len(h.m.matches) != want {
		t.Fatalf("matches %d want %d", len(h.m.matches), want)
	}
	// Clear all clears terms and pattern/source filters.
	h.m.hiddenPat[h.m.patRows[0].id] = true
	h.m.hiddenSrc["worker"] = true
	h.run(h.m.startFilter())
	h.singleZone(h.mustZone(zClearAll, ""), false)
	h.filterIs(t, "")
	if len(h.m.matches) != 302 || countTrue(h.m.hiddenPat) != 0 {
		t.Fatalf("clear all: %d", len(h.m.matches))
	}

	// Pattern/source chips' × removes them.
	h.m.hiddenSrc["worker"] = true
	h.m.hiddenPat[h.m.patRows[0].id] = true
	h.m.onlyPat[h.m.patRows[1].id] = true
	h.run(h.m.startFilter())
	for _, key := range []string{"src-hidden", "pat-hidden", "pat-only"} {
		h.singleZone(h.mustZone(zChipRemove, key), false)
		h.settle()
	}
	if len(h.m.hiddenSrc)+len(h.m.hiddenPat)+len(h.m.onlyPat) != 0 || len(h.m.matches) != 302 {
		t.Fatalf("chip removal left %v %v %v", h.m.hiddenSrc, h.m.hiddenPat, h.m.onlyPat)
	}
	// Clicking the bar (not a chip) edits the filter; clicking away applies it.
	h.singleZone(h.mustZone(zFilterInput, ""), false)
	if h.m.focus != focusFilter {
		t.Fatal("filter bar click")
	}
	h.typeText("level:warn")
	h.single(70, 20, false)
	h.filterIs(t, "level:warn")
	if h.m.focus != focusTable || len(h.m.matches) != 31 {
		t.Fatalf("click away: focus %d matches %d", h.m.focus, len(h.m.matches))
	}
}

func TestHeaderMenu(t *testing.T) {
	h := fixture(t, 160, 40)
	h.m.columns, h.m.colsTouched = []string{"service", "path"}, true
	h.m.showSidebar = false
	hdr := h.mustZone(zTableHeader, "service")
	h.singleZone(hdr, false)
	if got := menuLabels(h.m); strings.Join(got, "|") != "Remove column|Show values in sidebar" || h.m.menu.title != "service" {
		t.Fatalf("header menu %q", got)
	}
	h.press("2")
	if !h.m.showSidebar || !h.m.expanded["service"] {
		t.Fatal("show values in sidebar")
	}
	h.singleZone(h.mustZone(zTableHeader, "service"), false)
	h.press("1")
	if h.m.hasColumn("service") {
		t.Fatal("remove column")
	}
	// Right click removes directly.
	h.singleZone(h.mustZone(zTableHeader, "path"), true)
	if h.m.hasColumn("path") || h.m.menu != nil {
		t.Fatal("right click on header")
	}
	if _, ok := h.zoneOf(zTableHeader, ""); ok {
		t.Fatal("no extra columns should leave no header zones")
	}
}

func TestDetailPane(t *testing.T) {
	h := fixture(t, 160, 40)
	h.press("G")
	y := h.rowY(t, "slow request")
	h.single(80, y, false)
	if !h.m.showDetail {
		t.Fatal("click did not open detail")
	}
	s := h.screen()
	for _, want := range []string{"DETAIL", "RAW JSON", "\"path\": \"/api/v1/cart\""} {
		if !strings.Contains(s, want) {
			t.Fatalf("detail missing %q:\n%s", want, s)
		}
	}
	fields := h.m.detailFields()
	fz := h.zonesOf(zDetailField)
	if len(fz) < len(fields) {
		t.Fatalf("detail field zones %d < %d", len(fz), len(fields))
	}
	// Single click: field menu.
	var pathZ zone
	for _, z := range fz {
		if fields[z.i].Key == "path" {
			pathZ = z
		}
	}
	h.singleZone(pathZ, false)
	if h.m.focus != focusDetail || h.m.menu == nil || h.m.menu.title != "path" {
		t.Fatalf("field menu: focus %d menu %v", h.m.focus, menuLabels(h.m))
	}
	h.press("esc")
	// Double click: filter on it directly.
	h.m.lastClick = time.Time{}
	h.click(pathZ.x, pathZ.y, false)
	h.press("esc")
	h.click(pathZ.x, pathZ.y, false)
	h.filterIs(t, fieldTerm("path", "/api/v1/cart", false))
	// Keyboard in the detail pane.
	h.press("C")
	h.settle()
	h.m.cursor, h.m.follow = 5, false
	h.m.focus = focusDetail
	h.m.detailSel = 0
	e := h.m.selected()
	h.press("j")
	clip, ok := h.collect(keyMsg("y"))
	f := h.m.detailFields()[1]
	if !ok || clip != f.Value {
		t.Fatalf("y copied %q want %q", clip, f.Value)
	}
	clip, ok = h.collect(keyMsg("Y"))
	if !ok || clip != e.Raw {
		t.Fatalf("Y copied %q", clip)
	}
	h.press("J")
	if h.m.cursor != 6 || h.m.detailSel != 0 {
		t.Fatalf("J: cursor %d detailSel %d", h.m.cursor, h.m.detailSel)
	}
	h.press("K")
	first := h.m.detailFields()[0]
	h.press("-")
	h.filterIs(t, fieldTerm(first.Key, first.Value, true))
	// Close button.
	h.singleZone(h.mustZone(zDetailClose, ""), false)
	if h.m.showDetail || h.m.focus != focusTable {
		t.Fatal("close button")
	}
}

func TestResizeDrag(t *testing.T) {
	h := fixture(t, 160, 40)
	sp := h.mustZone(zSidebarSplit, "")
	h.drag(sp.x, sp.y, 45, sp.y)
	if h.m.sidebarW != 46 || h.m.layout().sideW != 46 {
		t.Fatalf("sidebar width %d", h.m.sidebarW)
	}
	checkView(t, h.m, "sidebar dragged")
	h.drag(45, sp.y, 2, sp.y)
	if h.m.sidebarW != 16 {
		t.Fatalf("sidebar min width %d", h.m.sidebarW)
	}
	h.drag(15, sp.y, 150, sp.y)
	if h.m.sidebarW != 80 {
		t.Fatalf("sidebar max width %d", h.m.sidebarW)
	}
	h.drag(79, sp.y, 30, sp.y)

	h.press("enter")
	dz := h.mustZone(zDetailSplit, "")
	h.drag(dz.x, dz.y, 100, dz.y)
	if h.m.detailW != 60 || h.m.layout().detailX != 100 {
		t.Fatalf("detail width %d x %d", h.m.detailW, h.m.layout().detailX)
	}
	checkView(t, h.m, "detail dragged")
	h.drag(100, dz.y, 159, dz.y)
	if h.m.detailW != 24 {
		t.Fatalf("detail min width %d", h.m.detailW)
	}
	h.drag(136, dz.y, 0, dz.y)
	if h.m.detailW != 106 {
		t.Fatalf("detail max width %d", h.m.detailW)
	}
	checkView(t, h.m, "detail max")
	// Shrinking the terminal keeps panes inside it.
	h.send(tea.WindowSizeMsg{Width: 90, Height: 30})
	l := h.m.layout()
	if l.sideW > 45 || l.tableW < 20 {
		t.Fatalf("after shrink %+v", l)
	}
	checkView(t, h.m, "shrunk")
}

func TestHistogram(t *testing.T) {
	h := fixture(t, 120, 30)
	l := h.m.layout()
	hist := h.m.stats.hist
	if hist.step <= 0 {
		t.Fatal("no histogram")
	}
	// Click jumps to that time.
	bx := 30
	h.single(l.histX+bx, l.histY, false)
	target := hist.from.Add(time.Duration(bx) * hist.step)
	e := h.m.selected()
	if h.m.follow || e == nil {
		t.Fatal("click should pause and select")
	}
	if d := e.Time.Sub(target); d < -2*hist.step || d > 2*hist.step {
		t.Fatalf("jumped to %v, want near %v", e.Time, target)
	}
	if h.m.drag.kind != dragNone {
		t.Fatal("drag state left behind")
	}
	// Drag zooms.
	h.send(tea.MouseClickMsg{X: l.histX + 10, Y: l.histY + 1, Button: tea.MouseLeft})
	h.send(tea.MouseMotionMsg{X: l.histX + 50, Y: l.histY, Button: tea.MouseLeft})
	if !strings.Contains(h.screen(), "release to zoom") {
		t.Fatalf("drag hint missing:\n%s", h.screen())
	}
	h.send(tea.MouseReleaseMsg{X: l.histX + 50, Y: l.histY, Button: tea.MouseLeft})
	h.settle()
	n := len(h.m.matches)
	if n == 0 || n >= 302 {
		t.Fatalf("zoom matches %d", n)
	}
	from, to := h.m.timeBounds()
	if from.IsZero() || to.IsZero() || !to.After(from) {
		t.Fatalf("bounds %v %v", from, to)
	}
	for _, s := range h.m.matches {
		if e := h.m.st.Snapshot().At(s); e.Time.Before(from) || e.Time.After(to) {
			t.Fatalf("entry %v outside zoom", e.Time)
		}
	}
	// Dragging past the edges clamps.
	h.drag(l.histX+5, l.histY, 500, l.histY)
	h.settle()
	// The reset link and z both clear it.
	h.singleZone(h.mustZone(zHistReset, ""), false)
	h.filterIs(t, "")
	if len(h.m.matches) != 302 {
		t.Fatalf("reset matches %d", len(h.m.matches))
	}
	h.drag(l.histX+10, l.histY, l.histX+40, l.histY)
	h.settle()
	h.press("z")
	h.filterIs(t, "")
	h.press("z") // nothing to reset: no-op
	h.filterIs(t, "")
	// Hidden histogram: no zone.
	h.press("H")
	if _, ok := h.zoneOf(zHist, ""); ok {
		t.Fatal("hist zone while hidden")
	}
}

func TestLiveBadge(t *testing.T) {
	h := fixture(t, 120, 30)
	if !strings.Contains(h.screen(), "LIVE") {
		t.Fatalf("no LIVE:\n%s", h.screen())
	}
	h.singleZone(h.mustZone(zLive, ""), false)
	if h.m.follow || !strings.Contains(h.screen(), "PAUSED") {
		t.Fatal("badge click should pause")
	}
	h.press("g")
	h.singleZone(h.mustZone(zLive, ""), false)
	if !h.m.follow || h.m.cursor != 301 {
		t.Fatalf("badge click should follow: cursor %d", h.m.cursor)
	}
	// New data while following moves the cursor; while paused it stays.
	h.feedSettle("worker", jsonLine(999, "info", "new line", ""))
	if h.m.cursor != 302 {
		t.Fatalf("follow cursor %d", h.m.cursor)
	}
	h.press("k")
	if h.m.follow {
		t.Fatal("moving up should pause")
	}
	c := h.m.cursor
	h.feedSettle("worker", jsonLine(1000, "info", "another", ""))
	if h.m.cursor != c {
		t.Fatalf("paused cursor moved %d → %d", c, h.m.cursor)
	}
	h.press("f")
	if !h.m.follow || h.m.cursor != 303 {
		t.Fatal("f should follow")
	}
	// Help button.
	h.singleZone(h.mustZone(zHelp, ""), false)
	if !h.m.help {
		t.Fatal("? button")
	}
	h.single(1, 1, false)
	if h.m.help {
		t.Fatal("click closes help")
	}
}

func TestErrorJumping(t *testing.T) {
	h := fixture(t, 120, 30)
	var errs []int
	v := h.m.st.Snapshot()
	for i, s := range h.m.matches {
		if v.At(s).Level >= parse.LevelWarn {
			errs = append(errs, i)
		}
	}
	h.press("g")
	for k := 0; k < 5; k++ {
		h.press("e")
		if h.m.cursor != errs[k] {
			t.Fatalf("e #%d: cursor %d want %d", k, h.m.cursor, errs[k])
		}
		r := h.m.cursor - h.m.top
		if r < 0 || r >= h.m.tableRows() {
			t.Fatal("jumped row not visible")
		}
	}
	h.press("E")
	if h.m.cursor != errs[3] {
		t.Fatalf("E: cursor %d want %d", h.m.cursor, errs[3])
	}
	h.press("G")
	h.press("e")
	if !strings.Contains(h.screen(), "no more warnings/errors") || h.m.cursor != 301 {
		t.Fatalf("e at end: cursor %d", h.m.cursor)
	}
	h.press("E")
	if h.m.cursor != errs[len(errs)-2] {
		t.Fatalf("E from end: %d want %d", h.m.cursor, errs[len(errs)-2])
	}
}

func TestExport(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	h := fixture(t, 120, 30)
	h.m.exportDir = "" // current directory, as in real use
	h.press("/")
	h.typeText("level:error")
	h.press("enter")
	h.settle()
	var want []string
	v := h.m.st.Snapshot()
	for _, s := range h.m.matches {
		want = append(want, v.At(s).Raw)
	}
	h.press("ctrl+s")
	if !strings.Contains(h.screen(), "saved 31 lines to datatui-") {
		t.Fatalf("toast:\n%s", h.screen())
	}
	files, _ := filepath.Glob(filepath.Join(dir, "datatui-*.log"))
	if len(files) != 1 {
		t.Fatalf("files %v", files)
	}
	b, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != strings.Join(want, "\n")+"\n" {
		t.Fatalf("export content:\n%s", b)
	}
	// Errors are reported, not fatal.
	h.m.exportDir = filepath.Join(dir, "missing", "dir")
	h.press("ctrl+s")
	if !h.m.toastErr {
		t.Fatal("export error not shown")
	}
}

func TestCopyCommands(t *testing.T) {
	h := fixture(t, 120, 30)
	h.press("g")
	clip, ok := h.collect(keyMsg("y"))
	if !ok || clip != h.m.selected().Raw {
		t.Fatalf("y: %q", clip)
	}
	if !strings.Contains(h.screen(), "copied line") {
		t.Fatal("copy toast")
	}
	// Nothing selected: nothing copied.
	h.press("/")
	h.typeText("nomatchwhatsoever")
	h.press("enter")
	h.settle()
	if _, ok := h.collect(keyMsg("y")); ok {
		t.Fatal("copied with no selection")
	}
}

func TestKeyboardTableNavigation(t *testing.T) {
	h := fixture(t, 120, 30)
	rows := h.m.tableRows()
	h.press("g")
	if h.m.cursor != 0 || h.m.top != 0 || h.m.follow {
		t.Fatal("g")
	}
	h.press("pgdown")
	if h.m.cursor != rows {
		t.Fatalf("pgdown %d", h.m.cursor)
	}
	h.press("pgup")
	h.press("pgup")
	if h.m.cursor != 0 {
		t.Fatalf("pgup %d", h.m.cursor)
	}
	for i := 0; i < 400; i++ {
		h.press("j")
	}
	if h.m.cursor != 301 {
		t.Fatalf("j past end %d", h.m.cursor)
	}
	h.press("k")
	h.wheel(60, 15, true)
	h.wheel(60, 15, false)
	checkBounds(t, h.m, "wheel")
	// Tab cycles sidebar → table → detail.
	h.press("enter")
	h.m.focus = focusTable
	h.press("tab")
	if h.m.focus != focusDetail {
		t.Fatalf("tab → %d", h.m.focus)
	}
	h.press("tab")
	if h.m.focus != focusSidebar {
		t.Fatalf("tab → %d", h.m.focus)
	}
	h.press("shift+tab")
	if h.m.focus != focusDetail {
		t.Fatalf("shift+tab → %d", h.m.focus)
	}
	// Narrow: sidebar is not drawn, so tab skips it.
	h.send(tea.WindowSizeMsg{Width: 66, Height: 30})
	h.m.focus = focusTable
	h.press("tab")
	h.press("tab")
	if h.m.focus == focusSidebar {
		t.Fatal("tab focused the hidden sidebar")
	}
	h.press("q")
	if !h.m.quitting {
		t.Fatal("q")
	}
}

func TestFilterEditing(t *testing.T) {
	h := fixture(t, 120, 30)
	h.press("/")
	h.typeText("level:eror")
	h.press("left")
	h.press("left")
	h.press("backspace")
	h.typeText("rr")
	if h.m.filter.String() != "level:error" {
		t.Fatalf("edit %q", h.m.filter.String())
	}
	h.press("ctrl+w")
	if h.m.filter.String() != "or" {
		t.Fatalf("ctrl+w %q", h.m.filter.String())
	}
	h.press("ctrl+u")
	h.press("ctrl+k")
	if h.m.filter.String() != "" {
		t.Fatalf("clear %q", h.m.filter.String())
	}
	// Bad syntax shows the error and keeps the old filter.
	h.typeText("level:error")
	h.press("enter")
	h.filterIs(t, "level:error")
	h.press("/")
	h.typeText(` /bad(regex/`)
	h.press("enter")
	h.settle()
	if h.m.qErr == "" || h.m.applied != "level:error" || len(h.m.matches) != 31 {
		t.Fatalf("bad query: err %q applied %q", h.m.qErr, h.m.applied)
	}
	// The bar keeps focus so the error stays visible.
	if h.m.focus != focusFilter || !strings.Contains(h.screen(), "⚠") {
		t.Fatal("error not shown in filter bar")
	}
	// Live filtering while typing (debounced by ticks).
	h.press("ctrl+u")
	h.press("ctrl+k")
	h.typeText("level:warn")
	for i := 0; i < 8; i++ {
		h.send(tickMsg(time.Now()))
	}
	h.settle()
	if h.m.applied != "level:warn" || h.m.focus != focusFilter {
		t.Fatalf("live filter: applied %q", h.m.applied)
	}
	h.press("esc")
	if h.m.focus != focusTable {
		t.Fatal("esc leaves filter")
	}
}
