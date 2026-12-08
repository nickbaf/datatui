package store

import (
	"context"
	"runtime"
	"sync"
	"time"

	"github.com/nickbaf/datatui/internal/parse"
)

// RebuildOpts says how Rebuild makes the new entries.
type RebuildOpts struct {
	// New returns the replacement for an entry, with the same Seq. It must
	// not modify old (readers may be using it) and is called from several
	// goroutines at once.
	New func(old *parse.Entry) *parse.Entry
	// Ordered, if set, sees every new entry exactly once, in sequence
	// order, from one goroutine at a time, before any reader can see it. It
	// may modify the new entries (to assign patterns, say).
	Ordered func(es []*parse.Entry)
	// Progress, if set, is told how many entries are done out of how many.
	Progress func(done, total int)
	// Exclusive, if set, is called with the final step: it must call commit
	// exactly once, and can hold other locks around it, for example to keep
	// a writer from appending entries made the old way.
	Exclusive func(commit func())
}

// rebuildBatch is how many entries are made between progress reports and
// cancellation checks.
const rebuildBatch = 1 << 14

// Rebuild replaces every entry with o.New(entry), copy-on-write: entries
// are never changed in place, so Views taken before the swap keep seeing the
// old entries and Views taken after see only new ones. The bulk of the work
// runs in parallel without holding the lock, while Append keeps working.
// Entries appended meanwhile are caught up in a few passes; the last few
// are done under the write lock just before the new entries are swapped in.
// Sequence numbers do not change. If ctx is cancelled before the swap,
// nothing changes and ctx.Err() is returned.
func (s *Store) Rebuild(ctx context.Context, o RebuildOpts) error {
	s.rebuildMu.Lock()
	defer s.rebuildMu.Unlock()
	s.mu.RLock()
	bits := s.bits
	s.mu.RUnlock()
	size := 1 << bits
	built := map[int][]*parse.Entry{} // absolute chunk number -> new chunk
	put := func(es []*parse.Entry) {
		for _, e := range es {
			c := e.Seq >> bits
			ch := built[c]
			if ch == nil {
				ch = make([]*parse.Entry, 0, size)
			}
			built[c] = append(ch, e)
		}
	}
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	next := -1 // next sequence number to rebuild
	// Passes over a snapshot, outside the lock. Each pass catches up with
	// what was appended during the previous one; stop once little is left
	// (or after a few passes under a fast stream) and do the rest locked.
	for pass := 0; pass < 8; pass++ {
		v := s.Snapshot()
		if next < v.First {
			next = v.First
			for c := range built {
				if c < v.First>>bits {
					delete(built, c) // evicted meanwhile
				}
			}
		}
		if pass > 0 && v.End-next <= rebuildBatch {
			break
		}
		if err := s.rebuildRange(ctx, v, next, workers, o, put); err != nil {
			return err
		}
		next = v.End
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	commit := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if next < s.dropped {
			next = s.dropped
		}
		end := s.dropped + s.n
		if next < end {
			rest := make([]*parse.Entry, 0, end-next)
			for q := next; q < end; q++ {
				i := q - s.dropped
				rest = append(rest, o.New(s.chunks[i>>bits][i&(size-1)]))
			}
			if o.Ordered != nil {
				o.Ordered(rest)
			}
			put(rest)
		}
		first := s.dropped >> bits
		// The time range is recomputed over the live entries (the times of
		// evicted ones may have been read differently).
		var minT, maxT time.Time
		for i, old := range s.chunks {
			nc := built[first+i]
			for _, e := range old {
				if int(e.Level) < len(s.levels) {
					s.levels[e.Level]--
				}
			}
			for _, e := range nc {
				if int(e.Level) < len(s.levels) {
					s.levels[e.Level]++
				}
				if minT.IsZero() || e.Time.Before(minT) {
					minT = e.Time
				}
				if e.Time.After(maxT) {
					maxT = e.Time
				}
			}
			if nc == nil {
				nc = make([]*parse.Entry, 0, size)
			}
			// A fresh slice: Views keep the old chunk and its entries.
			s.chunks[i] = nc
		}
		s.minT, s.maxT = minT, maxT
	}
	if o.Exclusive != nil {
		o.Exclusive(commit)
	} else {
		commit()
	}
	if o.Progress != nil {
		v := s.Snapshot()
		o.Progress(v.Len(), v.Len())
	}
	return nil
}

// rebuildRange makes new entries for [from, v.End) of v: batches are made in
// parallel and handed to Ordered and put in sequence order.
func (s *Store) rebuildRange(ctx context.Context, v View, from, workers int, o RebuildOpts, put func([]*parse.Entry)) error {
	type batch struct {
		lo  int
		out []*parse.Entry
	}
	ready := make(chan batch, 2)
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		defer close(ready)
		for lo := from; lo < v.End; lo += rebuildBatch {
			if cctx.Err() != nil {
				return
			}
			hi := min(lo+rebuildBatch, v.End)
			out := make([]*parse.Entry, hi-lo)
			var wg sync.WaitGroup
			per := (len(out) + workers - 1) / workers
			for w := 0; w < workers; w++ {
				a, b := w*per, min((w+1)*per, len(out))
				if a >= b {
					break
				}
				wg.Add(1)
				go func(a, b int) {
					defer wg.Done()
					for i := a; i < b; i++ {
						out[i] = o.New(v.At(lo + i))
					}
				}(a, b)
			}
			wg.Wait()
			select {
			case ready <- batch{lo, out}:
			case <-cctx.Done():
				return
			}
		}
	}()
	for b := range ready {
		if err := ctx.Err(); err != nil {
			cancel()
			for range ready {
			}
			return err
		}
		if o.Ordered != nil {
			o.Ordered(b.out)
		}
		put(b.out)
		if o.Progress != nil {
			o.Progress(b.lo+len(b.out)-v.First, v.Len())
		}
	}
	return ctx.Err()
}
