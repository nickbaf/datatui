package store

import (
	"context"
	"sync"
	"testing"

	"github.com/nickbaf/datatui/internal/parse"
)

func asError(e *parse.Entry) *parse.Entry {
	n := *e
	n.Level = parse.LevelError
	return &n
}

// Rebuild swaps in new entries copy-on-write: old views keep the old
// entries, sequence numbers stay, and level counts follow the new entries.
func TestRebuildCopyOnWrite(t *testing.T) {
	s := newStore(0, 6)
	s.Append(batch(0, 1000))
	old := s.Snapshot()
	var order []int
	if err := s.Rebuild(context.Background(), RebuildOpts{
		New: asError,
		Ordered: func(es []*parse.Entry) {
			for _, e := range es {
				order = append(order, e.Seq)
			}
		},
	}); err != nil {
		t.Fatal(err)
	}
	for i, q := range order {
		if q != i {
			t.Fatalf("Ordered saw seq %d at %d", q, i)
		}
	}
	v := s.Snapshot()
	if v.First != 0 || v.End != 1000 {
		t.Fatalf("view %d..%d", v.First, v.End)
	}
	for q := 0; q < 1000; q++ {
		if old.At(q).Level != parse.LevelInfo {
			t.Fatalf("old view changed at %d", q)
		}
		if e := v.At(q); e.Level != parse.LevelError || e.Seq != q || e == old.At(q) {
			t.Fatalf("new view at %d: %+v", q, e)
		}
	}
	st := s.Stats()
	if st.Levels[parse.LevelError] != 1000 || st.Levels[parse.LevelInfo] != 0 {
		t.Fatalf("levels %v", st.Levels)
	}
	// Appends keep working into the swapped chunks.
	s.Append(batch(1000, 100))
	if v := s.Snapshot(); v.End != 1100 || v.At(1050).Seq != 1050 {
		t.Fatalf("append after rebuild: %d", v.End)
	}
}

// Appends and evictions during a rebuild are caught up.
func TestRebuildWithConcurrentAppends(t *testing.T) {
	s := newStore(2000, 6)
	s.Append(batch(0, 3000))
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 3000; ; i += 50 {
			select {
			case <-stop:
				return
			default:
			}
			s.Append(batch(i, 50))
		}
	}()
	for r := 0; r < 5; r++ {
		if err := s.Rebuild(context.Background(), RebuildOpts{New: asError, Progress: func(done, total int) {
			if done > total {
				t.Errorf("progress %d/%d", done, total)
			}
		}}); err != nil {
			t.Fatal(err)
		}
	}
	// Stop appending and check: everything appended before the last swap
	// is an error entry; later appends are info.
	close(stop)
	wg.Wait()
	v := s.Snapshot()
	sawInfo := false
	for q := v.First; q < v.End; q++ {
		e := v.At(q)
		if e.Seq != q {
			t.Fatalf("seq %d has %d", q, e.Seq)
		}
		if e.Level == parse.LevelInfo {
			sawInfo = true
		} else if sawInfo {
			t.Fatalf("rebuilt entry %d after a plain one", q)
		}
	}
}

func TestRebuildCancelled(t *testing.T) {
	s := newStore(0, 6)
	s.Append(batch(0, 100))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.Rebuild(ctx, RebuildOpts{New: asError}); err == nil {
		t.Fatal("no error")
	}
	if s.Snapshot().At(5).Level != parse.LevelInfo || s.Stats().Levels[parse.LevelError] != 0 {
		t.Fatal("cancelled rebuild changed entries")
	}
}
