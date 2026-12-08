// Package patterns groups similar log messages into templates using a
// simplified version of the Drain algorithm (He et al., ICWS 2017).
//
//	"user 42 logged in from 10.0.0.1"
//	"user 7 logged in from 10.0.0.9"   →  "user <*> logged in from <*>"
package patterns

import (
	"math"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const wildcard = "<*>"

// Cluster is one message template.
type Cluster struct {
	ID       int
	Tokens   []string
	Count    int
	First    time.Time
	Last     time.Time
	MaxLevel uint8
}

// Template returns the template as a string.
func (c *Cluster) Template() string { return strings.Join(c.Tokens, " ") }

// Miner holds the clusters. Safe for concurrent use.
type Miner struct {
	mu     sync.Mutex
	groups map[groupKey][]*Cluster
	all    []*Cluster
	sim    float64
	maxPer int
	ver    uint64 // bumped whenever a cluster is added or a template changes
}

type groupKey struct {
	n     int
	first string
}

// NewMiner creates a miner. sim is the similarity threshold (0.4–0.7 works
// well); it is clamped to [0, 1], and NaN means 0.5. Above 1 even identical
// messages would never merge.
func NewMiner(sim float64) *Miner {
	switch {
	case math.IsNaN(sim):
		sim = 0.5
	case sim < 0:
		sim = 0
	case sim > 1:
		sim = 1
	}
	return &Miner{
		groups: map[groupKey][]*Cluster{},
		sim:    sim,
		maxPer: 200,
	}
}

func hasDigit(s string) bool {
	for _, r := range s {
		if unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func tokenize(msg string) []string {
	f := strings.Fields(msg)
	if len(f) > 40 {
		f = f[:40]
	}
	for i, t := range f {
		// Pre-mask obvious variables: numbers, ids, hex, ips, uuids.
		if hasDigit(t) && !isWordWithTrailingDigit(t) {
			f[i] = wildcard
		}
	}
	return f
}

// isWordWithTrailingDigit keeps tokens like "http2" or "v1" intact.
func isWordWithTrailingDigit(t string) bool {
	n := utf8.RuneCountInString(t)
	if n > 6 {
		return false
	}
	letters := 0
	for _, r := range t {
		if unicode.IsLetter(r) {
			letters++
		}
	}
	first, _ := utf8.DecodeRuneInString(t)
	return letters >= n-1 && unicode.IsLetter(first)
}

// Add assigns a message to a cluster and returns the cluster id.
func (m *Miner) Add(msg string, at time.Time, level uint8) int {
	toks := tokenize(msg)
	key := groupKey{n: len(toks)}
	if len(toks) > 0 && toks[0] != wildcard {
		key.first = toks[0]
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var best *Cluster
	bestSim := -1.0
	for _, c := range m.groups[key] {
		s := similarity(c.Tokens, toks)
		if s > bestSim {
			best, bestSim = c, s
		}
	}
	if best == nil || bestSim < m.sim {
		if len(m.groups[key]) >= m.maxPer && best != nil {
			// Group is saturated: merge into the closest cluster.
		} else {
			best = &Cluster{ID: len(m.all), Tokens: append([]string(nil), toks...), First: at}
			m.groups[key] = append(m.groups[key], best)
			m.all = append(m.all, best)
			m.ver++
		}
	}
	for i := range best.Tokens {
		if i < len(toks) && best.Tokens[i] != toks[i] && best.Tokens[i] != wildcard {
			best.Tokens[i] = wildcard
			m.ver++
		}
	}
	best.Count++
	if at.After(best.Last) {
		best.Last = at
	}
	if level > best.MaxLevel {
		best.MaxLevel = level
	}
	return best.ID
}

func similarity(a, b []string) float64 {
	if len(a) == 0 {
		return 1
	}
	same := 0
	params := 0
	for i := range a {
		if a[i] == wildcard {
			params++
			continue
		}
		if a[i] == b[i] {
			same++
		}
	}
	denom := len(a) - params
	if denom == 0 {
		return 1
	}
	return float64(same) / float64(denom)
}

// Snapshot is a copy of a cluster for display.
type Snapshot struct {
	ID       int
	Template string
	Count    int
	First    time.Time
	Last     time.Time
	MaxLevel uint8
}

// Top returns clusters sorted by count.
func (m *Miner) Top() []Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Snapshot, 0, len(m.all))
	for _, c := range m.all {
		if c.Count == 0 {
			continue
		}
		out = append(out, Snapshot{c.ID, c.Template(), c.Count, c.First, c.Last, c.MaxLevel})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Len returns the number of clusters.
func (m *Miner) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.all)
}

// Version changes whenever a cluster is added or an existing template is
// generalised, so callers can tell when a copy of Templates is stale.
func (m *Miner) Version() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ver
}

// Templates returns the template of every cluster, indexed by id.
func (m *Miner) Templates() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, len(m.all))
	for i, c := range m.all {
		out[i] = c.Template()
	}
	return out
}
