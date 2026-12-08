package ui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nickbaf/datatui/internal/source"
)

// Picker is the "connect" screen: choose a kube context, namespace and pods,
// or Docker containers, before streaming starts.
type Picker struct {
	Kind   string      // "k8s" or "docker"
	K8s    *source.K8s // base options (selector, since…) filled in by the picker
	Docker *source.Docker

	step    int
	items   []pickItem
	chosen  map[string]bool
	cursor  int
	top     int
	filter  editor
	loading bool
	err     string
	kctx    string
	ns      string
	crumbs  []string
	gen     int
}

type pickItem struct {
	label  string
	detail string
	value  string
	group  []string // for group rows: values it selects
	header bool
}

// Discovery functions, swappable in tests so the picker can run without a cluster.
var (
	kubeContexts     = source.KubeContexts
	kubeNamespaces   = source.KubeNamespaces
	kubePods         = source.KubePods
	dockerContainers = source.DockerContainers
)

const (
	stepContext = iota
	stepNamespace
	stepPods
	stepContainers
)

type pickerMsg struct {
	gen   int // which load produced it; older ones are ignored
	step  int
	items []pickItem
	def   string
	err   error
}

func (p *Picker) init() tea.Cmd {
	p.chosen = map[string]bool{}
	if p.Kind == "docker" {
		p.step = stepContainers
		return p.loadContainers()
	}
	if p.K8s != nil && p.K8s.Context != "" {
		p.kctx = p.K8s.Context
		p.crumbs = []string{p.kctx}
		if p.K8s.Namespace != "" || p.K8s.AllNS {
			p.ns = p.K8s.Namespace
			label := p.ns
			if p.K8s.AllNS {
				p.ns, label = "", "* all namespaces"
			}
			p.crumbs = append(p.crumbs, label)
			p.step = stepPods
			return p.loadPods()
		}
		p.step = stepNamespace
		return p.loadNamespaces()
	}
	return p.loadContexts()
}

func (p *Picker) loadContexts() tea.Cmd {
	p.step = stepContext
	p.crumbs = nil
	p.loading = true
	p.gen++
	gen := p.gen
	return func() tea.Msg {
		names, cur, err := kubeContexts()
		var items []pickItem
		for _, n := range names {
			d := ""
			if n == cur {
				d = "current"
			}
			items = append(items, pickItem{label: n, value: n, detail: d})
		}
		return pickerMsg{gen: gen, step: stepContext, items: items, def: cur, err: err}
	}
}

func (p *Picker) loadNamespaces() tea.Cmd {
	p.loading = true
	p.gen++
	gen := p.gen
	kctx := p.kctx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		names, def, err := kubeNamespaces(ctx, kctx)
		items := []pickItem{{label: "* all namespaces", value: "*"}}
		for _, n := range names {
			d := ""
			if n == def {
				d = "default"
			}
			items = append(items, pickItem{label: n, value: n, detail: d})
		}
		if err != nil && def != "" {
			// No permission to list namespaces: offer the default one.
			items = append(items, pickItem{label: def, value: def, detail: "from kubeconfig"})
			err = nil
		}
		return pickerMsg{gen: gen, step: stepNamespace, items: items, def: def, err: err}
	}
}

func (p *Picker) loadPods() tea.Cmd {
	p.loading = true
	p.gen++
	gen := p.gen
	kctx, ns := p.kctx, p.ns
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		pods, err := kubePods(ctx, kctx, ns)
		// Group pods by owner (≈ deployment/statefulset/job).
		groups := map[string][]source.PodInfo{}
		var order []string
		for _, pi := range pods {
			g := ownerBase(pi.Owner)
			if g == "" {
				g = pi.Name
			}
			if ns == "" {
				g = pi.Namespace + "/" + g
			}
			if _, ok := groups[g]; !ok {
				order = append(order, g)
			}
			groups[g] = append(groups[g], pi)
		}
		sort.Strings(order)
		var items []pickItem
		for _, g := range order {
			ps := groups[g]
			if len(ps) > 1 {
				var vals []string
				for _, pi := range ps {
					vals = append(vals, pi.Name)
				}
				items = append(items, pickItem{label: g, detail: fmt.Sprintf("%d pods", len(ps)), group: vals, header: true})
			}
			for _, pi := range ps {
				lbl := pi.Name
				if len(ps) > 1 {
					lbl = "  " + lbl
				} else if ns == "" {
					lbl = pi.Namespace + "/" + pi.Name // tell same-named pods apart
				}
				d := pi.Phase
				if len(pi.Containers) > 1 {
					d += fmt.Sprintf(" · %d containers", len(pi.Containers))
				}
				items = append(items, pickItem{label: lbl, value: pi.Name, detail: d})
			}
		}
		return pickerMsg{gen: gen, step: stepPods, items: items, err: err}
	}
}

// ownerBase strips the ReplicaSet hash: "api-7d9f8c6b5" → "api".
func ownerBase(owner string) string {
	i := strings.LastIndexByte(owner, '-')
	if i > 0 {
		suf := owner[i+1:]
		if len(suf) >= 8 && len(suf) <= 10 && isAlnumLower(suf) {
			return owner[:i]
		}
	}
	return owner
}

func isAlnumLower(s string) bool {
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

func (p *Picker) loadContainers() tea.Cmd {
	p.loading = true
	p.gen++
	gen := p.gen
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cs, err := dockerContainers(ctx)
		var items []pickItem
		for _, c := range cs {
			items = append(items, pickItem{label: c.Names, value: c.Names, detail: short(c.Image, 30) + " · " + c.Status})
		}
		return pickerMsg{gen: gen, step: stepContainers, items: items, err: err}
	}
}

func (p *Picker) update(m *Model, msg pickerMsg) tea.Cmd {
	if msg.step != p.step || msg.gen != p.gen {
		return nil
	}
	p.loading = false
	p.err = ""
	if msg.err != nil {
		p.err = msg.err.Error()
	}
	p.items = msg.items
	p.cursor, p.top = 0, 0
	p.filter.Set("")
	p.chosen = map[string]bool{}
	if msg.def != "" {
		for i, it := range p.items {
			if it.value == msg.def {
				p.cursor = i
			}
		}
	}
	return nil
}

func (p *Picker) visible() []int {
	q := strings.ToLower(p.filter.String())
	var out []int
	for i, it := range p.items {
		if q == "" || strings.Contains(strings.ToLower(it.label), q) {
			out = append(out, i)
		}
	}
	return out
}

func (p *Picker) multi() bool { return p.step == stepPods || p.step == stepContainers }

func (p *Picker) toggle(it pickItem) {
	if it.header {
		all := true
		for _, v := range it.group {
			if !p.chosen[v] {
				all = false
			}
		}
		for _, v := range it.group {
			p.chosen[v] = !all
		}
		return
	}
	p.chosen[it.value] = !p.chosen[it.value]
}

func (p *Picker) wheel(down bool) {
	if down {
		p.cursor += 3
	} else {
		p.cursor -= 3
	}
	p.clamp()
}

func (p *Picker) clamp() {
	n := len(p.visible())
	if p.cursor >= n {
		p.cursor = n - 1
	}
	if p.cursor < 0 {
		p.cursor = 0
	}
}

func (p *Picker) key(m *Model, k tea.KeyPressMsg) tea.Cmd {
	vis := p.visible()
	cur := func() *pickItem {
		if p.cursor >= 0 && p.cursor < len(vis) {
			return &p.items[vis[p.cursor]]
		}
		return nil
	}
	switch k.String() {
	case "up", "ctrl+k":
		p.cursor--
	case "down", "ctrl+j":
		p.cursor++
	case "pgup":
		p.cursor -= 10
	case "pgdown":
		p.cursor += 10
	case "esc":
		if p.filter.String() != "" {
			p.filter.Set("")
			p.cursor = 0
			return nil
		}
		return p.back(m)
	case "space":
		if p.multi() {
			if it := cur(); it != nil {
				p.toggle(*it)
				p.cursor++
			}
		} else {
			p.filter.insert(" ")
		}
	case "ctrl+a":
		if p.multi() {
			all := p.count() > 0
			p.chosen = map[string]bool{}
			if !all {
				for _, i := range vis {
					if v := p.items[i].value; v != "" {
						p.chosen[v] = true
					}
				}
			}
		}
	case "enter":
		return p.confirm(m, cur())
	default:
		if changed, _ := p.filter.Handle(k); changed {
			p.cursor = 0
		}
	}
	p.clamp()
	return nil
}

// count is the number of ticked items.
func (p *Picker) count() int {
	n := 0
	for _, on := range p.chosen {
		if on {
			n++
		}
	}
	return n
}

func (p *Picker) back(m *Model) tea.Cmd {
	switch p.step {
	case stepNamespace:
		// Always go back to the context list, even when the context came
		// from the command line (re-running init would land here again).
		return p.loadContexts()
	case stepPods:
		p.step = stepNamespace
		if len(p.crumbs) > 1 {
			p.crumbs = p.crumbs[:1]
		}
		return p.loadNamespaces()
	}
	m.quitting = true
	return tea.Quit
}

func (p *Picker) confirm(m *Model, it *pickItem) tea.Cmd {
	if p.loading {
		return nil // the list is not there yet; do not start by accident
	}
	switch p.step {
	case stepContext:
		if it == nil {
			return nil
		}
		p.kctx = it.value
		p.crumbs = []string{p.kctx}
		p.step = stepNamespace
		return p.loadNamespaces()
	case stepNamespace:
		if it == nil {
			return nil
		}
		p.ns = it.value
		if p.ns == "*" {
			p.ns = ""
		}
		p.crumbs = []string{p.kctx, it.label}
		p.step = stepPods
		return p.loadPods()
	case stepPods:
		k := p.K8s
		if k == nil {
			k = &source.K8s{Tail: -1}
		}
		k.Context, k.Namespace, k.AllNS = p.kctx, p.ns, p.ns == ""
		var pods []string
		for v, on := range p.chosen {
			if on {
				pods = append(pods, v)
			}
		}
		if len(pods) == 0 && p.filter.String() != "" {
			// Nothing ticked but a filter typed: take what is visible.
			for _, i := range p.visible() {
				if v := p.items[i].value; v != "" {
					pods = append(pods, v)
				}
			}
		}
		sort.Strings(pods)
		k.Pods = pods
		title := p.kctx
		if len(p.crumbs) > 1 {
			title += " › " + p.crumbs[len(p.crumbs)-1]
		}
		if len(pods) > 0 {
			title += fmt.Sprintf(" › %d pods", len(pods))
		} else {
			title += " › all pods"
		}
		return p.start(m, k, title)
	case stepContainers:
		d := p.Docker
		if d == nil {
			d = &source.Docker{}
		}
		var picked []string
		for v, on := range p.chosen {
			if on {
				picked = append(picked, v)
			}
		}
		sort.Strings(picked)
		if len(picked) == 0 && it != nil && it.value != "" {
			picked = []string{it.value}
		}
		if len(picked) == 0 {
			return nil // nothing to tail
		}
		d.Containers = picked
		return p.start(m, d, fmt.Sprintf("docker › %d containers", len(d.Containers)))
	}
	return nil
}

func (p *Picker) start(m *Model, s source.Source, title string) tea.Cmd {
	m.title = title
	m.mode = modeLogs
	m.startSources(s)
	m.opts.Picker = nil
	return nil
}

func (p *Picker) geometry(m *Model) (x, y, w, h int) {
	w = 76
	if w > m.w-4 {
		w = m.w - 4
	}
	h = m.h - 6
	if h < 6 {
		h = m.h - 2
	}
	if h > 30 {
		h = 30
	}
	x = (m.w - w - 2) / 2
	y = (m.h - h - 2) / 2
	return
}

func (p *Picker) listRows(m *Model) int {
	_, _, _, h := p.geometry(m)
	return h - 5
}

func (p *Picker) click(m *Model, ms tea.Mouse) tea.Cmd {
	z := m.hit(ms.X, ms.Y)
	if z == nil {
		return nil
	}
	switch z.kind {
	case zPickerItem:
		vis := p.visible()
		if z.i >= len(vis) {
			return nil
		}
		if p.loading {
			return nil // the list on screen is from the previous step
		}
		it := p.items[vis[z.i]]
		// The step is part of the identity: a click that confirmed a
		// single-select step loads a new list, and the second click of that
		// double click must not count as a double click on the new list.
		dbl := m.registerClick(fmt.Sprintf("picker|%d|%s|%s|%v", p.step, it.value, it.label, it.header), ms.Y)
		p.cursor = z.i
		if p.multi() && !dbl {
			p.toggle(it)
			return nil
		}
		if p.multi() && dbl {
			// The first click may have toggled it off: make sure it is in.
			if it.header {
				for _, v := range it.group {
					p.chosen[v] = true
				}
			} else {
				p.chosen[it.value] = true
			}
		}
		return p.confirm(m, &it)
	case zPickerOK:
		vis := p.visible()
		var it *pickItem
		if p.cursor < len(vis) {
			it = &p.items[vis[p.cursor]]
		}
		return p.confirm(m, it)
	}
	return nil
}

func (p *Picker) view(m *Model) string {
	x, y, w, h := p.geometry(m)
	titles := map[int]string{stepContext: "Pick a cluster context", stepNamespace: "Pick a namespace", stepPods: "Pick pods to tail", stepContainers: "Pick containers to tail"}
	var rows []string
	crumb := "connect"
	for _, c := range p.crumbs {
		crumb += " › " + c
	}
	rows = append(rows, seg(sFaint, " "+crumb, cPanel))
	in := p.filter.String()
	ph := ""
	if in == "" {
		ph = sFaint.Background(cPanel).Render("type to search")
	}
	rows = append(rows, seg(sAccent, " ⌕ ", cPanel)+seg(sText, sanitize(in), cPanel)+st().Background(cText).Render(" ")+ph)
	rows = append(rows, "")
	list := h - 5
	vis := p.visible()
	if p.cursor < p.top {
		p.top = p.cursor
	}
	if p.cursor >= p.top+list {
		p.top = p.cursor - list + 1
	}
	switch {
	case p.loading:
		rows = append(rows, seg(sDim, " loading…", cPanel))
	case p.err != "":
		for _, l := range strings.Split(ansi.Hardwrap(sanitize(p.err), w-2, true), "\n") {
			rows = append(rows, seg(levelStyle(5), " "+l, cPanel))
		}
	case len(vis) == 0:
		rows = append(rows, seg(sDim, " nothing here", cPanel))
	}
	for r := 0; r < list && !p.loading; r++ {
		i := p.top + r
		if i >= len(vis) {
			break
		}
		it := p.items[vis[i]]
		bg := cPanel
		if i == p.cursor {
			bg = cSelFocus
		}
		mark := ""
		if p.multi() {
			on := p.chosen[it.value]
			if it.header {
				on = len(it.group) > 0
				for _, v := range it.group {
					if !p.chosen[v] {
						on = false
					}
				}
			}
			mark = "◻ "
			if on {
				mark = "◼ "
			}
		}
		lsty := sText
		if it.header {
			lsty = sBold
		}
		det := it.detail
		lbl := fitPlain(" "+mark+it.label, w-ansi.StringWidth(det)-2)
		rows = append(rows, padStyled(seg(lsty, lbl, bg)+seg(sFaint, " "+det+" ", bg), w, bg))
		m.addZone(zone{x: x + 1, y: y + 1 + len(rows) - 1, w: w, h: 1, kind: zPickerItem, i: i})
	}
	if len(rows) > h-1 {
		rows = rows[:h-1] // long errors on a short terminal
	}
	for len(rows) < h-1 {
		rows = append(rows, "")
	}
	help := " ↑↓ move · enter next · esc back"
	if p.multi() {
		n := p.count()
		what := "all"
		if p.step == stepContainers {
			what = "the highlighted one"
		}
		if n > 0 {
			what = fmt.Sprintf("%d selected", n)
		}
		help = fmt.Sprintf(" space/click select · ctrl+a all · enter start (%s) · esc back", what)
	}
	rows = append(rows, seg(sFaint, help, cPanel))
	b := box(titles[p.step], rows, w)
	var out []string
	for i := 0; i < y; i++ {
		out = append(out, "")
	}
	for _, l := range strings.Split(b, "\n") {
		out = append(out, strings.Repeat(" ", x)+l)
	}
	for len(out) < m.h {
		out = append(out, "")
	}
	return strings.Join(out, "\n")
}
