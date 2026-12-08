package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nickbaf/datatui/internal/ingest"
	"github.com/nickbaf/datatui/internal/parse"
	"github.com/nickbaf/datatui/internal/patterns"
	"github.com/nickbaf/datatui/internal/store"
)

// TestMain makes tick commands resolve at once: the harness drives ticks
// itself and discards the ones commands produce.
func TestMain(m *testing.M) {
	tickInterval = time.Microsecond
	logoSettle = 0
	clipScreen = false
	// The UI only saves to Options.ConfigPath, but make sure nothing can
	// reach the user's real config from these tests.
	dir, err := os.MkdirTemp("", "datatui-ui-*")
	if err != nil {
		panic(err)
	}
	os.Setenv("DATATUI_CONFIG", dir+"/config.json")
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// newDirect builds a model with no sources; data is fed straight into the
// store with feed, which keeps tests deterministic.
func newDirect(t *testing.T, w, h, maxRows int, filter string) *harness {
	t.Helper()
	st := store.New(maxRows)
	miner := patterns.NewMiner(0.5)
	pipe := ingest.New(st, miner)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	m := New(ctx, st, miner, pipe, Options{Filter: filter})
	m.exportDir = t.TempDir()
	hs := &harness{t: t, m: m}
	hs.run(m.Init())
	hs.send(tea.WindowSizeMsg{Width: w, Height: h})
	return hs
}

var feedBase = time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)

// feed parses lines and appends them to the store synchronously.
func (h *harness) feed(src string, lines ...string) {
	n := h.m.st.Snapshot().End
	es := make([]*parse.Entry, len(lines))
	for i, l := range lines {
		e := parse.Parse(l, src, feedBase.Add(time.Duration(n+i)*time.Second))
		e.Pattern = int32(h.m.miner.Add(e.Msg, e.Time, uint8(e.Level)))
		es[i] = e
	}
	h.m.st.Append(es)
}

// feedSettle feeds and lets the model catch up.
func (h *harness) feedSettle(src string, lines ...string) {
	h.feed(src, lines...)
	h.settle()
}

// keyMsg builds a key press from a name like "ctrl+s", "shift+tab", "pgdown", "x".
func keyMsg(name string) tea.KeyPressMsg {
	var mod tea.KeyMod
	rest := name
	for {
		switch {
		case strings.HasPrefix(rest, "ctrl+") && len(rest) > 5:
			mod |= tea.ModCtrl
			rest = rest[5:]
			continue
		case strings.HasPrefix(rest, "alt+") && len(rest) > 4:
			mod |= tea.ModAlt
			rest = rest[4:]
			continue
		case strings.HasPrefix(rest, "shift+") && len(rest) > 6:
			mod |= tea.ModShift
			rest = rest[6:]
			continue
		}
		break
	}
	special := map[string]rune{
		"enter": tea.KeyEnter, "esc": tea.KeyEscape, "tab": tea.KeyTab, "up": tea.KeyUp,
		"down": tea.KeyDown, "left": tea.KeyLeft, "right": tea.KeyRight, "pgup": tea.KeyPgUp,
		"pgdown": tea.KeyPgDown, "home": tea.KeyHome, "end": tea.KeyEnd,
		"backspace": tea.KeyBackspace, "delete": tea.KeyDelete, "space": tea.KeySpace,
	}
	if c, ok := special[rest]; ok {
		k := tea.KeyPressMsg{Code: c, Mod: mod}
		if c == tea.KeySpace && mod == 0 {
			k.Text = " "
		}
		return k
	}
	r, _ := utf8.DecodeRuneInString(rest)
	k := tea.KeyPressMsg{Code: r, Mod: mod}
	if mod&^tea.ModShift == 0 {
		k.Text = rest
	}
	return k
}

func (h *harness) press(name string) { h.send(keyMsg(name)) }

func (h *harness) wheel(x, y int, down bool) {
	b := tea.MouseWheelUp
	if down {
		b = tea.MouseWheelDown
	}
	h.send(tea.MouseWheelMsg{X: x, Y: y, Button: b})
}

func (h *harness) drag(x0, y0, x1, y1 int) {
	h.send(tea.MouseClickMsg{X: x0, Y: y0, Button: tea.MouseLeft})
	h.send(tea.MouseMotionMsg{X: x1, Y: y1, Button: tea.MouseLeft})
	h.send(tea.MouseReleaseMsg{X: x1, Y: y1, Button: tea.MouseLeft})
}

// zoneOf returns the first rendered zone of a kind (and key, if non-empty).
func (h *harness) zoneOf(kind zoneKind, key string) (zone, bool) {
	h.m.View()
	for _, z := range h.m.zones {
		if z.kind == kind && (key == "" || z.key == key) {
			return z, true
		}
	}
	return zone{}, false
}

func (h *harness) zonesOf(kind zoneKind) []zone {
	h.m.View()
	var out []zone
	for _, z := range h.m.zones {
		if z.kind == kind {
			out = append(out, z)
		}
	}
	return out
}

func (h *harness) clickZone(z zone, right bool) {
	h.click(z.x, z.y, right)
}

// mustZone fails the test when the zone is missing.
func (h *harness) mustZone(kind zoneKind, key string) zone {
	h.t.Helper()
	z, ok := h.zoneOf(kind, key)
	if !ok {
		h.t.Fatalf("zone %d %q not rendered\n%s", kind, key, h.screen())
	}
	return z
}

// sgrRe matches the only escape sequences the UI is allowed to emit.
var sgrRe = regexp.MustCompile(`\x1b\[[0-9;:]*m`)

// checkView asserts the view fits the terminal and carries no raw control
// characters or foreign escape sequences.
func checkView(t *testing.T, m *Model, ctx string) {
	t.Helper()
	v := m.View()
	if !v.AltScreen {
		t.Fatalf("%s: alt screen not set", ctx)
	}
	if m.quitting {
		return
	}
	if m.w <= 0 || m.h <= 0 {
		return
	}
	lines := strings.Split(v.Content, "\n")
	if len(lines) != m.h {
		t.Fatalf("%s: view has %d lines, want %d (w=%d)", ctx, len(lines), m.h, m.w)
	}
	// Without overlays every line must fill the width exactly, so columns and
	// borders line up (the compositor trims trailing blanks, the picker pads
	// with empty lines; both are fine for the terminal).
	overlay := m.menu != nil || m.palette != nil || m.help || m.prompt != nil || (m.focus == focusFilter && len(m.suggest) > 0)
	exact := !overlay && m.mode != modePicker && m.mode != modeLauncher
	for i, l := range lines {
		if w := ansi.StringWidth(l); w > m.w || (w != m.w && exact) {
			t.Fatalf("%s: line %d width %d > %d: %q", ctx, i, w, m.w, ansi.Strip(l))
		}
		rest := sgrRe.ReplaceAllString(l, "")
		for _, r := range rest {
			if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
				t.Fatalf("%s: line %d has raw control %U: %q", ctx, i, r, rest)
			}
		}
	}
	checkBounds(t, m, ctx)
}

func checkBounds(t *testing.T, m *Model, ctx string) {
	t.Helper()
	n := len(m.matches)
	if m.cursor < 0 || (n > 0 && m.cursor >= n) || (n == 0 && m.cursor != 0) {
		t.Fatalf("%s: cursor %d out of range (n=%d)", ctx, m.cursor, n)
	}
	rows := m.tableRows()
	if rows < 1 {
		rows = 1
	}
	maxTop := n - rows
	if maxTop < 0 {
		maxTop = 0
	}
	if m.top < 0 || m.top > maxTop {
		t.Fatalf("%s: top %d out of range [0,%d] (n=%d rows=%d)", ctx, m.top, maxTop, n, rows)
	}
	if m.mode != modePicker {
		l := m.layout()
		if (m.focus == focusSidebar && l.sideW == 0) || (m.focus == focusDetail && l.detailW == 0) {
			t.Fatalf("%s: focus %d is on a pane that is not drawn (%+v)", ctx, m.focus, l)
		}
	}
	if len(m.patRows) > 0 && (m.patSel < 0 || m.patSel >= len(m.patRows)) {
		t.Fatalf("%s: patSel %d out of range %d", ctx, m.patSel, len(m.patRows))
	}
}

func jsonLine(i int, lvl, msg string, extra string) string {
	mb, _ := json.Marshal(msg)
	return fmt.Sprintf(`{"ts":"2026-01-02T10:%02d:%02dZ","level":"%s","msg":%s%s}`, (i/60)%60, i%60, lvl, mb, extra)
}
