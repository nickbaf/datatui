package ui

import (
	_ "embed"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// ---------- startup splash ----------
//
// On start the screen shows the logo for splashHold, then the logo breaks
// into cells that fly outward (left of centre to the left, right of centre to
// the right) while the app is revealed underneath. Sources start at once; the
// splash only covers the screen. Any key or click skips it.

// splashFile is a copy of assets/brand/splash.txt (go:embed cannot reach
// outside the package; a test keeps the two identical). Every line but the
// last is the logo; the last line is the tagline. The art can be swapped for
// any other art of any size (lines may be ragged). The file's tagline is
// replaced by a random one of Taglines on each start.
//
//go:embed splash.txt
var splashFile string

var splashArtLines, _ = splitSplash(splashFile)

// splashTagline is picked once per run, so every start can show a different
// slogan.
var splashTagline = pickTagline()

// splitSplash splits the splash file into the logo lines and the tagline.
func splitSplash(s string) (art []string, tagline string) {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) < 2 {
		return lines, ""
	}
	return lines[:len(lines)-1], strings.TrimSpace(lines[len(lines)-1])
}

const (
	splashHold     = 1500 * time.Millisecond
	splashDissolve = 700 * time.Millisecond
	splashTotal    = splashHold + splashDissolve
	splashFrame    = 33 * time.Millisecond // ~30fps
	splashFadeIn   = 250 * time.Millisecond
	splashSeed     = 0x5eedda7a
)

// Gradient stops across the logo: teal, purple, magenta, yellow.
var splashStops = []rgb{
	{0x73, 0xda, 0xca},
	{0x7a, 0xa2, 0xf7},
	{0xbb, 0x9a, 0xf7},
	{0xff, 0x79, 0xc6},
	{0xe0, 0xaf, 0x68},
}

var (
	splashBg   = rgb{0x16, 0x18, 0x1d} // what a cell fades into
	splashDim  = rgb{0x7a, 0x81, 0x90}
	splashDust = rgb{0x4b, 0x51, 0x62}
)

type splashState struct {
	start   time.Time
	elapsed time.Duration
}

type splashTickMsg time.Time

func splashTick() tea.Cmd {
	return tea.Tick(splashFrame, func(t time.Time) tea.Msg { return splashTickMsg(t) })
}

type rgb struct{ r, g, b uint8 }

func (c rgb) lerp(d rgb, t float64) rgb {
	t = clamp01(t)
	f := func(a, b uint8) uint8 { return uint8(math.Round(float64(a) + (float64(b)-float64(a))*t)) }
	return rgb{f(c.r, d.r), f(c.g, d.g), f(c.b, d.b)}
}

func (c rgb) sgr() string { return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", c.r, c.g, c.b) }

func clamp01(t float64) float64 {
	if t < 0 {
		return 0
	}
	if t > 1 {
		return 1
	}
	return t
}

func gradient(t float64) rgb {
	t = clamp01(t) * float64(len(splashStops)-1)
	i := int(t)
	if i >= len(splashStops)-1 {
		return splashStops[len(splashStops)-1]
	}
	return splashStops[i].lerp(splashStops[i+1], t-float64(i))
}

// hash01 is a deterministic pseudo-random number in [0,1) for (a, b, salt).
func hash01(a, b, salt int) float64 {
	x := uint64(splashSeed) ^ uint64(a)*0x9e3779b97f4a7c15 ^ uint64(b)*0xbf58476d1ce4e5b9 ^ uint64(salt)*0x94d049bb133111eb
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	x ^= x >> 31
	return float64(x>>11) / float64(1<<53)
}

// splashGlyph is one cell of the splash block (logo, tagline, version).
type splashGlyph struct {
	x, y  int // offset inside the block
	r     string
	color rgb
	solid bool // a full block: dissolves through ▓▒░·
	logo  bool // takes part in the shimmer
}

func splashArtSize() (w, h int) {
	for _, l := range splashArtLines {
		if n := utf8.RuneCountInString(l); n > w {
			w = n
		}
	}
	return w, len(splashArtLines)
}

// splashBlock lays out the logo, tagline and version line, centred on their
// widest line.
func splashBlock(version string) (glyphs []splashGlyph, bw, bh int) {
	aw, ah := splashArtSize()
	ver := splashVersion(version)
	bw = aw
	for _, s := range []string{splashTagline, ver} {
		if n := utf8.RuneCountInString(s); n > bw {
			bw = n
		}
	}
	ax := (bw - aw) / 2
	for y, l := range splashArtLines {
		x := 0
		for _, r := range l {
			if r != ' ' {
				c := gradient(float64(x) / float64(max(aw-1, 1)))
				solid := r == '█' || r == '▀' || r == '▄'
				if splashShadow(r) {
					c = c.lerp(splashBg, 0.45) // the drop shadow
				}
				glyphs = append(glyphs, splashGlyph{x: ax + x, y: y, r: string(r), color: c, solid: solid, logo: true})
			}
			x++
		}
	}
	text := func(s string, y int, c rgb) {
		x0 := (bw - utf8.RuneCountInString(s)) / 2
		i := 0
		for _, r := range s {
			if r != ' ' {
				glyphs = append(glyphs, splashGlyph{x: x0 + i, y: y, r: string(r), color: c})
			}
			i++
		}
	}
	text(splashTagline, ah+1, splashDim)
	text(ver, ah+2, splashDust)
	return glyphs, bw, ah + 3
}

// splashShadow reports whether r is part of the art's drop shadow (light
// shades or box-drawing strokes), which is drawn dimmer than the letters.
func splashShadow(r rune) bool {
	return r == '░' || r == '▒' || (r >= 0x2500 && r <= 0x257f)
}

func splashVersion(v string) string {
	v = sanitize(v)
	if v == "" {
		v = "dev"
	}
	if v[0] >= '0' && v[0] <= '9' {
		v = "v" + v
	}
	return v
}

// splashFits reports whether the splash block fits a w×h terminal with a
// little margin.
func splashFits(w, h int, version string) bool {
	_, bw, bh := splashBlock(version)
	return w >= bw+4 && h >= bh+4
}

// splashCell is one overlay cell; an unset cell shows the app frame.
type splashCell struct {
	set   bool
	r     string
	color rgb
	life  float64 // how far through its dissolve the cell is (lower wins)
}

// renderSplash draws one splash frame over base (the app's own frame, used
// once the dissolve starts) at time elapsed after start. The result is
// exactly h lines of exactly w cells, and is a pure function of its inputs.
func renderSplash(base string, w, h int, version string, elapsed time.Duration) string {
	glyphs, bw, bh := splashBlock(version)
	ox := (w - bw) / 2
	oy := (h - bh) / 2
	cx := float64(w-1) / 2
	half := math.Max(cx, 1)

	// p is the dissolve progress: 0 while holding, 1 when done.
	p := clamp01(float64(elapsed-splashHold) / float64(splashDissolve))
	cells := make([]splashCell, w*h)
	put := func(x, y int, c splashCell) {
		if x < 0 || y < 0 || x >= w || y >= h {
			return
		}
		if o := &cells[y*w+x]; !o.set || c.life < o.life {
			*o = c
		}
	}

	// The backdrop: blank while holding, then revealed cell by cell from the
	// centre outward, with a faint dust front just before a cell opens.
	if p < 1 {
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				d := math.Abs(float64(x)-cx) / half
				thr := 0.04 + 0.6*d + 0.22*hash01(x, y, 1)
				if p >= thr {
					continue
				}
				c := splashCell{set: true, r: " ", life: 2}
				if p > 0 && thr-p < 0.06 && hash01(x, y, 3) < 0.6 {
					c.r = "·"
					if hash01(x, y, 2) < 0.5 {
						c.r = "░"
					}
					c.color = splashDust.lerp(splashBg, 0.3)
				}
				cells[y*w+x] = c
			}
		}
	}

	fade := clamp01(float64(elapsed) / float64(splashFadeIn))
	// A bright band sweeps over the logo while it holds.
	sweep := (float64(elapsed-splashFadeIn)/float64(splashHold-splashFadeIn-200*time.Millisecond))*float64(bw+16) - 8
	for i, g := range glyphs {
		x0, y0 := ox+g.x, oy+g.y
		col := splashBg.lerp(g.color, fade)
		if g.logo && p == 0 {
			if b := 1 - math.Abs(float64(g.x)-sweep+float64(g.y))/5; b > 0 {
				col = col.lerp(rgb{0xff, 0xff, 0xff}, 0.55*b)
			}
		}
		if p == 0 {
			put(x0, y0, splashCell{set: true, r: g.r, color: col})
			continue
		}
		// Each cell waits, then accelerates away from the centre while it
		// shrinks and fades. Cells near the centre go first.
		d := math.Abs(float64(x0)-cx) / half
		delay := 0.22*d + 0.2*hash01(i, 0, 3)
		life := 0.35 + 0.2*hash01(i, 0, 4)
		t := (p - delay) / life
		if t <= 0 {
			put(x0, y0, splashCell{set: true, r: g.r, color: col})
			continue
		}
		if t >= 1 {
			continue
		}
		dir := 1.0
		if float64(x0) < cx || (float64(x0) == cx && hash01(i, 0, 5) < 0.5) {
			dir = -1
		}
		speed := 0.6 + 0.7*hash01(i, 0, 6)
		ease := t * t * (1.5 - 0.5*t) // accelerating, still moving at the end
		x := float64(x0) + dir*ease*speed*(half+6)
		y := float64(y0) + (hash01(i, 0, 7)*2-1)*2.5*ease
		stages := []string{g.r, "▓", "▒", "░", "·"}
		if !g.solid {
			stages = []string{g.r, "▒", "░", "·", "·"}
		}
		r := stages[min(int(t*float64(len(stages))), len(stages)-1)]
		put(int(math.Round(x)), int(math.Round(y)), splashCell{
			set: true, r: r, color: col.lerp(splashBg, 0.85*math.Pow(t, 1.4)), life: t,
		})
	}
	return composeSplash(base, cells, w, h)
}

// baseCell is one cell of a parsed app frame.
type baseCell struct {
	g     string // grapheme ("" for the right half of a wide one)
	wide  bool
	style string // the SGR sequences in effect
}

// parseFrame splits an ANSI frame line into exactly w cells. Only SGR
// sequences are kept; anything else is dropped (the app emits nothing else).
func parseFrame(line string, w int) []baseCell {
	cells := make([]baseCell, w)
	for i := range cells {
		cells[i].g = " "
	}
	var style strings.Builder
	var state byte
	col := 0
	for len(line) > 0 && col < w {
		seq, width, n, ns := ansi.DecodeSequence(line, state, nil)
		state = ns
		line = line[n:]
		switch {
		case n == 0:
			return cells
		case strings.HasPrefix(seq, "\x1b"):
			if strings.HasPrefix(seq, "\x1b[") && strings.HasSuffix(seq, "m") {
				if seq == "\x1b[m" || seq == "\x1b[0m" {
					style.Reset()
				} else {
					style.WriteString(seq)
				}
			}
		case width == 0:
			if col > 0 && !isControlString(seq) {
				// Combining marks belong to the cell before.
				for k := col - 1; k >= 0; k-- {
					if cells[k].g != "" {
						cells[k].g += seq
						break
					}
				}
			}
		default:
			if col+width > w {
				return cells
			}
			cells[col] = baseCell{g: seq, wide: width > 1, style: style.String()}
			for k := 1; k < width; k++ {
				cells[col+k] = baseCell{g: "", style: style.String()}
			}
			col += width
		}
	}
	return cells
}

func isControlString(s string) bool {
	for _, r := range s {
		if isControl(r) {
			return true
		}
	}
	return false
}

// composeSplash merges overlay cells onto the parsed base frame.
func composeSplash(base string, over []splashCell, w, h int) string {
	baseLines := strings.Split(base, "\n")
	out := make([]string, h)
	var b strings.Builder
	for y := 0; y < h; y++ {
		var bc []baseCell
		row := over[y*w : (y+1)*w]
		needBase := false
		for _, c := range row {
			if !c.set {
				needBase = true
				break
			}
		}
		if needBase {
			line := ""
			if y < len(baseLines) {
				line = baseLines[y]
			}
			bc = parseFrame(line, w)
		}
		b.Reset()
		cur := "\x00"
		emit := func(style, g string) {
			if style != cur {
				b.WriteString("\x1b[m")
				b.WriteString(style)
				cur = style
			}
			b.WriteString(g)
		}
		for x := 0; x < w; x++ {
			if c := row[x]; c.set {
				st := ""
				if c.r != " " {
					st = c.color.sgr()
				}
				emit(st, c.r)
				continue
			}
			cell := bc[x]
			switch {
			case cell.g == "":
				// The right half of a wide cell whose left half is covered.
				emit(cell.style, " ")
			case cell.wide:
				if x+1 < w && !row[x+1].set {
					emit(cell.style, cell.g)
					x++
				} else {
					emit(cell.style, " ")
				}
			default:
				emit(cell.style, cell.g)
			}
		}
		b.WriteString("\x1b[m")
		out[y] = b.String()
	}
	return strings.Join(out, "\n")
}

// ---------- model glue ----------

// splashActive reports whether the splash covers the screen right now.
func (m *Model) splashActive() bool {
	return m.splash != nil && m.w > 0 && m.h > 0
}

// splashUpdate handles messages while the splash shows. It reports whether
// the message was consumed: keys, clicks and pastes skip the splash and do
// nothing else (ctrl+c still quits).
func (m *Model) splashUpdate(msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case splashTickMsg:
		m.splash.elapsed = time.Time(msg).Sub(m.splash.start)
		if m.splash.elapsed >= splashTotal {
			m.splash = nil
			return nil, true
		}
		return splashTick(), true
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			return nil, false
		}
		m.splash = nil
		return nil, true
	case tea.MouseClickMsg:
		m.splash = nil
		m.eatRelease = true
		return nil, true
	case tea.PasteMsg:
		m.splash = nil
		return nil, true
	case tea.MouseReleaseMsg, tea.MouseMotionMsg, tea.MouseWheelMsg:
		return nil, true
	}
	return nil, false
}
