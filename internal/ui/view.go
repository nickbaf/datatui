package ui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/color"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nickbaf/datatui/internal/parse"
)

// ---------- layout ----------

type layout struct {
	histY, histH     int
	histX, histW     int
	filterY          int
	mainY, mainH     int
	statusY          int
	sideW            int
	tableX, tableW   int
	tableH           int
	detailX, detailW int
}

func (m *Model) layout() layout {
	l := layout{}
	y := 1
	if m.showHist && m.h > 16 {
		l.histY, l.histH = y, 3
		y += 3
	}
	l.filterY = y
	y++
	l.mainY = y
	l.statusY = m.h - 1
	l.mainH = l.statusY - l.mainY
	if l.mainH < 2 {
		l.mainH = 2
	}
	if m.showSidebar && m.w > 70 {
		// The saved width may come from a bigger terminal.
		l.sideW = m.sidebarW
		if l.sideW > m.w/2 {
			l.sideW = m.w / 2
		}
		if l.sideW < 16 {
			l.sideW = 16
		}
	}
	l.tableX = l.sideW
	l.tableW = m.w - l.sideW
	if m.showDetail && m.mode == modeLogs && m.w > 60 {
		dw := m.detailW
		if dw > l.tableW-20 {
			dw = l.tableW - 20
		}
		if dw >= 12 {
			l.detailW = dw
			l.detailX = m.w - dw
			l.tableW -= dw
		}
	}
	l.tableH = l.mainH
	l.histX = 1
	l.histW = m.w - 2
	return l
}

func (m *Model) histWidth() int {
	w := m.w - 2
	if w < 10 {
		w = 10
	}
	return w
}

// ---------- text helpers ----------

// seg renders text with a style on an optional background.
func seg(s lipgloss.Style, text string, bg color.Color) string {
	if bg != nil {
		s = s.Background(bg)
	}
	return s.Render(text)
}

// rawLimit caps how much of one line the detail pane shows (and re-wraps on
// every frame); the rest can still be copied.
const rawLimit = 32 << 10

// maxDetailLines is how many wrapped lines the message gets in the detail pane.
const maxDetailLines = 12

// clipBytes returns at most n bytes of s, cut on a rune boundary.
func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// isControl reports runes that must never reach the terminal raw: C0
// controls, DEL, C1 controls, the replacement for invalid UTF-8 and bidi
// formatting characters.
func isControl(r rune) bool {
	return r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == utf8.RuneError || isPrepend(r) || isBidi(r)
}

// isBidi reports Unicode bidirectional formatting characters (marks,
// embeddings, overrides and isolates). Terminals that apply bidi would let an
// untrusted line reorder how its own text (and the cells after it) displays.
func isBidi(r rune) bool {
	switch {
	case r < 0x61c:
		return false
	case r == 0x61c, r == 0x200e, r == 0x200f, r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
		return true
	}
	return false
}

// truncate cuts s to at most w cells. ansi.Truncate and ansi.StringWidth do
// not always agree (an ASCII character followed by U+FE0F, as in keycap
// emoji, is 1 cell to one and 2 to the other), so re-measure and cut again
// until the result really fits.
func truncate(s string, w int, tail string) string {
	if w <= 0 {
		return ""
	}
	n := w
	for {
		t := ansi.Truncate(s, n, tail)
		tw := ansi.StringWidth(t)
		if tw <= w {
			return t
		}
		if n <= 0 {
			return ""
		}
		over := tw - w
		if over < 1 {
			over = 1
		}
		n -= over
		if n < ansi.StringWidth(tail) {
			tail = ""
		}
		if n < 0 {
			n = 0
		}
	}
}

// isPrepend reports grapheme "prepend" characters: they glue onto whatever
// follows (padding, the next column), which breaks width math. They are
// vanishingly rare in logs, so they are dropped.
func isPrepend(r rune) bool {
	switch {
	case r < 0x600:
		return false
	case r >= 0x600 && r <= 0x605, r == 0x6dd, r == 0x70f, r == 0x890, r == 0x891, r == 0x8e2, r == 0xd4e,
		r == 0x110bd, r == 0x110cd, r == 0x111c2, r == 0x111c3, r == 0x1193f, r == 0x11941, r == 0x11a3a,
		r >= 0x11a84 && r <= 0x11a89, r == 0x11d46, r == 0x11f02:
		return true
	}
	// The list above can go stale as Unicode adds characters, so also ask the
	// width library: a character that merges with a following letter into a
	// single cluster behaves like a prepend character. Answers are cached.
	if v, ok := prependCache.Load(r); ok {
		return v.(bool)
	}
	one := string(r)
	glues := ansi.StringWidth(one+"a") != ansi.StringWidth(one)+1
	prependCache.Store(r, glues)
	return glues
}

var prependCache sync.Map // rune → bool

// isExtend reports characters that attach to the previous one (combining
// marks, joiners, variation selectors, skin tones).
func isExtend(r rune) bool {
	return unicode.In(r, unicode.Mn, unicode.Me, unicode.Mc) || r == 0x200d || r == 0x200c ||
		(r >= 0xfe00 && r <= 0xfe0f) || (r >= 0x1f3fb && r <= 0x1f3ff) || (r >= 0xe0020 && r <= 0xe007f)
}

// sanitize makes untrusted text (log lines, field values, source names) safe
// to print: escape sequences are removed, tabs and line breaks become spaces
// and any other control characters are dropped. Clean text is returned as is.
func sanitize(s string) string {
	clean := true
	for _, r := range s {
		if isControl(r) {
			clean = false
			break
		}
	}
	if clean {
		return s
	}
	if strings.ContainsAny(s, "\x1b\u009b\u009d\u0090\u009e\u009f") {
		s = ansi.Strip(s)
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\t' || r == '\n' || r == '\r' || r == '\v' || r == '\f':
			return ' '
		case r == utf8.RuneError:
			return '\uFFFD'
		case isControl(r):
			return -1
		}
		return r
	}, s)
}

// fitPlain sanitizes text and truncates or pads it to exactly w cells.
func fitPlain(text string, w int) string {
	if w <= 0 {
		return ""
	}
	// Very long values: only the start can be shown, so do not measure
	// (or sanitize) the rest on every frame.
	cut := false
	if lim := w*8 + 256; len(text) > lim {
		text, cut = clipBytes(text, lim), true
	}
	text = sanitize(text)
	// A leading combining mark would attach to the previous column.
	for len(text) > 0 {
		r, n := utf8.DecodeRuneInString(text)
		if !isExtend(r) {
			break
		}
		text = text[n:]
	}
	// A trailing joiner would glue an emoji onto the next column.
	text = strings.TrimRight(text, "\u200d")
	sw := ansi.StringWidth(text)
	if sw > w || (cut && sw == w) {
		text = truncate(text, w, "…")
		// A wide character cannot be split: pad the cell it leaves.
		return text + strings.Repeat(" ", w-ansi.StringWidth(text))
	}
	if cut {
		text += "…"
		sw++
	}
	if sw > w {
		return truncate(text, w, "")
	}
	return text + strings.Repeat(" ", w-sw)
}

// padStyled pads an already-styled string to w cells with background bg.
func padStyled(s string, w int, bg color.Color) string {
	if w <= 0 {
		return ""
	}
	sw := ansi.StringWidth(s)
	if sw > w {
		s = truncate(s, w, "")
		if sw = ansi.StringWidth(s); sw == w {
			return s
		}
		// A wide character did not fit in the last cell.
	}
	if sw == w {
		return s
	}
	return s + seg(st(), strings.Repeat(" ", w-sw), bg)
}

// foldSameLen lower-cases text rune by rune, keeping every rune's byte
// length, so byte offsets found in the result are valid in text. Runes whose
// lower case has a different length (Ⱥ, the Kelvin sign…) are kept as is.
func foldSameLen(text string) string {
	ascii := true
	for i := 0; i < len(text); i++ {
		if text[i] >= utf8.RuneSelf {
			ascii = false
			break
		}
	}
	if ascii {
		return strings.ToLower(text)
	}
	var b strings.Builder
	b.Grow(len(text))
	for i := 0; i < len(text); {
		r, n := utf8.DecodeRuneInString(text[i:])
		if r == utf8.RuneError && n <= 1 {
			b.WriteString(text[i : i+n])
			i += n
			continue
		}
		if lr := unicode.ToLower(r); lr != r && utf8.RuneLen(lr) == n {
			b.WriteRune(lr)
		} else {
			b.WriteString(text[i : i+n])
		}
		i += n
	}
	return b.String()
}

// span is a byte range [a, b) of a string.
type span struct{ a, b int }

// matchSpans finds the search matches in text as sorted byte ranges (they
// may overlap). limit caps the matches per regular expression.
func matchSpans(text string, words []string, res []*regexp.Regexp, limit int) []span {
	if len(words) == 0 && len(res) == 0 {
		return nil
	}
	lower := foldSameLen(text)
	if len(lower) != len(text) {
		return nil
	}
	var rs []span
	for _, w := range words {
		if w == "" {
			continue
		}
		for i := 0; i < len(lower); {
			j := strings.Index(lower[i:], w)
			if j < 0 {
				break
			}
			rs = append(rs, span{i + j, i + j + len(w)})
			i += j + len(w)
		}
	}
	for _, re := range res {
		for _, loc := range re.FindAllStringIndex(text, limit) {
			if loc[1] > loc[0] {
				rs = append(rs, span{loc[0], loc[1]})
			}
		}
	}
	sort.Slice(rs, func(i, j int) bool { return rs[i].a < rs[j].a })
	return rs
}

// highlight renders plain text (already fitted) with search matches marked.
func highlight(text string, base lipgloss.Style, bg color.Color, words []string, res []*regexp.Regexp) string {
	if len(words) == 0 && len(res) == 0 {
		return seg(base, text, bg)
	}
	return styleSpans(text, 0, len(text), len(text), matchSpans(text, words, res, 20), base, base, bg)
}

// styleSpans renders text[from:to] with the matches rs marked. Bytes before
// split use base, the rest use rest.
func styleSpans(text string, from, to, split int, rs []span, base, rest lipgloss.Style, bg color.Color) string {
	var b strings.Builder
	emit := func(a, c int) {
		if a >= c {
			return
		}
		if a < split {
			b.WriteString(seg(base, text[a:min(c, split)], bg))
		}
		if c > split {
			b.WriteString(seg(rest, text[max(a, split):c], bg))
		}
	}
	pos := from
	for _, r := range rs {
		if r.b <= pos || r.a >= to {
			continue
		}
		r.a, r.b = max(r.a, pos), min(r.b, to)
		emit(pos, r.a)
		b.WriteString(sMatch.Render(text[r.a:r.b]))
		pos = r.b
	}
	emit(pos, to)
	return b.String()
}

func humanCount(n int) string {
	switch {
	case n >= 10_000_000:
		return fmt.Sprintf("%.0fM", float64(n)/1e6)
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 10_000:
		return fmt.Sprintf("%.0fk", float64(n)/1e3)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}
	return fmt.Sprintf("%d", n)
}

// ---------- view ----------

func (m *Model) View() tea.View {
	v := tea.NewView("")
	v.AltScreen = true
	v.MouseMode = tea.MouseModeAllMotion
	v.WindowTitle = "datatui"
	if m.quitting || m.w == 0 || m.h == 0 {
		return v
	}
	m.zones = m.zones[:0]
	if m.splashActive() {
		// The app frame only shows through once the dissolve starts.
		base := ""
		if m.splash.elapsed > splashHold {
			base = m.render()
		}
		v.Content = renderSplash(base, m.w, m.h, m.opts.Version, m.splash.elapsed)
		return v
	}
	v.Content = m.render()
	return v
}

// render draws the app screen: exactly m.h lines.
func (m *Model) render() string {
	if m.w < minWidth || m.h < minHeight {
		return m.renderTooSmall()
	}
	if m.mode == modePicker && m.opts.Picker != nil {
		return fitScreen(m.opts.Picker.view(m), m.w, m.h)
	}
	if m.mode == modeLauncher && m.launcher != nil {
		return m.renderLauncher()
	}

	l := m.layout()
	lines := make([]string, m.h)
	lines[0] = m.renderTop()
	if l.histH > 0 {
		h := m.renderHist(l)
		copy(lines[l.histY:], h)
	}
	lines[l.filterY] = m.renderFilter(l)

	var side, mid, det []string
	if l.sideW > 0 {
		side = m.renderSidebar(l)
	}
	if m.mode == modePatterns {
		mid = m.renderPatterns(l)
	} else {
		mid = m.renderTable(l)
	}
	if l.detailW > 0 {
		det = m.renderDetail(l)
	}
	for i := 0; i < l.mainH; i++ {
		var b strings.Builder
		if side != nil {
			b.WriteString(side[i])
		}
		b.WriteString(mid[i])
		if det != nil {
			b.WriteString(det[i])
		}
		lines[l.mainY+i] = b.String()
	}
	lines[l.statusY] = m.renderStatus()

	base := strings.Join(lines, "\n")
	layers := []*lipgloss.Layer{lipgloss.NewLayer(base)}
	if m.focus == focusFilter && len(m.suggest) > 0 {
		layers = append(layers, m.renderSuggest(l))
	}
	if m.menu != nil {
		layers = append(layers, m.renderMenu())
	}
	if m.palette != nil {
		layers = append(layers, m.renderPalette())
	}
	if m.help {
		layers = append(layers, m.renderHelp())
	}
	if m.prompt != nil {
		layers = append(layers, m.renderPrompt())
	}
	if len(layers) > 1 {
		return fitScreen(lipgloss.NewCompositor(layers...).Render(), m.w, m.h)
	}
	return base
}

// Below this size the layout cannot fit; a short notice is shown instead.
const (
	minWidth  = 30
	minHeight = 8
)

func (m *Model) renderTooSmall() string {
	lines := make([]string, m.h)
	msg := []string{"datatui", "terminal too small", fmt.Sprintf("need %dx%d", minWidth, minHeight)}
	for i := range lines {
		if i < len(msg) {
			lines[i] = fitPlain(msg[i], m.w)
		} else {
			lines[i] = strings.Repeat(" ", m.w)
		}
	}
	return strings.Join(lines, "\n")
}

// ---------- top bar ----------

func (m *Model) renderTop() string {
	bg := cPanel
	var b strings.Builder
	x := 0
	put := func(s string) {
		b.WriteString(s)
		x += ansi.StringWidth(s)
	}
	// Right side first: the title gives way to it on narrow terminals.
	var live string
	switch {
	case m.ended && m.follow:
		live = seg(st().Foreground(cDim).Bold(true), " ■ END ", bg)
	case m.follow:
		blink := time.Now().UnixMilli()/600%2 == 0
		dot := "●"
		if !blink && m.storeStats.Rate > 0 {
			dot = "○"
		}
		live = seg(st().Foreground(cGood).Bold(true), " "+dot+" LIVE ", bg)
	default:
		live = seg(st().Foreground(cMatch).Bold(true), " ❚❚ PAUSED ", bg)
	}
	rate := ""
	if m.storeStats.Rate > 0 {
		rate = seg(sDim, fmt.Sprintf("%s/s ", humanCount(int(m.storeStats.Rate))), bg)
	}
	help := seg(sDim, " ? ", bg)
	right := rate + live + help
	rw := ansi.StringWidth(right)
	tabs := []string{" Logs ", fmt.Sprintf(" Patterns %s ", humanCount(len(m.patRows)))}
	tabsW := 0
	for _, t := range tabs {
		tabsW += ansi.StringWidth(t)
	}

	put(seg(st().Foreground(cBg).Background(cAccent).Bold(true), " datatui ", nil))
	put(seg(sText, " ", bg))
	if m.title != "" {
		room := m.w - x - tabsW - rw - 1 - 2
		if room > 40 {
			room = 40
		}
		if room >= 4 {
			put(seg(sDim, short(m.title, room)+"  ", bg))
		}
	}
	// Tabs.
	for i, t := range tabs {
		active := (i == 0 && m.mode == modeLogs) || (i == 1 && m.mode == modePatterns)
		s := seg(sDim, t, bg)
		if active {
			s = seg(st().Foreground(cText).Bold(true).Underline(true), t, bg)
		}
		if tw := ansi.StringWidth(t); x < m.w {
			if x+tw > m.w {
				tw = m.w - x
			}
			m.addZone(zone{x: x, y: 0, w: tw, h: 1, kind: zModeTab, i: i})
		}
		put(s)
	}
	gap := m.w - x - rw
	if gap < 1 {
		// No room for the right side: leave it out rather than recording
		// clickable zones for labels that are cut off.
		return padStyled(b.String(), m.w, bg)
	}
	put(seg(st(), strings.Repeat(" ", gap), bg))
	liveX := x + ansi.StringWidth(rate)
	m.addZone(zone{x: liveX, y: 0, w: ansi.StringWidth(live), h: 1, kind: zLive})
	m.addZone(zone{x: m.w - 3, y: 0, w: 3, h: 1, kind: zHelp})
	put(right)
	return padStyled(b.String(), m.w, bg)
}

// ---------- histogram ----------

var blocks = []rune(" ▁▂▃▄▅▆▇█")

func (m *Model) renderHist(l layout) []string {
	h := m.stats.hist
	out := make([]string, 3)
	w := l.histW
	m.addZone(zone{x: l.histX, y: l.histY, w: w, h: 2, kind: zHist})
	selA, selB := -1, -1
	if m.drag.kind == dragHist {
		selA, selB = m.drag.x0, m.drag.x1
		if selA > selB {
			selA, selB = selB, selA
		}
	}
	var top, bot strings.Builder
	top.WriteString(" ")
	bot.WriteString(" ")
	for i := 0; i < w; i++ {
		var c, e, wn int
		if i < len(h.total) {
			c, e, wn = h.total[i], h.err[i], h.warn[i]
		}
		lvl := 0
		if h.max > 0 && c > 0 {
			lvl = c * 16 / h.max
			if lvl == 0 {
				lvl = 1
			}
		}
		// Color by how unusual the error share is compared with the whole range,
		// so spikes stand out instead of every bar being tinted.
		col := cAccent
		if c > 0 {
			er := float64(e) / float64(c)
			base := h.errRate
			switch {
			case e > 0 && (er >= 2*base || base == 0) && er >= 0.02:
				col = levelColors[parse.LevelError]
			case e > 0 && er >= 1.4*base:
				col = lipgloss.Color("#c77d9b")
			case wn*8 >= c:
				col = levelColors[parse.LevelWarn]
			}
		}
		var bg color.Color
		if i >= selA && i <= selB {
			bg = cSelFocus
		} else if i == m.histHover {
			bg = cHover
		}
		s := st().Foreground(col)
		lo, hi := lvl, 0
		if lvl > 8 {
			lo, hi = 8, lvl-8
		}
		bot.WriteString(seg(s, string(blocks[lo]), bg))
		top.WriteString(seg(s, string(blocks[hi]), bg))
	}
	out[0] = padStyled(top.String(), m.w, nil)
	out[1] = padStyled(bot.String(), m.w, nil)

	// Axis / info line.
	if h.from.IsZero() {
		out[2] = padStyled(sFaint.Render(" waiting for logs…"), m.w, nil)
		return out
	}
	fmtT := func(t time.Time) string {
		if h.to.Sub(h.from) > 24*time.Hour {
			return t.Local().Format("01-02 15:04")
		}
		if h.to.Sub(h.from) < time.Minute {
			return t.Local().Format("15:04:05.000")
		}
		return t.Local().Format("15:04:05")
	}
	left := sFaint.Render(" " + fmtT(h.from))
	right := sFaint.Render(fmtT(h.to) + " ")
	mid := ""
	switch {
	case selA >= 0:
		a := h.from.Add(time.Duration(selA) * h.step)
		b := h.from.Add(time.Duration(selB+1) * h.step)
		mid = sAccent.Render(fmt.Sprintf("release to zoom  %s → %s", fmtT(a), fmtT(b)))
	case m.histHover >= 0 && m.histHover < len(h.total):
		i := m.histHover
		t := h.from.Add(time.Duration(i) * h.step)
		mid = sText.Render(fmt.Sprintf("%s  %s lines", fmtT(t), humanCount(h.total[i])))
		if h.err[i] > 0 {
			mid += levelStyle(parse.LevelError).Render(fmt.Sprintf("  %s err", humanCount(h.err[i])))
		}
		if h.warn[i] > 0 {
			mid += levelStyle(parse.LevelWarn).Render(fmt.Sprintf("  %s warn", humanCount(h.warn[i])))
		}
		mid += sFaint.Render("  · click to jump, drag to zoom")
	default:
		mid = sFaint.Render(fmt.Sprintf("%s per bar · drag to zoom", roundDur(h.step)))
	}
	from, _ := m.timeBounds()
	if !from.IsZero() {
		reset := sAccent.Render("  ⟲ reset zoom")
		mid += reset
	}
	lw, rw, mw := ansi.StringWidth(left), ansi.StringWidth(right), ansi.StringWidth(mid)
	pad := (m.w - lw - rw - mw) / 2
	if pad < 1 {
		pad = 1
	}
	line := left + strings.Repeat(" ", pad) + mid
	if !from.IsZero() {
		m.addZone(zone{x: ansi.StringWidth(line) - 14, y: l.histY + 2, w: 14, h: 1, kind: zHistReset})
	}
	gap := m.w - ansi.StringWidth(line) - rw
	if gap < 0 {
		gap = 0
	}
	out[2] = padStyled(line+strings.Repeat(" ", gap)+right, m.w, nil)
	return out
}

func roundDur(d time.Duration) string {
	switch {
	case d >= time.Hour:
		return d.Round(time.Minute).String()
	case d >= time.Minute:
		return d.Round(time.Second).String()
	case d >= time.Second:
		return d.Round(100 * time.Millisecond).String()
	case d >= time.Millisecond:
		return d.Round(time.Millisecond).String()
	}
	return d.String()
}

// ---------- filter bar ----------

func (m *Model) renderFilter(l layout) string {
	y := l.filterY
	bg := cBg
	var b strings.Builder
	x := 0
	put := func(s string) {
		b.WriteString(s)
		x += ansi.StringWidth(s)
	}
	icon := " ⌕ "
	if m.focus == focusFilter {
		put(seg(st().Foreground(cAccent).Bold(true), icon, bg))
		txt := m.filter.text
		start := x
		m.scrollFilter(m.w - start)
		for i := m.filterOff; i < len(txt); i++ {
			s := string(filterRune(txt[i]))
			if x+ansi.StringWidth(s) > m.w {
				break
			}
			if i == m.filter.pos {
				put(st().Foreground(cBg).Background(cText).Render(s))
			} else {
				put(seg(sText, s, bg))
			}
		}
		if m.filter.pos >= len(txt) && x < m.w {
			put(st().Foreground(cBg).Background(cText).Render(" "))
		}
		m.addZone(zone{x: start, y: y, w: m.w - start, h: 1, kind: zFilterInput})
		hint := "  enter apply · esc done · tab complete"
		if m.qErr != "" {
			hint = "  ⚠ " + m.qErr
			put(seg(levelStyle(parse.LevelError), hint, bg))
		} else {
			put(seg(sFaint, hint, bg))
		}
		return padStyled(b.String(), m.w, bg)
	}
	if m.qErr != "" {
		// The text in the editor was rejected; the chips show what is in force.
		icon = " ⚠ "
		put(seg(levelStyle(parse.LevelError), icon, bg))
	} else {
		put(seg(sDim, icon, bg))
	}
	m.addZone(zone{x: 0, y: y, w: m.w, h: 1, kind: zFilterInput})
	chip := func(label string, neg bool, key string, i int) {
		cbg := cChip
		fg := cText
		if neg {
			cbg, fg = cChipNeg, lipgloss.Color("#f4b8c4")
		}
		body := seg(st().Foreground(fg), " "+short(label, 60)+" ", cbg)
		cross := seg(st().Foreground(cDim), "× ", cbg)
		bw := ansi.StringWidth(body)
		if key == "term" {
			m.addZone(zone{x: x, y: y, w: bw, h: 1, kind: zChip, key: key, i: i})
		}
		m.addZone(zone{x: x + bw, y: y, w: 2, h: 1, kind: zChipRemove, key: key, i: i})
		put(body + cross + seg(st(), " ", bg))
	}
	any := false
	for i, t := range m.terms() {
		label := t
		if strings.HasPrefix(t, "time>") || strings.HasPrefix(t, "time<") {
			if tm, ok := parseTermTime(strings.TrimLeft(t[4:], "<>=")); ok {
				label = t[:strings.IndexAny(t, "0123456789")] + tm.Format("15:04:05")
			}
		}
		chip(strings.TrimPrefix(label, "-"), strings.HasPrefix(t, "-"), "term", i)
		any = true
	}
	if len(m.onlyPat) > 0 {
		for id := range m.onlyPat {
			t := ""
			if int(id) < len(m.templates) {
				t = m.templates[id]
			}
			chip("pattern: "+short(t, 30), false, "pat-only", 0)
		}
		any = true
	}
	if n := countTrue(m.hiddenPat); n > 0 {
		chip(hiddenLabel(n, "pattern"), true, "pat-hidden", 0)
		any = true
	}
	if n := countTrueS(m.hiddenSrc); n > 0 {
		chip(hiddenLabel(n, "source"), true, "src-hidden", 0)
		any = true
	}
	if !any {
		put(seg(sFaint, "press / to filter   e.g.  level:error   user=42   -msg:health   latency>500   /time.?out/", bg))
	} else {
		clr := seg(sDim, " ✕ clear ", bg)
		cw := ansi.StringWidth(clr)
		if x+cw < m.w {
			put(seg(st(), strings.Repeat(" ", m.w-x-cw), bg))
			m.addZone(zone{x: x, y: y, w: cw, h: 1, kind: zClearAll})
			put(clr)
		}
	}
	return padStyled(b.String(), m.w, bg)
}

// filterTextX is where the filter text starts while editing (after " ⌕ ").
const filterTextX = 3

// filterRune is how a rune of the filter text is drawn.
func filterRune(r rune) rune {
	if isControl(r) {
		return '?'
	}
	return r
}

func runeCells(r rune) int { return ansi.StringWidth(string(filterRune(r))) }

func runesCells(rs []rune) int {
	n := 0
	for _, r := range rs {
		n += runeCells(r)
	}
	return n
}

// scrollFilter adjusts filterOff, the first rune shown while editing, so the
// cursor stays inside avail cells: the view scrolls sideways with it.
func (m *Model) scrollFilter(avail int) {
	txt, pos := m.filter.text, m.filter.pos
	if pos > len(txt) {
		pos = len(txt)
	}
	if m.filterOff > pos {
		m.filterOff = pos
	}
	if m.filterOff < 0 {
		m.filterOff = 0
	}
	cur := 1 // the cursor block past the end
	if pos < len(txt) {
		cur = runeCells(txt[pos])
	}
	w := runesCells(txt[m.filterOff:pos])
	for m.filterOff < pos && w+cur > avail {
		w -= runeCells(txt[m.filterOff])
		m.filterOff++
	}
	// When the text got shorter, show as much of its start as still fits.
	tail := runesCells(txt[m.filterOff:])
	if pos >= len(txt) {
		tail++
	}
	for m.filterOff > 0 && tail+runeCells(txt[m.filterOff-1]) <= avail {
		m.filterOff--
		tail += runeCells(txt[m.filterOff])
	}
}

// filterPosAt maps a cell offset in the filter text (as drawn) to a rune
// index: wide characters take two cells and the view may be scrolled.
func (m *Model) filterPosAt(cx int) int {
	txt := m.filter.text
	if cx < 0 {
		return m.filterOff
	}
	acc := 0
	for i := m.filterOff; i < len(txt); i++ {
		cw := runeCells(txt[i])
		if cx < acc+cw || (cw == 0 && cx == acc) {
			return i
		}
		acc += cw
	}
	return len(txt)
}

func countTrue(mp map[int32]bool) int {
	n := 0
	for _, v := range mp {
		if v {
			n++
		}
	}
	return n
}

func countTrueS(mp map[string]bool) int {
	n := 0
	for _, v := range mp {
		if v {
			n++
		}
	}
	return n
}

func (m *Model) renderSuggest(l layout) *lipgloss.Layer {
	x := filterTextX
	if ws := m.filter.wordStart(); ws > m.filterOff {
		x += runesCells(m.filter.text[m.filterOff:ws])
	}
	y := l.filterY + 1
	w := 10
	for _, s := range m.suggest {
		if n := ansi.StringWidth(s.label) + ansi.StringWidth(s.hint) + 4; n > w {
			w = n
		}
	}
	if w > 60 {
		w = 60
	}
	if w > m.w {
		w = m.w
	}
	if x+w > m.w {
		x = m.w - w
	}
	var rows []string
	for i, s := range m.suggest {
		if y+i >= m.h-1 {
			break // keep the status bar visible on short terminals
		}
		bg := cPanel
		if i == m.suggestSel {
			bg = cSelFocus
		}
		lbl := fitPlain(" "+s.label, w-ansi.StringWidth(s.hint)-2)
		row := seg(sText, lbl, bg) + seg(sFaint, " "+s.hint+" ", bg)
		rows = append(rows, padStyled(row, w, bg))
		m.addZone(zone{x: x, y: y + i, w: w, h: 1, kind: zSuggest, i: i})
	}
	return lipgloss.NewLayer(strings.Join(rows, "\n")).X(x).Y(y).Z(2)
}

// ---------- sidebar ----------

type sideItem struct {
	kind     zoneKind
	key, val string
	label    string
	count    int
	header   bool
}

func (m *Model) buildSidebar() []sideItem {
	var items []sideItem
	if len(m.storeStats.Sources) > 1 {
		items = append(items, sideItem{header: true, label: "SOURCES"})
		for _, s := range m.storeStats.Sources {
			items = append(items, sideItem{kind: zSidebarSource, key: s.Name, label: s.Name, count: m.stats.sources[s.Name]})
		}
	}
	items = append(items, sideItem{header: true, label: "LEVELS"})
	hasLevel := false
	for lv := parse.LevelFatal; lv >= parse.LevelTrace; lv-- {
		if m.storeStats.Levels[lv] == 0 {
			continue
		}
		hasLevel = true
		items = append(items, sideItem{kind: zSidebarLevel, key: lv.Name(), label: lv.Name(), count: m.stats.levels[lv]})
	}
	hints := m.roleHints()
	for _, h := range hints {
		items = append(items, sideItem{kind: zSidebarHint, key: h.key, val: h.role.String(), label: h.label()})
	}
	if !hasLevel && len(hints) == 0 {
		items = items[:len(items)-1]
	}
	if len(m.stats.fields) > 0 {
		items = append(items, sideItem{header: true, label: "FIELDS"})
		for _, f := range m.stats.fields {
			items = append(items, sideItem{kind: zSidebarField, key: f.Key, label: f.Key, count: f.Present})
			if m.expanded[f.Key] {
				for _, v := range f.Top {
					items = append(items, sideItem{kind: zSidebarValue, key: f.Key, val: v.Value, label: v.Value, count: v.Count})
				}
			}
		}
	}
	return items
}

func (m *Model) renderSidebar(l layout) []string {
	w := l.sideW - 1
	out := make([]string, l.mainH)
	items := m.buildSidebar()
	focused := m.focus == focusSidebar
	maxScroll := len(items) - l.mainH
	if maxScroll < 0 {
		maxScroll = 0
	}
	// Bring the selection into view when it moved (not on every frame, or
	// the mouse wheel could never scroll away from it).
	if focused && m.sideSel != m.sideSeen {
		if m.sideSel < m.sideScroll {
			m.sideScroll = m.sideSel
		}
		if m.sideSel >= m.sideScroll+l.mainH {
			m.sideScroll = m.sideSel - l.mainH + 1
		}
		m.sideSeen = m.sideSel
	}
	if m.sideScroll > maxScroll {
		m.sideScroll = maxScroll
	}
	srcIdx := map[string]int{}
	for i, s := range m.storeStats.Sources {
		srcIdx[s.Name] = i
	}
	sample := m.stats.sampled
	split := seg(st().Foreground(cBorder), "│", nil)
	// The faded logo sits in the bottom-left corner when the sidebar has
	// room to spare below its last item (and two blank rows above it). It is
	// drawn only once the terminal's placement has its size (see logoUpdate).
	var logo []string
	logoTop := -1
	if m.opts.Logo {
		m.logoWant = cornerLogoSize(w, l.mainH-(len(items)-m.sideScroll))
		if m.logoFirst.IsZero() && m.logoWant != (logoSize{}) {
			m.logoFirst = time.Now()
		}
		if m.logoWant != (logoSize{}) && m.logoWant == m.logoPlaced && !m.logoBusy && !m.logoGone {
			logo = logoRows(m.logoWant)
			logoTop = l.mainH - len(logo)
		}
	}
	for row := 0; row < l.mainH; row++ {
		i := m.sideScroll + row
		y := l.mainY + row
		m.addZone(zone{x: l.sideW - 1, y: y, w: 1, h: 1, kind: zSidebarSplit})
		if i >= len(items) {
			if logoTop >= 0 && row >= logoTop {
				out[row] = " " + logo[row-logoTop] + strings.Repeat(" ", w-1-m.logoWant.cols) + split
				continue
			}
			out[row] = strings.Repeat(" ", w) + split
			continue
		}
		it := items[i]
		var bg color.Color
		if i == m.sideSel && focused {
			bg = cSelFocus
		}
		var line string
		switch {
		case it.header:
			line = seg(sHeader, fitPlain(" "+it.label, w), bg)
		case it.kind == zSidebarSource:
			box := "■"
			fg := sourceColor(srcIdx[it.key])
			if m.hiddenSrc[it.key] {
				box = "□"
				fg = cFaint
			}
			cnt := humanCount(it.count)
			name := fitPlain(" "+m.shortSrc(it.label), w-4-len(cnt))
			line = seg(st().Foreground(fg), " "+box, bg) + seg(sText, name, bg) + seg(sFaint, " "+cnt+" ", bg)
			m.addZone(zone{x: 0, y: y, w: w, h: 1, kind: zSidebarSource, key: it.key, i: i})
		case it.kind == zSidebarLevel:
			lv := parse.ParseLevel(it.key)
			total := 0
			for _, c := range m.stats.levels {
				total += c
			}
			cnt := humanCount(it.count)
			barW := w - 12 - len(cnt)
			if barW < 0 {
				barW = 0
			}
			fill := 0
			if total > 0 {
				fill = it.count * barW / total
				if fill == 0 && it.count > 0 {
					fill = 1
				}
				if fill > barW {
					fill = barW // narrow sidebar: no room for a bar
				}
			}
			line = seg(levelStyle(lv), fitPlain(" "+it.label, 8), bg) +
				seg(st().Foreground(levelColors[lv]), strings.Repeat("━", fill), bg) +
				seg(sFaint, strings.Repeat("─", barW-fill), bg) +
				seg(sDim, " "+cnt, bg)
			m.addZone(zone{x: 0, y: y, w: w, h: 1, kind: zSidebarLevel, key: it.key, i: i})
		case it.kind == zSidebarField:
			arrow := "▸"
			if m.expanded[it.key] {
				arrow = "▾"
			}
			pct := ""
			if sample > 0 {
				pct = fmt.Sprintf("%d%%", it.count*100/sample)
			}
			col := "◻"
			colStyle := sFaint
			if m.hasColumn(it.key) {
				col, colStyle = "◼", sAccent
			}
			name := fitPlain(" "+arrow+" "+it.label, w-len(pct)-4)
			line = seg(sKey, name, bg) + seg(sFaint, " "+pct+" ", bg) + seg(colStyle, col, bg)
			m.addZone(zone{x: 0, y: y, w: w - 2, h: 1, kind: zSidebarField, key: it.key, i: i})
			m.addZone(zone{x: w - 2, y: y, w: 2, h: 1, kind: zSidebarColumn, key: it.key, i: i})
		case it.kind == zSidebarHint:
			lbl := it.label
			if ansi.StringWidth(lbl)+5 > w {
				lbl = roleHint{roleByName(it.val), it.key}.shortLabel()
			}
			line = seg(sAccent, fitPlain(" ? "+lbl, w-2), bg) + seg(sDim, " ×", bg)
			m.addZone(zone{x: 0, y: y, w: w - 2, h: 1, kind: zSidebarHint, key: it.key, val: it.val, i: i})
			m.addZone(zone{x: w - 2, y: y, w: 2, h: 1, kind: zSidebarHintClose, key: it.key, val: it.val, i: i})
		case it.kind == zSidebarValue:
			cnt := humanCount(it.count)
			val := it.label
			if val == "" {
				val = `""`
			}
			name := fitPlain("    "+val, w-len(cnt)-1)
			line = seg(sText, name, bg) + seg(sFaint, " "+cnt, bg)
			m.addZone(zone{x: 0, y: y, w: w, h: 1, kind: zSidebarValue, key: it.key, val: it.val, i: i})
		}
		out[row] = padStyled(line, w, bg) + split
	}
	return out
}

// ---------- table ----------

type col struct {
	key   string
	title string
	x, w  int
}

func (m *Model) tableCols(w int) []col {
	cols := []col{{key: "time", title: "TIME", w: 12}, {key: "level", title: "LVL", w: 3}}
	if len(m.storeStats.Sources) > 1 {
		sw := 6
		for _, s := range m.storeStats.Sources {
			if n := ansi.StringWidth(m.shortSrc(s.Name)); n > sw {
				sw = n
			}
		}
		if sw > 22 {
			sw = 22
		}
		cols = append(cols, col{key: "source", title: "SOURCE", w: sw})
	}
	maxLen := map[string]int{}
	for _, f := range m.stats.fields {
		maxLen[f.Key] = f.MaxLen
	}
	for _, c := range m.columns {
		cw := maxLen[c]
		if n := ansi.StringWidth(c); n > cw {
			cw = n
		}
		if cw > 24 {
			cw = 24
		}
		if cw < 3 {
			cw = 3
		}
		cols = append(cols, col{key: c, title: strings.ToUpper(c), w: cw})
	}
	x := 0
	for i := range cols {
		cols[i].x = x
		x += cols[i].w + 1
	}
	msgW := w - x - 1
	if msgW < 30 {
		// Not enough room: drop extra columns from the right.
		for len(cols) > 2 && msgW < 30 {
			last := cols[len(cols)-1]
			cols = cols[:len(cols)-1]
			msgW += last.w + 1
			x -= last.w + 1
		}
	}
	cols = append(cols, col{key: "msg", title: "MESSAGE", x: x, w: msgW})
	return cols
}

func (m *Model) columnAt(sx int) string {
	l := m.layout()
	x := sx - l.tableX - 1
	for _, c := range m.tableCols(l.tableW) {
		if x >= c.x && x < c.x+c.w+1 {
			return c.key
		}
	}
	return "msg"
}

func (m *Model) renderTable(l layout) []string {
	out := make([]string, l.mainH)
	w := l.tableW
	cols := m.tableCols(w)
	rows := l.mainH - 1
	vw := m.msgViewWidth(cols, rows)
	lines, off := m.msgLines(cols, rows, m.hscroll, false)
	m.hoff = off
	// Header.
	var hb strings.Builder
	hb.WriteString(" ")
	for _, c := range cols {
		if c.key == "msg" && off > 0 && c.w > len(c.title)+8 {
			// Say how far the column is scrolled, and how to get back.
			hint := fmt.Sprintf("  ‹ scrolled %d · 0 resets", off)
			hb.WriteString(seg(sHeader, c.title, nil) + seg(sFaint, fitPlain(hint, c.w-len(c.title)), nil) + " ")
			continue
		}
		hb.WriteString(seg(sHeader, fitPlain(c.title, c.w), nil) + " ")
		if c.key != "time" && c.key != "level" && c.key != "msg" && c.key != "source" {
			m.addZone(zone{x: l.tableX + 1 + c.x, y: l.mainY, w: c.w, h: 1, kind: zTableHeader, key: c.key})
		}
	}
	out[0] = padStyled(hb.String(), w, nil)

	v := m.st.Snapshot()
	words, res := m.query.Highlights()
	srcIdx := map[string]int{}
	for i, s := range m.storeStats.Sources {
		srcIdx[s.Name] = i
	}
	if len(m.matches) == 0 {
		msg := "no logs yet — waiting for input…"
		if m.filtering {
			msg = "filtering…"
		} else if v.End > v.First {
			msg = "nothing matches the filter  ·  C clears all filters"
		}
		for i := 1; i < l.mainH; i++ {
			out[i] = strings.Repeat(" ", w)
		}
		if l.mainH > 3 {
			out[3] = padStyled(sFaint.Render(fitPlain("   "+msg, w)), w, nil)
		}
		return out
	}
	for r := 0; r < rows; r++ {
		idx := m.top + r
		y := l.mainY + 1 + r
		if idx >= len(m.matches) {
			out[r+1] = strings.Repeat(" ", w)
			continue
		}
		e := v.At(m.matches[idx])
		if e == nil {
			out[r+1] = strings.Repeat(" ", w)
			continue
		}
		var bg color.Color
		switch {
		case idx == m.cursor && m.focus == focusTable:
			bg = cSelFocus
		case idx == m.cursor:
			bg = cSel
		case idx == m.hoverRow:
			bg = cHover
		}
		m.addZone(zone{x: l.tableX, y: y, w: w, h: 1, kind: zTableRow, i: idx})
		var b strings.Builder
		marker := " "
		if idx == m.cursor {
			marker = "▌"
		}
		b.WriteString(seg(st().Foreground(cAccent), marker, bg))
		for _, c := range cols {
			var cell string
			switch c.key {
			case "time":
				ts := e.Time.Local().Format("15:04:05.000")
				sty := sDim
				if !e.HasTime {
					sty = sFaint
				}
				cell = seg(sty, fitPlain(ts, c.w), bg)
			case "level":
				cell = seg(levelStyle(e.Level), fitPlain(e.Level.Short(), c.w), bg)
			case "source":
				cell = seg(st().Foreground(sourceColor(srcIdx[e.Source])), fitPlain(m.shortSrc(e.Source), c.w), bg)
			case "msg":
				base := sText
				if e.Level >= parse.LevelError {
					base = st().Foreground(lipgloss.Color("#f2c4cc"))
				}
				ml := lines[r]
				cell = renderMsgWindow(ml, off, vw, base, bg, msgSpans(ml, words, res))
			default:
				val, _ := e.Get(c.key)
				cell = highlight(fitPlain(val, c.w), st().Foreground(lipgloss.Color("#a9b1d6")), bg, words, res)
			}
			b.WriteString(cell)
			b.WriteString(seg(st(), " ", bg))
		}
		out[r+1] = padStyled(b.String(), w, bg)
	}
	// Scrollbar on the right edge.
	if n := len(m.matches); n > rows && rows > 2 {
		thumb := rows * rows / n
		if thumb < 1 {
			thumb = 1
		}
		pos := 0
		if n-rows > 0 {
			pos = m.top * (rows - thumb) / (n - rows)
		}
		for r := 0; r < rows; r++ {
			ch := sFaint.Render("│")
			if r >= pos && r < pos+thumb {
				ch = sDim.Render("┃")
			}
			// Re-pad after cutting: truncation can take more than asked.
			out[r+1] = padStyled(out[r+1], w-1, nil) + ch
		}
	}
	return out
}

// ---------- detail ----------

func (m *Model) renderDetail(l layout) []string {
	w := l.detailW - 1
	out := make([]string, l.mainH)
	focused := m.focus == focusDetail
	border := seg(st().Foreground(cBorder), "│", nil)
	e := m.selected()

	type dline struct {
		s     string
		field int // -1 if not a field line
	}
	var lines []dline
	add := func(s string, f int) { lines = append(lines, dline{s, f}) }
	title := " DETAIL"
	add(padStyled(sTitle.Render(title)+sFaint.Render("   enter: only · -: hide · c: column · y: copy"), w-2, nil)+sDim.Render(" ×"), -1)
	m.addZone(zone{x: l.detailX + w - 1, y: l.mainY, w: 2, h: 1, kind: zDetailClose})
	if e == nil {
		add(sFaint.Render(" nothing selected"), -1)
	} else {
		ts := e.Time.Local().Format("2006-01-02 15:04:05.000000 MST")
		if !e.HasTime {
			ts += "  (arrival)"
		}
		tsLine := " " + sDim.Render(ts)
		if k := e.RoleKey(parse.RoleTime); k != "" {
			tsLine += sFaint.Render("  ← " + short(k, w/3))
		}
		add(tsLine, -1)
		parsed := detailParsed(e)
		add("", -1)
		fields := m.detailFields()
		kw := 6
		for _, f := range fields {
			if n := ansi.StringWidth(f.Key); n > kw {
				kw = n
			}
		}
		if kw > w/3 {
			kw = w / 3
		}
		vw := w - kw - 3
		if vw < 8 {
			vw = 8
		}
		for i, f := range fields {
			var bg color.Color
			if focused && i == m.detailSel {
				bg = cSelFocus
			}
			val := sanitize(clipBytes(f.Value, vw*maxDetailLines*4+64))
			if val == "" {
				val = `""`
			}
			// Where a parsed level or message came from ("← sev"), when
			// that is not a field of the same name.
			from, wrapW := "", vw
			if r := synthRole(f.Key); i < parsed && r != parse.RoleNone {
				if k := e.RoleKey(r); k != "" && k != f.Key {
					from = " ← " + short(k, vw/3)
					if vw-ansi.StringWidth(from) >= 8 {
						wrapW = vw - ansi.StringWidth(from)
					} else {
						from = ""
					}
				}
			}
			wrapped := strings.Split(ansi.Hardwrap(ansi.Wordwrap(val, wrapW, " ,;/"), wrapW, true), "\n")
			maxL := 6
			if f.Key == "msg" {
				maxL = maxDetailLines
			}
			if len(wrapped) > maxL {
				wrapped = append(wrapped[:maxL-1], "…")
			}
			vs := sText
			switch f.Key {
			case "level":
				vs = levelStyle(parse.ParseLevel(f.Value))
			case "msg":
				vs = sBold
			}
			for j, wl := range wrapped {
				k := ""
				if j == 0 {
					k = f.Key
				}
				line := seg(sKey, " "+fitPlain(k, kw)+"  ", bg)
				if j == 0 && from != "" {
					line += seg(vs, fitPlain(wl, wrapW), bg) + seg(sFaint, from, bg)
				} else {
					line += seg(vs, fitPlain(wl, vw), bg)
				}
				add(padStyled(line, w, bg), i)
			}
		}
		// Raw line (pretty JSON when it is small enough). Huge lines are cut;
		// the header says so, and Y still copies the whole line.
		raw, title := e.Raw, "RAW"
		js := e.JSON()
		if js != "" {
			raw, title = js, "RAW JSON"
		}
		hdr := " " + sHeader.Render(title)
		if len(raw) > rawLimit {
			hdr += sFaint.Render(fmt.Sprintf("  first %s of %s bytes · Y copies all", humanCount(rawLimit), humanCount(len(raw))))
		}
		add("", -1)
		add(hdr, -1)
		var buf bytes.Buffer
		if js != "" && len(js) <= rawLimit && json.Indent(&buf, []byte(js), " ", "  ") == nil {
			for _, jl := range strings.Split(buf.String(), "\n") {
				for _, wl := range strings.Split(ansi.Hardwrap(sanitize(jl), w-1, true), "\n") {
					add(" "+colorJSON(wl), -1)
				}
			}
		} else {
			for _, wl := range strings.Split(ansi.Hardwrap(sanitize(clipBytes(raw, rawLimit)), w-1, true), "\n") {
				add(" "+sDim.Render(wl), -1)
			}
		}
	}
	maxScroll := len(lines) - l.mainH
	if maxScroll < 0 {
		maxScroll = 0
	}
	if focused && m.detailSel != m.detSeen {
		// Bring the selected field into view when it moved.
		m.detSeen = m.detailSel
		for i, dl := range lines {
			if dl.field == m.detailSel {
				if i < m.detailScroll+1 {
					m.detailScroll = i - 1
				}
				if i >= m.detailScroll+l.mainH {
					m.detailScroll = i - l.mainH + 1
				}
				break
			}
		}
	}
	if m.detailScroll > maxScroll {
		m.detailScroll = maxScroll
	}
	if m.detailScroll < 0 {
		m.detailScroll = 0
	}
	for r := 0; r < l.mainH; r++ {
		y := l.mainY + r
		m.addZone(zone{x: l.detailX, y: y, w: 1, h: 1, kind: zDetailSplit})
		i := r
		if r > 0 {
			i = r + m.detailScroll
		}
		if i >= len(lines) {
			out[r] = border + strings.Repeat(" ", w)
			continue
		}
		dl := lines[i]
		if dl.field >= 0 {
			m.addZone(zone{x: l.detailX + 1, y: y, w: w, h: 1, kind: zDetailField, i: dl.field})
		}
		out[r] = border + padStyled(dl.s, w, nil)
	}
	return out
}

var jsonKeyRe = regexp.MustCompile(`^(\s*)("(?:[^"\\]|\\.)*")(:\s*)(.*)$`)

func colorJSON(line string) string {
	if mm := jsonKeyRe.FindStringSubmatch(line); mm != nil {
		return mm[1] + sKey.Render(mm[2]) + sFaint.Render(mm[3]) + colorJSONValue(mm[4])
	}
	return colorJSONValue(line)
}

func colorJSONValue(v string) string {
	t := strings.TrimRight(v, ",")
	switch {
	case strings.HasPrefix(t, "\""):
		return st().Foreground(lipgloss.Color("#9ece6a")).Render(v)
	case t == "true" || t == "false" || t == "null":
		return st().Foreground(lipgloss.Color("#ff9e64")).Render(v)
	case len(t) > 0 && (t[0] >= '0' && t[0] <= '9' || t[0] == '-'):
		return st().Foreground(lipgloss.Color("#e0af68")).Render(v)
	}
	return sFaint.Render(v)
}

// ---------- patterns ----------

func (m *Model) renderPatterns(l layout) []string {
	out := make([]string, l.mainH)
	w := l.tableW
	total := 0
	for _, p := range m.patRows {
		total += p.count
	}
	hdr := fmt.Sprintf(" PATTERNS  %d message shapes in %s lines", len(m.patRows), humanCount(total))
	out[0] = padStyled(sHeader.Render(hdr)+sFaint.Render("   click/enter: show only · x: hide as noise"), w, nil)
	rows := l.mainH - 1
	if m.patSel != m.patSeen {
		if m.patSel < m.patTop {
			m.patTop = m.patSel
		}
		if m.patSel >= m.patTop+rows {
			m.patTop = m.patSel - rows + 1
		}
		m.patSeen = m.patSel
	}
	if m.patTop > len(m.patRows)-rows {
		m.patTop = len(m.patRows) - rows
	}
	if m.patTop < 0 {
		m.patTop = 0
	}
	barW := 12
	for r := 0; r < rows; r++ {
		i := m.patTop + r
		y := l.mainY + 1 + r
		if i >= len(m.patRows) {
			out[r+1] = strings.Repeat(" ", w)
			continue
		}
		p := m.patRows[i]
		var bg color.Color
		switch {
		case i == m.patSel && m.focus == focusTable:
			bg = cSelFocus
		case i == m.patSel:
			bg = cSel
		case i == m.hoverRow:
			bg = cHover
		}
		hidden := m.hiddenPat[p.id]
		m.addZone(zone{x: l.tableX, y: y, w: w - 4, h: 1, kind: zPatRow, i: i})
		m.addZone(zone{x: l.tableX + w - 4, y: y, w: 4, h: 1, kind: zPatHide, i: i})
		cnt := fmt.Sprintf("%8s", humanCount(p.count))
		fill := 0
		if total > 0 {
			fill = p.count * barW / total
			if fill == 0 && p.count > 0 {
				fill = 1
			}
		}
		pct := 0.0
		if total > 0 {
			pct = float64(p.count) * 100 / float64(total)
		}
		var b strings.Builder
		b.WriteString(seg(sText, cnt, bg))
		b.WriteString(seg(sFaint, fmt.Sprintf(" %5.1f%% ", pct), bg))
		b.WriteString(seg(sAccent, strings.Repeat("█", fill), bg))
		b.WriteString(seg(sFaint, strings.Repeat("░", barW-fill)+" ", bg))
		tw := w - 8 - 8 - barW - 1 - 5
		tmpl := fitPlain(p.tmpl, tw)
		base := sText
		if hidden {
			base = sFaint.Strikethrough(true)
		}
		// Color wildcards.
		parts := strings.Split(tmpl, "<*>")
		for j, part := range parts {
			b.WriteString(seg(base, part, bg))
			if j < len(parts)-1 {
				b.WriteString(seg(st().Foreground(cAccent2), "<*>", bg))
			}
		}
		line := padStyled(b.String(), w-4, bg)
		btn := " ⊘ "
		bs := sFaint
		if hidden {
			btn, bs = " ↺ ", sAccent
		}
		out[r+1] = line + seg(bs, btn, bg) + seg(st(), " ", bg)
	}
	return out
}

// ---------- status bar ----------

func (m *Model) renderStatus() string {
	bg := cPanel
	y := m.h - 1
	var left string
	if m.toast != "" && time.Since(m.toastAt) < 4*time.Second {
		sty := sAccent
		if m.toastErr {
			sty = levelStyle(parse.LevelError)
		}
		left = seg(sty, " "+short(m.toast, m.w-1), bg)
	} else {
		total := m.st.Snapshot().End
		if total < len(m.matches) {
			total = len(m.matches)
		}
		s := fmt.Sprintf(" %s lines · %s shown", humanCount(total), humanCount(len(m.matches)))
		if m.filtering {
			s += " · filtering…"
		} else if m.filterTook > 50*time.Millisecond {
			s += fmt.Sprintf(" · filter %s", m.filterTook.Round(time.Millisecond))
		}
		if m.storeStats.Dropped > 0 {
			s += fmt.Sprintf(" · %s oldest dropped", humanCount(m.storeStats.Dropped))
		}
		if len(m.matches) > 0 && !m.follow {
			s += fmt.Sprintf(" · row %s", humanCount(m.cursor+1))
		}
		left = seg(sDim, s, bg)
	}
	hints := []struct{ key, label, id string }{
		{"/", "filter", "filter"},
		{"p", "patterns", "patterns"},
		{"f", "follow", "follow"},
		{"e", "next error", "nexterr"},
		{"^p", "commands", ""},
		{"?", "help", "help"},
	}
	var right strings.Builder
	var zs []zone
	x := 0
	for _, h := range hints {
		k := seg(st().Foreground(cAccent).Bold(true), " "+h.key, bg)
		lbl := seg(sDim, " "+h.label+" ", bg)
		ww := ansi.StringWidth(k) + ansi.StringWidth(lbl)
		zs = append(zs, zone{x: x, w: ww, key: h.id})
		x += ww
		right.WriteString(k + lbl)
	}
	rs := right.String()
	rw := ansi.StringWidth(rs)
	lw := ansi.StringWidth(left)
	if lw+rw >= m.w {
		return padStyled(left, m.w, bg)
	}
	off := m.w - rw
	for _, z := range zs {
		z.x += off
		z.y = y
		z.h = 1
		z.kind = zStatusHint
		if z.key == "" {
			z.kind = zNone
		}
		m.addZone(z)
	}
	return left + seg(st(), strings.Repeat(" ", m.w-lw-rw), bg) + rs
}

// ---------- overlay boxes ----------

func box(title string, rows []string, w int) string {
	bc := st().Foreground(cBorder).Background(cPanel)
	var b strings.Builder
	t := ""
	if title != "" {
		t = " " + short(title, w-4) + " "
	}
	b.WriteString(bc.Render("╭") + seg(sTitle, t, cPanel) + bc.Render(strings.Repeat("─", w-ansi.StringWidth(t))+"╮") + "\n")
	for _, r := range rows {
		b.WriteString(bc.Render("│") + padStyled(r, w, cPanel) + bc.Render("│") + "\n")
	}
	b.WriteString(bc.Render("╰" + strings.Repeat("─", w) + "╯"))
	return b.String()
}

// window returns the first index of a list of n items shown in rows lines
// so that sel stays visible.
func window(n, rows, sel int) int {
	if rows <= 0 || n <= rows {
		return 0
	}
	top := sel - rows + 1
	if top < 0 {
		top = 0
	}
	if top > n-rows {
		top = n - rows
	}
	return top
}

func (m *Model) renderMenu() *lipgloss.Layer {
	mn := m.menu
	w := 20
	for _, it := range mn.items {
		if n := ansi.StringWidth(it.label) + 6; n > w {
			w = n
		}
	}
	if w > m.w-4 {
		w = m.w - 4
	}
	vis := len(mn.items)
	if vis > m.h-2 {
		vis = m.h - 2
	}
	x, y := mn.x, mn.y
	if x+w+2 > m.w {
		x = m.w - w - 2
	}
	if y+vis+2 > m.h {
		y = m.h - vis - 2
	}
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	first := window(len(mn.items), vis, mn.sel)
	var rows []string
	for i := first; i < first+vis && i < len(mn.items); i++ {
		it := mn.items[i]
		bg := cPanel
		if i == mn.sel {
			bg = cSelFocus
		}
		num := ""
		if i < 9 {
			num = fmt.Sprintf("%d", i+1)
		}
		rows = append(rows, padStyled(seg(sFaint, " "+num+" ", bg)+seg(sText, fitPlain(it.label, w-4), bg), w, bg))
		m.addZone(zone{x: x + 1, y: y + len(rows), w: w, h: 1, kind: zMenuItem, i: i})
	}
	return lipgloss.NewLayer(box(mn.title, rows, w)).X(x).Y(y).Z(5)
}

func (m *Model) renderPalette() *lipgloss.Layer {
	w := 56
	if w > m.w-4 {
		w = m.w - 4
	}
	acts := m.paletteMatches()
	in := m.palette.in.String()
	rows := []string{seg(sAccent, " › ", cPanel) + seg(sText, short(in, w-4), cPanel) + st().Background(cText).Render(" "), ""}
	list := 14
	y := 3
	if list+len(rows)+2+y > m.h {
		y = 0
		list = m.h - len(rows) - 2
	}
	if list < 1 {
		list = 1
	}
	x := (m.w - w - 2) / 2
	first := window(len(acts), list, m.palette.sel)
	for i := first; i < first+list && i < len(acts); i++ {
		a := acts[i]
		bg := cPanel
		if i == m.palette.sel {
			bg = cSelFocus
		}
		k := a.keys
		row := seg(sText, fitPlain(" "+a.label, w-len(k)-2), bg) + seg(sFaint, k+" ", bg)
		rows = append(rows, padStyled(row, w, bg))
		m.addZone(zone{x: x + 1, y: y + len(rows), w: w, h: 1, kind: zPaletteItem, i: i})
	}
	return lipgloss.NewLayer(box("Commands", rows, w)).X(x).Y(y).Z(6)
}

func (m *Model) renderHelp() *lipgloss.Layer {
	w := 64
	if w > m.w-4 {
		w = m.w - 4
	}
	var rows []string
	for _, h := range helpText {
		switch {
		case h[0] == "" && h[1] == "":
			rows = append(rows, "")
		case h[1] == "":
			rows = append(rows, seg(sHeader, " "+h[0], cPanel))
		default:
			rows = append(rows, seg(sAccent, " "+fitPlain(h[0], 20), cPanel)+seg(sText, " "+h[1], cPanel))
		}
	}
	rows = append(rows, "", seg(sFaint, " press any key to close", cPanel))
	if max := m.h - 2; len(rows) > max {
		// Not enough room: keep what fits and say how to close.
		rows = append(rows[:max-1], seg(sFaint, " … (enlarge the terminal for more) · any key closes", cPanel))
	}
	x := (m.w - w - 2) / 2
	y := (m.h - len(rows) - 2) / 2
	if y < 0 {
		y = 0
	}
	return lipgloss.NewLayer(box("datatui — help", rows, w)).X(x).Y(y).Z(7)
}

// clipScreen enables fitScreen; tests turn it off to catch overlays that
// would overflow.
var clipScreen = true

// fitScreen forces content to exactly h lines of at most w cells, so the
// terminal never scrolls or wraps whatever the overlays did.
func fitScreen(content string, w, h int) string {
	if !clipScreen {
		return content
	}
	lines := strings.Split(content, "\n")
	if len(lines) > h {
		lines = lines[:h]
	}
	for i, l := range lines {
		if ansi.StringWidth(l) > w {
			lines[i] = truncate(l, w, "")
		}
	}
	for len(lines) < h {
		lines = append(lines, "")
	}
	return strings.Join(lines, "\n")
}

var podNameRe = regexp.MustCompile(`^(.*)-[a-z0-9]{8,10}-([a-z0-9]{5})$`)

// shortSrc is shortSource, memoized per model: it runs for every source on
// every frame.
func (m *Model) shortSrc(s string) string {
	if v, ok := m.srcShort[s]; ok {
		return v
	}
	if m.srcShort == nil || len(m.srcShort) > 10000 {
		m.srcShort = map[string]string{}
	}
	v := shortSource(s)
	m.srcShort[s] = v
	return v
}

// shortSource turns "checkout-766c7d6879-jwcrf" into "checkout·jwcrf" so the
// part that tells pods apart stays visible.
func shortSource(s string) string {
	prefix := ""
	if i := strings.LastIndexByte(s, '/'); i >= 0 {
		prefix, s = s[:i+1], s[i+1:]
	}
	if m := podNameRe.FindStringSubmatch(s); m != nil {
		s = m[1] + "·" + m[2]
	}
	return prefix + s
}

// hiddenLabel is the chip text for n hidden things: "1 pattern hidden",
// "3 sources hidden".
func hiddenLabel(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s hidden", n, noun)
}
