// Package ingest connects sources to the store: it batches raw lines,
// parses them in parallel, assigns message patterns and appends to the store.
package ingest

import (
	"context"
	"runtime"
	"sort"
	"sync"
	"time"

	"github.com/nickbaf/datatui/internal/parse"
	"github.com/nickbaf/datatui/internal/patterns"
	"github.com/nickbaf/datatui/internal/source"
	"github.com/nickbaf/datatui/internal/store"
)

// Pipeline is a source.Sink that feeds a store.
type Pipeline struct {
	Store  *store.Store
	Miner  *patterns.Miner
	lines  chan source.Line
	mu     sync.Mutex
	events []source.Event
	done   chan struct{}
	active sync.WaitGroup
}

// New creates a pipeline and starts its workers.
func New(st *store.Store, m *patterns.Miner) *Pipeline {
	p := &Pipeline{Store: st, Miner: m, lines: make(chan source.Line, 65536), done: make(chan struct{})}
	go p.loop()
	return p
}

// Line implements source.Sink.
func (p *Pipeline) Line(l source.Line) { p.lines <- l }

// Event implements source.Sink.
func (p *Pipeline) Event(e source.Event) {
	p.mu.Lock()
	p.events = append(p.events, e)
	if len(p.events) > 200 {
		p.events = p.events[len(p.events)-200:]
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
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	batch := make([]source.Line, 0, 8192)
	// Lines from several pods arrive interleaved (and each pod first sends
	// its recent history). Hold them briefly and release in time order.
	var pending []held
	multi := false
	const window = 400 * time.Millisecond
	reorder := func(in []*parse.Entry) []*parse.Entry {
		if !multi && len(in) > 0 && mixed(in) {
			multi = true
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
			if h.at.Before(cut) {
				ready = append(ready, h)
			} else {
				keep = append(keep, h)
			}
		}
		pending = keep
		sort.SliceStable(ready, func(i, j int) bool { return ready[i].e.Time.Before(ready[j].e.Time) })
		out := make([]*parse.Entry, len(ready))
		for i, h := range ready {
			out[i] = h.e
		}
		return out
	}
	flush := func() {
		if len(batch) == 0 && len(pending) == 0 {
			return
		}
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
		out = reorder(out)
		if len(out) == 0 {
			batch = batch[:0]
			return
		}
		if p.Miner != nil {
			for _, e := range out {
				e.Pattern = int32(p.Miner.Add(e.Msg, e.Time, uint8(e.Level)))
			}
		}
		p.Store.Append(out)
		batch = batch[:0]
	}
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case l := <-p.lines:
			batch = append(batch, l)
			if len(batch) == cap(batch) {
				flush()
			}
		case <-tick.C:
			flush()
		}
	}
}

func mixed(es []*parse.Entry) bool {
	if len(es) == 0 {
		return false
	}
	for _, e := range es[1:] {
		if e.Source != es[0].Source {
			return true
		}
	}
	return false
}

type held struct {
	e  *parse.Entry
	at time.Time
}
