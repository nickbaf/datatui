package ui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/color"
	"regexp"
	"sort"
	"strings"
	"time"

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
		l.sideW = m.sidebarW
	}
	l.tableX = l.sideW
	l.tableW = m.w - l.sideW
	if m.showDetail && m.mode == modeLogs && m.w > 60 {
		dw := m.detailW
		if dw > l.tableW-20 {
			dw = l.tableW - 20
		}
		l.detailW = dw
		l.detailX = m.w - dw
		l.tableW -= dw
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

// fit truncates or pads plain text to exactly w cells.
func fitPlain(text string, w int) string {
	if w <= 0 {
		return ""
	}
	text = strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' {
			return ' '
		}
		if r < 32 {
			return -1
		}
		return r
	}, text)
	sw := ansi.StringWidth(text)
	if sw > w {
		return ansi.Truncate(text, w, "…")
	}
	return text + strings.Repeat(" ", w-sw)
}

// padStyled pads an already-styled string to w cells with background bg.
func padStyled(s string, w int, bg color.Color) string {
	sw := ansi.StringWidth(s)
	if sw > w {
		return ansi.Truncate(s, w, "")
	}
	if sw == w {
		return s
	}
	return s + seg(st(), strings.Repeat(" ", w-sw), bg)
}

// highlight renders plain text (already fitted) with search matches marked.
func highlight(text string, base lipgloss.Style, bg color.Color, words []string, res []*regexp.Regexp) string {
	if len(words) == 0 && len(res) == 0 {
		return seg(base, text, bg)
	}
	lower := strings.ToLower(text)
	type rng struct{ a, b int }
	var rs []rng
	for _, w := range words {
		for i := 0; i < len(lower); {
			j := strings.Index(lower[i:], w)
			if j < 0 {
				break
			}
			rs = append(rs, rng{i + j, i + j + len(w)})
			i += j + len(w)
		}
	}
	for _, re := range res {
		for _, loc := range re.FindAllStringIndex(text, 20) {
			if loc[1] > loc[0] {
				rs = append(rs, rng{loc[0], loc[1]})
			}
		}
	}
	if len(rs) == 0 || len(lower) != len(text) {
		return seg(base, text, bg)
	}
	sort.Slice(rs, func(i, j int) bool { return rs[i].a < rs[j].a })
	var b strings.Builder
	pos := 0
	for _, r := range rs {
		if r.a < pos {
			if r.b <= pos {
				continue
			}
			r.a = pos
		}
		b.WriteString(seg(base, text[pos:r.a], bg))
		b.WriteString(sMatch.Render(text[r.a:r.b]))
		pos = r.b
	}
	b.WriteString(seg(base, text[pos:], bg))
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
	if m.mode == modePicker && m.opts.Picker != nil {
		v.Content = m.opts.Picker.view(m)
		return v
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
	if len(layers) > 1 {
		v.Content = lipgloss.NewCompositor(layers...).Render()
	} else {
		v.Content = base
	}
	return v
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
	put(seg(st().Foreground(cBg).Background(cAccent).Bold(true), " datatui ", nil))
	put(seg(sText, " ", bg))
	if m.title != "" {
		put(seg(sDim, short(m.title, 40)+"  ", bg))
	}
	// Tabs.
	tabs := []string{" Logs ", fmt.Sprintf(" Patterns %s ", humanCount(len(m.patRows)))}
	for i, t := range tabs {
		active := (i == 0 && m.mode == modeLogs) || (i == 1 && m.mode == modePatterns)
		s := seg(sDim, t, bg)
		if active {
			s = seg(st().Foreground(cText).Bold(true).Underline(true), t, bg)
		}
		m.addZone(zone{x: x, y: 0, w: ansi.StringWidth(t), h: 1, kind: zModeTab, i: i})
		put(s)
	}

	// Right side.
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
	gap := m.w - x - rw
	if gap < 1 {
		gap = 1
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
		for i, r := range txt {
			s := string(r)
			if i == m.filter.pos {
				put(st().Foreground(cBg).Background(cText).Render(s))
			} else {
				put(seg(sText, s, bg))
			}
		}
		if m.filter.pos >= len(txt) {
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
	put(seg(sDim, icon, bg))
	m.addZone(zone{x: 0, y: y, w: m.w, h: 1, kind: zFilterInput})
	chip := func(label string, neg bool, key string, i int) {
		cbg := cChip
		fg := cText
		if neg {
			cbg, fg = cChipNeg, lipgloss.Color("#f4b8c4")
		}
		body := seg(st().Foreground(fg), " "+label+" ", cbg)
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
		chip(fmt.Sprintf("%d patterns hidden", n), true, "pat-hidden", 0)
		any = true
	}
	if n := countTrueS(m.hiddenSrc); n > 0 {
		chip(fmt.Sprintf("%d sources hidden", n), true, "src-hidden", 0)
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
	x := 3 + m.filter.wordStart()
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
	var rows []string
	for i, s := range m.suggest {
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
	if !hasLevel {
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
	if focused {
		if m.sideSel < m.sideScroll {
			m.sideScroll = m.sideSel
		}
		if m.sideSel >= m.sideScroll+l.mainH {
			m.sideScroll = m.sideSel - l.mainH + 1
		}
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
	for row := 0; row < l.mainH; row++ {
		i := m.sideScroll + row
		y := l.mainY + row
		m.addZone(zone{x: l.sideW - 1, y: y, w: 1, h: 1, kind: zSidebarSplit})
		if i >= len(items) {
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
			name := fitPlain(" "+shortSource(it.label), w-4-len(cnt))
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
			if n := ansi.StringWidth(shortSource(s.Name)); n > sw {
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
	// Header.
	var hb strings.Builder
	hb.WriteString(" ")
	for _, c := range cols {
		hb.WriteString(seg(sHeader, fitPlain(c.title, c.w), nil) + " ")
		if c.key != "time" && c.key != "level" && c.key != "msg" && c.key != "source" {
			m.addZone(zone{x: l.tableX + 1 + c.x, y: l.mainY, w: c.w, h: 1, kind: zTableHeader, key: c.key})
		}
	}
	out[0] = padStyled(hb.String(), w, nil)

	rows := l.mainH - 1
	v := m.st.Snapshot()
	words, res := m.query.Highlights()
	srcIdx := map[string]int{}
	for i, s := range m.storeStats.Sources {
		srcIdx[s.Name] = i
	}
	shown := map[string]bool{}
	for _, c := range m.columns {
		shown[c] = true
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
				cell = seg(st().Foreground(sourceColor(srcIdx[e.Source])), fitPlain(shortSource(e.Source), c.w), bg)
			case "msg":
				text := e.Msg
				var rest strings.Builder
				e.EachField(func(k, v string) bool {
					if !shown[k] {
						rest.WriteString(" ")
						rest.WriteString(k)
						rest.WriteString("=")
						rest.WriteString(v)
					}
					return rest.Len() < 400
				})
				base := sText
				if e.Level >= parse.LevelError {
					base = st().Foreground(lipgloss.Color("#f2c4cc"))
				}
				tw := ansi.StringWidth(text)
				if tw >= c.w || rest.Len() == 0 {
					cell = highlight(fitPlain(text, c.w), base, bg, words, res)
				} else {
					restTxt := fitPlain(rest.String(), c.w-tw)
					cell = highlight(text, base, bg, words, res) + highlight(restTxt, sFaint, bg, words, res)
				}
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
			line := out[r+1]
			out[r+1] = ansi.Truncate(line, w-1, "") + ch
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
		add(" "+sDim.Render(ts), -1)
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
			val := f.Value
			if val == "" {
				val = `""`
			}
			wrapped := strings.Split(ansi.Hardwrap(ansi.Wordwrap(val, vw, " ,;/"), vw, true), "\n")
			maxL := 6
			if f.Key == "msg" {
				maxL = 12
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
				line := seg(sKey, " "+fitPlain(k, kw)+"  ", bg) + seg(vs, fitPlain(wl, vw), bg)
				add(padStyled(line, w, bg), i)
			}
		}
		if js := e.JSON(); js != "" {
			add("", -1)
			add(" "+sHeader.Render("RAW JSON"), -1)
			var buf bytes.Buffer
			if json.Indent(&buf, []byte(js), " ", "  ") == nil {
				for _, jl := range strings.Split(buf.String(), "\n") {
					for _, wl := range strings.Split(ansi.Hardwrap(jl, w-1, true), "\n") {
						add(" "+colorJSON(wl), -1)
					}
				}
			}
		} else {
			add("", -1)
			add(" "+sHeader.Render("RAW"), -1)
			for _, wl := range strings.Split(ansi.Hardwrap(e.Raw, w-1, true), "\n") {
				add(" "+sDim.Render(wl), -1)
			}
		}
	}
	maxScroll := len(lines) - l.mainH
	if maxScroll < 0 {
		maxScroll = 0
	}
	if focused {
		// Keep the selected field in view.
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
	if m.patSel < m.patTop {
		m.patTop = m.patSel
	}
	if m.patSel >= m.patTop+rows {
		m.patTop = m.patSel - rows + 1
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
		left = seg(sty, " "+m.toast, bg)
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

func (m *Model) renderMenu() *lipgloss.Layer {
	mn := m.menu
	w := 20
	for i, it := range mn.items {
		if n := ansi.StringWidth(it.label) + 6; n > w {
			w = n
		}
		_ = i
	}
	if w > m.w-4 {
		w = m.w - 4
	}
	x, y := mn.x, mn.y
	if x+w+2 > m.w {
		x = m.w - w - 2
	}
	if y+len(mn.items)+2 > m.h {
		y = m.h - len(mn.items) - 2
	}
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	var rows []string
	for i, it := range mn.items {
		bg := cPanel
		if i == mn.sel {
			bg = cSelFocus
		}
		num := ""
		if i < 9 {
			num = fmt.Sprintf("%d", i+1)
		}
		rows = append(rows, padStyled(seg(sFaint, " "+num+" ", bg)+seg(sText, fitPlain(it.label, w-4), bg), w, bg))
		m.addZone(zone{x: x + 1, y: y + 1 + i, w: w, h: 1, kind: zMenuItem, i: i})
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
	rows := []string{seg(sAccent, " › ", cPanel) + seg(sText, in, cPanel) + st().Background(cText).Render(" "), ""}
	x := (m.w - w - 2) / 2
	y := 3
	for i, a := range acts {
		if i >= 14 {
			break
		}
		bg := cPanel
		if i == m.palette.sel {
			bg = cSelFocus
		}
		k := a.keys
		row := seg(sText, fitPlain(" "+a.label, w-len(k)-2), bg) + seg(sFaint, k+" ", bg)
		rows = append(rows, padStyled(row, w, bg))
		m.addZone(zone{x: x + 1, y: y + 1 + len(rows) - 1, w: w, h: 1, kind: zPaletteItem, i: i})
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
	x := (m.w - w - 2) / 2
	y := (m.h - len(rows) - 2) / 2
	if y < 0 {
		y = 0
	}
	return lipgloss.NewLayer(box("datatui — help", rows, w)).X(x).Y(y).Z(7)
}

var podNameRe = regexp.MustCompile(`^(.*)-[a-z0-9]{8,10}-([a-z0-9]{5})$`)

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
