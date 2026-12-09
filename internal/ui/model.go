// Package ui is the Bubble Tea interface.
package ui

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/nickbaf/datatui/internal/config"
	"github.com/nickbaf/datatui/internal/ingest"
	"github.com/nickbaf/datatui/internal/parse"
	"github.com/nickbaf/datatui/internal/patterns"
	"github.com/nickbaf/datatui/internal/query"
	"github.com/nickbaf/datatui/internal/source"
	"github.com/nickbaf/datatui/internal/store"
)

type focus int

const (
	focusTable focus = iota
	focusFilter
	focusSidebar
	focusDetail
)

type mode int

const (
	modeLogs mode = iota
	modePatterns
	modePicker
	modeLauncher
)

// Options configure the UI.
type Options struct {
	Title       string // shown in the top bar (e.g. "k8s prod/payments")
	Filter      string // initial filter
	Picker      *Picker
	Sources     []source.Source
	SourcesDone <-chan struct{}
	// Splash shows the startup logo animation (when the terminal is big
	// enough). Off by default, so tests and embedders get the app at once.
	Splash  bool
	Version string // shown on the splash
	// ConfigPath is the settings file field roles chosen in the app are
	// saved to ("" = they are not saved).
	ConfigPath string
	// RolesFromFlags says the field roles came from command line flags:
	// they are for this run only, so changes are not saved either.
	RolesFromFlags bool
	// Warning is shown as an error toast at startup (a bad config file…).
	Warning string
	// Logo shows the faded mascot image in the sidebar's bottom-left corner
	// with kitty graphics. Only set it when LogoSupported says the terminal
	// can show it, and run the program with tea.WithFilter(LogoFilter).
	Logo bool
	// Launcher starts on the start screen: favorites, then Kubernetes,
	// Docker or a file (datatui run with nothing to open).
	Launcher bool
	// Favorites are the saved favorites (see config.Favorite).
	Favorites []config.Favorite
}

// Model is the root Bubble Tea model.
type Model struct {
	ctx   context.Context
	opts  Options
	st    *store.Store
	miner *patterns.Miner
	pipe  *ingest.Pipeline
	w, h  int
	mode  mode
	focus focus
	title string
	ended bool // all sources finished

	// filtering
	filter     editor
	applied    string
	query      *query.Query
	qErr       string
	hiddenSrc  map[string]bool
	hiddenPat  map[int32]bool
	onlyPat    map[int32]bool
	pred       *predicate
	gen        int
	filtering  bool
	filterTook time.Duration
	matches    []int
	scanned    int
	debounce   int
	filterOff  int // first rune of the filter text shown while editing
	suggest    []suggestion
	suggestSel int

	// table
	cursor      int
	top         int
	follow      bool
	columns     []string
	colsTouched bool
	hoverRow    int
	hscroll     int  // cells the message column is scrolled right (as asked)
	hoff        int  // ... and as last drawn, after clamping
	keyMenu     bool // a menu is being opened from the keyboard, not a click
	lastClick   time.Time
	lastClickY  int
	lastClickID string // what the last click hit (see registerClick)

	// side panels
	showSidebar  bool
	sidebarW     int
	sideScroll   int
	sideSel      int
	expanded     map[string]bool
	showDetail   bool
	detailW      int
	detailSel    int
	detailScroll int
	showHist     bool

	// stats from background job
	stats        statsMsg
	statsBusy    bool
	statsAt      time.Time
	storeStats   store.Stats
	storeStatsAt time.Time
	lastStats    statsKey // inputs of the last stats run (skip when unchanged)
	templates    []string
	tmplVer      uint64 // miner version templates was copied at
	patSel       int
	patTop       int
	patRows      []patRow

	// mouse interaction
	drag      dragState
	histHover int

	// overlays
	menu     *menu
	palette  *palette
	help     bool
	toast    string
	toastAt  time.Time
	toastErr bool
	events   []source.Event

	zones    []zone
	quitting bool

	// startHook, when set, replaces starting sources on the pipeline
	// (lets tests observe what the picker would start).
	startHook func(srcs ...source.Source)
	// exportDir is where ctrl+s writes files ("" = current directory).
	exportDir string
	srcShort  map[string]string // shortSource cache

	// Selections last scrolled into view (see renderSidebar & co).
	sideSeen, detSeen, patSeen int
	total                      int // lines ingested so far (updated every tick)

	// splash is the startup animation, nil once it is over or skipped.
	splash *splashState
	// eatRelease drops the release of the click that skipped the splash.
	eatRelease bool

	// field roles (see roles.go)
	reparseID     int
	reparseCancel context.CancelFunc
	reparsing     bool
	reparseNote   string
	saver         *roleSaver      // orders saves of the roles to the config file
	colsUser      bool            // the user chose the columns
	hintOff       map[string]bool // dismissed role hints
	pendingWarn   string          // Options.Warning, held back by the splash
	// Corner logo: the size the last frame wanted and the size of the
	// terminal's placement; whether the image was sent, whether a command
	// for it is still on its way, and whether it was deleted for quitting.
	logoWant, logoPlaced         logoSize
	logoSent, logoBusy, logoGone bool
	logoFirst                    time.Time // when a frame first wanted the logo

	// favorites (see favorites.go and launcher.go)
	launcher *launcher         // the start screen, while it is shown
	prompt   *prompt           // modal question or text input
	started  []source.Source   // every source this session started
	favs     []config.Favorite // saved favorites
	favName  string            // the favorite this session was opened from
}

type patRow struct {
	id    int32
	tmpl  string
	count int
}

type dragKind int

const (
	dragNone dragKind = iota
	dragHist
	dragSidebar
	dragDetail
)

type dragState struct {
	kind   dragKind
	x0, x1 int
}

// statsKey is everything runStats depends on; when it has not changed the
// result would be the same, so the run is skipped.
type statsKey struct {
	first, end, gen, matches, width int
	from, to                        time.Time
}

type tickMsg time.Time

// tickMatchBudget bounds how long one tick spends matching new lines on the
// UI goroutine; the rest is picked up by the following ticks.
var tickMatchBudget = 8 * time.Millisecond

// tickInterval is how often the UI polls the store (a var so tests can speed it up).
var tickInterval = 33 * time.Millisecond

func tick() tea.Cmd {
	return tea.Tick(tickInterval, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// New creates the model.
func New(ctx context.Context, st *store.Store, miner *patterns.Miner, pipe *ingest.Pipeline, opts Options) *Model {
	m := &Model{
		ctx: ctx, opts: opts, st: st, miner: miner, pipe: pipe,
		follow: true, showSidebar: true, sidebarW: 30, detailW: 56, showHist: true,
		hiddenSrc: map[string]bool{}, hiddenPat: map[int32]bool{}, onlyPat: map[int32]bool{},
		expanded: map[string]bool{}, title: opts.Title, hoverRow: -1, histHover: -1,
		sideSeen: -1, detSeen: -1, patSeen: -1,
	}
	m.filter.Set(opts.Filter)
	m.applyFilter()
	if opts.Warning != "" {
		m.flash(opts.Warning, true)
	}
	if opts.Splash {
		m.splash = &splashState{}
		m.pendingWarn = opts.Warning // shown again once the splash is over
	}
	m.favs = opts.Favorites
	if opts.Picker != nil {
		m.mode = modePicker
	} else if opts.Launcher {
		m.mode = modeLauncher
		m.launcher = newLauncher(opts.Warning)
	}
	return m
}

func (m *Model) Init() tea.Cmd {
	cmds := []tea.Cmd{tick(), m.startFilter()}
	if m.opts.Picker != nil {
		cmds = append(cmds, m.opts.Picker.init())
	}
	if m.splash != nil {
		m.splash.start = time.Now()
		cmds = append(cmds, splashTick())
	}
	if len(m.opts.Sources) > 0 {
		m.startSources(m.opts.Sources...)
	}
	return tea.Batch(cmds...)
}

func (m *Model) startSources(srcs ...source.Source) {
	m.started = append(m.started, srcs...)
	if m.startHook != nil {
		m.startHook(srcs...)
		return
	}
	done := m.pipe.Start(m.ctx, srcs...)
	m.opts.SourcesDone = done
}

// ---------- filtering ----------

func (m *Model) buildPred() *predicate {
	cp := func(src map[int32]bool) map[int32]bool {
		out := make(map[int32]bool, len(src))
		for k, v := range src {
			if v {
				out[k] = true
			}
		}
		return out
	}
	hs := map[string]bool{}
	for k, v := range m.hiddenSrc {
		if v {
			hs[k] = true
		}
	}
	return &predicate{q: m.query, hiddenSrc: hs, hiddenPat: cp(m.hiddenPat), onlyPat: cp(m.onlyPat)}
}

// applyFilter parses the editor text into a query.
func (m *Model) applyFilter() {
	txt := strings.TrimSpace(m.filter.String())
	q, err := query.Parse(txt)
	if err != nil {
		m.qErr = err.Error()
		return
	}
	m.qErr = ""
	m.query = q
	m.applied = txt
}

// startFilter rebuilds the predicate and rescans everything in the background.
func (m *Model) startFilter() tea.Cmd {
	m.pred = m.buildPred()
	m.gen++
	m.filtering = true
	v := m.st.Snapshot()
	return runFilter(m.gen, v, m.pred)
}

func (m *Model) refilter() tea.Cmd {
	m.applyFilter()
	return m.startFilter()
}

// setFilterText replaces the whole filter and refilters.
func (m *Model) setFilterText(s string) tea.Cmd {
	m.filter.Set(strings.TrimSpace(s))
	return m.refilter()
}

// terms returns the raw tokens of the applied filter.
func (m *Model) terms() []string {
	if m.query == nil {
		return nil
	}
	out := make([]string, len(m.query.Terms))
	for i, t := range m.query.Terms {
		out[i] = t.Raw
	}
	return out
}

// addTerm adds a filter term, replacing a conflicting one for the same key.
func (m *Model) addTerm(term string) tea.Cmd {
	ts := m.terms()
	for _, t := range ts {
		if t == term {
			return nil
		}
	}
	// Replace the opposite polarity of the same term.
	opp := "-" + term
	if strings.HasPrefix(term, "-") {
		opp = term[1:]
	}
	out := ts[:0:0]
	for _, t := range ts {
		if t != opp {
			out = append(out, t)
		}
	}
	out = append(out, term)
	m.flash(fmt.Sprintf("filter + %s", term), false)
	return m.setFilterText(strings.Join(out, " "))
}

func (m *Model) removeTerm(i int) tea.Cmd {
	ts := m.terms()
	if i < 0 || i >= len(ts) {
		return nil
	}
	ts = append(ts[:i], ts[i+1:]...)
	return m.setFilterText(strings.Join(ts, " "))
}

func (m *Model) removeTimeTerms() []string {
	var out []string
	for _, t := range m.terms() {
		if !strings.HasPrefix(t, "time>") && !strings.HasPrefix(t, "time<") {
			out = append(out, t)
		}
	}
	return out
}

func fieldTerm(key, val string, neg bool) string {
	t := query.QuoteKey(key) + "=" + query.Quote(val)
	if key == "level" {
		t = "level:" + val
	}
	if neg {
		t = "-" + t
	}
	return t
}

func (m *Model) clearAll() tea.Cmd {
	m.hiddenSrc = map[string]bool{}
	m.hiddenPat = map[int32]bool{}
	m.onlyPat = map[int32]bool{}
	m.flash("filters cleared", false)
	return m.setFilterText("")
}

// ---------- ingest tick ----------

func (m *Model) onTick() tea.Cmd {
	var cmds []tea.Cmd
	v := m.st.Snapshot()
	m.total = v.End
	// Evicted entries: drop from the front.
	if len(m.matches) > 0 && m.matches[0] < v.First {
		k := sort.SearchInts(m.matches, v.First)
		m.matches = m.matches[k:]
		m.cursor -= k
		m.top -= k
		if m.cursor < 0 {
			m.cursor = 0
		}
		if m.top < 0 {
			m.top = 0
		}
	}
	if m.scanned < v.First {
		m.scanned = v.First
	}
	if !m.filtering && m.pred != nil {
		end := v.End
		if end-m.scanned > 300_000 {
			end = m.scanned + 300_000
		}
		// The line cap alone does not bound the time (text filters on big
		// lines are slow), so also stop when the time budget is spent.
		start := time.Now()
		s := m.scanned
		for ; s < end; s++ {
			if m.pred.match(v.At(s)) {
				m.matches = append(m.matches, s)
			}
			if s&255 == 255 && time.Since(start) > tickMatchBudget {
				s++
				break
			}
		}
		m.scanned = s
	}

	if m.follow {
		m.cursor = len(m.matches) - 1
		if m.cursor < 0 {
			m.cursor = 0
		}
	}
	m.clampScroll()

	// Debounced live filter while typing.
	if m.debounce > 0 {
		m.debounce--
		if m.debounce == 0 {
			if c := m.refilter(); c != nil {
				cmds = append(cmds, c)
			}
		}
	}

	for _, e := range m.pipe.Events() {
		m.events = append(m.events, e)
		if e.Err {
			m.flash(e.Source+": "+e.Text, true)
		}
	}
	if len(m.events) > 100 {
		m.events = m.events[len(m.events)-100:]
	}
	if !m.ended && m.opts.SourcesDone != nil {
		select {
		case <-m.opts.SourcesDone:
			m.ended = true
		default:
		}
	}

	// Background stats about every 300ms.
	// Background stats about every 300ms, but only when something they depend
	// on changed: an idle session with millions of lines must not keep
	// recomputing the same result.
	if !m.statsBusy && time.Since(m.statsAt) > 300*time.Millisecond && !m.filtering {
		from, to := m.timeBounds()
		key := statsKey{first: v.First, end: v.End, gen: m.gen, matches: len(m.matches), width: m.histWidth(), from: from, to: to}
		if key != m.lastStats {
			m.lastStats = key
			m.statsBusy = true
			m.keepSideSel(func() { m.storeStats = m.st.Stats() })
			cmds = append(cmds, runStats(m.gen, v, m.matches, key.width, from, to))
			// The miner also generalises existing templates in place, so
			// compare versions rather than the number of clusters.
			if ver := m.miner.Version(); ver != m.tmplVer || len(m.templates) < m.miner.Len() {
				m.templates, m.tmplVer = m.miner.Templates(), ver
			}
			m.storeStatsAt = time.Now()
		}
	}
	if time.Since(m.storeStatsAt) > time.Second {
		// Nothing to recompute, but keep the rate in the top bar fresh.
		m.keepSideSel(func() { m.storeStats = m.st.Stats() })
		m.storeStatsAt = time.Now()
	}
	cmds = append(cmds, tick())
	return tea.Batch(cmds...)
}

// timeBounds returns the explicit time window from the filter, if any.
func (m *Model) timeBounds() (from, to time.Time) {
	if m.query == nil {
		return
	}
	for _, t := range m.query.Terms {
		if t.Key != "time" || t.Neg || len(t.Values) == 0 {
			continue
		}
		tm, ok := parseTermTime(t.Values[0])
		if !ok {
			continue
		}
		switch t.Op {
		case query.OpGE, query.OpGT:
			from = tm
		case query.OpLE, query.OpLT:
			to = tm
		}
	}
	if from.IsZero() || to.IsZero() {
		return time.Time{}, time.Time{}
	}
	return
}

func parseTermTime(s string) (time.Time, bool) {
	for _, l := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if t, err := time.ParseInLocation(l, s, time.Local); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func (m *Model) flash(s string, isErr bool) {
	m.toast, m.toastAt, m.toastErr = s, time.Now(), isErr
}

// ---------- selection & scrolling ----------

func (m *Model) tableRows() int {
	l := m.layout()
	return l.tableH - 1
}

func (m *Model) clampScroll() {
	n := len(m.matches)
	if m.cursor >= n {
		m.cursor = n - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	rows := m.tableRows()
	if rows < 1 {
		rows = 1
	}
	if m.cursor < m.top {
		m.top = m.cursor
	}
	if m.cursor >= m.top+rows {
		m.top = m.cursor - rows + 1
	}
	if m.top > n-rows {
		m.top = n - rows
	}
	if m.top < 0 {
		m.top = 0
	}
}

func (m *Model) moveCursor(d int) {
	m.cursor += d
	if d < 0 {
		m.follow = false
	}
	if m.cursor >= len(m.matches)-1 && d > 0 {
		m.cursor = len(m.matches) - 1
	}
	m.detailSel, m.detailScroll = 0, 0
	m.clampScroll()
}

func (m *Model) scroll(d int) {
	rows := m.tableRows()
	n := len(m.matches)
	m.top += d
	if m.top > n-rows {
		m.top = n - rows
	}
	if m.top < 0 {
		m.top = 0
	}
	if d < 0 {
		m.follow = false
	}
	// Keep cursor inside the viewport.
	if m.cursor < m.top {
		m.cursor = m.top
	}
	if m.cursor >= m.top+rows {
		m.cursor = m.top + rows - 1
	}
	if m.top >= n-rows && d > 0 && m.cursor >= n-1 {
		m.follow = true
	}
}

func (m *Model) selected() *parse.Entry {
	if m.cursor < 0 || m.cursor >= len(m.matches) {
		return nil
	}
	return m.st.Snapshot().At(m.matches[m.cursor])
}

func (m *Model) goEnd() {
	m.cursor = len(m.matches) - 1
	m.follow = true
	m.clampScroll()
}

func (m *Model) toggleFollow() {
	if m.follow {
		m.follow = false
	} else {
		m.goEnd()
	}
}

// keepPosition re-finds the selected entry after a refilter.
func (m *Model) keepPosition(prevSeq int) {
	if m.follow || prevSeq < 0 {
		m.cursor = len(m.matches) - 1
	} else {
		m.cursor = sort.SearchInts(m.matches, prevSeq)
	}
	m.top = m.cursor - m.tableRows()/2
	m.clampScroll()
}

// ---------- columns ----------

func (m *Model) toggleColumn(key string) {
	m.colsTouched, m.colsUser = true, true
	for i, c := range m.columns {
		if c == key {
			m.columns = append(m.columns[:i], m.columns[i+1:]...)
			m.flash("column − "+key, false)
			return
		}
	}
	m.columns = append(m.columns, key)
	m.flash("column + "+key, false)
}

func (m *Model) hasColumn(key string) bool {
	for _, c := range m.columns {
		if c == key {
			return true
		}
	}
	return false
}

// autoColumns picks a few short, low-cardinality fields as columns,
// leaving the message column enough room.
func (m *Model) autoColumns() {
	if m.colsTouched || m.stats.sampled < 50 || len(m.columns) > 0 {
		return
	}
	budget := m.w - m.sidebarW - 12 - 4 - 50 // time, level, message
	if len(m.storeStats.Sources) > 1 {
		budget -= 23
	}
	for _, f := range m.stats.fields {
		if len(m.columns) >= 4 {
			break
		}
		k := strings.ToLower(f.Key)
		idLike := strings.HasSuffix(k, "id") && k != "user_id" || strings.Contains(k, "trace") ||
			strings.Contains(k, "span") || strings.Contains(k, "stack") || strings.Contains(k, "caller")
		if idLike || f.MaxLen > 28 || f.MaxLen == 0 {
			continue
		}
		if float64(f.Present) < 0.6*float64(f.Sample) {
			continue
		}
		// Mostly-unique values (ids, hashes) make poor columns.
		if !f.Number && f.Distinct > 200 && f.Distinct*2 > f.Present {
			continue
		}
		w := f.MaxLen
		if n := len(f.Key); n > w {
			w = n
		}
		if budget-w-1 < 0 {
			break
		}
		budget -= w + 1
		m.columns = append(m.columns, f.Key)
	}
	m.colsTouched = true
}

// ---------- export ----------

func (m *Model) export() tea.Cmd {
	v := m.st.Snapshot()
	seqs := m.matches
	base := filepath.Join(m.exportDir, "datatui-"+time.Now().Format("20060102-150405"))
	return func() tea.Msg {
		// Never overwrite an earlier export from the same second.
		var f *os.File
		var err error
		name := base + ".log"
		for i := 1; ; i++ {
			f, err = os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
			if !os.IsExist(err) || i > 1000 {
				break
			}
			name = fmt.Sprintf("%s-%d.log", base, i)
		}
		if err != nil {
			return toastMsg{"save failed: " + err.Error(), true}
		}
		w := bufio.NewWriter(f)
		n := 0
		for _, s := range seqs {
			if e := v.At(s); e != nil {
				w.WriteString(e.Raw)
				w.WriteByte('\n')
				n++
			}
		}
		err = w.Flush()
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return toastMsg{"save failed: " + err.Error(), true}
		}
		return toastMsg{fmt.Sprintf("saved %d lines to %s", n, name), false}
	}
}

type toastMsg struct {
	text string
	err  bool
}

// ---------- update ----------

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if _, ok := msg.(logoMsg); ok {
		return m, m.logoUpdate(msg, nil)
	}
	_, cmd := m.update(msg)
	cmd = m.logoUpdate(msg, cmd)
	if m.pendingWarn != "" && m.splash == nil {
		m.flash(m.pendingWarn, true)
		m.pendingWarn = ""
	}
	// Any message can change the number of visible rows (panes toggled,
	// histogram hidden, data evicted…); keep the cursor and scroll valid.
	m.clampScroll()
	m.fixFocus()
	return m, cmd
}

// fixFocus moves focus back to the table when the focused pane is no longer
// on screen (hidden, too narrow, or not shown in the current mode).
func (m *Model) fixFocus() {
	if m.mode == modePicker || m.mode == modeLauncher {
		return
	}
	l := m.layout()
	if (m.focus == focusSidebar && l.sideW == 0) || (m.focus == focusDetail && l.detailW == 0) {
		m.focus = focusTable
	}
}

func (m *Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.splash != nil {
		if cmd, done := m.splashUpdate(msg); done {
			return m, cmd
		}
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		if m.detailW > m.w/2 {
			m.detailW = m.w / 2
		}
		if m.splash != nil && !splashFits(m.w, m.h, m.opts.Version) {
			m.splash = nil
		}
		m.clampScroll()
		return m, nil
	case splashTickMsg:
		return m, nil // a late frame after the splash was skipped
	case tea.MouseReleaseMsg:
		if m.eatRelease {
			m.eatRelease = false
			return m, nil
		}
		return m, m.onRelease(tea.Mouse(msg))
	case tickMsg:
		return m, m.onTick()
	case filterDoneMsg:
		if msg.gen != m.gen {
			return m, nil
		}
		prev := -1
		if m.cursor >= 0 && m.cursor < len(m.matches) {
			prev = m.matches[m.cursor]
		}
		m.matches, m.scanned, m.filtering, m.filterTook = msg.seqs, msg.end, false, msg.took
		m.keepPosition(prev)
		m.statsAt = time.Time{}
		return m, nil
	case statsMsg:
		m.statsBusy = false
		m.statsAt = time.Now()
		if msg.gen == m.gen {
			m.keepSideSel(func() { m.stats = msg })
			m.autoColumns()
			m.buildPatRows()
		} else {
			m.lastStats = statsKey{} // the result was dropped: run again
		}
		return m, nil
	case toastMsg:
		m.flash(msg.text, msg.err)
		return m, nil
	case reparseMsg:
		return m, m.onReparse(msg)
	case rolesSavedMsg:
		if msg.err != nil {
			m.flash("could not save field roles: "+msg.err.Error(), true)
		}
		return m, nil
	case favoritesMsg:
		m.onFavorites(msg)
		return m, nil
	case pickerMsg:
		if m.opts.Picker != nil {
			return m, m.opts.Picker.update(m, msg)
		}
		return m, nil
	case tea.PasteMsg:
		txt := sanitize(msg.Content)
		switch {
		case m.prompt != nil:
			if m.prompt.input {
				m.prompt.in.insert(txt)
			}
			return m, nil
		case m.mode == modeLauncher && m.launcher != nil:
			if m.launcher.open != nil {
				m.launcher.open.in.insert(txt)
			} else {
				m.launcher.filtering = true
				m.launcher.filter.insert(txt)
				m.launcher.clamp(m)
			}
			return m, nil
		}
		if m.focus == focusFilter {
			m.filter.insert(sanitize(msg.Content))
			m.debounce = 5
			m.updateSuggest()
		} else if m.mode == modePicker && m.opts.Picker != nil {
			m.opts.Picker.filter.insert(sanitize(msg.Content))
		}
		return m, nil
	case tea.KeyPressMsg:
		return m, m.onKey(msg)
	case tea.MouseClickMsg:
		return m, m.onClick(tea.Mouse(msg))
	case tea.MouseMotionMsg:
		return m, m.onMotion(tea.Mouse(msg))
	case tea.MouseWheelMsg:
		return m, m.onWheel(tea.Mouse(msg))
	}
	return m, nil
}

// keepSideSel runs change (which alters what the sidebar lists) and then
// moves the sidebar selection so it stays on the same item: rows above it
// come and go as sources appear and field statistics change.
func (m *Model) keepSideSel(change func()) {
	before := m.buildSidebar()
	if m.sideSel < 0 || m.sideSel >= len(before) {
		change()
		return
	}
	want := before[m.sideSel]
	change()
	after := m.buildSidebar()
	if m.sideSel < len(after) && sameSideItem(after[m.sideSel], want) {
		return
	}
	for i, it := range after {
		if sameSideItem(it, want) {
			m.sideSel = i
			return
		}
	}
	if m.sideSel >= len(after) {
		m.sideSel = len(after) - 1
	}
	if m.sideSel < 0 {
		m.sideSel = 0
	}
}

func sameSideItem(a, b sideItem) bool {
	return a.kind == b.kind && a.key == b.key && a.val == b.val && a.header == b.header && (!a.header || a.label == b.label)
}

func (m *Model) buildPatRows() {
	// Rows are re-sorted by count on every refresh: keep the selection on
	// the same pattern, not on the same position.
	selID, hadSel := int32(0), false
	if m.patSel >= 0 && m.patSel < len(m.patRows) {
		selID, hadSel = m.patRows[m.patSel].id, true
	}
	rows := m.patRows[:0]
	for id, c := range m.stats.patterns {
		t := ""
		if int(id) < len(m.templates) {
			t = m.templates[id]
		}
		rows = append(rows, patRow{id: id, tmpl: t, count: c})
	}
	// Hidden patterns still appear (dimmed) so they can be restored.
	for id := range m.hiddenPat {
		if _, ok := m.stats.patterns[id]; !ok && m.hiddenPat[id] {
			t := ""
			if int(id) < len(m.templates) {
				t = m.templates[id]
			}
			rows = append(rows, patRow{id: id, tmpl: t, count: 0})
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].count != rows[j].count {
			return rows[i].count > rows[j].count
		}
		return rows[i].id < rows[j].id
	})
	m.patRows = rows
	if hadSel {
		for i, r := range rows {
			if r.id == selID {
				m.patSel = i
				break
			}
		}
	}
	if m.patSel >= len(rows) {
		m.patSel = len(rows) - 1
	}
	if m.patSel < 0 {
		m.patSel = 0
	}
}

func (m *Model) togglePatternHidden(id int32) tea.Cmd {
	if m.hiddenPat[id] {
		delete(m.hiddenPat, id)
		m.flash("pattern shown again", false)
	} else {
		m.hiddenPat[id] = true
		delete(m.onlyPat, id)
		m.flash("pattern hidden as noise", false)
	}
	return m.startFilter()
}

func (m *Model) onlyPattern(id int32) tea.Cmd {
	m.onlyPat = map[int32]bool{id: true}
	delete(m.hiddenPat, id)
	m.mode = modeLogs
	m.follow = false
	m.flash("showing one pattern — esc or click × to undo", false)
	return m.startFilter()
}

func (m *Model) toggleSource(name string) tea.Cmd {
	m.hiddenSrc[name] = !m.hiddenSrc[name]
	return m.startFilter()
}

func (m *Model) soloSource(name string) tea.Cmd {
	m.hiddenSrc = map[string]bool{}
	for _, s := range m.storeStats.Sources {
		if s.Name != name {
			m.hiddenSrc[s.Name] = true
		}
	}
	return m.startFilter()
}

func (m *Model) copyText(s, what string) tea.Cmd {
	m.flash("copied "+what, false)
	return tea.SetClipboard(s)
}
