package ui

import (
	"math"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/nickbaf/datatui/internal/parse"
	"github.com/nickbaf/datatui/internal/query"
	"github.com/nickbaf/datatui/internal/store"
)

// predicate decides whether an entry is visible. It is immutable once built
// so it can be shared with background goroutines.
type predicate struct {
	q         *query.Query
	hiddenSrc map[string]bool
	hiddenPat map[int32]bool
	onlyPat   map[int32]bool
}

func (p *predicate) match(e *parse.Entry) bool {
	if e == nil {
		return false
	}
	if len(p.hiddenSrc) > 0 && p.hiddenSrc[e.Source] {
		return false
	}
	if len(p.onlyPat) > 0 && !p.onlyPat[e.Pattern] {
		return false
	}
	if len(p.hiddenPat) > 0 && p.hiddenPat[e.Pattern] {
		return false
	}
	return p.q.Match(e)
}

type filterDoneMsg struct {
	gen  int
	seqs []int
	end  int
	took time.Duration
}

// runFilter scans the whole store in parallel.
func runFilter(gen int, v store.View, p *predicate) tea.Cmd {
	return func() tea.Msg {
		start := time.Now()
		n := v.End - v.First
		workers := runtime.NumCPU()
		if n < 50000 {
			workers = 1
		}
		parts := make([][]int, workers)
		per := (n + workers - 1) / workers
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			lo := v.First + w*per
			hi := lo + per
			if hi > v.End {
				hi = v.End
			}
			wg.Add(1)
			go func(w, lo, hi int) {
				defer wg.Done()
				var out []int
				for s := lo; s < hi; s++ {
					if p.match(v.At(s)) {
						out = append(out, s)
					}
				}
				parts[w] = out
			}(w, lo, hi)
		}
		wg.Wait()
		total := 0
		for _, p := range parts {
			total += len(p)
		}
		seqs := make([]int, 0, total+1024)
		for _, p := range parts {
			seqs = append(seqs, p...)
		}
		return filterDoneMsg{gen: gen, seqs: seqs, end: v.End, took: time.Since(start)}
	}
}

// histogram data for the time strip.
type histogram struct {
	from, to time.Time
	step     time.Duration
	total    []int
	warn     []int
	err      []int
	max      int
	errRate  float64 // overall share of errors, to judge spikes
}

type fieldTop struct {
	Key      string
	Present  int // entries in the sample that have the key
	Sample   int
	Top      []store.ValueCount
	Number   bool
	MaxLen   int
	Distinct int
	// For role hints (see roleHints), over the values tracked in the
	// sample: how many are non-empty, and how many read as a level or a
	// time. The last two are only counted when most lines lack that role.
	NonEmpty  int
	LevelVals int
	TimeVals  int
}

type statsMsg struct {
	gen      int
	hist     histogram
	fields   []fieldTop
	patterns map[int32]int
	levels   [parse.LevelFatal + 1]int
	sources  map[string]int
	sampled  int
	noLevel  int // sampled lines without a level
	noTime   int // sampled lines without a time of their own
}

const fieldSample = 20000

// runStats computes the histogram, pattern counts and field values over the
// current matches.
func runStats(gen int, v store.View, seqs []int, width int, from, to time.Time) tea.Cmd {
	return func() tea.Msg {
		res := statsMsg{gen: gen, patterns: map[int32]int{}, sources: map[string]int{}}
		n := len(seqs)
		if width < 10 {
			width = 10
		}
		stride := 1
		if n > 1_000_000 {
			stride = n / 1_000_000
		}
		// Time range. Go's zero time ("0001-01-01T00:00:00Z", written by many
		// Go services for "unset") is not a real timestamp: it would stretch
		// the axis over two thousand years, so it is left out of the strip.
		if from.IsZero() || to.IsZero() {
			from, to = time.Time{}, time.Time{}
			found := false
			for i := 0; i < n; i += stride {
				e := v.At(seqs[i])
				if e == nil || e.Time.IsZero() {
					continue
				}
				if !found || e.Time.Before(from) {
					from = e.Time
				}
				if !found || e.Time.After(to) {
					to = e.Time
				}
				found = true
			}
		}
		h := histogram{from: from, to: to, total: make([]int, width), warn: make([]int, width), err: make([]int, width)}
		// Keep width*step (and every bar's start) inside time.Duration: past
		// about 292 years to.Sub(from) saturates. A far-off placeholder time
		// then ends the axis early; its lines land in the last bar.
		maxSpan := time.Duration(math.MaxInt64/int64(width+1)) * time.Duration(width)
		span := to.Sub(from)
		if span >= maxSpan || to.After(from.Add(span)) {
			span = maxSpan
			h.to = from.Add(span)
		}
		if span <= 0 {
			span = time.Second
		}
		// Round the step up so the last line (at "to") falls inside the
		// last bar even when the span is only a few nanoseconds per bar.
		h.step = (span + time.Duration(width) - 1) / time.Duration(width)
		if h.step <= 0 {
			h.step = 1
		}
		for i := 0; i < n; i += stride {
			e := v.At(seqs[i])
			if e == nil {
				continue
			}
			res.patterns[e.Pattern] += stride
			res.levels[e.Level] += stride
			res.sources[e.Source] += stride
			if e.Time.IsZero() {
				continue
			}
			// Lines outside the range (it can be estimated from a sample, or
			// cut short above) are counted in the nearest bar, not dropped.
			b := int(e.Time.Sub(from) / h.step)
			if b < 0 {
				b = 0
			}
			if b >= width {
				b = width - 1
			}
			h.total[b] += stride
			switch {
			case e.Level >= parse.LevelError:
				h.err[b] += stride
			case e.Level == parse.LevelWarn:
				h.warn[b] += stride
			}
		}
		allErr, all := 0, 0
		for i, c := range h.total {
			if c > h.max {
				h.max = c
			}
			all += c
			allErr += h.err[i]
		}
		if all > 0 {
			h.errRate = float64(allErr) / float64(all)
		}
		res.hist = h

		// Field values from the most recent matches.
		lo := n - fieldSample
		if lo < 0 {
			lo = 0
		}
		type acc struct {
			present int
			vals    map[string]int
			number  bool
			maxLen  int
			order   int
		}
		accs := map[string]*acc{}
		for i := lo; i < n; i++ {
			e := v.At(seqs[i])
			if e == nil {
				continue
			}
			res.sampled++
			if e.Level == parse.LevelNone {
				res.noLevel++
			}
			if !e.HasTime {
				res.noTime++
			}
			e.EachField(func(key, val string) bool {
				a := accs[key]
				if a == nil {
					a = &acc{vals: map[string]int{}, number: true, order: len(accs)}
					accs[strings.Clone(key)] = a
				}
				a.present++
				if len(val) > a.maxLen {
					a.maxLen = len(val)
				}
				if a.number && !isNum(val) {
					a.number = false
				}
				if len(a.vals) < 2000 || a.vals[val] > 0 {
					a.vals[val]++
				}
				return true
			})
		}
		wantLevel, wantTime := res.noLevel*2 >= res.sampled, res.noTime*2 >= res.sampled
		for k, a := range accs {
			ft := fieldTop{Key: k, Present: a.present, Sample: res.sampled, Number: a.number, MaxLen: a.maxLen, Distinct: len(a.vals)}
			for val, c := range a.vals {
				ft.Top = append(ft.Top, store.ValueCount{Value: val, Count: c})
				if val == "" {
					continue
				}
				ft.NonEmpty += c
				if wantLevel && parse.ParseLevel(val) != parse.LevelNone {
					ft.LevelVals += c
				}
				if wantTime {
					if _, ok := parse.ParseTime(val); ok {
						ft.TimeVals += c
					}
				}
			}
			sort.Slice(ft.Top, func(i, j int) bool {
				if ft.Top[i].Count != ft.Top[j].Count {
					return ft.Top[i].Count > ft.Top[j].Count
				}
				return ft.Top[i].Value < ft.Top[j].Value
			})
			if len(ft.Top) > 8 {
				ft.Top = ft.Top[:8]
			}
			res.fields = append(res.fields, ft)
		}
		sort.Slice(res.fields, func(i, j int) bool {
			a, b := res.fields[i], res.fields[j]
			if a.Present != b.Present {
				return a.Present > b.Present
			}
			return accs[a.Key].order < accs[b.Key].order
		})
		return res
	}
}

func isNum(v string) bool {
	if v == "" {
		return false
	}
	for i, c := range v {
		if !(c >= '0' && c <= '9' || c == '.' || (c == '-' && i == 0)) {
			return false
		}
	}
	return true
}
