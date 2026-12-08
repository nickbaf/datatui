package ui

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nickbaf/datatui/internal/ingest"
	"github.com/nickbaf/datatui/internal/patterns"
	"github.com/nickbaf/datatui/internal/source"
	"github.com/nickbaf/datatui/internal/store"
)

// harness drives the model without a terminal.
type harness struct {
	t *testing.T
	m *Model
}

type memSource struct{ lines []string }

func (s memSource) Name() string { return "mem" }
func (s memSource) Run(ctx context.Context, sink source.Sink) error {
	base := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
	for i, l := range s.lines {
		sink.Line(source.Line{Text: l, Source: "", At: base.Add(time.Duration(i) * time.Second)})
	}
	return nil
}

func newHarness(t *testing.T, w, h int, lines []string, filter string) *harness {
	st := store.New(0)
	miner := patterns.NewMiner(0.5)
	pipe := ingest.New(st, miner)
	m := New(context.Background(), st, miner, pipe, Options{Filter: filter, Sources: []source.Source{memSource{lines}}})
	hs := &harness{t: t, m: m}
	hs.run(m.Init())
	hs.send(tea.WindowSizeMsg{Width: w, Height: h})
	// Wait for ingest.
	deadline := time.Now().Add(3 * time.Second)
	for st.Stats().Total < len(lines) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	hs.settle()
	return hs
}

// run executes a command synchronously, feeding results back (except ticks).
func (h *harness) run(c tea.Cmd) {
	if c == nil {
		return
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- c() }()
	var msg tea.Msg
	select {
	case msg = <-done:
	case <-time.After(1500 * time.Millisecond):
		return // ticks and other slow commands are driven manually
	}
	switch mm := msg.(type) {
	case nil, tickMsg:
	case tea.BatchMsg:
		for _, c := range mm {
			h.run(c)
		}
	default:
		h.send(msg)
	}
}

func (h *harness) send(msg tea.Msg) {
	if _, ok := msg.(tea.MouseMsg); ok {
		h.m.View() // clickable zones are recorded while rendering
	}
	_, c := h.m.Update(msg)
	h.run(c)
}

// settle runs a few ticks so filters and stats finish.
func (h *harness) settle() {
	for i := 0; i < 4; i++ {
		h.m.statsAt = time.Time{}
		h.send(tickMsg(time.Now()))
	}
}

func (h *harness) key(k string) {
	var msg tea.KeyPressMsg
	switch k {
	case "enter":
		msg = tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		msg = tea.KeyPressMsg{Code: tea.KeyEscape}
	case "tab":
		msg = tea.KeyPressMsg{Code: tea.KeyTab}
	case "down":
		msg = tea.KeyPressMsg{Code: tea.KeyDown}
	case "up":
		msg = tea.KeyPressMsg{Code: tea.KeyUp}
	case "space":
		msg = tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	default:
		r := []rune(k)
		msg = tea.KeyPressMsg{Code: r[0], Text: k}
	}
	h.send(msg)
}

func (h *harness) typeText(s string) {
	for _, r := range s {
		if r == ' ' {
			h.key("space")
			continue
		}
		h.key(string(r))
	}
}

func (h *harness) click(x, y int, right bool) {
	b := tea.MouseLeft
	if right {
		b = tea.MouseRight
	}
	h.send(tea.MouseClickMsg{X: x, Y: y, Button: b})
	h.send(tea.MouseReleaseMsg{X: x, Y: y, Button: b})
}

func (h *harness) screen() string {
	v := h.m.View()
	return ansi.Strip(v.Content)
}

func (h *harness) dump(name string) {
	if os.Getenv("DUMP") != "" {
		fmt.Printf("===== %s =====\n%s\n", name, h.screen())
	}
}

// find returns the position of text on screen.
func (h *harness) find(text string) (int, int, bool) {
	for y, line := range strings.Split(h.screen(), "\n") {
		if i := strings.Index(line, text); i >= 0 {
			return ansi.StringWidth(line[:i]), y, true
		}
	}
	return 0, 0, false
}

func sampleLines() []string {
	var out []string
	for i := 0; i < 300; i++ {
		lvl := "info"
		msg := "request completed"
		extra := fmt.Sprintf(`,"path":"/api/v1/users","status":200,"user_id":%d`, i%7)
		switch {
		case i%10 == 3:
			lvl, msg = "error", fmt.Sprintf("connection to db-%d failed: timeout after %dms", i%3, 1000+i)
			extra = ""
		case i%10 == 5:
			lvl, msg = "warn", fmt.Sprintf("slow request took %dms", 800+i)
			extra = `,"path":"/api/v1/cart"`
		}
		out = append(out, fmt.Sprintf(`{"ts":"2026-01-02T10:%02d:%02dZ","level":"%s","msg":"%s","service":"svc%d"%s}`, i/60, i%60, lvl, msg, i%3, extra))
	}
	out = append(out, "plain text line with ERROR inside", "level=warn msg=\"logfmt line\" user_id=99")
	return out
}

func TestScreens(t *testing.T) {
	h := newHarness(t, 140, 40, sampleLines(), "")
	h.dump("initial")
	s := h.screen()
	for _, want := range []string{"datatui", "END", "LEVELS", "FIELDS", "MESSAGE", "request completed"} {
		if !strings.Contains(s, want) {
			t.Errorf("initial screen missing %q", want)
		}
	}
	if got := len(h.m.matches); got != 302 {
		t.Fatalf("matches = %d, want 302", got)
	}

	// Filter by typing.
	h.key("/")
	h.typeText("level:error")
	h.key("enter")
	h.settle()
	h.dump("level:error")
	if got := len(h.m.matches); got != 31 {
		t.Fatalf("level:error matches = %d, want 31", got)
	}
	if !strings.Contains(h.screen(), "level:error ×") {
		t.Errorf("chip not shown")
	}

	// Remove the chip with the mouse.
	x, y, ok := h.find("level:error ×")
	if !ok {
		t.Fatal("chip not found")
	}
	h.click(x+len("level:error "), y, false)
	h.settle()
	if got := len(h.m.matches); got != 302 {
		t.Fatalf("after removing chip matches = %d, want 302", got)
	}

	// Click a row → detail opens.
	_, y, _ = h.find("slow request")
	h.click(60, y, false)
	h.settle()
	h.dump("detail")
	if !h.m.showDetail || !strings.Contains(h.screen(), "DETAIL") {
		t.Errorf("detail did not open")
	}

	// Patterns view.
	h.key("p")
	h.settle()
	h.dump("patterns")
	if !strings.Contains(h.screen(), "connection to <*> failed: timeout after <*>") {
		t.Errorf("patterns view missing clustered template")
	}
	// Hide the top pattern via its button.
	h.m.patSel = 0
	top := h.m.patRows[0]
	h.key("x")
	h.settle()
	if !h.m.hiddenPat[top.id] {
		t.Errorf("pattern not hidden")
	}
	h.key("p")
	h.settle()
	h.dump("after hide")
	if strings.Contains(h.screen(), top.tmpl) && top.tmpl == "request completed" {
		t.Errorf("hidden pattern still in table")
	}

	// Right-click menu on a row.
	_, y, ok = h.find("connection to")
	if ok {
		h.click(60, y, true)
		h.dump("menu")
		if h.m.menu == nil {
			t.Errorf("menu did not open")
		}
		h.key("esc")
	}

	// Help and palette render.
	h.key("?")
	h.dump("help")
	h.key("q") // closes help
	h.send(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	h.dump("palette")
	if h.m.palette == nil {
		t.Errorf("palette did not open")
	}
}

func TestSuggest(t *testing.T) {
	h := newHarness(t, 120, 30, sampleLines(), "")
	h.key("/")
	h.typeText("ser")
	h.dump("suggest keys")
	if len(h.m.suggest) == 0 || h.m.suggest[0].text != "service:" {
		t.Fatalf("suggest = %+v", h.m.suggest)
	}
	h.key("tab")
	h.dump("suggest values")
	if h.m.filter.String() != "service:" || len(h.m.suggest) != 3 {
		t.Fatalf("after tab: %q %+v", h.m.filter.String(), h.m.suggest)
	}
	h.key("tab")
	h.key("enter")
	h.settle()
	if got := len(h.m.matches); got != 101 && got != 100 {
		t.Fatalf("service filter matches = %d", got)
	}
}

func TestHistogramZoom(t *testing.T) {
	h := newHarness(t, 120, 30, sampleLines(), "")
	h.dump("hist")
	l := h.m.layout()
	h.send(tea.MouseClickMsg{X: l.histX + 10, Y: l.histY, Button: tea.MouseLeft})
	h.send(tea.MouseMotionMsg{X: l.histX + 40, Y: l.histY, Button: tea.MouseLeft})
	h.send(tea.MouseReleaseMsg{X: l.histX + 40, Y: l.histY, Button: tea.MouseLeft})
	h.settle()
	h.dump("zoomed")
	if len(h.m.matches) == 0 || len(h.m.matches) >= 302 {
		t.Fatalf("zoom matches = %d step=%v total=%d busy=%v filter=%q", len(h.m.matches), h.m.stats.hist.step, len(h.m.stats.hist.total), h.m.statsBusy, h.m.filter.String())
	}
	h.key("z")
	h.settle()
	if len(h.m.matches) != 302 {
		t.Fatalf("after reset = %d", len(h.m.matches))
	}
}

type slowSource struct{ n int }

func (s slowSource) Name() string { return "slow" }
func (s slowSource) Run(ctx context.Context, sink source.Sink) error {
	for i := 0; i < s.n; i++ {
		sink.Line(source.Line{Text: fmt.Sprintf(`{"level":"info","msg":"n %d"}`, i), Source: fmt.Sprintf("p%d", i%3), At: time.Now()})
		if i%50 == 0 {
			time.Sleep(5 * time.Millisecond)
		}
	}
	return nil
}

func TestNoDuplicateMatches(t *testing.T) {
	st := store.New(0)
	miner := patterns.NewMiner(0.5)
	pipe := ingest.New(st, miner)
	m := New(context.Background(), st, miner, pipe, Options{Sources: []source.Source{slowSource{3000}}})
	h := &harness{t: t, m: m}
	h.run(m.Init())
	h.send(tea.WindowSizeMsg{Width: 120, Height: 30})
	for i := 0; i < 60; i++ {
		h.send(tickMsg(time.Now()))
		if i == 10 {
			h.key("/")
			h.typeText("n")
			h.key("enter")
		}
		time.Sleep(5 * time.Millisecond)
	}
	deadline := time.Now().Add(5 * time.Second)
	for st.Stats().Total < 3000 && time.Now().Before(deadline) {
		h.send(tickMsg(time.Now()))
		time.Sleep(5 * time.Millisecond)
	}
	h.settle()
	seen := map[int]bool{}
	for i, s := range m.matches {
		if seen[s] {
			t.Fatalf("duplicate seq %d at %d (len %d, total %d)", s, i, len(m.matches), m.total)
		}
		if i > 0 && s < m.matches[i-1] {
			t.Fatalf("unsorted at %d", i)
		}
		seen[s] = true
	}
	if len(m.matches) != 3000 {
		t.Fatalf("matches = %d", len(m.matches))
	}
}
