package ui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nickbaf/datatui/internal/parse"
)

// ---------- context menu ----------

type menuItem struct {
	label string
	act   func(m *Model) tea.Cmd
}

type menu struct {
	x, y  int
	title string
	items []menuItem
	sel   int
	// origin is the zone whose left click opened the menu, clicked at
	// (ox, oy); a quick second click there is a double click on it.
	origin *zone
	ox, oy int
}

func (m *Model) runMenu(i int) tea.Cmd {
	mn := m.menu
	m.menu = nil
	if mn == nil || i < 0 || i >= len(mn.items) {
		return nil
	}
	return mn.items[i].act(m)
}

func (m *Model) menuKey(k tea.KeyPressMsg) tea.Cmd {
	switch k.String() {
	case "esc", "q":
		m.menu = nil
	case "j", "down", "tab":
		m.menu.sel = (m.menu.sel + 1) % len(m.menu.items)
	case "k", "up", "shift+tab":
		m.menu.sel = (m.menu.sel - 1 + len(m.menu.items)) % len(m.menu.items)
	case "enter", "space":
		return m.runMenu(m.menu.sel)
	default:
		// Number shortcuts 1-9.
		if s := k.String(); len(s) == 1 && s[0] >= '1' && s[0] <= '9' {
			return m.runMenu(int(s[0] - '1'))
		}
	}
	return nil
}

// short sanitizes s and truncates it to at most n terminal cells.
func short(s string, n int) string {
	s = sanitize(s)
	if n <= 0 {
		return ""
	}
	if ansi.StringWidth(s) > n {
		return truncate(s, n, "…")
	}
	return s
}

// openFieldMenu opens the menu for a field and one of its values. The names
// msg, level and source stand for the parsed message, level and source.
func (m *Model) openFieldMenu(key, val string, ms tea.Mouse) tea.Cmd {
	var roles []menuItem
	if key != "msg" && key != "level" && key != "source" {
		roles = m.roleItems(key, parse.RoleNone)
	}
	return m.openFieldMenuWith(key, val, ms, roles)
}

// openFieldMenuWith is openFieldMenu with the field role items given.
func (m *Model) openFieldMenuWith(key, val string, ms tea.Mouse, roles []menuItem) tea.Cmd {
	items := []menuItem{
		{label: fmt.Sprintf("Only  %s = %s", key, short(val, 30)), act: func(m *Model) tea.Cmd { return m.addTerm(fieldTerm(key, val, false)) }},
		{label: fmt.Sprintf("Hide  %s = %s", key, short(val, 30)), act: func(m *Model) tea.Cmd { return m.addTerm(fieldTerm(key, val, true)) }},
	}
	if key != "msg" && key != "level" && key != "source" {
		lbl := "Add as column"
		if m.hasColumn(key) {
			lbl = "Remove column"
		}
		items = append(items,
			menuItem{label: lbl, act: func(m *Model) tea.Cmd { m.toggleColumn(key); return nil }},
			menuItem{label: "Only lines that have " + key, act: func(m *Model) tea.Cmd { return m.addTerm("has:" + key) }},
		)
	}
	if key == "source" {
		items = append(items, menuItem{label: "Solo this source", act: func(m *Model) tea.Cmd { return m.soloSource(val) }})
	}
	items = append(items, roles...)
	items = append(items, menuItem{label: "Copy value", act: func(m *Model) tea.Cmd { return m.copyText(val, key) }})
	m.menu = &menu{x: ms.X, y: ms.Y, title: key, items: items}
	return nil
}

// synthRole is the role of the parsed value shown under a reserved name.
func synthRole(key string) parse.Role {
	switch key {
	case "level":
		return parse.RoleLevel
	case "msg":
		return parse.RoleMsg
	case "time":
		return parse.RoleTime
	}
	return parse.RoleNone
}

// openCellMenu opens the menu for the table cell under the mouse.
func (m *Model) openCellMenu(ms tea.Mouse) tea.Cmd {
	e := m.selected()
	if e == nil {
		return nil
	}
	col := m.columnAt(ms.X)
	key := col
	val, ok := e.Get(key)
	if key == "time" || key == "" || !ok {
		key, val = "msg", e.Msg
	}
	if col == "msg" && !m.keyMenu {
		// A click on one of the fields after the message: that field.
		if k, v, ok := m.msgFieldAt(ms.X); ok {
			col, key, val = k, k, v
		}
	}
	var roles []menuItem
	switch r := synthRole(col); {
	case r != parse.RoleNone:
		// The level, time or message column: offer to stop using the
		// field it came from, if the user chose it.
		roles = m.roleItems(e.RoleKey(r), r)
	case key == "source" && e.Source != "":
	case key != "msg":
		roles = m.roleItems(key, parse.RoleNone)
	}
	if err := m.openFieldMenuWith(key, val, ms, roles); err != nil {
		return err
	}
	pat := e.Pattern
	raw := e.Raw
	m.menu.items = append(m.menu.items,
		menuItem{label: "Only this message pattern", act: func(m *Model) tea.Cmd { return m.onlyPattern(pat) }},
		menuItem{label: "Hide this message pattern", act: func(m *Model) tea.Cmd { return m.togglePatternHidden(pat) }},
		menuItem{label: "Copy whole line", act: func(m *Model) tea.Cmd { return m.copyText(raw, "line") }},
	)
	return nil
}

// openDetailMenu opens the menu for field i of the detail pane.
func (m *Model) openDetailMenu(i int, ms tea.Mouse) tea.Cmd {
	e := m.selected()
	fs := m.detailFields()
	if e == nil || i < 0 || i >= len(fs) {
		return nil
	}
	f := fs[i]
	var roles []menuItem
	if i < detailParsed(e) {
		if r := synthRole(f.Key); r != parse.RoleNone {
			roles = m.roleItems(e.RoleKey(r), r)
		}
	} else {
		roles = m.roleItems(f.Key, parse.RoleNone)
	}
	return m.openFieldMenuWith(f.Key, f.Value, ms, roles)
}

func (m *Model) openSideMenu(it sideItem, ms tea.Mouse) tea.Cmd {
	switch it.kind {
	case zSidebarValue:
		return m.openFieldMenu(it.key, it.val, ms)
	case zSidebarLevel:
		return m.openFieldMenuWith("level", it.key, ms, nil)
	case zSidebarSource:
		name := it.key
		m.menu = &menu{x: ms.X, y: ms.Y, title: name, items: []menuItem{
			{label: "Show / hide", act: func(m *Model) tea.Cmd { return m.toggleSource(name) }},
			{label: "Solo (hide all others)", act: func(m *Model) tea.Cmd { return m.soloSource(name) }},
			{label: "Show all sources", act: func(m *Model) tea.Cmd {
				m.hiddenSrc = map[string]bool{}
				return m.startFilter()
			}},
		}}
	case zSidebarField:
		key := it.key
		lbl := "Add as column"
		if m.hasColumn(key) {
			lbl = "Remove column"
		}
		items := []menuItem{
			{label: lbl, act: func(m *Model) tea.Cmd { m.toggleColumn(key); return nil }},
			{label: "Only lines that have " + key, act: func(m *Model) tea.Cmd { return m.addTerm("has:" + key) }},
			{label: "Only lines without " + key, act: func(m *Model) tea.Cmd { return m.addTerm("-has:" + key) }},
		}
		m.menu = &menu{x: ms.X, y: ms.Y, title: key, items: append(items, m.roleItems(key, parse.RoleNone)...)}
	case zSidebarHint:
		role, key := roleByName(it.val), it.key
		m.menu = &menu{x: ms.X, y: ms.Y, title: key, items: []menuItem{
			{label: "Use " + key + " as " + role.String(), act: func(m *Model) tea.Cmd { return m.useHint(role, key) }},
			{label: "Dismiss this hint", act: func(m *Model) tea.Cmd { m.dismissHint(role, key); return nil }},
		}}
	}
	return nil
}

func (m *Model) openPatternMenu(p patRow, ms tea.Mouse) tea.Cmd {
	id := p.id
	hideLbl := "Hide as noise"
	if m.hiddenPat[id] {
		hideLbl = "Show again"
	}
	tmpl := p.tmpl
	m.menu = &menu{x: ms.X, y: ms.Y, title: "pattern", items: []menuItem{
		{label: "Show only these lines", act: func(m *Model) tea.Cmd { return m.onlyPattern(id) }},
		{label: hideLbl, act: func(m *Model) tea.Cmd { return m.togglePatternHidden(id) }},
		{label: "Copy template", act: func(m *Model) tea.Cmd { return m.copyText(tmpl, "template") }},
	}}
	return nil
}

// ---------- command palette ----------

type action struct {
	id    string
	label string
	keys  string
	run   func(m *Model) tea.Cmd
}

func (m *Model) actions() []action {
	return []action{
		{"filter", "Edit filter", "/", func(m *Model) tea.Cmd { m.focusFilterBar(); return nil }},
		{"follow", "Follow live / pause", "f", func(m *Model) tea.Cmd { m.toggleFollow(); return nil }},
		{"patterns", "Patterns view (group similar messages)", "p", func(m *Model) tea.Cmd {
			if m.mode == modePatterns {
				m.mode = modeLogs
			} else {
				m.mode = modePatterns
			}
			return nil
		}},
		{"detail", "Show / hide detail pane", "enter", func(m *Model) tea.Cmd { m.showDetail = !m.showDetail; return nil }},
		{"sidebar", "Show / hide sidebar", "[", func(m *Model) tea.Cmd { m.showSidebar = !m.showSidebar; return nil }},
		{"hist", "Show / hide histogram", "H", func(m *Model) tea.Cmd { m.showHist = !m.showHist; return nil }},
		{"nexterr", "Jump to next warning/error", "e", func(m *Model) tea.Cmd { return m.jumpLevel(1) }},
		{"preverr", "Jump to previous warning/error", "E", func(m *Model) tea.Cmd { return m.jumpLevel(-1) }},
		{"errors", "Only warnings and errors", "", func(m *Model) tea.Cmd { return m.addTerm("level>=warn") }},
		{"zoomreset", "Reset time zoom", "z", func(m *Model) tea.Cmd { return m.setFilterText(strings.Join(m.removeTimeTerms(), " ")) }},
		{"clear", "Clear all filters", "C", func(m *Model) tea.Cmd { return m.clearAll() }},
		{"export", "Save matching lines to file", "ctrl+s", func(m *Model) tea.Cmd { return m.export() }},
		{"copy", "Copy selected line", "y", func(m *Model) tea.Cmd {
			if e := m.selected(); e != nil {
				return m.copyText(e.Raw, "line")
			}
			return nil
		}},
		{"scrollright", "Scroll right (long lines)", ">", func(m *Model) tea.Cmd { m.hscrollBy(m.hscrollStep()); return nil }},
		{"scrollleft", "Scroll left", "<", func(m *Model) tea.Cmd { m.hscrollBy(-m.hscrollStep()); return nil }},
		{"scrollstart", "Scroll to line start", "0", func(m *Model) tea.Cmd { m.hscroll, m.hoff = 0, 0; return nil }},
		{"cols", "Reset columns to automatic", "", func(m *Model) tea.Cmd {
			m.columns, m.colsTouched, m.colsUser = nil, false, false
			m.autoColumns()
			return nil
		}},
		{"nocols", "Remove all extra columns", "", func(m *Model) tea.Cmd { m.columns, m.colsTouched, m.colsUser = nil, true, true; return nil }},
		{"roles", "Reset field roles to automatic (level, time, message)", "", func(m *Model) tea.Cmd { return m.resetRoles() }},
		{"favorite", "Save as favorite… (these sources and filter)", "", func(m *Model) tea.Cmd { return m.saveFavorite() }},
		{"favorites", "Manage favorites… (rename, delete)", "", func(m *Model) tea.Cmd { return m.manageFavorites() }},
		{"help", "Keyboard & mouse help", "?", func(m *Model) tea.Cmd { m.help = true; return nil }},
		{"quit", "Quit", "q", func(m *Model) tea.Cmd { m.quitting = true; return tea.Quit }},
	}
}

type palette struct {
	in  editor
	sel int
}

func (m *Model) openPalette() { m.palette = &palette{} }

func (m *Model) paletteMatches() []action {
	q := strings.ToLower(m.palette.in.String())
	var out []action
	for _, a := range m.actions() {
		// Match the id too, so "export" finds "Save matching lines to file".
		if fuzzy(strings.ToLower(a.label), q) || fuzzy(a.id, q) {
			out = append(out, a)
		}
	}
	return out
}

func fuzzy(s, q string) bool {
	i := 0
	for _, r := range s {
		if i < len(q) && rune(q[i]) == r {
			i++
		}
	}
	return i == len(q)
}

func (m *Model) runPalette() tea.Cmd {
	acts := m.paletteMatches()
	sel := m.palette.sel
	m.palette = nil
	if sel >= 0 && sel < len(acts) {
		return acts[sel].run(m)
	}
	return nil
}

func (m *Model) paletteKey(k tea.KeyPressMsg) tea.Cmd {
	switch k.String() {
	case "esc":
		m.palette = nil
		return nil
	case "enter":
		return m.runPalette()
	case "down", "tab", "ctrl+n":
		m.palette.sel++
	case "up", "shift+tab", "ctrl+p":
		m.palette.sel--
	default:
		if changed, _ := m.palette.in.Handle(k); changed {
			m.palette.sel = 0
		}
	}
	n := len(m.paletteMatches())
	if m.palette.sel >= n {
		m.palette.sel = n - 1
	}
	if m.palette.sel < 0 {
		m.palette.sel = 0
	}
	return nil
}

var helpText = [][2]string{
	{"MOUSE", ""},
	{"click row", "select · opens detail"},
	{"double-click row", "toggle detail"},
	{"right-click", "menu: only / hide / column / copy"},
	{"right-click field", "use it as the level, time or message"},
	{"click value", "in sidebar or detail → filter on it"},
	{"click chip", "flip include ⇄ exclude · × removes"},
	{"drag histogram", "zoom into a time range · click jumps"},
	{"drag │ borders", "resize panes"},
	{"wheel", "scroll whatever is under the mouse"},
	{"swipe · shift+wheel", "scroll long lines sideways"},
	{"", ""},
	{"KEYS", ""},
	{"/", "filter (tab completes fields & values)"},
	{"↑↓ j k  pgup pgdn", "move · g/G top/bottom (G follows)"},
	{"shift+→ ←  > <", "scroll long lines sideways · 0 to start"},
	{"f", "follow live / pause"},
	{"enter  ]", "detail pane · [ sidebar · H histogram"},
	{"tab", "move focus sidebar ⇄ table ⇄ detail"},
	{"= / -", "in sidebar/detail: only / hide value"},
	{"c", "toggle field as column"},
	{"p", "patterns view · o only pattern · x hide"},
	{"e / E", "next / previous warning or error"},
	{"z", "reset time zoom · C clear all filters"},
	{"y", "copy line · ctrl+s save matches"},
	{"ctrl+p  :", "command palette · q quit"},
	{"m", "menu for the selected row, field or value"},
	{"--level-field KEY", "also --time-field, --msg-field (this run)"},
	{"", ""},
	{"FAVORITES", ""},
	{"ctrl+p → Save as…", "save these sources + filter under a name"},
	{"datatui @name", "open one · no args: start screen to pick"},
	{"datatui fav", "list · rm NAME · add NAME -- ARGS"},
	{"", ""},
	{"FILTER LANGUAGE", ""},
	{"timeout", "text anywhere · \"two words\" · /re.?ex/"},
	{"level:error,warn", "field contains (comma = or)"},
	{"user=42", "exact · latency>500 · level>=warn"},
	{"-pod:canary", "leading - excludes · has:trace_id"},
}
