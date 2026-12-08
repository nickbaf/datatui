package ui

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image/png"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestLogoSupported(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{"nothing", nil, false},
		{"plain xterm", map[string]string{"TERM": "xterm-256color"}, false},
		{"ghostty", map[string]string{"TERM_PROGRAM": "ghostty", "TERM": "xterm-ghostty"}, true},
		{"cmux (ghostty, xterm TERM)", map[string]string{"TERM_PROGRAM": "ghostty", "TERM": "xterm-256color"}, true},
		{"ghostty over ssh", map[string]string{"TERM": "xterm-ghostty"}, true},
		{"kitty TERM", map[string]string{"TERM": "xterm-kitty"}, true},
		{"kitty window id", map[string]string{"KITTY_WINDOW_ID": "3", "TERM": "xterm-256color"}, true},
		{"wezterm", map[string]string{"TERM_PROGRAM": "WezTerm"}, false},
		{"iterm", map[string]string{"TERM_PROGRAM": "iTerm.app"}, false},
		{"apple terminal", map[string]string{"TERM_PROGRAM": "Apple_Terminal"}, false},
		{"ghostty in tmux", map[string]string{"TERM_PROGRAM": "ghostty", "TMUX": "/tmp/tmux-1/default,1,0"}, false},
		{"kitty in tmux TERM", map[string]string{"KITTY_WINDOW_ID": "1", "TERM": "tmux-256color"}, false},
		{"kitty in screen", map[string]string{"KITTY_WINDOW_ID": "1", "TERM": "screen-256color"}, false},
		{"screen session", map[string]string{"TERM_PROGRAM": "ghostty", "STY": "123.pts-0"}, false},
		{"opted out", map[string]string{"TERM_PROGRAM": "ghostty", "DATATUI_NO_LOGO": "1"}, false},
		{"opted out yes", map[string]string{"TERM": "xterm-kitty", "DATATUI_NO_LOGO": "yes"}, false},
		{"opt-out off", map[string]string{"TERM_PROGRAM": "ghostty", "DATATUI_NO_LOGO": "0"}, true},
		{"opt-out empty", map[string]string{"TERM_PROGRAM": "ghostty", "DATATUI_NO_LOGO": ""}, true},
		{"no colour", map[string]string{"TERM_PROGRAM": "ghostty", "NO_COLOR": "1"}, false},
	}
	for _, c := range cases {
		got := LogoSupported(func(k string) string { return c.env[k] })
		if got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestLogoRows(t *testing.T) {
	s := logoSize{cols: 20, rows: 10}
	rows := logoRows(s)
	if len(rows) != s.rows {
		t.Fatalf("%d rows, want %d", len(rows), s.rows)
	}
	colour := fmt.Sprintf("\x1b[38;5;%dm", logoImageID)
	for r, row := range rows {
		if w := ansi.StringWidth(row); w != s.cols {
			t.Errorf("row %d is %d cells wide, want %d", r, w, s.cols)
		}
		if !strings.HasPrefix(row, colour) || !strings.HasSuffix(row, "\x1b[39m") {
			t.Errorf("row %d does not carry the image id colour: %q", r, row)
		}
		cells := []rune(ansi.Strip(row))
		if len(cells) != 3*s.cols {
			t.Fatalf("row %d has %d runes, want %d", r, len(cells), 3*s.cols)
		}
		for c := 0; c < s.cols; c++ {
			got := cells[3*c : 3*c+3]
			want := []rune{0x10EEEE, placeholderDiacritics[r], placeholderDiacritics[c]}
			if string(got) != string(want) {
				t.Errorf("cell (%d,%d) = %U, want %U", r, c, got, want)
			}
		}
		// The sanitizer is for log text, but it must not mangle these either.
		if text := ansi.Strip(row); sanitize(text) != text {
			t.Errorf("row %d changed by sanitize", r)
		}
	}
	// Spot-check the diacritics against the spec: 0 is U+0305, 1 is U+030D.
	if placeholderDiacritics[0] != 0x0305 || placeholderDiacritics[1] != 0x030D || placeholderDiacritics[19] != 0x0365 {
		t.Errorf("diacritics table does not match the kitty spec")
	}
	if len(placeholderDiacritics) < 2*logoMaxRows {
		t.Errorf("diacritics table too short for %d columns", 2*logoMaxRows)
	}
}

var apcRe = regexp.MustCompile(`\x1b_G([^;\x1b]*)(?:;([^\x1b]*))?\x1b\\`)

func TestLogoTransmit(t *testing.T) {
	seq := logoTransmit()
	cmds := apcRe.FindAllStringSubmatch(seq, -1)
	if strings.Join(apcRe.FindAllString(seq, -1), "") != seq {
		t.Fatalf("transmit is not a run of well-formed graphics commands")
	}
	if len(cmds) < 2 {
		t.Fatalf("expected several chunks, got %d", len(cmds))
	}
	var data strings.Builder
	for i, c := range cmds {
		keys, payload := c[1], c[2]
		if len(payload) > 4096 || (i < len(cmds)-1 && len(payload)%4 != 0) {
			t.Errorf("chunk %d has a bad size %d", i, len(payload))
		}
		last := i == len(cmds)-1
		switch {
		case i == 0 && keys != fmt.Sprintf("a=t,f=100,t=d,i=%d,q=2,m=1", logoImageID):
			t.Errorf("first chunk keys %q", keys)
		case i > 0 && !last && keys != "m=1,q=2", last && keys != "m=0,q=2":
			t.Errorf("chunk %d keys %q", i, keys)
		}
		data.WriteString(payload)
	}
	raw, err := base64.StdEncoding.DecodeString(data.String())
	if err != nil || !bytes.Equal(raw, cornerLogoPNG) {
		t.Fatalf("chunks do not reassemble into the PNG (err %v)", err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	// Faded: no pixel is more than about half opaque.
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if _, _, _, a := img.At(x, y).RGBA(); a > 0xffff*55/100 {
				t.Fatalf("pixel (%d,%d) alpha %d: not faded", x, y, a>>8)
			}
		}
	}
	if got := logoPlace(logoSize{20, 10}); got != fmt.Sprintf("\x1b_Ga=p,U=1,i=%d,p=1,c=20,r=10,q=2\x1b\\", logoImageID) {
		t.Errorf("placement %q", got)
	}
	if got := logoDelete(); got != fmt.Sprintf("\x1b_Ga=d,d=I,i=%d,q=2\x1b\\", logoImageID) {
		t.Errorf("delete %q", got)
	}
}

func TestCornerLogoSize(t *testing.T) {
	cases := []struct {
		w, free int
		want    logoSize
	}{
		{29, 40, logoSize{20, 10}},
		{29, 12, logoSize{20, 10}},
		{29, 11, logoSize{18, 9}},
		{15, 40, logoSize{12, 6}},
		{29, 7, logoSize{10, 5}},
		{29, 6, logoSize{}},
		{9, 40, logoSize{}},
		{29, -3, logoSize{}},
	}
	for _, c := range cases {
		if got := cornerLogoSize(c.w, c.free); got != c.want {
			t.Errorf("w=%d free=%d: got %v, want %v", c.w, c.free, got, c.want)
		}
	}
}

// logoHarness is a harness with the corner logo on, after one frame and
// the update that follows it. It returns the graphics commands sent.
func logoHarness(t *testing.T, w, h int) (*harness, []string) {
	lines := []string{`{"level":"info","msg":"hello","service":"api"}`, `{"level":"error","msg":"boom","service":"api"}`}
	hs := newHarness(t, w, h, lines, "")
	hs.m.opts.Logo = true
	return hs, logoStep(hs.m, tickMsg{})
}

// logoStep renders a frame (which records the size the corner wants), then
// updates with msg the way Bubble Tea would: the graphics commands it sends
// are written, then handed back to Update. It returns those commands.
func logoStep(m *Model, msg tea.Msg) []string {
	m.View()
	_, c := m.Update(msg)
	var raws []string
	for _, out := range flatten(c) {
		if r, ok := out.(tea.RawMsg); ok {
			raws = append(raws, fmt.Sprint(r.Msg))
			_, c := m.Update(r)
			_ = flatten(c)
		}
	}
	return raws
}

// flatten runs a command and its batches, returning the messages (ticks
// that would wait are skipped).
func flatten(c tea.Cmd) []tea.Msg {
	if c == nil {
		return nil
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- c() }()
	var msg tea.Msg
	select {
	case msg = <-done:
	case <-time.After(1500 * time.Millisecond):
		return nil
	}
	if b, ok := msg.(tea.BatchMsg); ok {
		var out []tea.Msg
		for _, cc := range b {
			out = append(out, flatten(cc)...)
		}
		return out
	}
	return []tea.Msg{msg}
}

func TestCornerLogoInSidebar(t *testing.T) {
	hs, raws := logoHarness(t, 140, 60)
	// The image goes out once, in the same write as the first placement, so
	// it is in the terminal before the placement refers to it.
	if len(raws) != 1 || raws[0] != logoTransmit()+logoPlace(logoSize{20, 10}) {
		t.Fatalf("first command is not upload + placement: %.80q", raws)
	}
	if again := logoStep(hs.m, tickMsg{}); len(again) != 0 {
		t.Fatalf("sent again with nothing changed: %.80q", again)
	}
	v := hs.m.View().Content
	if n := strings.Count(v, string(placeholderRune)); n != 200 {
		t.Fatalf("%d placeholder cells on screen, want 200:\n%s", n, ansi.Strip(v))
	}
	// The logo starts at column 1 of the bottom 10 rows of the main area.
	lines := strings.Split(v, "\n")
	l := hs.m.layout()
	for i := 0; i < 10; i++ {
		row := ansi.Strip(lines[l.mainY+l.mainH-10+i])
		if !strings.HasPrefix(row, " "+string(placeholderRune)+string(placeholderDiacritics[i])+string(placeholderDiacritics[0])) {
			t.Errorf("logo row %d misplaced: %q", i, row)
		}
	}
	checkView(t, hs.m, "logo")

	// A shorter terminal shrinks it, once the placement follows.
	logoStep(hs.m, tea.WindowSizeMsg{Width: 140, Height: 20})
	raws = logoStep(hs.m, tickMsg{})
	if len(raws) != 1 || raws[0] != logoPlace(hs.m.logoPlaced) || hs.m.logoPlaced.rows >= 10 || hs.m.logoPlaced.rows < logoMinRows {
		t.Fatalf("placement not shrunk: %v (sent %q)", hs.m.logoPlaced, raws)
	}
	v = hs.m.View().Content
	if n := strings.Count(v, string(placeholderRune)); n != hs.m.logoPlaced.cols*hs.m.logoPlaced.rows {
		t.Errorf("%d placeholder cells for %v", n, hs.m.logoPlaced)
	}
	checkView(t, hs.m, "logo shrunk")

	// No room: hidden, and frames still fit exactly.
	for _, sz := range [][2]int{{140, 12}, {40, 60}, {60, 11}} {
		logoStep(hs.m, tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		logoStep(hs.m, tickMsg{})
		v := hs.m.View().Content
		if strings.ContainsRune(v, placeholderRune) && sz[1] <= 12 {
			t.Errorf("%v: logo shown without room:\n%s", sz, ansi.Strip(v))
		}
		checkView(t, hs.m, fmt.Sprintf("logo %v", sz))
	}
}

// Only one graphics command is in flight at a time, so a placement can't
// overtake the upload or an older placement.
func TestCornerLogoOneCommandInFlight(t *testing.T) {
	lines := []string{`{"level":"info","msg":"hello"}`}
	hs := newHarness(t, 140, 60, lines, "")
	hs.m.opts.Logo = true
	hs.m.View()
	_, c := hs.m.Update(tickMsg{})
	first := flatten(c)
	// Resize before the first command was written: nothing new is sent and
	// nothing is drawn yet.
	hs.m.Update(tea.WindowSizeMsg{Width: 140, Height: 18})
	v := hs.m.View().Content
	if strings.ContainsRune(v, placeholderRune) {
		t.Fatalf("placeholders drawn before the placement was written")
	}
	_, c = hs.m.Update(tickMsg{})
	for _, msg := range flatten(c) {
		if _, ok := msg.(tea.RawMsg); ok {
			t.Fatalf("second command sent while the first was in flight")
		}
	}
	// Once the first is written, the new size follows.
	var raw tea.RawMsg
	for _, msg := range first {
		if r, ok := msg.(tea.RawMsg); ok {
			raw = r
		}
	}
	_, c = hs.m.Update(raw)
	var sent []string
	for _, msg := range flatten(c) {
		if r, ok := msg.(tea.RawMsg); ok {
			sent = append(sent, fmt.Sprint(r.Msg))
		}
	}
	if len(sent) != 1 || sent[0] != logoPlace(hs.m.logoPlaced) || hs.m.logoPlaced.rows == 10 {
		t.Fatalf("new size not placed after the first command: %v %.80q", hs.m.logoPlaced, sent)
	}
}

// The logo is off unless asked for, so tests and plain terminals never see
// a graphics command or placeholder.
func TestCornerLogoOffByDefault(t *testing.T) {
	lines := []string{`{"level":"info","msg":"hello"}`}
	h := newHarness(t, 140, 60, lines, "")
	if v := h.m.View().Content; strings.ContainsRune(v, placeholderRune) || strings.Contains(v, "\x1b_G") {
		t.Fatalf("logo drawn while off")
	}
	for _, msg := range flatten(h.m.Init()) {
		if _, ok := msg.(tea.RawMsg); ok {
			t.Fatalf("raw output while the logo is off: %v", msg)
		}
	}
	if got := LogoFilter(h.m, tea.QuitMsg{}); got != (tea.QuitMsg{}) {
		t.Fatalf("filter changed quit while the logo is off: %#v", got)
	}
}

// Quitting deletes the image first, then quits.
func TestCornerLogoDeletedOnQuit(t *testing.T) {
	hs, _ := logoHarness(t, 140, 60)
	msg := LogoFilter(hs.m, tea.QuitMsg{})
	lm, ok := msg.(logoMsg)
	if !ok {
		t.Fatalf("filter passed quit through: %#v", msg)
	}
	_, c := hs.m.Update(lm)
	if c == nil {
		t.Fatal("no cleanup command")
	}
	seq := c()
	if seq == nil {
		t.Fatal("cleanup returned nothing")
	}
	// tea.Sequence returns an internal message holding the commands.
	v := reflect.ValueOf(seq)
	if v.Kind() != reflect.Slice {
		t.Fatalf("cleanup is not a sequence: %#v", seq)
	}
	var cmds []tea.Cmd
	for i := 0; i < v.Len(); i++ {
		cmds = append(cmds, v.Index(i).Interface().(tea.Cmd))
	}
	if len(cmds) != 2 {
		t.Fatalf("cleanup has %d steps, want 2", len(cmds))
	}
	if r, ok := cmds[0]().(tea.RawMsg); !ok || fmt.Sprint(r.Msg) != logoDelete() {
		t.Fatalf("first step is not the delete: %#v", r)
	}
	if _, ok := cmds[1]().(tea.QuitMsg); !ok {
		t.Fatalf("second step does not quit")
	}
	if got := LogoFilter(hs.m, tea.QuitMsg{}); got != (tea.QuitMsg{}) {
		t.Fatalf("second quit should pass: %#v", got)
	}
	if strings.ContainsRune(hs.m.View().Content, placeholderRune) {
		t.Fatalf("placeholders drawn after the image was deleted")
	}
}

// The image is not sent with the first frame: that frame switches to the
// alternate screen, and an image sent ahead of it would land on the main one.
func TestCornerLogoWaitsForFirstFrame(t *testing.T) {
	logoSettle = time.Hour
	defer func() { logoSettle = 0 }()
	hs, raws := logoHarness(t, 140, 60)
	if len(raws) != 0 || hs.m.logoSent {
		t.Fatalf("sent before the first frame settled: %.80q", raws)
	}
	if strings.ContainsRune(hs.m.View().Content, placeholderRune) {
		t.Fatalf("placeholders drawn before the image was sent")
	}
	hs.m.logoFirst = time.Now().Add(-2 * time.Hour)
	if raws := logoStep(hs.m, tickMsg{}); len(raws) != 1 {
		t.Fatalf("not sent once settled: %d commands", len(raws))
	}
}
