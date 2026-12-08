package store

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nickbaf/datatui/internal/parse"
)

// Eviction of whole chunks in the middle of a rebuild pass, a fast stream
// and repeated rebuilds: no line is lost or duplicated, Ordered sees each
// new entry once in order, every entry stored before the final swap is new,
// and the level counts still add up to the total.
func TestRebuildEvictionStress(t *testing.T) {
	for _, bits := range []uint{6, 7} {
		s := newStore(300, bits)
		s.Append(batch(0, 2000))
		var appended atomic.Int64
		appended.Store(2000)
		stop := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 2000; ; i += 37 {
				select {
				case <-stop:
					return
				default:
				}
				s.Append(batch(i, 37))
				appended.Add(37)
			}
		}()
		// Readers with old snapshots must keep seeing the old entries.
		var rwg sync.WaitGroup
		rwg.Add(1)
		go func() {
			defer rwg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				v := s.Snapshot()
				for q := v.First; q < v.End; q++ {
					if e := v.At(q); e == nil || e.Seq != q {
						t.Errorf("reader: seq %d entry %v", q, e)
						return
					}
				}
			}
		}()
		for r := 0; r < 6; r++ {
			lvl := parse.LevelError
			if r%2 == 1 {
				lvl = parse.LevelWarn
			}
			last := -1
			err := s.Rebuild(context.Background(), RebuildOpts{
				New: func(e *parse.Entry) *parse.Entry {
					time.Sleep(time.Microsecond) // let eviction overtake the pass
					n := *e
					n.Level = lvl
					n.Pattern = -7
					return &n
				},
				Ordered: func(es []*parse.Entry) {
					for _, e := range es {
						if e.Seq <= last {
							t.Errorf("Ordered: seq %d after %d", e.Seq, last)
						}
						last = e.Seq
						if e.Pattern != -7 {
							t.Errorf("Ordered: seq %d seen twice", e.Seq)
						}
						e.Pattern = 1
					}
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			// Everything visible right after the swap is new, up to what was
			// appended since.
			v := s.Snapshot()
			sawOld := false
			for q := v.First; q < v.End; q++ {
				e := v.At(q)
				if e.Seq != q {
					t.Fatalf("seq %d has %d", q, e.Seq)
				}
				if e.Level != lvl {
					sawOld = true
				} else if sawOld {
					t.Fatalf("bits %d round %d: new entry %d after an old one", bits, r, q)
				} else if e.Pattern != 1 {
					t.Fatalf("seq %d skipped by Ordered", q)
				}
			}
		}
		close(stop)
		wg.Wait()
		rwg.Wait()
		st := s.Stats()
		sum := 0
		for _, c := range st.Levels {
			sum += c
		}
		if sum != st.Total || int64(st.Total) != appended.Load() {
			t.Fatalf("levels sum %d, total %d, appended %d", sum, st.Total, appended.Load())
		}
	}
}
