package ui

import (
	"fmt"
	"math/rand"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// Every key the UI binds somewhere, plus editing and navigation keys.
var boundKeys = []string{
	"q", "?", "/", "ctrl+f", "ctrl+p", ":", "p", "f", "[", "]", "enter", "H", "tab", "shift+tab",
	"esc", "C", "ctrl+s", "z", "j", "k", "down", "up", "pgdown", "pgup", "ctrl+d", "ctrl+u",
	"space", "g", "G", "home", "end", "y", "Y", "x", "o", "l", "h", "left", "right", "e", "E",
	"J", "K", "=", "-", "!", "c", "s", "delete", "backspace", "ctrl+a", "ctrl+e", "ctrl+k",
	"ctrl+w", "ctrl+b", "ctrl+n", "ctrl+j", "alt+left", "alt+right", "alt+b", "alt+f",
	"alt+backspace", "ctrl+h", "1", "2", "3", "9",
	"shift+right", "shift+left", ">", "<", "0",
}

var sizes = [][2]int{{1, 1}, {2, 2}, {10, 3}, {20, 5}, {40, 10}, {300, 120}, {80, 24}, {120, 40}, {61, 17}, {71, 16}}

// nasty log lines exercising the renderer.
func nastyLine(r *rand.Rand, i int) (src, line string) {
	srcs := []string{"", "api-7d9f8c6b5-x2x9z", "worker", "ns/payments-66b7c9d8f-abcde", "日本語ソース", "s" + strconv.Itoa(r.Intn(500))}
	src = srcs[r.Intn(len(srcs))]
	switch r.Intn(14) {
	case 0:
		return src, "plain text with\ttabs\tand\x00nul and \x07bell"
	case 1:
		return src, "ansi \x1b[31mred\x1b[0m clear \x1b[2J home \x1b[H osc \x1b]0;pwned\x07 end"
	case 2:
		return src, jsonLine(i, "error", "json with \x1b[2J and \x1b]8;;http://x\x1b\\link\x1b]8;;\x1b\\ c1:\u009b31m", `,"k\u001b[2J":"v\u001b]0;t\u0007"`)
	case 3:
		return src, jsonLine(i, "info", "日本語のログメッセージ 🚀🔥 emoji 👨‍👩‍👧 wide", `,"名前":"値🙂","path":"/ü"`)
	case 4:
		return src, strings.Repeat("x", 100_000)
	case 5:
		var b strings.Builder
		for k := 0; k < 300; k++ {
			fmt.Fprintf(&b, `,"f%03d":"%d"`, k, r.Intn(5))
		}
		return src, jsonLine(i, "warn", "many fields", b.String())
	case 6:
		return src, fmt.Sprintf(`level=warn msg="logfmt %d" user_id=%d dur=%dms`, i, r.Intn(9), r.Intn(900))
	case 7:
		return src, ""
	case 8:
		return src, "\r\n\v\f"
	case 9:
		return src, jsonLine(i, "debug", strings.Repeat("long message ", 400), `,"blob":"`+strings.Repeat("ab", 3000)+`"`)
	default:
		lv := []string{"info", "warn", "error", "debug", "fatal", "trace"}[r.Intn(6)]
		return src, jsonLine(i, lv, fmt.Sprintf("request %d took %dms", r.Intn(50), r.Intn(2000)), fmt.Sprintf(`,"service":"svc%d","status":%d`, r.Intn(4), 200+r.Intn(4)*100))
	}
}

func randKey(r *rand.Rand) tea.KeyPressMsg {
	switch r.Intn(5) {
	case 0:
		// random printable, including wide runes
		pool := []rune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 :=-<>!\"'/\\,.*()[]{}日本🚀é")
		c := pool[r.Intn(len(pool))]
		return tea.KeyPressMsg{Code: c, Text: string(c)}
	case 1:
		// random ctrl / alt combos
		c := rune('a' + r.Intn(26))
		mod := tea.ModCtrl
		if r.Intn(2) == 0 {
			mod = tea.ModAlt
		}
		return tea.KeyPressMsg{Code: c, Mod: mod}
	default:
		return keyMsg(boundKeys[r.Intn(len(boundKeys))])
	}
}

func randMouse(r *rand.Rand, w, h int) []tea.Msg {
	x, y := r.Intn(w+2), r.Intn(h+2)
	buttons := []tea.MouseButton{tea.MouseLeft, tea.MouseRight, tea.MouseMiddle}
	b := buttons[r.Intn(len(buttons))]
	var mod tea.KeyMod
	if r.Intn(8) == 0 {
		mod = tea.ModAlt
	}
	switch r.Intn(6) {
	case 0, 1:
		return []tea.Msg{tea.MouseClickMsg{X: x, Y: y, Button: b, Mod: mod}, tea.MouseReleaseMsg{X: x, Y: y, Button: b}}
	case 2:
		// Up and down, sideways (a trackpad swipe), and shift+wheel.
		wbs := []tea.MouseButton{tea.MouseWheelUp, tea.MouseWheelDown, tea.MouseWheelLeft, tea.MouseWheelRight}
		wb := wbs[r.Intn(len(wbs))]
		var wm tea.KeyMod
		if r.Intn(4) == 0 {
			wm = tea.ModShift
		}
		return []tea.Msg{tea.MouseWheelMsg{X: x, Y: y, Button: wb, Mod: wm}}
	case 3:
		return []tea.Msg{tea.MouseMotionMsg{X: x, Y: y}}
	case 4:
		x2, y2 := r.Intn(w+2), r.Intn(h+2)
		return []tea.Msg{tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}, tea.MouseMotionMsg{X: (x + x2) / 2, Y: y, Button: tea.MouseLeft}, tea.MouseMotionMsg{X: x2, Y: y2, Button: tea.MouseLeft}, tea.MouseReleaseMsg{X: x2, Y: y2, Button: tea.MouseLeft}}
	default:
		// double click
		return []tea.Msg{tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}, tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft}, tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}, tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft}}
	}
}

func describe(msg tea.Msg) string {
	switch m := msg.(type) {
	case tea.KeyPressMsg:
		return "key " + m.String()
	case tickMsg:
		return "tick"
	}
	return fmt.Sprintf("%T%+v", msg, msg)
}

func runRobust(t *testing.T, seed int64, events int, maxRows int) {
	r := rand.New(rand.NewSource(seed))
	h := newDirect(t, 120, 40, maxRows, "")
	m := h.m
	var hist []string
	defer func() {
		if t.Failed() && os.Getenv("DUMP") != "" {
			fmt.Printf("menu=%v palette=%v help=%v focus=%d mode=%d suggest=%d\n%s\n", m.menu != nil, m.palette != nil, m.help, m.focus, m.mode, len(m.suggest), m.View().Content)
		}
		if p := recover(); p != nil {
			fmt.Println(string(debug.Stack()))
			n := len(hist)
			from := n - 25
			if from < 0 {
				from = 0
			}
			t.Fatalf("seed %d panicked after %d events: %v\nlast events:\n  %s", seed, n, p, strings.Join(hist[from:], "\n  "))
		}
	}()
	step := func(msg tea.Msg) {
		hist = append(hist, describe(msg))
		// Zones come from the previous checkView render, as in the real loop.
		_, c := m.Update(msg)
		h.run(c)
		if m.quitting {
			m.quitting = false
		}
		checkView(t, m, fmt.Sprintf("seed %d event %d (%s)", seed, len(hist), hist[len(hist)-1]))
	}
	lineNo := 0
	for i := 0; i < events; i++ {
		switch p := r.Intn(100); {
		case p < 40:
			step(randKey(r))
		case p < 62:
			for _, mm := range randMouse(r, m.w, m.h) {
				step(mm)
			}
		case p < 68:
			sz := sizes[r.Intn(len(sizes))]
			step(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		case p < 85:
			m.statsAt = time.Time{}
			step(tickMsg(time.Now()))
		case p < 95:
			n := 1 + r.Intn(30)
			for k := 0; k < n; k++ {
				src, line := nastyLine(r, lineNo)
				lineNo++
				h.feed(src, line)
			}
			hist = append(hist, fmt.Sprintf("feed %d", n))
		case p < 97:
			step(tea.PasteMsg{Content: "pasted \x1b[2J\ttext\nline2 level:error"})
		default:
			step(tea.WindowSizeMsg{Width: 1 + r.Intn(320), Height: 1 + r.Intn(130)})
		}
	}
}

func TestRobustRandomEvents(t *testing.T) {
	seeds := 20
	events := 400
	if raceEnabled {
		events = 80 // the race detector makes rendering ~10x slower
	}
	if testing.Short() {
		seeds = 5
	}
	if s := os.Getenv("ROBUST_SEEDS"); s != "" {
		seeds, _ = strconv.Atoi(s)
	}
	for seed := int64(1); seed <= int64(seeds); seed++ {
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) {
			t.Parallel()
			maxRows := 0
			if seed%3 == 0 {
				maxRows = 40 // exercise eviction while scrolled
			}
			runRobust(t, seed, events, maxRows)
		})
	}
}
