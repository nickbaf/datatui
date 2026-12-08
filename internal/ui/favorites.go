package ui

import (
	"errors"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nickbaf/datatui/internal/config"
	"github.com/nickbaf/datatui/internal/favorites"
	"github.com/nickbaf/datatui/internal/parse"
)

// Favorites: the sources of the current session (and its filter) can be
// saved under a name, then opened again from the launcher or with
// `datatui @name`. Saves go through the same lock as field-role saves, so
// two changes to the config file never overwrite each other, and a config
// file that cannot be read is never replaced.

// favoritesMsg reports the result of a change to the saved favorites.
type favoritesMsg struct {
	favs []config.Favorite // the favorites now in the file (nil on error)
	note string            // toast on success
	err  error
}

// changeFavorites runs change on the config file off the UI goroutine,
// serialized with every other config save.
func (m *Model) changeFavorites(note string, change func(c *config.Config) error) tea.Cmd {
	path := m.opts.ConfigPath
	if path == "" {
		m.flash("favorites cannot be saved: no config file location", true)
		return nil
	}
	if m.saver == nil {
		m.saver = &roleSaver{}
	}
	sv := m.saver
	return func() tea.Msg {
		sv.mu.Lock()
		defer sv.mu.Unlock()
		c, err := config.Update(path, change)
		if err != nil {
			return favoritesMsg{err: err}
		}
		return favoritesMsg{favs: c.Favorites, note: note}
	}
}

func (m *Model) onFavorites(msg favoritesMsg) {
	if msg.err != nil {
		m.flash("favorites: "+msg.err.Error(), true)
		return
	}
	m.favs = msg.favs
	if m.launcher != nil {
		m.launcher.clamp(m)
	}
	if msg.note != "" {
		m.flash(msg.note, false)
	}
}

// findFav returns the saved favorite with this name.
func (m *Model) findFav(name string) (config.Favorite, bool) {
	c := config.Config{Favorites: m.favs}
	return c.Favorite(name)
}

// saveFavorite starts "Save as favorite…": it captures what this session
// opened and its filter, and asks for a name.
func (m *Model) saveFavorite() tea.Cmd {
	f, err := favorites.FromSources(m.started)
	if err != nil {
		if errors.Is(err, favorites.ErrStdin) {
			m.flash("can't save piped input as a favorite — save the command instead: datatui fav add NAME -- cmd 'your command'", true)
		} else {
			m.flash("can't save as a favorite: "+err.Error(), true)
		}
		return nil
	}
	if m.opts.ConfigPath == "" {
		m.flash("favorites cannot be saved: no config file location", true)
		return nil
	}
	f.Filter = m.applied
	def := m.favName
	if def == "" {
		def = favorites.DefaultName(f)
	}
	p := &prompt{
		title: "Save as favorite",
		text:  favorites.Describe(f),
		input: true,
		hint:  "enter save · esc cancel",
	}
	p.in.Set(def)
	p.ok = func(m *Model, val string) (tea.Cmd, string) {
		name := config.SanitizeName(val)
		if name == "" {
			return nil, "type a name"
		}
		f.Name = name
		write := func(m *Model, replace bool) tea.Cmd {
			m.favName = name
			note := "saved favorite @" + name + " · open it with: datatui " + favorites.Ref(name)
			return m.changeFavorites(note, func(c *config.Config) error {
				if old, ok := c.Favorite(name); ok && !replace {
					return fmt.Errorf("a favorite named %q was just saved elsewhere; save again to replace it", old.Name)
				}
				_, err := c.PutFavorite(f)
				return err
			})
		}
		if old, ok := m.findFav(name); ok {
			m.prompt = &prompt{
				title: "Replace favorite?",
				text:  fmt.Sprintf("@%s already exists: %s", old.Name, favorites.Describe(old)),
				hint:  "y / enter replace · n / esc keep the old one",
				ok:    func(m *Model, _ string) (tea.Cmd, string) { return write(m, true), "" },
			}
			return nil, ""
		}
		return write(m, false), ""
	}
	m.prompt = p
	return nil
}

// confirmDeleteFavorite asks before deleting a favorite.
func (m *Model) confirmDeleteFavorite(name string) {
	f, ok := m.findFav(name)
	if !ok {
		return
	}
	m.prompt = &prompt{
		title: "Delete favorite?",
		text:  fmt.Sprintf("@%s · %s", f.Name, favorites.Describe(f)),
		hint:  "y / enter delete · n / esc keep it",
		ok: func(m *Model, _ string) (tea.Cmd, string) {
			return m.changeFavorites("deleted favorite @"+f.Name, func(c *config.Config) error {
				c.RemoveFavorite(f.Name)
				return nil
			}), ""
		},
	}
}

// renameFavorite asks for a new name.
func (m *Model) renameFavorite(name string) {
	f, ok := m.findFav(name)
	if !ok {
		return
	}
	p := &prompt{title: "Rename favorite", text: "@" + f.Name + " · " + favorites.Describe(f), input: true, hint: "enter rename · esc cancel"}
	p.in.Set(f.Name)
	p.ok = func(m *Model, val string) (tea.Cmd, string) {
		nn := config.SanitizeName(val)
		if nn == "" {
			return nil, "type a name"
		}
		if nn == f.Name {
			return nil, ""
		}
		if other, ok := m.findFav(nn); ok && !config.SameName(other.Name, f.Name) {
			return nil, fmt.Sprintf("@%s already exists", other.Name)
		}
		if m.favName != "" && config.SameName(m.favName, f.Name) {
			m.favName = nn
		}
		return m.changeFavorites("renamed @"+f.Name+" to @"+nn, func(c *config.Config) error {
			return c.RenameFavorite(f.Name, nn)
		}), ""
	}
	m.prompt = p
}

// manageFavorites opens a menu of the saved favorites; each one offers
// rename and delete.
func (m *Model) manageFavorites() tea.Cmd {
	if len(m.favs) == 0 {
		m.flash("no favorites yet · ctrl+p → Save as favorite… saves what is open now", false)
		return nil
	}
	var items []menuItem
	for _, f := range m.favs {
		name := f.Name
		items = append(items, menuItem{label: "@" + name + "  " + short(favorites.Describe(f), 40), act: func(m *Model) tea.Cmd {
			m.menu = &menu{x: m.w/2 - 16, y: 4, title: "@" + name, items: []menuItem{
				{label: "Rename…", act: func(m *Model) tea.Cmd { m.renameFavorite(name); return nil }},
				{label: "Delete…", act: func(m *Model) tea.Cmd { m.confirmDeleteFavorite(name); return nil }},
			}}
			return nil
		}})
	}
	m.menu = &menu{x: m.w/2 - 30, y: 3, title: "favorites", items: items}
	return nil
}

// ---------- prompt ----------

// prompt is a small modal dialog: a question to confirm (y/n), or a line of
// text to enter.
type prompt struct {
	title string
	text  string
	input bool // ask for text, not yes/no
	in    editor
	err   string
	hint  string
	// ok runs on confirm with the text entered. A non-empty message keeps
	// the prompt open and shows it as an error.
	ok func(m *Model, val string) (tea.Cmd, string)
}

func (m *Model) promptOK() tea.Cmd {
	p := m.prompt
	m.prompt = nil
	if p == nil || p.ok == nil {
		return nil
	}
	cmd, msg := p.ok(m, p.in.String())
	if msg != "" {
		p.err = msg
		m.prompt = p
	}
	return cmd
}

func (m *Model) promptKey(k tea.KeyPressMsg) tea.Cmd {
	p := m.prompt
	switch k.String() {
	case "esc":
		m.prompt = nil
		return nil
	case "enter":
		return m.promptOK()
	}
	if !p.input {
		switch k.String() {
		case "y", "Y":
			return m.promptOK()
		case "n", "N", "q":
			m.prompt = nil
		}
		return nil
	}
	if changed, _ := p.in.Handle(k); changed {
		p.err = ""
	}
	return nil
}

func (m *Model) promptClick(ms tea.Mouse) tea.Cmd {
	z := m.hit(ms.X, ms.Y)
	switch {
	case z != nil && z.kind == zPromptOK:
		return m.promptOK()
	case z != nil && z.kind == zPromptBox:
		return nil // inside the dialog
	}
	m.prompt = nil // a click outside cancels
	return nil
}

func (m *Model) renderPrompt() *lipgloss.Layer {
	p := m.prompt
	w := 64
	if w > m.w-4 {
		w = m.w - 4
	}
	if w < 10 {
		w = 10
	}
	var rows []string
	for _, l := range strings.Split(ansi.Hardwrap(sanitize(p.text), w-2, true), "\n") {
		rows = append(rows, seg(sDim, " "+l, cPanel))
		if len(rows) >= 3 {
			break
		}
	}
	rows = append(rows, "")
	if p.input {
		in := p.in.String()
		rows = append(rows, seg(sAccent, " › ", cPanel)+seg(sText, short(in, w-5), cPanel)+st().Background(cText).Render(" "))
	}
	if p.err != "" {
		rows = append(rows, seg(levelStyle(parse.LevelError), " "+short(p.err, w-2), cPanel))
	} else {
		rows = append(rows, "")
	}
	okLabel := " OK "
	if !p.input {
		okLabel = " Yes "
	}
	btn := st().Foreground(cBg).Background(cAccent).Bold(true).Render(okLabel)
	rows = append(rows, " "+btn+seg(sFaint, "  "+short(p.hint, w-ansi.StringWidth(okLabel)-4), cPanel))
	h := len(rows) + 2
	x := (m.w - w - 2) / 2
	y := (m.h - h) / 2
	if y < 0 {
		y = 0
	}
	if x < 0 {
		x = 0
	}
	m.addZone(zone{x: x, y: y, w: w + 2, h: h, kind: zPromptBox})
	m.addZone(zone{x: x + 2, y: y + len(rows), w: ansi.StringWidth(okLabel), h: 1, kind: zPromptOK})
	return lipgloss.NewLayer(box(p.title, rows, w)).X(x).Y(y).Z(8)
}
