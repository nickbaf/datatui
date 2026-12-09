package ui

import (
	"image/color"
	"regexp"
	"strings"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nickbaf/datatui/internal/parse"
)

// Horizontal scrolling of the table. The fixed columns (time, level, source
// and the field columns) stay put; only the last column, the message plus
// the fields that have no column of their own, moves sideways by m.hscroll
// cells.

// wheelHStep is how many cells one sideways wheel or trackpad event moves.
const wheelHStep = 4

// maxMsgBytes caps how much of a line the message column can scroll
// through; the detail pane shows the same amount.
const maxMsgBytes = rawLimit

// msgPart is one " key=value" of a message line.
type msgPart struct {
	a, b     int // byte range in msgLine.text, from the space before the key
	key, val string
}

// msgLine is the text of the message column for one row.
type msgLine struct {
	text   string // sanitized: safe to print
	msgEnd int    // bytes before this are the message, after it the fields
	width  int    // cells of text
	cut    bool   // the line goes on past text
	parts  []msgPart
}

// msgLimit is how many bytes of a line to build so that cells up to
// off+w can be shown (a cell is rarely more than 8 bytes).
func msgLimit(off, w int) int {
	n := (off+w)*8 + 256
	if n > maxMsgBytes || n < 0 {
		n = maxMsgBytes
	}
	return n
}

// buildMsgLine builds the message column of e: the message, then " key=value"
// for every field not shown in a column of its own, up to limit bytes. With
// keep, the parts are recorded (for mouse hits).
func buildMsgLine(e *parse.Entry, shown map[string]bool, limit int, keep bool) msgLine {
	var b strings.Builder
	var ml msgLine
	msg := e.Msg
	if len(msg) > limit {
		msg, ml.cut = clipBytes(msg, limit), true
	}
	msg = sanitize(msg)
	// A leading combining mark would attach to the column before.
	for len(msg) > 0 {
		r, n := utf8.DecodeRuneInString(msg)
		if !isExtend(r) {
			break
		}
		msg = msg[n:]
	}
	b.WriteString(msg)
	ml.msgEnd = b.Len()
	if !ml.cut {
		e.EachField(func(k, v string) bool {
			if shown[k] {
				return true
			}
			if b.Len() >= limit {
				ml.cut = true
				return false
			}
			a := b.Len()
			b.WriteByte(' ')
			b.WriteString(sanitize(clipBytes(k, limit)))
			b.WriteByte('=')
			room := limit - b.Len()
			if room < 0 {
				room = 0
			}
			if len(v) > room {
				ml.cut = true
			}
			b.WriteString(sanitize(clipBytes(v, room)))
			if keep {
				ml.parts = append(ml.parts, msgPart{a: a, b: b.Len(), key: strings.Clone(k), val: v})
			}
			return !ml.cut
		})
	}
	// A trailing joiner would glue onto whatever follows.
	ml.text = strings.TrimRight(b.String(), "\u200d")
	ml.width = textWidth(ml.text)
	return ml
}

// isASCII reports whether s is all ASCII; sanitized ASCII text is one
// cell per byte.
func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func textWidth(s string) int {
	if isASCII(s) {
		return len(s)
	}
	return ansi.StringWidth(s)
}

// extent is how far the line reaches, for clamping the scroll offset: a
// line that was cut short reaches at least one cell past the view.
func (ml msgLine) extent(off, w int) int {
	if ml.cut && ml.width <= off+w && len(ml.text) < maxMsgBytes {
		return off + w + 1
	}
	return ml.width
}

// cellByte returns the byte offset in text where cell c starts, and the
// cells the grapheme cluster there is ahead of c (0 unless c falls inside
// a wide character). It returns len(text) past the end.
func cellByte(text string, c int) (int, int) {
	if isASCII(text) {
		if c > len(text) {
			c = len(text)
		}
		return c, 0
	}
	cell := 0
	for i := 0; i < len(text); {
		cl, w := ansi.FirstGraphemeCluster(text[i:], ansi.GraphemeWidth)
		if cell+w > c {
			if cell == c || w == 0 {
				return i, 0
			}
			return i, c - cell
		}
		cell += w
		i += len(cl)
	}
	return len(text), 0
}

// renderMsgWindow draws cells [off, off+w) of ml in exactly w cells, with
// search matches marked. A faint ‹ in the first cell says the line goes on
// to the left, a faint › in the last that it goes on to the right.
func renderMsgWindow(ml msgLine, off, w int, base lipgloss.Style, bg color.Color, rs []span) string {
	if w <= 0 {
		return ""
	}
	left := off > 0 && ml.width > 0 && w >= 3
	right := ml.extent(off, w) > off+w && w >= 3
	from, to := off, off+w
	if left {
		from++
	}
	if right {
		to--
	}
	var b strings.Builder
	if left {
		b.WriteString(seg(sFaint, "‹", bg))
	}
	// Byte range [a, c) holds the clusters that fit wholly in [from, to).
	a, skip := cellByte(ml.text, from)
	lead := 0
	if skip > 0 {
		// A wide character straddles the left edge: blank its visible half
		// and start after it.
		_, w0 := ansi.FirstGraphemeCluster(ml.text[a:], ansi.GraphemeWidth)
		lead = w0 - skip
		if lead > to-from {
			lead = to - from
		}
		a += len(firstCluster(ml.text[a:]))
	}
	c, _ := cellByte(ml.text, to)
	if c < a {
		c = a
	}
	if lead > 0 {
		b.WriteString(seg(st(), strings.Repeat(" ", lead), bg))
	}
	if c > a {
		b.WriteString(styleSpans(ml.text, a, c, ml.msgEnd, rs, base, sFaint, bg))
	}
	body := (to - from)
	if got := lead + textWidth(ml.text[a:c]); got < body {
		b.WriteString(seg(st(), strings.Repeat(" ", body-got), bg))
	}
	if right {
		b.WriteString(seg(sFaint, "›", bg))
	}
	// Belt and braces: whatever the width tables did, fill exactly w cells.
	return padStyled(b.String(), w, bg)
}

func firstCluster(s string) string {
	cl, _ := ansi.FirstGraphemeCluster(s, ansi.GraphemeWidth)
	return cl
}

// msgSpans finds the search matches in a message line. Matches are found
// in the whole line, so one cut by the edge of the view stays marked.
func msgSpans(ml msgLine, words []string, res []*regexp.Regexp) []span {
	return matchSpans(ml.text, words, res, 1000)
}

// msgViewWidth is how many cells of the message column show: the scroll
// bar takes the last one when there is one.
func (m *Model) msgViewWidth(cols []col, rows int) int {
	vw := cols[len(cols)-1].w
	if len(m.matches) > rows && rows > 2 {
		vw--
	}
	return vw
}

// msgLines builds the message column of every visible row and clamps the
// offset off so the longest of them ends at the right edge at most.
func (m *Model) msgLines(cols []col, rows, off int, keep bool) ([]msgLine, int) {
	if rows < 0 {
		rows = 0
	}
	lines := make([]msgLine, rows)
	vw := m.msgViewWidth(cols, rows)
	if off < 0 || vw <= 0 {
		off = 0
	}
	shown := m.shownCols()
	v := m.st.Snapshot()
	limit := msgLimit(off, vw)
	reach := 0
	for r := 0; r < rows; r++ {
		idx := m.top + r
		if idx < 0 || idx >= len(m.matches) {
			continue
		}
		e := v.At(m.matches[idx])
		if e == nil {
			continue
		}
		lines[r] = buildMsgLine(e, shown, limit, keep)
		if n := lines[r].extent(off, vw); n > reach {
			reach = n
		}
	}
	if mx := reach - vw; off > mx {
		off = max(mx, 0)
	}
	return lines, off
}

// hscrollStep is how far the keys scroll: a third of the column.
func (m *Model) hscrollStep() int {
	l := m.layout()
	cols := m.tableCols(l.tableW)
	if n := m.msgViewWidth(cols, m.tableRows()) / 3; n > 1 {
		return n
	}
	return 1
}

// hscrollBy scrolls the message column by d cells, from where it is drawn
// now, and keeps it within the longest visible line.
func (m *Model) hscrollBy(d int) {
	if m.mode != modeLogs {
		return
	}
	l := m.layout()
	cols := m.tableCols(l.tableW)
	rows := m.tableRows()
	_, cur := m.msgLines(cols, rows, m.hscroll, false)
	next := cur + d
	if next < 0 {
		next = 0
	}
	_, next = m.msgLines(cols, rows, next, false)
	m.hscroll, m.hoff = next, next
}

// shownCols is the set of fields that have a column of their own (even one
// dropped for lack of room); the message column leaves them out.
func (m *Model) shownCols() map[string]bool {
	shown := make(map[string]bool, len(m.columns))
	for _, c := range m.columns {
		shown[c] = true
	}
	return shown
}

// msgFieldAt finds the " key=value" of the selected row's message column
// under screen column sx, as last drawn (scrolled by m.hoff).
func (m *Model) msgFieldAt(sx int) (key, val string, ok bool) {
	e := m.selected()
	if e == nil {
		return "", "", false
	}
	l := m.layout()
	cols := m.tableCols(l.tableW)
	vw := m.msgViewWidth(cols, m.tableRows())
	cell := sx - (l.tableX + 1 + cols[len(cols)-1].x)
	if cell < 0 || cell >= vw {
		return "", "", false
	}
	ml := buildMsgLine(e, m.shownCols(), msgLimit(m.hoff, vw), true)
	pos, _ := cellByte(ml.text, m.hoff+cell)
	for _, p := range ml.parts {
		if pos >= p.a && pos < p.b {
			return p.key, p.val, true
		}
	}
	return "", "", false
}
