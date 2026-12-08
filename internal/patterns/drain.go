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
	// maxAll caps the total number of clusters. Once it is reached, a
	// message that matches nothing joins the closest cluster of its group,
	// or the shared overflow cluster ("<*>") if its group is empty, so
	// memory stays bounded however varied the input is.
	maxAll   int
	overflow *Cluster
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
		maxAll: 10000,
	}
}

// Fresh returns an empty miner with the same settings.
func (m *Miner) Fresh() *Miner {
	m.mu.Lock()
	defer m.mu.Unlock()
	return &Miner{groups: map[groupKey][]*Cluster{}, sim: m.sim, maxPer: m.maxPer, maxAll: m.maxAll}
}

func hasDigit(s string) bool {
	for _, r := range s {
		if unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// maxTokens and maxTokenLen bound how much of a message a template keeps.
const (
	maxTokens   = 40
	maxTokenLen = 64
)

// tokenize splits msg into at most maxTokens tokens. The tokens are slices
// of msg; callers that keep them must copy them (see keep).
func tokenize(msg string) []string {
	f := strings.Fields(msg)
	if len(f) > maxTokens {
		f = f[:maxTokens]
	}
	for i, t := range f {
		// Pre-mask obvious variables: numbers, ids, hex, ips, uuids.
		if hasDigit(t) && !isWordWithTrailingDigit(t) {
			f[i] = wildcard
		} else if len(t) > maxTokenLen {
			f[i] = clip(t)
		}
	}
	return f
}

// clip cuts a long token to maxTokenLen bytes on a rune boundary.
func clip(t string) string {
	n := maxTokenLen
	for n > 0 && !utf8.RuneStart(t[n]) {
		n--
	}
	return t[:n]
}

// keep copies tokens so a cluster does not pin the (possibly huge) line the
// message was sliced from after the store has evicted it.
func keep(toks []string) []string {
	out := make([]string, len(toks))
	for i, t := range toks {
		if t != wildcard {
			t = strings.Clone(t)
		}
		out[i] = t
	}
	return out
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
		switch {
		case best != nil && (len(m.groups[key]) >= m.maxPer || len(m.all) >= m.maxAll):
			// Group or miner is saturated: merge into the closest cluster.
		case len(m.all) >= m.maxAll:
			if m.overflow == nil {
				m.overflow = &Cluster{ID: len(m.all), Tokens: []string{wildcard}, First: at}
				m.all = append(m.all, m.overflow)
				m.ver++
			}
			best = m.overflow
		default:
			best = &Cluster{ID: len(m.all), Tokens: keep(toks), First: at}
			if _, ok := m.groups[key]; !ok {
				key.first = strings.Clone(key.first) // the map keeps the key
			}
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

// similarity is the share of positions where template a and message b hold
// the same token, as in Drain. A wildcard in the template only matches a
// token the tokenizer already masked, so a template that has degraded to
// mostly wildcards stops absorbing unrelated messages.
func similarity(a, b []string) float64 {
	if len(a) == 0 {
		return 1
	}
	same := 0
	for i := range a {
		if a[i] == b[i] {
			same++
		}
	}
	return float64(same) / float64(len(a))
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
