package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nickbaf/datatui/internal/config"
	"github.com/nickbaf/datatui/internal/favorites"
	"github.com/nickbaf/datatui/internal/parse"
	"github.com/nickbaf/datatui/internal/source"
)

// The launcher is the start screen, shown when datatui is run with nothing
// to open: the saved favorites, then Kubernetes…, Docker… and Open file….

type launchKind int

const (
	launchFav launchKind = iota
	launchK8s
	launchDocker
	launchFile
)

type launchItem struct {
	kind   launchKind
	name   string // favorite name
	label  string
	detail string
}

type launcher struct {
	cursor    int
	top       int
	filter    editor
	filtering bool       // "/" was pressed: typing goes to the filter
	open      *fileInput // the "Open file…" screen, when shown
	warn      string     // problems found loading favorites
}

// fileInput is the "Open file…" screen: a path with tab completion.
type fileInput struct {
	in     editor
	follow bool
	err    string
	cands  []string // completions of the last tab
}

func newLauncher(warn string) *launcher { return &launcher{warn: warn} }

// items lists what the launcher offers: the favorites matching the filter,
// then the ways to start from scratch.
func (l *launcher) items(m *Model) []launchItem {
	q := strings.ToLower(strings.TrimSpace(l.filter.String()))
	var out []launchItem
	for _, f := range m.favs {
		d := favorites.Describe(f)
		if q != "" && !strings.Contains(strings.ToLower(f.Name), q) && !strings.Contains(strings.ToLower(d), q) {
			continue
		}
		out = append(out, launchItem{kind: launchFav, name: f.Name, label: f.Name, detail: d})
	}
	return append(out,
		launchItem{kind: launchK8s, label: "Kubernetes…", detail: "pick a context, namespace and pods"},
		launchItem{kind: launchDocker, label: "Docker…", detail: "pick running containers"},
		launchItem{kind: launchFile, label: "Open file…", detail: "type a path (tab completes)"},
	)
}

func (l *launcher) clamp(m *Model) {
	n := len(l.items(m))
	if l.cursor >= n {
		l.cursor = n - 1
	}
	if l.cursor < 0 {
		l.cursor = 0
	}
}

func (l *launcher) current(m *Model) *launchItem {
	its := l.items(m)
	if l.cursor >= 0 && l.cursor < len(its) {
		return &its[l.cursor]
	}
	return nil
}

func (m *Model) launcherKey(k tea.KeyPressMsg) tea.Cmd {
	l := m.launcher
	if m.menu != nil {
		return m.menuKey(k)
	}
	if l.open != nil {
		return m.fileInputKey(k)
	}
	key := k.String()
	switch key {
	case "up", "ctrl+p":
		l.cursor--
	case "down", "ctrl+n":
		l.cursor++
	case "pgup":
		l.cursor -= 10
	case "pgdown":
		l.cursor += 10
	case "enter":
		l.filtering = false
		return m.launch(l.current(m))
	case "esc":
		switch {
		case l.filter.String() != "":
			l.filter.Set("")
			l.filtering = false
			l.cursor = 0
		case l.filtering:
			l.filtering = false
		default:
			m.quitting = true
			return tea.Quit
		}
	default:
		if l.filtering {
			if key == "backspace" && l.filter.String() == "" {
				l.filtering = false
				break
			}
			if changed, _ := l.filter.Handle(k); changed {
				l.cursor = 0
			}
			break
		}
		switch key {
		case "k":
			l.cursor--
		case "j":
			l.cursor++
		case "g", "home":
			l.cursor = 0
		case "G", "end":
			l.cursor = len(l.items(m)) - 1
		case "/":
			l.filtering = true
		case "q":
			m.quitting = true
			return tea.Quit
		case "d", "delete", "x":
			if it := l.current(m); it != nil && it.kind == launchFav {
				m.confirmDeleteFavorite(it.name)
			}
		case "r":
			if it := l.current(m); it != nil && it.kind == launchFav {
				m.renameFavorite(it.name)
			}
		case "m":
			if it := l.current(m); it != nil {
				m.openLaunchMenu(*it, m.w/2-12, m.h/2-3)
			}
		}
	}
	l.clamp(m)
	return nil
}

// launch opens a launcher item.
func (m *Model) launch(it *launchItem) tea.Cmd {
	if it == nil {
		return nil
	}
	switch it.kind {
	case launchFav:
		f, ok := m.findFav(it.name)
		if !ok {
			return nil
		}
		return m.openFavorite(f)
	case launchK8s:
		return m.openPicker(&Picker{Kind: "k8s", K8s: &source.K8s{Tail: -1}})
	case launchDocker:
		return m.openPicker(&Picker{Kind: "docker", Docker: &source.Docker{Tail: -1}})
	case launchFile:
		m.launcher.open = &fileInput{follow: true}
	}
	return nil
}

func (m *Model) openPicker(p *Picker) tea.Cmd {
	m.opts.Picker = p
	m.mode = modePicker
	return p.init()
}

// backToLauncher returns from the picker to the launcher it came from. It
// reports false when the app did not start on the launcher.
func (m *Model) backToLauncher() bool {
	if m.launcher == nil {
		return false
	}
	m.opts.Picker = nil
	m.mode = modeLauncher
	return true
}

// openFavorite starts the sources of a favorite. The favorite's filter is
// used unless one was given with -q.
func (m *Model) openFavorite(f config.Favorite) tea.Cmd {
	srcs, title, err := favorites.Sources(f)
	if err != nil {
		m.flash(err.Error(), true)
		return nil
	}
	m.leaveLauncher(title)
	m.favName = f.Name
	var cmd tea.Cmd
	if m.opts.Filter == "" && f.Filter != "" {
		cmd = m.setFilterText(f.Filter)
	}
	m.startSources(srcs...)
	return cmd
}

func (m *Model) leaveLauncher(title string) {
	m.launcher = nil
	m.menu = nil
	m.mode = modeLogs
	m.title = title
}

// openLaunchMenu is the right-click menu of a launcher item.
func (m *Model) openLaunchMenu(it launchItem, x, y int) {
	items := []menuItem{{label: "Open", act: func(m *Model) tea.Cmd { return m.launch(&it) }}}
	title := it.label
	if it.kind == launchFav {
		name := it.name
		title = "@" + name
		items = append(items,
			menuItem{label: "Rename…", act: func(m *Model) tea.Cmd { m.renameFavorite(name); return nil }},
			menuItem{label: "Delete…", act: func(m *Model) tea.Cmd { m.confirmDeleteFavorite(name); return nil }},
		)
	}
	m.menu = &menu{x: x, y: y, title: title, items: items}
}

func (m *Model) launcherClick(ms tea.Mouse) tea.Cmd {
	l := m.launcher
	z := m.hit(ms.X, ms.Y)
	if m.menu != nil {
		if z != nil && z.kind == zMenuItem {
			return m.runMenu(z.i)
		}
		m.menu = nil
		return nil
	}
	if z == nil {
		return nil
	}
	right := ms.Button == tea.MouseRight
	switch z.kind {
	case zLaunchItem:
		its := l.items(m)
		if z.i >= len(its) {
			return nil
		}
		l.cursor = z.i
		if right {
			m.openLaunchMenu(its[z.i], ms.X, ms.Y)
			return nil
		}
		return m.launch(&its[z.i])
	case zLaunchFilter:
		l.filtering = true
	case zFileCand:
		if l.open != nil && z.i < len(l.open.cands) {
			l.open.in.Set(l.open.cands[z.i])
			l.open.err = ""
			return m.fileInputTab()
		}
	case zFileFollow:
		if l.open != nil {
			l.open.follow = !l.open.follow
		}
	}
	return nil
}

func (m *Model) launcherWheel(down bool) {
	l := m.launcher
	if m.menu != nil || l.open != nil {
		return
	}
	if down {
		l.cursor += 3
	} else {
		l.cursor -= 3
	}
	l.clamp(m)
}

// ---------- Open file… ----------

func (m *Model) fileInputKey(k tea.KeyPressMsg) tea.Cmd {
	fi := m.launcher.open
	switch k.String() {
	case "esc":
		m.launcher.open = nil
	case "tab":
		return m.fileInputTab()
	case "enter":
		return m.fileInputOpen()
	case "ctrl+t":
		fi.follow = !fi.follow
	default:
		if changed, _ := fi.in.Handle(k); changed {
			fi.err, fi.cands = "", nil
		}
	}
	return nil
}

func (m *Model) fileInputTab() tea.Cmd {
	fi := m.launcher.open
	done, cands := completePath(fi.in.String())
	fi.in.Set(done)
	fi.cands = cands
	fi.err = ""
	if len(cands) == 0 && done == fi.in.String() {
		if _, err := os.Stat(expandHome(done)); err != nil && done != "" {
			fi.err = "nothing matches"
		}
	}
	return nil
}

func (m *Model) fileInputOpen() tea.Cmd {
	fi := m.launcher.open
	p := strings.TrimSpace(fi.in.String())
	if p == "" {
		fi.err = "type the path of a log file (tab completes)"
		return nil
	}
	path := expandHome(p)
	st, err := os.Stat(path)
	if err != nil {
		fi.err = "no such file: " + p
		return nil
	}
	if st.IsDir() {
		// Show what is inside instead of opening a directory.
		if !strings.HasSuffix(p, string(filepath.Separator)) {
			fi.in.Set(p + string(filepath.Separator))
		}
		return m.fileInputTab()
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	m.leaveLauncher(filepath.Base(path))
	m.startSources(source.File{Path: path, Follow: fi.follow})
	return nil
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}

// maxCands is the most completions completePath lists.
const maxCands = 200

// completePath completes a path like a shell: to the only match (with a
// trailing separator for a directory), or to the longest prefix all
// matches share, returning the matches when there are several. Hidden
// entries are offered only when the typed name starts with a dot.
func completePath(in string) (string, []string) {
	dir, base := filepath.Split(in)
	readDir := expandHome(dir)
	if readDir == "" {
		readDir = "."
	}
	ents, err := os.ReadDir(readDir)
	if err != nil {
		return in, nil
	}
	var names []string
	for _, e := range ents {
		n := e.Name()
		if !strings.HasPrefix(n, base) || (strings.HasPrefix(n, ".") && !strings.HasPrefix(base, ".")) {
			continue
		}
		isDir := e.IsDir()
		if !isDir && e.Type()&os.ModeSymlink != 0 {
			if st, err := os.Stat(filepath.Join(readDir, n)); err == nil && st.IsDir() {
				isDir = true
			}
		}
		if isDir {
			n += string(filepath.Separator)
		}
		names = append(names, n)
	}
	sort.Strings(names)
	switch len(names) {
	case 0:
		return in, nil
	case 1:
		return dir + names[0], nil
	}
	pre := names[0]
	for _, n := range names[1:] {
		for !strings.HasPrefix(n, pre) {
			pre = pre[:len(pre)-1]
		}
	}
	// Never end inside a character ("é" and "è" share their first byte).
	for !utf8.ValidString(pre) {
		pre = pre[:len(pre)-1]
	}
	if len(names) > maxCands {
		names = names[:maxCands]
	}
	cands := make([]string, len(names))
	for i, n := range names {
		cands[i] = dir + n
	}
	return dir + pre, cands
}

// ---------- view ----------

func (m *Model) renderLauncher() string {
	base := m.launcher.view(m)
	if m.menu == nil && m.prompt == nil {
		return fitScreen(base, m.w, m.h)
	}
	layers := []*lipgloss.Layer{lipgloss.NewLayer(base)}
	if m.menu != nil {
		layers = append(layers, m.renderMenu())
	}
	if m.prompt != nil {
		layers = append(layers, m.renderPrompt())
	}
	return fitScreen(lipgloss.NewCompositor(layers...).Render(), m.w, m.h)
}

// launcherGeometry places the launcher box like the picker's.
func (m *Model) launcherGeometry() (x, y, w, h int) {
	w = 80
	if w > m.w-4 {
		w = m.w - 4
	}
	h = m.h - 4
	if h > 30 {
		h = 30
	}
	x = (m.w - w - 2) / 2
	y = (m.h - h - 2) / 2
	if y < 0 {
		y = 0
	}
	return
}

func (l *launcher) view(m *Model) string {
	x, y, w, h := m.launcherGeometry()
	var rows []string
	add := func(r string) { rows = append(rows, r) }
	title := "datatui — open logs"
	var footer string
	if l.open != nil {
		title = "Open a file"
		footer = l.fileView(m, x, y, w, h, add)
	} else {
		footer = l.listView(m, x, y, w, h, add)
	}
	body := h - 1
	if len(rows) > body {
		rows = rows[:body]
	}
	for len(rows) < body {
		rows = append(rows, "")
	}
	if m.toast != "" && toastFresh(m) {
		sty := sAccent
		if m.toastErr {
			sty = levelStyle(parse.LevelError)
		}
		footer = seg(sty, " "+short(m.toast, w-2), cPanel)
	}
	rows = append(rows, footer)
	b := box(title, rows, w)
	out := make([]string, 0, m.h)
	for i := 0; i < y; i++ {
		out = append(out, "")
	}
	for _, line := range strings.Split(b, "\n") {
		out = append(out, strings.Repeat(" ", x)+line)
	}
	for len(out) < m.h {
		out = append(out, "")
	}
	return strings.Join(out, "\n")
}

// listView draws the favorites and actions; it returns the footer.
func (l *launcher) listView(m *Model, x, y, w, h int, add func(string)) string {
	its := l.items(m)
	nFav := len(its) - 3
	n := 0 // rows added so far
	line := func(s string) { add(s); n++ }
	// zoneRow makes the row just added clickable (rows start below the
	// box's top border, at y+1). Rows past the box's body are cut off when
	// it is drawn, so they get no zone (it would cover the border, the
	// footer or the blank lines below).
	zoneRow := func(kind zoneKind, i int) {
		if n <= h-1 {
			m.addZone(zone{x: x + 1, y: y + n, w: w, h: 1, kind: kind, i: i})
		}
	}

	in := l.filter.String()
	if l.filtering || in != "" {
		cur := ""
		if l.filtering {
			cur = st().Background(cText).Render(" ")
		}
		line(seg(sAccent, " ⌕ ", cPanel) + seg(sText, short(in, w-6), cPanel) + cur)
	} else {
		line(seg(sAccent, " ⌕ ", cPanel) + seg(sFaint, "press / to search your favorites", cPanel))
	}
	zoneRow(zLaunchFilter, 0)
	if l.warn != "" {
		line(seg(levelStyle(parse.LevelWarn), " "+short("⚠ "+l.warn, w-2), cPanel))
	}
	line("")
	head := " FAVORITES"
	if len(m.favs) > 0 {
		head += fmt.Sprintf(" (%d)", len(m.favs))
	}
	line(seg(sHeader, head, cPanel))

	// The favorites get whatever the START section leaves.
	win := (h - 1) - n - 5
	if win < 1 {
		win = 1
	}
	nameW := 8
	for _, it := range its {
		if c := ansi.StringWidth(sanitize(it.label)); c > nameW {
			nameW = c
		}
	}
	if nameW > 24 {
		nameW = 24
	}
	row := func(i int, icon string) {
		it := its[i]
		bg := cPanel
		if i == l.cursor {
			bg = cSelFocus
		}
		lbl := fitPlain(" "+icon+" "+sanitize(it.label), nameW+4)
		det := short(it.detail, w-nameW-6)
		line(padStyled(seg(sText, lbl, bg)+seg(sFaint, "  "+det, bg), w, bg))
		zoneRow(zLaunchItem, i)
	}
	switch {
	case len(m.favs) == 0:
		hint := []string{
			"No favorites yet. Open some logs below (or from the command line),",
			"then press ctrl+p → Save as favorite… to come back to them here.",
			"From a shell: datatui fav add NAME -- k8s -n prod -l app=api",
		}
		for i, hl := range hint {
			if i >= win {
				break
			}
			line(seg(sDim, " "+short(hl, w-2), cPanel))
		}
	case nFav == 0:
		line(seg(sDim, " no favorite matches “"+short(in, w-30)+"”", cPanel))
	default:
		if l.cursor < nFav {
			if l.cursor < l.top {
				l.top = l.cursor
			}
			if l.cursor >= l.top+win {
				l.top = l.cursor - win + 1
			}
		}
		if l.top > nFav-win {
			l.top = nFav - win
		}
		if l.top < 0 {
			l.top = 0
		}
		for i := l.top; i < nFav && i < l.top+win; i++ {
			row(i, "★")
		}
	}
	line("")
	line(seg(sHeader, " START", cPanel))
	icons := []string{"⎈", "◆", "▤"}
	for i := nFav; i < len(its); i++ {
		row(i, icons[i-nFav])
	}
	return seg(sFaint, " "+short("↑↓ move · enter open · / search · right-click or m: menu · d delete · q quit", w-2), cPanel)
}

// fileView draws the Open file… screen; it returns the footer.
func (l *launcher) fileView(m *Model, x, y, w, h int, add func(string)) string {
	fi := l.open
	n := 0
	line := func(s string) { add(s); n++ }
	line(seg(sDim, " Path of a log file (relative to "+short(cwd(), w-30)+"):", cPanel))
	line(seg(sAccent, " › ", cPanel) + seg(sText, short(fi.in.String(), w-5), cPanel) + st().Background(cText).Render(" "))
	mark := "◻"
	if fi.follow {
		mark = "◼"
	}
	line(seg(sText, " "+mark+" keep following as it grows", cPanel) + seg(sFaint, "  ctrl+t", cPanel))
	if n <= h-1 {
		m.addZone(zone{x: x + 1, y: y + n, w: w, h: 1, kind: zFileFollow})
	}
	if fi.err != "" {
		line(seg(levelStyle(parse.LevelError), " "+short(fi.err, w-2), cPanel))
	} else {
		line("")
	}
	room := h - 1 - n - 1
	for i, c := range fi.cands {
		if i >= room {
			line(seg(sFaint, fmt.Sprintf(" … %d more", len(fi.cands)-i), cPanel))
			break
		}
		line(seg(sText, " "+short(filepath.Base(strings.TrimSuffix(c, string(filepath.Separator)))+suffixSep(c), w-2), cPanel))
		if n <= h-1 {
			m.addZone(zone{x: x + 1, y: y + n, w: w, h: 1, kind: zFileCand, i: i})
		}
	}
	return seg(sFaint, " tab complete · enter open · esc back", cPanel)
}

func suffixSep(p string) string {
	if strings.HasSuffix(p, string(filepath.Separator)) {
		return string(filepath.Separator)
	}
	return ""
}

func cwd() string {
	d, err := os.Getwd()
	if err != nil {
		return "."
	}
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(d, home) {
		d = "~" + d[len(home):]
	}
	return d
}

func toastFresh(m *Model) bool { return m.toast != "" && time.Since(m.toastAt) < 4*time.Second }
