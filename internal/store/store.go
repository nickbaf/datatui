// Package store keeps parsed log entries in append-only chunks, plus running
// statistics about fields, sources and levels. It is safe for one writer and
// many readers.
package store

import (
	"sort"
	"sync"
	"time"

	"github.com/nickbaf/datatui/internal/parse"
)

const chunkBits = 16
const chunkSize = 1 << chunkBits

// Store is an append-only log store.
type Store struct {
	mu      sync.RWMutex
	chunks  [][]*parse.Entry
	n       int
	maxRows int
	dropped int // entries evicted from the front

	fields  map[string]*FieldStat
	order   []string // field keys in first-seen order
	sources map[string]int
	srcOrd  []string
	levels  [parse.LevelFatal + 1]int
	minT    time.Time
	maxT    time.Time

	rate     float64 // lines/sec, smoothed
	rateN    int
	rateTick time.Time
}

// FieldStat counts how often a field appears and its most common values.
type FieldStat struct {
	Key    string
	Count  int
	Values map[string]int // capped
	Capped bool           // too many distinct values to track all
	Number bool           // all values seen so far look numeric
	MaxLen int
}

const maxTrackedValues = 500

// New creates a store that keeps at most maxRows entries (0 = unlimited).
func New(maxRows int) *Store {
	return &Store{
		fields:   map[string]*FieldStat{},
		sources:  map[string]int{},
		maxRows:  maxRows,
		rateTick: time.Now(),
	}
}

// Append adds entries, assigning sequence numbers.
func (s *Store) Append(es []*parse.Entry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range es {
		e.Seq = s.dropped + s.n
		ci := s.n >> chunkBits
		if ci == len(s.chunks) {
			s.chunks = append(s.chunks, make([]*parse.Entry, 0, chunkSize))
		}
		s.chunks[ci] = append(s.chunks[ci], e)
		s.n++
		s.levels[e.Level]++
		if e.Source != "" {
			if _, ok := s.sources[e.Source]; !ok {
				s.srcOrd = append(s.srcOrd, e.Source)
			}
			s.sources[e.Source]++
		}
		if s.minT.IsZero() || e.Time.Before(s.minT) {
			s.minT = e.Time
		}
		if e.Time.After(s.maxT) {
			s.maxT = e.Time
		}
	}
	s.rateN += len(es)
	if d := time.Since(s.rateTick); d > 500*time.Millisecond {
		inst := float64(s.rateN) / d.Seconds()
		s.rate = s.rate*0.5 + inst*0.5
		s.rateN = 0
		s.rateTick = time.Now()
	}
	if s.maxRows > 0 && s.n > s.maxRows+chunkSize {
		// Drop whole chunks from the front.
		drop := (s.n - s.maxRows) >> chunkBits
		s.chunks = s.chunks[drop:]
		s.n -= drop * chunkSize
		s.dropped += drop * chunkSize
	}
}

func looksNumeric(v string) bool {
	if v == "" {
		return false
	}
	dot := false
	for i, c := range v {
		switch {
		case c >= '0' && c <= '9':
		case c == '-' && i == 0:
		case c == '.' && !dot:
			dot = true
		default:
			return false
		}
	}
	return true
}

// View is a consistent snapshot for reading entries by sequence number.
type View struct {
	chunks [][]*parse.Entry
	First  int // first live sequence number
	End    int // one past the last sequence number
}

// Snapshot returns a read view of the current entries.
func (s *Store) Snapshot() View {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cs := make([][]*parse.Entry, len(s.chunks))
	copy(cs, s.chunks)
	if len(cs) > 0 {
		last := len(cs) - 1
		cs[last] = cs[last][:len(cs[last]):len(cs[last])]
	}
	return View{chunks: cs, First: s.dropped, End: s.dropped + s.n}
}

// At returns the entry with sequence number seq, or nil if evicted.
func (v View) At(seq int) *parse.Entry {
	i := seq - v.First
	if i < 0 || seq >= v.End {
		return nil
	}
	return v.chunks[i>>chunkBits][i&(chunkSize-1)]
}

// Stats is a summary for the UI.
type Stats struct {
	Total   int
	Dropped int
	Rate    float64
	Levels  [parse.LevelFatal + 1]int
	Sources []SourceStat
	MinT    time.Time
	MaxT    time.Time
}

type SourceStat struct {
	Name  string
	Count int
}

// Stats returns running totals.
func (s *Store) Stats() Stats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := Stats{Total: s.n + s.dropped, Dropped: s.dropped, Rate: s.rate, Levels: s.levels, MinT: s.minT, MaxT: s.maxT}
	if time.Since(s.rateTick) > 2*time.Second {
		st.Rate = 0
	}
	for _, name := range s.srcOrd {
		st.Sources = append(st.Sources, SourceStat{name, s.sources[name]})
	}
	return st
}

// ValueCount is one value of a field and how often it occurs.
type ValueCount struct {
	Value string
	Count int
}

// FieldSummary is a field with its top values.
type FieldSummary struct {
	Key      string
	Count    int
	Distinct int
	Capped   bool
	Number   bool
	MaxLen   int
	Top      []ValueCount
}

// Fields returns all known fields with up to topN values each,
// ordered by how many entries contain them.
func (s *Store) Fields(topN int) []FieldSummary {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]FieldSummary, 0, len(s.order))
	for _, k := range s.order {
		st := s.fields[k]
		fs := FieldSummary{Key: k, Count: st.Count, Distinct: len(st.Values), Capped: st.Capped, Number: st.Number, MaxLen: st.MaxLen}
		vals := make([]ValueCount, 0, len(st.Values))
		for v, c := range st.Values {
			vals = append(vals, ValueCount{v, c})
		}
		sort.Slice(vals, func(i, j int) bool {
			if vals[i].Count != vals[j].Count {
				return vals[i].Count > vals[j].Count
			}
			return vals[i].Value < vals[j].Value
		})
		if len(vals) > topN {
			vals = vals[:topN]
		}
		fs.Top = vals
		out = append(out, fs)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Count > out[j].Count })
	return out
}
