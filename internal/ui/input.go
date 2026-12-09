package ui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/nickbaf/datatui/internal/parse"
)

// zone is a clickable area recorded while rendering.
type zone struct {
	x, y, w, h int
	kind       zoneKind
	key, val   string
	i          int
}

type zoneKind int

const (
	zNone zoneKind = iota
	zLive
	zHelp
	zChipRemove
	zChip
	zClearAll
	zFilterInput
	zSuggest
	zSidebarSource
	zSidebarLevel
	zSidebarField
	zSidebarColumn
	zSidebarValue
	zTableRow
	zTableHeader
	zDetailField
	zDetailClose
	zDetailTitle
	zHist
	zHistReset
	zPatRow
	zPatHide
	zModeTab
	zMenuItem
	zPaletteItem
	zStatusHint
	zPickerItem
	zPickerOK
	zSidebarSplit
	zDetailSplit
	zSidebarHint
	zSidebarHintClose
	zLaunchItem
	zLaunchFilter
	zFileCand
	zFileFollow
	zPromptBox
	zPromptOK
)

func (m *Model) hit(x, y int) *zone {
	// Later zones are drawn on top.
	for i := len(m.zones) - 1; i >= 0; i-- {
		z := &m.zones[i]
		if x >= z.x && x < z.x+z.w && y >= z.y && y < z.y+z.h {
			return z
		}
	}
	return nil
}

func (m *Model) addZone(z zone) { m.zones = append(m.zones, z) }

// ---------- keyboard ----------

func (m *Model) onKey(k tea.KeyPressMsg) tea.Cmd {
	key := k.String()
	if key == "ctrl+c" {
		m.quitting = true
		return tea.Quit
	}
	if m.prompt != nil {
		return m.promptKey(k)
	}
	if m.mode == modeLauncher && m.launcher != nil {
		return m.launcherKey(k)
	}
	if m.mode == modePicker && m.opts.Picker != nil {
		return m.opts.Picker.key(m, k)
	}
	if m.menu != nil {
		return m.menuKey(k)
	}
	if m.palette != nil {
		return m.paletteKey(k)
	}
	if m.help {
		m.help = false
		return nil
	}
	if m.focus == focusFilter {
		return m.filterKey(k)
	}

	// Global keys.
	switch key {
	case "q":
		m.quitting = true
		return tea.Quit
	case "?":
		m.help = true
		return nil
	case "/", "ctrl+f":
		m.focusFilterBar()
		return nil
	case "ctrl+p", ":":
		m.openPalette()
		return nil
	case "p":
		if m.mode == modePatterns {
			m.mode = modeLogs
		} else {
			m.mode = modePatterns
			m.focus = focusTable
		}
		return nil
	case "f":
		m.toggleFollow()
		return nil
	case "[":
		m.showSidebar = !m.showSidebar
		return nil
	case "]", "enter":
		if m.mode == modePatterns && key == "enter" {
			break
		}
		if m.focus == focusDetail && key == "enter" {
			break
		}
		if m.focus == focusSidebar && key == "enter" {
			break
		}
		m.showDetail = !m.showDetail
		if !m.showDetail && m.focus == focusDetail {
			m.focus = focusTable
		}
		return nil
	case "H":
		m.showHist = !m.showHist
		return nil
	case "tab":
		m.cycleFocus(1)
		return nil
	case "shift+tab":
		m.cycleFocus(-1)
		return nil
	case "esc":
		switch {
		case m.focus != focusTable:
			m.focus = focusTable
		case m.mode == modePatterns:
			m.mode = modeLogs
		case len(m.onlyPat) > 0:
			m.onlyPat = map[int32]bool{}
			return m.startFilter()
		case m.showDetail:
			m.showDetail = false
		}
		return nil
	case "C":
		return m.clearAll()
	case "ctrl+s":
		return m.export()
	case "z":
		from, to := m.timeBounds()
		if !from.IsZero() || !to.IsZero() {
			m.flash("zoom reset", false)
			return m.setFilterText(strings.Join(m.removeTimeTerms(), " "))
		}
		return nil
	}

	// Sideways scrolling of the message column, whichever pane has focus.
	if m.mode == modeLogs {
		switch key {
		case "shift+right", ">":
			m.hscrollBy(m.hscrollStep())
			return nil
		case "shift+left", "<":
			m.hscrollBy(-m.hscrollStep())
			return nil
		case "0":
			m.hscroll, m.hoff = 0, 0
			return nil
		}
	}

	switch m.focus {
	case focusSidebar:
		return m.sidebarKey(k)
	case focusDetail:
		return m.detailKey(k)
	}
	if m.mode == modePatterns {
		return m.patternsKey(k)
	}
	return m.tableKey(k)
}

func (m *Model) cycleFocus(d int) {
	l := m.layout()
	order := []focus{focusTable}
	if l.sideW > 0 {
		order = append([]focus{focusSidebar}, order...)
	}
	if l.detailW > 0 {
		order = append(order, focusDetail)
	}
	idx := 0
	for i, f := range order {
		if f == m.focus {
			idx = i
		}
	}
	m.focus = order[(idx+d+len(order))%len(order)]
}

func (m *Model) focusFilterBar() {
	m.focus = focusFilter
	m.filter.pos = len(m.filter.text)
	m.updateSuggest()
}

func (m *Model) tableKey(k tea.KeyPressMsg) tea.Cmd {
	rows := m.tableRows()
	switch k.String() {
	case "j", "down":
		m.moveCursor(1)
	case "k", "up":
		m.moveCursor(-1)
	case "pgdown", "ctrl+d", "space":
		m.moveCursor(rows)
	case "pgup", "ctrl+u":
		m.moveCursor(-rows)
	case "g", "home":
		m.cursor, m.follow = 0, false
		m.clampScroll()
	case "G", "end":
		m.goEnd()
	case "y":
		if e := m.selected(); e != nil {
			return m.copyText(e.Raw, "line")
		}
	case "x":
		if e := m.selected(); e != nil {
			return m.togglePatternHidden(e.Pattern)
		}
	case "o":
		if e := m.selected(); e != nil {
			return m.onlyPattern(e.Pattern)
		}
	case "l", "right":
		if m.layout().detailW > 0 {
			m.focus = focusDetail
		}
	case "h", "left":
		if m.layout().sideW > 0 {
			m.focus = focusSidebar
		}
	case "e":
		return m.jumpLevel(1)
	case "E":
		return m.jumpLevel(-1)
	case "m":
		if m.mode == modeLogs {
			return m.menuAtZone(m.cursor, zTableRow)
		}
	}
	return nil
}

// jumpLevel moves to the next/previous warning or error.
func (m *Model) jumpLevel(dir int) tea.Cmd {
	v := m.st.Snapshot()
	for i := m.cursor + dir; i >= 0 && i < len(m.matches); i += dir {
		if e := v.At(m.matches[i]); e != nil && e.Level >= parse.LevelWarn {
			m.cursor = i
			m.follow = false
			m.top = m.cursor - m.tableRows()/3
			m.clampScroll()
			return nil
		}
	}
	m.flash("no more warnings/errors", false)
	return nil
}

func (m *Model) patternsKey(k tea.KeyPressMsg) tea.Cmd {
	switch k.String() {
	case "j", "down":
		m.patSel++
	case "k", "up":
		m.patSel--
	case "pgdown", "space":
		m.patSel += 10
	case "pgup":
		m.patSel -= 10
	case "g", "home":
		m.patSel = 0
	case "G", "end":
		m.patSel = len(m.patRows) - 1
	case "enter", "o":
		if m.patSel < len(m.patRows) {
			return m.onlyPattern(m.patRows[m.patSel].id)
		}
	case "x", "delete", "backspace":
		if m.patSel < len(m.patRows) {
			return m.togglePatternHidden(m.patRows[m.patSel].id)
		}
	}
	if m.patSel >= len(m.patRows) {
		m.patSel = len(m.patRows) - 1
	}
	if m.patSel < 0 {
		m.patSel = 0
	}
	return nil
}

func (m *Model) filterKey(k tea.KeyPressMsg) tea.Cmd {
	switch k.String() {
	case "esc":
		if len(m.suggest) > 0 {
			m.suggest = nil
			return nil
		}
		m.focus = focusTable
		return nil
	case "enter":
		m.suggest = nil
		m.debounce = 0
		m.applyFilter()
		if m.qErr != "" {
			// Rejected: stay in the bar, where the error is drawn, and say so.
			m.flash("filter not applied: "+m.qErr, true)
			return nil
		}
		m.focus = focusTable
		return m.startFilter()
	case "tab", "down":
		if len(m.suggest) > 0 {
			if k.String() == "tab" {
				m.acceptSuggest()
				return nil
			}
			m.suggestSel = (m.suggestSel + 1) % len(m.suggest)
			return nil
		}
		if k.String() == "tab" {
			m.focus = focusTable
		}
		return nil
	case "up":
		if len(m.suggest) > 0 {
			m.suggestSel = (m.suggestSel - 1 + len(m.suggest)) % len(m.suggest)
		}
		return nil
	}
	changed, _ := m.filter.Handle(k)
	if changed {
		m.debounce = 6 // ~200ms
	}
	m.updateSuggest()
	return nil
}

func (m *Model) sidebarItems() []sideItem { return m.buildSidebar() }

func (m *Model) sidebarKey(k tea.KeyPressMsg) tea.Cmd {
	items := m.sidebarItems()
	sel := func() *sideItem {
		if m.sideSel >= 0 && m.sideSel < len(items) {
			return &items[m.sideSel]
		}
		return nil
	}
	switch k.String() {
	case "j", "down":
		m.sideSel++
	case "k", "up":
		m.sideSel--
	case "l", "right":
		if it := sel(); it != nil && it.kind == zSidebarField && !m.expanded[it.key] {
			m.expanded[it.key] = true
		} else {
			m.focus = focusTable
		}
	case "h", "left":
		if it := sel(); it != nil && (it.kind == zSidebarField || it.kind == zSidebarValue) {
			m.expanded[it.key] = false
			if it.kind == zSidebarValue {
				for i := m.sideSel; i >= 0; i-- {
					if items[i].kind == zSidebarField && items[i].key == it.key {
						m.sideSel = i
						break
					}
				}
			}
		}
	case "enter", "space", "=":
		if it := sel(); it != nil {
			return m.sideActivate(*it, false)
		}
	case "-", "!":
		if it := sel(); it != nil {
			return m.sideActivate(*it, true)
		}
	case "c":
		if it := sel(); it != nil && (it.kind == zSidebarField || it.kind == zSidebarValue) {
			m.toggleColumn(it.key)
		}
	case "s":
		if it := sel(); it != nil && it.kind == zSidebarSource {
			return m.soloSource(it.key)
		}
	case "x":
		if it := sel(); it != nil && it.kind == zSidebarHint {
			m.dismissHint(roleByName(it.val), it.key)
		}
	case "m":
		return m.menuAtZone(m.sideSel, zSidebarSource, zSidebarLevel, zSidebarField, zSidebarValue, zSidebarHint)
	}
	if m.sideSel >= len(items) {
		m.sideSel = len(items) - 1
	}
	if m.sideSel < 0 {
		m.sideSel = 0
	}
	return nil
}

func (m *Model) sideActivate(it sideItem, neg bool) tea.Cmd {
	switch it.kind {
	case zSidebarSource:
		return m.toggleSource(it.key)
	case zSidebarLevel:
		return m.addTerm(fieldTerm("level", it.key, neg))
	case zSidebarField:
		if neg {
			return m.addTerm("-has:" + it.key)
		}
		m.expanded[it.key] = !m.expanded[it.key]
	case zSidebarValue:
		return m.addTerm(fieldTerm(it.key, it.val, neg))
	case zSidebarHint:
		if neg {
			m.dismissHint(roleByName(it.val), it.key)
			return nil
		}
		return m.useHint(roleByName(it.val), it.key)
	}
	return nil
}

// menuAtZone opens the context menu of the zone of kind showing item i, as
// a right click on it would (keyboard access to the menus).
func (m *Model) menuAtZone(i int, kinds ...zoneKind) tea.Cmd {
	m.View() // zones are recorded while rendering
	m.keyMenu = true
	defer func() { m.keyMenu = false }()
	for _, k := range kinds {
		for j := range m.zones {
			if z := m.zones[j]; z.kind == k && z.i == i {
				return m.handleZoneClick(&z, tea.Mouse{X: z.x + z.w - 2, Y: z.y, Button: tea.MouseRight}, true)
			}
		}
	}
	return nil
}

// detailParsed is how many rows at the top of detailFields show parsed
// values (level, source, message) rather than fields of the line.
func detailParsed(e *parse.Entry) int {
	n := 1
	if e.Level != parse.LevelNone {
		n++
	}
	if e.Source != "" {
		n++
	}
	return n
}

func (m *Model) detailFields() []parse.Field {
	e := m.selected()
	if e == nil {
		return nil
	}
	fs := []parse.Field{}
	if e.Level != parse.LevelNone {
		fs = append(fs, parse.Field{Key: "level", Value: e.Level.Name()})
	}
	if e.Source != "" {
		fs = append(fs, parse.Field{Key: "source", Value: e.Source})
	}
	fs = append(fs, parse.Field{Key: "msg", Value: e.Msg})
	return append(fs, e.Fields()...)
}

func (m *Model) detailKey(k tea.KeyPressMsg) tea.Cmd {
	fs := m.detailFields()
	switch k.String() {
	case "j", "down":
		m.detailSel++
	case "k", "up":
		m.detailSel--
	case "h", "left":
		m.focus = focusTable
	case "J":
		m.moveCursor(1)
	case "K":
		m.moveCursor(-1)
	case "enter", "=":
		if m.detailSel < len(fs) {
			f := fs[m.detailSel]
			return m.addTerm(fieldTerm(f.Key, f.Value, false))
		}
	case "-", "!":
		if m.detailSel < len(fs) {
			f := fs[m.detailSel]
			return m.addTerm(fieldTerm(f.Key, f.Value, true))
		}
	case "c":
		if m.detailSel < len(fs) {
			m.toggleColumn(fs[m.detailSel].Key)
		}
	case "y":
		if m.detailSel < len(fs) {
			return m.copyText(fs[m.detailSel].Value, fs[m.detailSel].Key)
		}
	case "Y":
		if e := m.selected(); e != nil {
			return m.copyText(e.Raw, "line")
		}
	case "m":
		return m.menuAtZone(m.detailSel, zDetailField)
	}
	if m.detailSel >= len(fs) {
		m.detailSel = len(fs) - 1
	}
	if m.detailSel < 0 {
		m.detailSel = 0
	}
	return nil
}

// ---------- suggestions ----------

type suggestion struct {
	text  string // replacement for the current word
	label string
	hint  string
}

func (m *Model) updateSuggest() {
	m.suggest = nil
	m.suggestSel = 0
	word := m.filter.CurrentWord()
	neg := ""
	if strings.HasPrefix(word, "-") {
		neg, word = "-", word[1:]
	}
	if word == "" {
		return
	}
	if i := strings.IndexAny(word, ":="); i > 0 {
		key, sep, part := word[:i], word[i:i+1], strings.ToLower(word[i+1:])
		var vals []string
		counts := map[string]int{}
		if key == "level" || key == "lvl" {
			for l := parse.LevelTrace; l <= parse.LevelFatal; l++ {
				vals = append(vals, l.Name())
				counts[l.Name()] = m.stats.levels[l]
			}
		} else if key == "source" {
			for _, s := range m.storeStats.Sources {
				vals = append(vals, s.Name)
				counts[s.Name] = s.Count
			}
		} else {
			for _, f := range m.stats.fields {
				if f.Key == key {
					for _, v := range f.Top {
						vals = append(vals, v.Value)
						counts[v.Value] = v.Count
					}
				}
			}
		}
		for _, v := range vals {
			if strings.Contains(strings.ToLower(v), part) && v != part {
				m.suggest = append(m.suggest, suggestion{
					text:  neg + key + sep + quoteVal(v),
					label: v,
					hint:  fmt.Sprintf("%d", counts[v]),
				})
			}
		}
	} else {
		lw := strings.ToLower(word)
		keys := []string{"level", "msg", "source", "has", "time"}
		for _, f := range m.stats.fields {
			keys = append(keys, f.Key)
		}
		seen := map[string]bool{}
		for _, k := range keys {
			if seen[k] {
				continue
			}
			seen[k] = true
			if strings.HasPrefix(strings.ToLower(k), lw) && k != lw {
				m.suggest = append(m.suggest, suggestion{text: neg + k + ":", label: k + ":", hint: "field"})
			}
		}
		sort.SliceStable(m.suggest, func(i, j int) bool { return len(m.suggest[i].label) < len(m.suggest[j].label) })
	}
	if len(m.suggest) > 8 {
		m.suggest = m.suggest[:8]
	}
}

func quoteVal(v string) string {
	if strings.ContainsAny(v, " \t\",") {
		return fmt.Sprintf("%q", v)
	}
	return v
}

func (m *Model) acceptSuggest() {
	if m.suggestSel >= len(m.suggest) {
		return
	}
	s := m.suggest[m.suggestSel]
	m.filter.ReplaceWord(s.text)
	if !strings.HasSuffix(s.text, ":") {
		m.filter.insert(" ")
		m.debounce = 1
	}
	m.updateSuggest()
}

// ---------- mouse ----------

func (m *Model) onWheel(ms tea.Mouse) tea.Cmd {
	if m.prompt != nil {
		return nil
	}
	horiz := ms.Button == tea.MouseWheelLeft || ms.Button == tea.MouseWheelRight
	if m.mode == modeLogs && (horiz || ms.Mod&tea.ModShift != 0) {
		// Sideways (a trackpad swipe, or shift and the wheel) over the table
		// scrolls the message column.
		l := m.layout()
		if ms.X >= l.tableX && ms.X < l.tableX+l.tableW && ms.Y >= l.mainY && ms.Y < l.mainY+l.mainH {
			d := wheelHStep
			if ms.Button == tea.MouseWheelLeft || ms.Button == tea.MouseWheelUp {
				d = -d
			}
			m.hscrollBy(d)
			return nil
		}
	}
	if horiz {
		return nil // nothing else scrolls sideways
	}
	if m.mode == modeLauncher && m.launcher != nil {
		m.launcherWheel(ms.Button == tea.MouseWheelDown)
		return nil
	}
	if m.mode == modePicker && m.opts.Picker != nil {
		m.opts.Picker.wheel(ms.Button == tea.MouseWheelDown)
		return nil
	}
	down := ms.Button == tea.MouseWheelDown
	d := -3
	if down {
		d = 3
	}
	l := m.layout()
	switch {
	case m.showSidebar && ms.X < l.sideW:
		m.sideScroll += d
		if m.sideScroll < 0 {
			m.sideScroll = 0
		}
	case l.detailW > 0 && ms.X >= l.detailX:
		m.detailScroll += d
		if m.detailScroll < 0 {
			m.detailScroll = 0
		}
	case m.mode == modePatterns:
		// Like the table: scroll, and keep the selection on screen.
		rows := m.tableRows()
		m.patTop += d
		if m.patTop > len(m.patRows)-rows {
			m.patTop = len(m.patRows) - rows
		}
		if m.patTop < 0 {
			m.patTop = 0
		}
		if m.patSel < m.patTop {
			m.patSel = m.patTop
		}
		if rows > 0 && m.patSel >= m.patTop+rows {
			m.patSel = m.patTop + rows - 1
		}
		if m.patSel >= len(m.patRows) {
			m.patSel = len(m.patRows) - 1
		}
		if m.patSel < 0 {
			m.patSel = 0
		}
		m.patSeen = m.patSel
	default:
		m.scroll(d)
	}
	return nil
}

func (m *Model) onMotion(ms tea.Mouse) tea.Cmd {
	if m.drag.kind != dragNone && ms.Button == tea.MouseNone {
		// Motion with no button held: the release was lost (let go outside
		// the window). End the drag instead of resizing or zooming on hover.
		m.drag = dragState{}
	}
	switch m.drag.kind {
	case dragHist:
		l := m.layout()
		x := ms.X - l.histX
		if x < 0 {
			x = 0
		}
		if x >= l.histW {
			x = l.histW - 1
		}
		m.drag.x1 = x
		return nil
	case dragSidebar:
		w := ms.X + 1
		if w < 16 {
			w = 16
		}
		if w > m.w/2 {
			w = m.w / 2
		}
		m.sidebarW = w
		return nil
	case dragDetail:
		w := m.w - ms.X
		if w < 24 {
			w = 24
		}
		if w > m.w*2/3 {
			w = m.w * 2 / 3
		}
		m.detailW = w
		return nil
	}
	m.hoverRow = -1
	m.histHover = -1
	if z := m.hit(ms.X, ms.Y); z != nil {
		switch z.kind {
		case zTableRow, zPatRow:
			m.hoverRow = z.i
		case zHist:
			m.histHover = ms.X - z.x
		case zMenuItem:
			if m.menu != nil {
				m.menu.sel = z.i
			}
		}
	}
	return nil
}

func (m *Model) onRelease(ms tea.Mouse) tea.Cmd {
	d := m.drag
	m.drag = dragState{}
	if d.kind != dragHist {
		return nil
	}
	l := m.layout()
	h := m.stats.hist
	if h.step <= 0 || l.histW <= 0 {
		return nil
	}
	a, b := d.x0, d.x1
	if a > b {
		a, b = b, a
	}
	if b-a < 1 {
		// A click: jump to the first match in that bucket.
		return m.jumpToTime(h.from.Add(time.Duration(a) * h.step))
	}
	from := h.from.Add(time.Duration(a) * h.step)
	to := h.from.Add(time.Duration(b+1) * h.step)
	if b >= len(h.total)-1 && h.to.After(to) {
		to = h.to // the last bar holds everything up to the newest line
	}
	// The filter keeps milliseconds: round the start down and the end up so
	// no line inside the selected bars is left out.
	from = from.Truncate(time.Millisecond)
	if t := to.Truncate(time.Millisecond); !t.Equal(to) {
		to = t.Add(time.Millisecond)
	}
	ts := m.removeTimeTerms()
	ts = append(ts, "time>="+from.Local().Format("2006-01-02T15:04:05.000"), "time<="+to.Local().Format("2006-01-02T15:04:05.000"))
	m.follow = false
	m.flash(fmt.Sprintf("zoomed to %s – %s  (z to reset)", from.Local().Format("15:04:05"), to.Local().Format("15:04:05")), false)
	return m.setFilterText(strings.Join(ts, " "))
}

func (m *Model) jumpToTime(t time.Time) tea.Cmd {
	v := m.st.Snapshot()
	best, bestD := -1, time.Duration(1<<62)
	// Matches are mostly time-ordered; binary search then refine nearby.
	i := sort.Search(len(m.matches), func(i int) bool {
		e := v.At(m.matches[i])
		return e != nil && !e.Time.Before(t)
	})
	for j := i - 50; j < i+50; j++ {
		if j < 0 || j >= len(m.matches) {
			continue
		}
		if e := v.At(m.matches[j]); e != nil {
			d := e.Time.Sub(t)
			if d < 0 {
				d = -d
			}
			if d < bestD {
				best, bestD = j, d
			}
		}
	}
	if best >= 0 {
		m.cursor = best
		m.follow = false
		m.top = best - m.tableRows()/3
		m.clampScroll()
		m.mode = modeLogs
	}
	return nil
}

func (m *Model) onClick(ms tea.Mouse) tea.Cmd {
	if m.prompt != nil {
		return m.promptClick(ms)
	}
	if m.mode == modeLauncher && m.launcher != nil {
		return m.launcherClick(ms)
	}
	if m.mode == modePicker && m.opts.Picker != nil {
		return m.opts.Picker.click(m, ms)
	}
	// A new press always starts afresh: a drag whose release was lost must
	// not turn this click into a zoom or resize.
	m.drag = dragState{}
	z := m.hit(ms.X, ms.Y)
	right := ms.Button == tea.MouseRight
	if m.menu != nil {
		mn := m.menu
		if o := mn.origin; o != nil && !right && ms.Y == mn.oy && ms.X >= mn.ox-1 && ms.X <= mn.ox+1 &&
			time.Since(m.lastClick) < doubleClickTime {
			// The second half of a double click on what opened this menu
			// (the menu appears under the pointer): treat it as a double
			// click on that item, not as a click on the menu.
			m.menu = nil
			oz := *o
			return m.handleZoneClick(&oz, ms, false)
		}
		if z != nil && z.kind == zMenuItem {
			return m.runMenu(z.i)
		}
		m.menu = nil
		return nil
	}
	if m.palette != nil {
		if z != nil && z.kind == zPaletteItem {
			m.palette.sel = z.i
			return m.runPalette()
		}
		m.palette = nil
		return nil
	}
	if m.help {
		m.help = false
		return nil
	}
	if z == nil {
		return nil
	}
	var pre tea.Cmd
	if m.focus == focusFilter && z.kind != zFilterInput && z.kind != zSuggest {
		m.focus = focusTable
		m.suggest = nil
		m.debounce = 0
		if m.filter.String() != m.applied {
			pre = m.refilter()
			if m.qErr != "" {
				m.flash("filter not applied: "+m.qErr, true)
			}
		}
	}
	zc := *z
	cmd := m.handleZoneClick(&zc, ms, right)
	if m.menu != nil && !right {
		// Remember what opened the menu, for a double click (see above).
		m.menu.origin, m.menu.ox, m.menu.oy = &zc, ms.X, ms.Y
	}
	if pre != nil {
		return tea.Batch(pre, cmd)
	}
	return cmd
}

// doubleClickTime is the longest gap between the two clicks of a double click.
const doubleClickTime = 400 * time.Millisecond

// registerClick records a click on the item id and reports whether it is
// the second click of a double click: the same item, soon after. A double
// click is consumed, so a third click starts over.
func (m *Model) registerClick(id string, y int) bool {
	now := time.Now()
	double := id == m.lastClickID && now.Sub(m.lastClick) < doubleClickTime
	if double {
		m.lastClick = time.Time{}
	} else {
		m.lastClick = now
	}
	m.lastClickID, m.lastClickY = id, y
	return double
}

func (m *Model) handleZoneClick(z *zone, ms tea.Mouse, right bool) tea.Cmd {
	double := m.registerClick(fmt.Sprintf("%d|%s|%s|%d|%v", z.kind, z.key, z.val, z.i, right), ms.Y)
	switch z.kind {
	case zLive:
		m.toggleFollow()
	case zHelp:
		m.help = true
	case zModeTab:
		if z.i == 0 {
			m.mode = modeLogs
		} else {
			m.mode = modePatterns
		}
	case zChipRemove:
		switch z.key {
		case "term":
			return m.removeTerm(z.i)
		case "pat-only":
			m.onlyPat = map[int32]bool{}
			return m.startFilter()
		case "pat-hidden":
			m.hiddenPat = map[int32]bool{}
			return m.startFilter()
		case "src-hidden":
			m.hiddenSrc = map[string]bool{}
			return m.startFilter()
		}
	case zChip:
		if z.key == "term" {
			// Clicking a chip toggles it between include and exclude.
			ts := m.terms()
			if z.i < len(ts) {
				t := ts[z.i]
				if strings.HasPrefix(t, "-") {
					ts[z.i] = t[1:]
				} else {
					ts[z.i] = "-" + t
				}
				return m.setFilterText(strings.Join(ts, " "))
			}
		}
	case zClearAll:
		return m.clearAll()
	case zFilterInput:
		editing := m.focus == focusFilter
		m.focusFilterBar()
		if editing {
			m.filter.pos = m.filterPosAt(ms.X - z.x)
		}
	case zSuggest:
		m.suggestSel = z.i
		m.acceptSuggest()
	case zSidebarSplit:
		m.drag = dragState{kind: dragSidebar}
	case zDetailSplit:
		m.drag = dragState{kind: dragDetail}
	case zSidebarHintClose:
		m.dismissHint(roleByName(z.val), z.key)
	case zSidebarSource, zSidebarLevel, zSidebarField, zSidebarValue, zSidebarHint:
		m.focus = focusSidebar
		m.sideSel = z.i
		it := sideItem{kind: z.kind, key: z.key, val: z.val}
		if right {
			return m.openSideMenu(it, ms)
		}
		if z.kind == zSidebarSource && double {
			return m.soloSource(z.key)
		}
		return m.sideActivate(it, false)
	case zSidebarColumn:
		m.toggleColumn(z.key)
	case zTableRow:
		m.focus = focusTable
		if z.i != m.cursor {
			m.follow = false
		}
		m.cursor = z.i
		m.detailSel, m.detailScroll = 0, 0
		m.clampScroll()
		if right {
			return m.openCellMenu(ms)
		}
		if double {
			m.showDetail = !m.showDetail
		} else if !m.showDetail {
			m.showDetail = true
		}
	case zTableHeader:
		if z.key != "" && right {
			m.toggleColumn(z.key)
		} else if z.key != "" {
			m.menu = &menu{x: ms.X, y: ms.Y + 1, title: z.key, items: []menuItem{
				{label: "Remove column", act: func(m *Model) tea.Cmd { m.toggleColumn(z.key); return nil }},
				{label: "Show values in sidebar", act: func(m *Model) tea.Cmd {
					m.showSidebar = true
					m.expanded[z.key] = true
					return nil
				}},
			}}
		}
	case zDetailField:
		m.focus = focusDetail
		m.detailSel = z.i
		fs := m.detailFields()
		if z.i < len(fs) {
			f := fs[z.i]
			if right || !double {
				return m.openDetailMenu(z.i, ms)
			}
			return m.addTerm(fieldTerm(f.Key, f.Value, false))
		}
	case zDetailClose:
		m.showDetail = false
		m.focus = focusTable
	case zHist:
		m.drag = dragState{kind: dragHist, x0: ms.X - z.x, x1: ms.X - z.x}
	case zHistReset:
		return m.setFilterText(strings.Join(m.removeTimeTerms(), " "))
	case zPatRow:
		if z.i >= len(m.patRows) {
			return nil // the list changed since it was drawn
		}
		m.patSel = z.i
		if right {
			return m.openPatternMenu(m.patRows[z.i], ms)
		}
		if double || ms.Mod&tea.ModAlt != 0 {
			return m.onlyPattern(m.patRows[z.i].id)
		}
	case zPatHide:
		if z.i < len(m.patRows) {
			return m.togglePatternHidden(m.patRows[z.i].id)
		}
	case zStatusHint:
		return m.runAction(z.key)
	}
	return nil
}

// runAction runs a named action (used by status bar hints and the palette).
func (m *Model) runAction(name string) tea.Cmd {
	for _, a := range m.actions() {
		if a.id == name {
			return a.run(m)
		}
	}
	return nil
}
