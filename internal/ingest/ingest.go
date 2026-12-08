// Package ingest connects sources to the store: it batches raw lines,
// parses them in parallel, assigns message patterns and appends to the store.
package ingest

import (
	"context"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/nickbaf/datatui/internal/parse"
	"github.com/nickbaf/datatui/internal/patterns"
	"github.com/nickbaf/datatui/internal/source"
	"github.com/nickbaf/datatui/internal/store"
)

// Pipeline is a source.Sink that feeds a store.
type Pipeline struct {
	Store *store.Store
	miner atomic.Pointer[patterns.Miner]
	lines chan source.Line
	// flushMu is held while a batch is parsed, given patterns and appended,
	// so a re-parse can swap in its entries and miner between batches.
	flushMu sync.Mutex
	mu      sync.Mutex
	events  []source.Event
	quit    chan struct{} // closed by Close
	done    chan struct{} // closed when the loop has exited
	once    sync.Once
	active  sync.WaitGroup
	cfg     config
}

// config holds tunables; tests shrink them to stay fast.
type config struct {
	window   time.Duration // multi-source reorder window
	tick     time.Duration // flush interval
	batchCap int           // flush as soon as this many lines are queued
	queue    int           // capacity of the line channel
}

var defaultConfig = config{window: 400 * time.Millisecond, tick: 25 * time.Millisecond, batchCap: 8192, queue: 65536}

// maxEvents is how many undelivered events are kept; older ones are dropped.
const maxEvents = 200

// New creates a pipeline and starts its workers.
func New(st *store.Store, m *patterns.Miner) *Pipeline { return newPipeline(st, m, defaultConfig) }

func newPipeline(st *store.Store, m *patterns.Miner, cfg config) *Pipeline {
	p := &Pipeline{
		Store: st, cfg: cfg,
		lines: make(chan source.Line, cfg.queue),
		quit:  make(chan struct{}),
		done:  make(chan struct{}),
	}
	if m != nil {
		p.miner.Store(m)
	}
	go p.loop()
	return p
}

// Miner returns the pattern miner that assigns pattern ids to new entries.
// Reparse replaces it.
func (p *Pipeline) Miner() *patterns.Miner { return p.miner.Load() }

// Reparse parses every stored line again with the current role keys (see
// parse.SetRoleKeys), while sources keep appending and readers keep reading
// snapshots. Pattern ids depend on the message, so the entries are given
// patterns by a fresh miner, in sequence order, which replaces the old one
// when the new entries are swapped in. Sequence numbers do not change.
// progress, if set, is called with the number of lines done and the total.
// On cancellation nothing changes.
func (p *Pipeline) Reparse(ctx context.Context, progress func(done, total int)) error {
	old := p.miner.Load()
	var fresh *patterns.Miner
	if old != nil {
		fresh = old.Fresh()
	}
	return p.Store.Rebuild(ctx, store.RebuildOpts{
		New: func(e *parse.Entry) *parse.Entry { return e.Reparse() },
		Ordered: func(es []*parse.Entry) {
			if fresh == nil {
				return
			}
			for _, e := range es {
				e.Pattern = int32(fresh.Add(patternText(e), e.Time, uint8(e.Level)))
			}
		},
		Progress: progress,
		Exclusive: func(commit func()) {
			// No batch is between parsing and appending while this is held,
			// so nothing parsed with the old roles is appended after the
			// swap, and new batches get patterns from the new miner.
			p.flushMu.Lock()
			defer p.flushMu.Unlock()
			commit()
			if fresh != nil {
				p.miner.Store(fresh)
			}
		},
	})
}

// Line implements source.Sink. It blocks while the queue is full. After
// Close it drops the line instead of blocking forever.
func (p *Pipeline) Line(l source.Line) {
	select {
	case p.lines <- l:
	case <-p.quit:
	}
}

// Close stops the pipeline: queued lines, including any held back for
// reordering, are flushed to the store before it returns. Lines sent after
// (or concurrently with) Close may be dropped, so stop the sources first.
// Close is safe to call more than once.
func (p *Pipeline) Close() {
	p.once.Do(func() { close(p.quit) })
	<-p.done
}

// Event implements source.Sink.
func (p *Pipeline) Event(e source.Event) {
	p.mu.Lock()
	p.events = append(p.events, e)
	if len(p.events) > maxEvents {
		p.events = append([]source.Event(nil), p.events[len(p.events)-maxEvents:]...)
	}
	p.mu.Unlock()
}

// Events returns and clears pending events.
func (p *Pipeline) Events() []source.Event {
	p.mu.Lock()
	defer p.mu.Unlock()
	ev := p.events
	p.events = nil
	return ev
}

// Start runs sources in the background. The returned channel closes when
// every source has finished.
func (p *Pipeline) Start(ctx context.Context, srcs ...source.Source) <-chan struct{} {
	all := make(chan struct{})
	for _, s := range srcs {
		p.active.Add(1)
		go func(s source.Source) {
			defer p.active.Done()
			if err := s.Run(ctx, p); err != nil && ctx.Err() == nil {
				p.Event(source.Event{Source: s.Name(), Text: err.Error(), Err: true})
			}
		}(s)
	}
	go func() { p.active.Wait(); close(all) }()
	return all
}

func (p *Pipeline) loop() {
	defer close(p.done)
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	batch := make([]source.Line, 0, p.cfg.batchCap)
	// Lines from several pods arrive interleaved (and each pod first sends
	// its recent history). Hold them briefly and release in time order.
	// A single source is passed through untouched, in arrival order.
	var pending []held
	multi := false
	firstSrc, haveSrc := "", false
	window := p.cfg.window
	reorder := func(in []*parse.Entry, final bool) []*parse.Entry {
		// Detect a second source across batches, not only within one: slow
		// sources rarely land in the same batch.
		for _, e := range in {
			if multi {
				break
			}
			if !haveSrc {
				firstSrc, haveSrc = e.Source, true
			} else if e.Source != firstSrc {
				multi = true
			}
		}
		if !multi && len(pending) == 0 {
			return in
		}
		now := time.Now()
		for _, e := range in {
			pending = append(pending, held{e, now})
		}
		cut := now.Add(-window)
		var ready, keep []held
		for _, h := range pending {
			if final || h.at.Before(cut) {
				ready = append(ready, h)
			} else {
				keep = append(keep, h)
			}
		}
		// Release held lines that are not newer than the newest ready line
		// too: emitting them later would put them out of order. With this,
		// a line only lands out of order if it arrives more than window
		// after a newer line.
		if len(ready) > 0 && len(keep) > 0 {
			newest := ready[0].e.Time
			for _, h := range ready[1:] {
				if h.e.Time.After(newest) {
					newest = h.e.Time
				}
			}
			kept := keep[:0]
			for _, h := range keep {
				if h.e.Time.After(newest) {
					kept = append(kept, h)
				} else {
					ready = append(ready, h)
				}
			}
			keep = kept
		}
		pending = keep
		sort.SliceStable(ready, func(i, j int) bool { return ready[i].e.Time.Before(ready[j].e.Time) })
		out := make([]*parse.Entry, len(ready))
		for i, h := range ready {
			out[i] = h.e
		}
		return out
	}
	flush := func(final bool) {
		if len(batch) == 0 && len(pending) == 0 {
			return
		}
		p.flushMu.Lock()
		defer p.flushMu.Unlock()
		out := make([]*parse.Entry, len(batch))
		if len(batch) < 256 {
			for i, l := range batch {
				out[i] = parse.Parse(l.Text, l.Source, l.At)
			}
		} else {
			var wg sync.WaitGroup
			per := (len(batch) + workers - 1) / workers
			for w := 0; w < workers; w++ {
				lo, hi := w*per, (w+1)*per
				if hi > len(batch) {
					hi = len(batch)
				}
				if lo >= hi {
					break
				}
				wg.Add(1)
				go func(lo, hi int) {
					defer wg.Done()
					for i := lo; i < hi; i++ {
						l := batch[i]
						out[i] = parse.Parse(l.Text, l.Source, l.At)
					}
				}(lo, hi)
			}
			wg.Wait()
		}
		out = reorder(out, final)
		if len(out) == 0 {
			batch = batch[:0]
			return
		}
		// Lines held back for reordering may have been parsed before the
		// role keys changed: parse them again so every appended entry uses
		// the current roles (a re-parse only catches up on stored lines).
		for i, e := range out {
			if !e.RolesCurrent() {
				out[i] = e.Reparse()
			}
		}
		if mn := p.miner.Load(); mn != nil {
			for _, e := range out {
				e.Pattern = int32(mn.Add(patternText(e), e.Time, uint8(e.Level)))
			}
		}
		p.Store.Append(out)
		batch = batch[:0]
	}
	tick := time.NewTicker(p.cfg.tick)
	defer tick.Stop()
	for {
		select {
		case l := <-p.lines:
			batch = append(batch, l)
			if len(batch) == cap(batch) {
				flush(false)
			}
		case <-tick.C:
			flush(false)
		case <-p.quit:
			// Drain whatever is already queued, then release everything.
			for {
				select {
				case l := <-p.lines:
					batch = append(batch, l)
					if len(batch) == cap(batch) {
						flush(false)
					}
					continue
				default:
				}
				break
			}
			flush(true)
			return
		}
	}
}

type held struct {
	e  *parse.Entry
	at time.Time
}

// patternText is the text the pattern miner groups an entry by: its message,
// or, for a structured line without a message key, its fields as "k=v"
// words, so such lines are grouped by content instead of all landing in one
// empty pattern.
func patternText(e *parse.Entry) string {
	if e.Msg != "" || e.Format == parse.FormatPlain {
		return e.Msg
	}
	var b strings.Builder
	n := 0
	e.EachField(func(k, v string) bool {
		if n > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(k)
		b.WriteByte('=')
		if len(v) > 256 {
			cut := 256
			for cut > 0 && !utf8.RuneStart(v[cut]) {
				cut--
			}
			v = v[:cut]
		}
		// One word per field, so a value with spaces does not shift the
		// positions of the fields after it.
		for i := 0; i < len(v); i++ {
			if c := v[i]; c == ' ' || c == '\t' || c == '\n' || c == '\r' {
				b.WriteByte('_')
			} else {
				b.WriteByte(c)
			}
		}
		n++
		return n < 40 && b.Len() < 4096
	})
	return b.String()
}
