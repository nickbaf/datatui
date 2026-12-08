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
	"github.com/nickbaf/datatui/internal/store"
)

// newSplash builds a model with the splash on and some data in the store.
func newSplash(t *testing.T, w, h int, opts Options) *harness {
	t.Helper()
	st := store.New(0)
	miner := patterns.NewMiner(0.5)
	pipe := ingest.New(st, miner)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	opts.Splash = true
	m := New(ctx, st, miner, pipe, opts)
	m.exportDir = t.TempDir()
	hs := &harness{t: t, m: m}
	// Init returns a batch whose splash tick would be run for real; only
	// take the non-tick parts by calling the pieces we need.
	m.splash.start = time.Now()
	hs.run(m.startFilter())
	hs.send(tea.WindowSizeMsg{Width: w, Height: h})
	lines := make([]string, 40)
	for i := range lines {
		lines[i] = jsonLine(i, []string{"info", "warn", "error"}[i%3], fmt.Sprintf("request %d 世界 handled", i), `,"svc":"api"`)
	}
	hs.feed("pod-a", lines...)
	for i := 0; i < 5; i++ {
		hs.send(tickMsg(time.Now()))
	}
	return hs
}

// at moves the splash clock to d after start. The next-frame command is
// dropped: running it would tick on in real time.
func (h *harness) at(d time.Duration) {
	h.m.Update(splashTickMsg(h.m.splash.start.Add(d)))
}

func checkSplashFrame(t *testing.T, s string, w, hh int, ctx string) {
	t.Helper()
	lines := strings.Split(s, "\n")
	if len(lines) != hh {
		t.Fatalf("%s: %d lines, want %d", ctx, len(lines), hh)
	}
	for i, l := range lines {
		if got := ansi.StringWidth(l); got != w {
			t.Fatalf("%s: line %d width %d, want %d: %q", ctx, i, got, w, ansi.Strip(l))
		}
		rest := sgrRe.ReplaceAllString(l, "")
		for _, r := range rest {
			if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
				t.Fatalf("%s: line %d has raw control %U", ctx, i, r)
			}
		}
	}
}

func TestSplashFramesFitAndAreDeterministic(t *testing.T) {
	for _, sz := range [][2]int{{58, 13}, {80, 24}, {120, 32}, {201, 61}, {300, 120}} {
		w, hh := sz[0], sz[1]
		h := newSplash(t, w, hh, Options{Version: "1.2.3"})
		base := h.m.render()
		for d := time.Duration(0); d <= splashTotal+100*time.Millisecond; d += splashFrame {
			a := renderSplash(base, w, hh, "1.2.3", d)
			b := renderSplash(base, w, hh, "1.2.3", d)
			if a != b {
				t.Fatalf("%dx%d at %v: frames differ between runs", w, hh, d)
			}
			checkSplashFrame(t, a, w, hh, fmt.Sprintf("%dx%d at %v", w, hh, d))
			if os.Getenv("SPLASH_DUMP") != "" && w == 120 && d%(3*splashFrame) == 0 {
				fmt.Printf("---- %v\n%s\n", d, ansi.Strip(a))
			}
		}
		// The last frame is the plain app frame.
		if got, want := ansi.Strip(renderSplash(base, w, hh, "1.2.3", splashTotal)), ansi.Strip(base); got != want {
			t.Fatalf("%dx%d: final frame is not the app frame:\n%s\n----\n%s", w, hh, got, want)
		}
	}
}

func TestSplashShowsLogoThenApp(t *testing.T) {
	h := newSplash(t, 120, 32, Options{Version: "1.2.3"})
	scr := h.screen()
	for _, want := range []string{strings.TrimSpace(splashArtLines[1]), splashTagline, "v1.2.3"} {
		if !strings.Contains(scr, want) {
			t.Fatalf("splash missing %q:\n%s", want, scr)
		}
	}
	if strings.Contains(scr, "request 1") {
		t.Fatalf("app visible while the logo holds:\n%s", scr)
	}
	h.at(splashHold - 10*time.Millisecond)
	if h.m.splash == nil {
		t.Fatal("splash ended before the hold")
	}
	h.at(splashHold + splashDissolve/2)
	checkView(t, h.m, "mid dissolve")
	h.at(splashTotal)
	if h.m.splash != nil {
		t.Fatal("splash still on after it should have ended")
	}
	scr = h.screen()
	if strings.Contains(scr, splashTagline) || !strings.Contains(scr, "request 1") {
		t.Fatalf("app not shown after the splash:\n%s", scr)
	}
	checkView(t, h.m, "after splash")
}

func TestSplashTickSchedulesNextFrame(t *testing.T) {
	h := newSplash(t, 120, 32, Options{})
	_, cmd := h.m.Update(splashTickMsg(h.m.splash.start.Add(100 * time.Millisecond)))
	if cmd == nil {
		t.Fatal("no next frame scheduled")
	}
	_, cmd = h.m.Update(splashTickMsg(h.m.splash.start.Add(splashTotal)))
	if cmd != nil || h.m.splash != nil {
		t.Fatal("splash should end without scheduling more frames")
	}
	// A late frame after the end is ignored.
	h.send(splashTickMsg(time.Now()))
	checkView(t, h.m, "late tick")
}

func TestSplashKeySkipsWithoutActing(t *testing.T) {
	h := newSplash(t, 120, 32, Options{})
	h.press("?") // would open help
	if h.m.splash != nil {
		t.Fatal("key did not skip the splash")
	}
	if h.m.help {
		t.Fatal("the skipping key also acted on the app")
	}
	h.press("?")
	if !h.m.help {
		t.Fatal("keys do not reach the app after the splash")
	}
}

func TestSplashClickSkipsWithoutActing(t *testing.T) {
	h := newSplash(t, 120, 32, Options{})
	follow := h.m.follow
	h.send(tea.MouseWheelMsg{X: 60, Y: 15, Button: tea.MouseWheelUp})
	if h.m.splash == nil || h.m.follow != follow {
		t.Fatal("wheel during the splash acted on the app")
	}
	h.send(tea.MouseClickMsg{X: 60, Y: 15, Button: tea.MouseLeft})
	h.send(tea.MouseReleaseMsg{X: 60, Y: 15, Button: tea.MouseLeft})
	if h.m.splash != nil {
		t.Fatal("click did not skip the splash")
	}
	if h.m.menu != nil || h.m.eatRelease {
		t.Fatal("the skipping click acted on the app")
	}
	checkView(t, h.m, "after click")
}

func TestSplashCtrlCQuits(t *testing.T) {
	h := newSplash(t, 120, 32, Options{})
	_, cmd := h.m.Update(keyMsg("ctrl+c"))
	if cmd == nil || !h.m.quitting {
		t.Fatal("ctrl+c did not quit during the splash")
	}
}

func TestSplashDisabled(t *testing.T) {
	// Off unless asked for: the default harnesses never see it.
	if h := newDirect(t, 120, 32, 0, ""); h.m.splash != nil {
		t.Fatal("splash on by default")
	}
	// Too small for the art.
	aw, ah := splashArtSize()
	for _, sz := range [][2]int{{aw, 32}, {120, ah + 2}, {20, 6}} {
		h := newSplash(t, sz[0], sz[1], Options{})
		if h.m.splash != nil {
			t.Fatalf("splash on at %dx%d", sz[0], sz[1])
		}
		checkView(t, h.m, "small")
	}
	// Shrinking during the splash turns it off.
	h := newSplash(t, 120, 32, Options{})
	h.send(tea.WindowSizeMsg{Width: 40, Height: 10})
	if h.m.splash != nil {
		t.Fatal("splash survived shrinking below the art")
	}
	checkView(t, h.m, "shrunk")
}

func TestSplashBeforePicker(t *testing.T) {
	st := store.New(0)
	miner := patterns.NewMiner(0.5)
	pipe := ingest.New(st, miner)
	m := New(context.Background(), st, miner, pipe, Options{Splash: true, Picker: &Picker{Kind: "docker"}})
	m.splash.start = time.Now()
	h := &harness{t: t, m: m}
	h.send(tea.WindowSizeMsg{Width: 100, Height: 30})
	if !strings.Contains(h.screen(), splashTagline) || m.mode != modePicker {
		t.Fatalf("splash not shown before the picker:\n%s", h.screen())
	}
	h.at(splashHold + splashDissolve/3)
	checkView(t, m, "picker dissolve")
	h.press("x")
	if m.splash != nil || m.mode != modePicker {
		t.Fatal("key did not skip to the picker")
	}
	if m.opts.Picker.filter.String() != "" {
		t.Fatal("the skipping key was typed into the picker")
	}
}

func TestParseFrameWideAndStyles(t *testing.T) {
	line := "\x1b[31ma\x1b[m世b"
	cells := parseFrame(line, 6)
	if cells[0].g != "a" || cells[0].style != "\x1b[31m" || !cells[1].wide || cells[2].g != "" || cells[3].g != "b" || cells[4].g != " " {
		t.Fatalf("bad cells: %+v", cells)
	}
	// Covering the left half of a wide cell leaves a blank, never a half glyph.
	over := make([]splashCell, 6)
	over[1] = splashCell{set: true, r: "x"}
	out := composeSplash(line, over, 6, 1)
	if got := ansi.Strip(out); got != "ax b  " || ansi.StringWidth(out) != 6 {
		t.Fatalf("got %q", got)
	}
	over[1] = splashCell{}
	over[2] = splashCell{set: true, r: "x"}
	if got := ansi.Strip(composeSplash(line, over, 6, 1)); got != "a xb  " {
		t.Fatalf("got %q", got)
	}
}

// The embedded art is a copy of the brand file; they must not drift.
func TestSplashArtMatchesBrand(t *testing.T) {
	want, err := os.ReadFile("../../assets/brand/splash.txt")
	if err != nil {
		t.Fatal(err)
	}
	if splashFile != string(want) {
		t.Fatal("internal/ui/splash.txt differs from assets/brand/splash.txt; copy it over")
	}
	if len(splashArtLines) < 2 || splashTagline == "" {
		t.Fatalf("splash file did not split into art and tagline: %d lines, tagline %q", len(splashArtLines), splashTagline)
	}
}
