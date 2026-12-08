package ui

import (
	_ "embed"
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

// The corner logo: the real mascot image, faded to half opacity, drawn in
// the bottom-left corner of the sidebar with the kitty graphics protocol.
//
// The image is sent to the terminal once, the first time there is room for it. The terminal is then
// told to show it through Unicode placeholders: ordinary text cells
// (U+10EEEE plus two combining marks giving the row and column of the image
// piece) whose foreground colour names the image. To Bubble Tea they are just
// text, so its cell-diffing renderer moves, redraws and erases them like any
// other glyph, and the terminal paints the matching slice of the picture in
// each cell. https://sw.kovidgoyal.net/kitty/graphics-protocol/#unicode-placeholders
//
// corner-logo.png is assets/brand/logo-512.png shrunk to 192px with its alpha
// halved, so the terminal blends it at 50% over the background. Regenerate:
//
//	magick assets/brand/logo-512.png -resize 192x192 -channel A -evaluate multiply 0.5 +channel -strip -define png:compression-level=9 internal/ui/corner-logo.png
//
//go:embed corner-logo.png
var cornerLogoPNG []byte

// logoImageID names the image in the terminal. It is below 256 so the
// placeholder colour can be the 256-colour index 38;5;N, which no colour
// profile conversion changes.
const logoImageID = 218

// logoPlacementID names our single virtual placement of the image.
const logoPlacementID = 1

// Logo sizes in cells. The image is square and cells are about twice as tall
// as wide, so it takes twice as many columns as rows.
const (
	logoMaxRows = 10
	logoMinRows = 5
)

// logoSize is a placement size in cells; the zero value means no logo.
type logoSize struct{ cols, rows int }

// logoSettle is how long after the first frame the image is first sent.
// Bubble Tea writes raw output ahead of the frame, and the first frame is the
// one that switches to the alternate screen; terminals keep images per screen,
// so an image sent with it would land on the main screen and never show. (A
// var so tests can skip the wait.)
var logoSettle = 150 * time.Millisecond

// logoQuitDelay gives the renderer time to write the delete command to the
// terminal before the program exits.
const logoQuitDelay = 50 * time.Millisecond

// placeholderDiacritics are the first entries of the kitty spec's
// rowcolumn-diacritics.txt: the combining mark for row or column number i.
var placeholderDiacritics = []rune{
	0x0305, 0x030D, 0x030E, 0x0310, 0x0312, 0x033D, 0x033E, 0x033F,
	0x0346, 0x034A, 0x034B, 0x034C, 0x0350, 0x0351, 0x0352, 0x0357,
	0x035B, 0x0363, 0x0364, 0x0365, 0x0366, 0x0367, 0x0368, 0x0369,
	0x036A, 0x036B, 0x036C, 0x036D, 0x036E, 0x036F, 0x0483, 0x0484,
}

const placeholderRune = '\U0010EEEE'

// LogoSupported reports whether the terminal described by the environment
// can show the corner logo: kitty graphics with Unicode placeholders (kitty
// and Ghostty, cmux included), not inside tmux or screen (they do not pass the
// image through), not with colours off (the colour names the image), and not
// when DATATUI_NO_LOGO is set. WezTerm has kitty graphics but no placeholders,
// so it is left out.
func LogoSupported(getenv func(string) string) bool {
	switch strings.ToLower(strings.TrimSpace(getenv("DATATUI_NO_LOGO"))) {
	case "", "0", "false", "no", "off":
	default:
		return false
	}
	term := getenv("TERM")
	if getenv("NO_COLOR") != "" || getenv("TMUX") != "" || getenv("STY") != "" ||
		strings.HasPrefix(term, "screen") || strings.HasPrefix(term, "tmux") {
		return false
	}
	return getenv("TERM_PROGRAM") == "ghostty" || term == "xterm-ghostty" ||
		term == "xterm-kitty" || getenv("KITTY_WINDOW_ID") != ""
}

// kittyCmd wraps a graphics command in its APC escape sequence.
func kittyCmd(keys, payload string) string {
	if payload == "" {
		return "\x1b_G" + keys + "\x1b\\"
	}
	return "\x1b_G" + keys + ";" + payload + "\x1b\\"
}

// logoTransmit uploads the PNG under logoImageID without showing it, in
// 4096-byte base64 chunks, quietly (q=2: the terminal sends no replies that
// could be mistaken for key presses).
func logoTransmit() string {
	data := base64.StdEncoding.EncodeToString(cornerLogoPNG)
	var b strings.Builder
	for first := true; first || data != ""; first = false {
		n := min(len(data), 4096)
		chunk := data[:n]
		data = data[n:]
		more := 0
		if data != "" {
			more = 1
		}
		if first {
			b.WriteString(kittyCmd(fmt.Sprintf("a=t,f=100,t=d,i=%d,q=2,m=%d", logoImageID, more), chunk))
		} else {
			b.WriteString(kittyCmd(fmt.Sprintf("m=%d,q=2", more), chunk))
		}
	}
	return b.String()
}

// logoPlace creates (or replaces) the virtual placement: the image fitted to
// cols×rows cells, shown wherever placeholder cells for it are printed.
func logoPlace(s logoSize) string {
	return kittyCmd(fmt.Sprintf("a=p,U=1,i=%d,p=%d,c=%d,r=%d,q=2", logoImageID, logoPlacementID, s.cols, s.rows), "")
}

// logoDelete frees the image and its placements in the terminal.
func logoDelete() string {
	return kittyCmd(fmt.Sprintf("a=d,d=I,i=%d,q=2", logoImageID), "")
}

// logoRows returns the placeholder text for a cols×rows placement: one
// string per row, each cols cells wide. Every cell carries both its row and
// column mark, so it is right even when the renderer redraws only part of a
// row.
func logoRows(s logoSize) []string {
	rows := make([]string, s.rows)
	for r := range rows {
		var b strings.Builder
		fmt.Fprintf(&b, "\x1b[38;5;%dm", logoImageID)
		for c := 0; c < s.cols; c++ {
			b.WriteRune(placeholderRune)
			b.WriteRune(placeholderDiacritics[r])
			b.WriteRune(placeholderDiacritics[c])
		}
		b.WriteString("\x1b[39m")
		rows[r] = b.String()
	}
	return rows
}

// cornerLogoSize picks the largest logo that fits a sidebar w cells wide with
// free empty rows below its last item, keeping a blank column on each side
// and two blank rows above it. The zero size means it does not fit.
func cornerLogoSize(w, free int) logoSize {
	for r := logoMaxRows; r >= logoMinRows; r-- {
		if c := 2 * r; w >= c+2 && free-r >= 2 {
			return logoSize{cols: c, rows: r}
		}
	}
	return logoSize{}
}

// logoMsg asks the model to delete the image, then deliver then (the quit
// or interrupt it stood in for).
type logoMsg struct{ then tea.Msg }

// LogoFilter is a tea.WithFilter filter that, when the corner logo is on,
// deletes the image from the terminal before the program quits, while the
// alternate screen it lives on is still active.
func LogoFilter(model tea.Model, msg tea.Msg) tea.Msg {
	m, ok := model.(*Model)
	if !ok || !m.opts.Logo || m.logoGone {
		return msg
	}
	switch msg.(type) {
	case tea.QuitMsg, tea.InterruptMsg:
		return logoMsg{then: msg}
	}
	return msg
}

// logoRaw is a graphics command on its way to the terminal. Bubble Tea
// writes it, then hands the message to Update, which is how the model knows
// it went out.
type logoRaw string

// logoUpdate handles the corner logo's messages and keeps the terminal's
// placement the size the last frame asked for. The image is sent together
// with the first placement, and only one command is in flight at a time, so
// they reach the terminal in order.
func (m *Model) logoUpdate(msg tea.Msg, cmd tea.Cmd) tea.Cmd {
	if !m.opts.Logo {
		return cmd
	}
	switch msg := msg.(type) {
	case logoMsg:
		m.logoGone = true
		then := msg.then
		if !m.logoSent {
			return func() tea.Msg { return then }
		}
		return tea.Sequence(tea.Raw(logoRaw(logoDelete())), tea.Tick(logoQuitDelay, func(time.Time) tea.Msg { return then }))
	case tea.RawMsg:
		if _, ok := msg.Msg.(logoRaw); ok {
			m.logoBusy = false
		}
	}
	if m.logoGone || m.logoBusy || m.logoWant == (logoSize{}) || m.logoWant == m.logoPlaced {
		return cmd
	}
	if !m.logoSent && (m.logoFirst.IsZero() || time.Since(m.logoFirst) < logoSettle) {
		return cmd
	}
	seq := logoPlace(m.logoWant)
	if !m.logoSent {
		seq = logoTransmit() + seq
		m.logoSent = true
	}
	m.logoPlaced, m.logoBusy = m.logoWant, true
	return tea.Batch(cmd, tea.Raw(logoRaw(seq)))
}
