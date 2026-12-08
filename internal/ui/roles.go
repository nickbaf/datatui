package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/nickbaf/datatui/internal/config"
	"github.com/nickbaf/datatui/internal/parse"
)

// Field roles: the user can say which field holds the level, the time or
// the message when automatic detection misses it. Changing a role re-parses
// every stored line in the background (see ingest.Pipeline.Reparse); the UI
// shows progress in a toast and refreshes everything when it is done.

// reparseMsg reports progress of a background re-parse. Messages of a
// re-parse that was superseded by a newer one are ignored.
type reparseMsg struct {
	id          int
	ch          chan reparseMsg
	done, total int
	finished    bool
	err         error
}

// rolesSavedMsg reports the result of saving the roles to the config file.
type rolesSavedMsg struct{ err error }

// reparseEvery is the minimum time between progress messages.
const reparseEvery = 100 * time.Millisecond

func waitReparse(ch chan reparseMsg) tea.Cmd {
	return func() tea.Msg { return <-ch }
}

// roleKeyLists returns the current preferred keys of every role.
func roleKeyLists() map[parse.Role][]string {
	l, t, ms := parse.RoleKeys()
	return map[parse.Role][]string{parse.RoleLevel: l, parse.RoleTime: t, parse.RoleMsg: ms}
}

func withoutKey(keys []string, key string) []string {
	var out []string
	for _, k := range keys {
		if !strings.EqualFold(k, key) {
			out = append(out, k)
		}
	}
	return out
}

// setRole makes key supply role (on) or stops it doing so. A key has at
// most one role, and the latest choice is preferred over earlier ones.
func (m *Model) setRole(role parse.Role, key string, on bool) tea.Cmd {
	lists := roleKeyLists()
	for r, ks := range lists {
		lists[r] = withoutKey(ks, key)
	}
	note := fmt.Sprintf("%s no longer used as %s", key, role)
	if on {
		lists[role] = append([]string{key}, lists[role]...)
		note = fmt.Sprintf("%s now read from %s", role, key)
		// The field becomes the role: it is no longer a column of its own.
		for i, c := range m.columns {
			if c == key {
				m.columns = append(m.columns[:i], m.columns[i+1:]...)
				break
			}
		}
	}
	return m.applyRoles(lists[parse.RoleLevel], lists[parse.RoleTime], lists[parse.RoleMsg], note)
}

// resetRoles goes back to automatic detection only.
func (m *Model) resetRoles() tea.Cmd {
	if l, t, ms := parse.RoleKeys(); len(l)+len(t)+len(ms) == 0 {
		m.flash("field roles are already automatic", false)
		return nil
	}
	return m.applyRoles(nil, nil, nil, "field roles reset to automatic")
}

// applyRoles installs new role keys, saves them and re-parses all lines.
func (m *Model) applyRoles(level, tim, msg []string, note string) tea.Cmd {
	parse.SetRoleKeys(level, tim, msg)
	m.reparseNote = note
	cmds := []tea.Cmd{m.startReparse()}
	if c := m.saveRoles(); c != nil {
		cmds = append(cmds, c)
	}
	return tea.Batch(cmds...)
}

// saveRoles writes the roles to the config file, off the UI goroutine.
// Roles given on the command line are for one run: nothing is saved then.
func (m *Model) saveRoles() tea.Cmd {
	path := m.opts.ConfigPath
	if path == "" {
		return nil
	}
	if m.opts.RolesFromFlags {
		m.reparseNote += " · not saved (field flags in use)"
		return nil
	}
	l, t, ms := parse.RoleKeys()
	if m.saver == nil {
		m.saver = &roleSaver{}
	}
	sv := m.saver
	sv.issued++
	seq := sv.issued
	return func() tea.Msg {
		// Commands run concurrently: write one at a time, and never an
		// older choice over a newer one.
		sv.mu.Lock()
		defer sv.mu.Unlock()
		if seq < sv.saved {
			return rolesSavedMsg{}
		}
		sv.saved = seq
		// Keep any other settings in the file. One that cannot be read is
		// left alone rather than replaced (its other settings would be lost).
		c, err := config.Load(path)
		if err != nil {
			return rolesSavedMsg{err}
		}
		c.Roles = config.Roles{Level: l, Time: t, Msg: ms}
		return rolesSavedMsg{config.Save(path, c)}
	}
}

// roleSaver orders the saves of the roles. issued is only touched on the UI
// goroutine; saved is guarded by mu.
type roleSaver struct {
	mu     sync.Mutex
	issued int
	saved  int
}

// startReparse cancels any running re-parse and starts a new one in the
// background. Progress arrives as reparseMsg.
func (m *Model) startReparse() tea.Cmd {
	if m.reparseCancel != nil {
		m.reparseCancel()
	}
	m.reparseID++
	id := m.reparseID
	ctx, cancel := context.WithCancel(m.ctx)
	m.reparseCancel = cancel
	m.reparsing = true
	m.flash("re-reading lines with the new field roles…", false)
	ch := make(chan reparseMsg, 1)
	pipe := m.pipe
	go func() {
		defer cancel()
		var last time.Time
		err := pipe.Reparse(ctx, func(done, total int) {
			if now := time.Now(); now.Sub(last) >= reparseEvery {
				last = now
				select {
				case ch <- reparseMsg{id: id, ch: ch, done: done, total: total}:
				default: // the UI has not read the last one yet
				}
			}
		})
		// Only this goroutine sends, so after taking back an unread
		// progress message there is room for the final one.
		select {
		case <-ch:
		default:
		}
		n := pipe.Store.Snapshot().Len()
		ch <- reparseMsg{id: id, ch: ch, done: n, total: n, finished: true, err: err}
	}()
	return waitReparse(ch)
}

func (m *Model) onReparse(msg reparseMsg) tea.Cmd {
	if msg.id != m.reparseID {
		return nil // superseded
	}
	if !msg.finished {
		pct := 0
		if msg.total > 0 {
			pct = msg.done * 100 / msg.total
		}
		m.flash(fmt.Sprintf("re-reading %s lines with the new field roles… %d%%", humanCount(msg.total), pct), false)
		return waitReparse(msg.ch)
	}
	m.reparsing = false
	m.reparseCancel = nil
	if msg.err != nil {
		if !errors.Is(msg.err, context.Canceled) {
			m.flash("re-reading lines failed: "+msg.err.Error(), true)
		}
		return nil
	}
	note := m.reparseNote
	// Pattern ids come from a new miner now; filters on old ids are void.
	if countTrue(m.hiddenPat)+countTrue(m.onlyPat) > 0 {
		note += " · pattern filters cleared"
	}
	m.hiddenPat, m.onlyPat = map[int32]bool{}, map[int32]bool{}
	m.miner = m.pipe.Miner()
	m.templates, m.tmplVer, m.patRows = nil, 0, nil
	m.keepSideSel(func() { m.storeStats = m.st.Stats() })
	m.storeStatsAt = time.Now()
	// Stats (levels, histogram, fields, patterns) are recomputed on the
	// next tick even though the line count did not change.
	m.lastStats, m.statsAt = statsKey{}, time.Time{}
	if !m.colsUser {
		m.columns, m.colsTouched = nil, false
	} else {
		cols := m.columns[:0:0]
		for _, c := range m.columns {
			if !isAnyRoleKey(c) {
				cols = append(cols, c)
			}
		}
		m.columns = cols
	}
	m.flash(fmt.Sprintf("%s · %s lines updated", note, humanCount(msg.total)), false)
	return m.startFilter()
}

func isAnyRoleKey(key string) bool {
	for _, r := range parse.Roles {
		if parse.IsRoleKey(r, key) {
			return true
		}
	}
	return false
}

// roleItems are the "Use as …" menu items for a field. synth is the role of
// a row that shows a parsed value (the level or message row of the detail
// pane) rather than a field; key is then the field it came from, and the
// only item offered is to stop using it.
func (m *Model) roleItems(key string, synth parse.Role) []menuItem {
	// Role keys are trimmed when set, so a key with surrounding spaces
	// could never be matched.
	if key == "" || strings.TrimSpace(key) != key {
		return nil
	}
	var items []menuItem
	for _, r := range parse.Roles {
		if synth != parse.RoleNone && r != synth {
			continue
		}
		if parse.IsRoleKey(r, key) {
			lbl := fmt.Sprintf("Stop using as %s  ✓ current", r)
			if synth != parse.RoleNone {
				lbl = fmt.Sprintf("Stop using %s as %s", key, r)
			}
			items = append(items, menuItem{label: lbl, act: func(m *Model) tea.Cmd { return m.setRole(r, key, false) }})
		} else if synth == parse.RoleNone {
			items = append(items, menuItem{label: "Use as " + r.String(), act: func(m *Model) tea.Cmd { return m.setRole(r, key, true) }})
		}
	}
	return items
}

// ---------- smart hints ----------

// roleHint suggests using a field as a role.
type roleHint struct {
	role parse.Role
	key  string
}

func (h roleHint) id() string { return h.role.String() + "\x00" + h.key }

func (h roleHint) label() string {
	return fmt.Sprintf("%s looks like a %s — use it?", h.key, h.role)
}

// shortLabel is label for a narrow sidebar.
func (h roleHint) shortLabel() string {
	return fmt.Sprintf("use %s as the %s?", h.key, h.role)
}

// Thresholds for suggesting a field as the level or the time.
const (
	hintMinSample = 20  // sampled lines needed before suggesting anything
	hintMinValues = 10  // non-empty values the field needs
	hintMissing   = 0.5 // share of lines without the role
	hintMatch     = 0.9 // share of the field's values that must fit the role
)

// roleHints suggests a field for the level and for the time when most
// recent lines have none but some field's values almost all look like one.
func (m *Model) roleHints() []roleHint {
	s := &m.stats
	if s.sampled < hintMinSample || m.reparsing {
		return nil
	}
	var out []roleHint
	pick := func(role parse.Role, missing int, fits func(f *fieldTop) int) {
		if float64(missing) < hintMissing*float64(s.sampled) {
			return
		}
		for i := range s.fields {
			f := &s.fields[i]
			h := roleHint{role, f.Key}
			if m.hintOff[h.id()] || isAnyRoleKey(f.Key) || f.NonEmpty < hintMinValues {
				continue
			}
			if float64(fits(f)) >= hintMatch*float64(f.NonEmpty) {
				out = append(out, h)
				return
			}
		}
	}
	pick(parse.RoleLevel, s.noLevel, func(f *fieldTop) int {
		if f.Number {
			return 0 // counters and codes, not pino-style levels (those are built in)
		}
		return f.LevelVals
	})
	pick(parse.RoleTime, s.noTime, func(f *fieldTop) int {
		if f.Number && !timeish(f.Key) {
			return 0 // a big number is only an epoch if the name says so
		}
		return f.TimeVals
	})
	return out
}

func timeish(key string) bool {
	k := strings.ToLower(key)
	for _, w := range []string{"time", "date", "ts", "when", "_at", "epoch"} {
		if strings.Contains(k, w) {
			return true
		}
	}
	return false
}

func roleByName(name string) parse.Role {
	for _, r := range parse.Roles {
		if r.String() == name {
			return r
		}
	}
	return parse.RoleNone
}

// useHint applies a suggestion.
func (m *Model) useHint(role parse.Role, key string) tea.Cmd {
	if role == parse.RoleNone || key == "" {
		return nil
	}
	return m.setRole(role, key, true)
}

func (m *Model) dismissHint(role parse.Role, key string) {
	if m.hintOff == nil {
		m.hintOff = map[string]bool{}
	}
	m.hintOff[roleHint{role, key}.id()] = true
	m.flash("hint dismissed", false)
}
