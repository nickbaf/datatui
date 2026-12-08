package store

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nickbaf/datatui/internal/parse"
)

var t0 = time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)

func mk(i int, src string, lvl parse.Level) *parse.Entry {
	return &parse.Entry{Raw: fmt.Sprintf("line %d", i), Msg: fmt.Sprintf("line %d", i), Source: src, Level: lvl, Time: t0.Add(time.Duration(i) * time.Second)}
}

func batch(from, n int) []*parse.Entry {
	out := make([]*parse.Entry, n)
	for i := range out {
		out[i] = mk(from+i, "a", parse.LevelInfo)
	}
	return out
}

func TestAppendAssignsSequentialSeqs(t *testing.T) {
	s := New(0)
	s.Append(batch(0, 10))
	s.Append(nil)
	s.Append([]*parse.Entry{})
	s.Append(batch(10, 5))
	v := s.Snapshot()
	if v.First != 0 || v.End != 15 || v.Len() != 15 {
		t.Fatalf("view = [%d,%d) len %d", v.First, v.End, v.Len())
	}
	for i := 0; i < 15; i++ {
		e := v.At(i)
		if e == nil || e.Seq != i || e.Raw != fmt.Sprintf("line %d", i) {
			t.Fatalf("At(%d) = %+v", i, e)
		}
	}
}

func TestAtOutOfRange(t *testing.T) {
	var zero View
	for _, seq := range []int{-1, 0, 1, 1 << 40} {
		if zero.At(seq) != nil {
			t.Fatalf("zero view At(%d) != nil", seq)
		}
	}
	s := newStore(0, 2)
	if v := s.Snapshot(); v.At(0) != nil || v.Len() != 0 {
		t.Fatal("empty store view should be empty")
	}
	s.Append(batch(0, 7))
	v := s.Snapshot()
	for _, seq := range []int{-100, -1, 7, 8, 1000} {
		if v.At(seq) != nil {
			t.Fatalf("At(%d) should be nil", seq)
		}
	}
}

func TestNilEntriesSkipped(t *testing.T) {
	s := New(0)
	s.Append([]*parse.Entry{nil, mk(0, "a", parse.LevelInfo), nil, mk(1, "a", parse.LevelInfo)})
	v := s.Snapshot()
	if v.Len() != 2 || v.At(0) == nil || v.At(1) == nil || v.At(1).Seq != 1 {
		t.Fatalf("nil entries not skipped: len %d", v.Len())
	}
}

func TestOutOfRangeLevelDoesNotPanic(t *testing.T) {
	s := New(0)
	e := mk(0, "a", parse.LevelFatal+5)
	s.Append([]*parse.Entry{e})
	if s.Stats().Total != 1 {
		t.Fatal("entry not stored")
	}
}

// TestEvictionSmallChunks checks the chunk math with 4-entry chunks.
func TestEvictionSmallChunks(t *testing.T) {
	const bits, size = 2, 4
	for _, maxRows := range []int{1, 2, 3, 4, 5, 7, 8, 9, 13} {
		for _, step := range []int{1, 3, 4, 5, 17} {
			t.Run(fmt.Sprintf("max%d_step%d", maxRows, step), func(t *testing.T) {
				s := newStore(maxRows, bits)
				total := 0
				prevFirst := 0
				for total < 200 {
					s.Append(batch(total, step))
					total += step
					v := s.Snapshot()
					st := s.Stats()
					if v.End != total || st.Total != total {
						t.Fatalf("End=%d Total=%d want %d", v.End, st.Total, total)
					}
					if v.First%size != 0 {
						t.Fatalf("First=%d not chunk aligned", v.First)
					}
					if v.First < prevFirst {
						t.Fatalf("First went backwards %d -> %d", prevFirst, v.First)
					}
					prevFirst = v.First
					if st.Dropped != v.First {
						t.Fatalf("Dropped=%d First=%d", st.Dropped, v.First)
					}
					live := v.Len()
					if live < maxRows && v.First > 0 {
						t.Fatalf("kept %d < maxRows %d", live, maxRows)
					}
					if live > maxRows+size+step+size {
						t.Fatalf("kept %d, far above maxRows %d", live, maxRows)
					}
					for seq := v.First - size; seq < v.End+size; seq++ {
						e := v.At(seq)
						if seq < v.First || seq >= v.End {
							if e != nil {
								t.Fatalf("At(%d) should be nil (view [%d,%d))", seq, v.First, v.End)
							}
							continue
						}
						if e == nil || e.Seq != seq || e.Raw != fmt.Sprintf("line %d", seq) {
							t.Fatalf("At(%d) = %+v", seq, e)
						}
					}
				}
				if prevFirst == 0 {
					t.Fatal("nothing was ever evicted")
				}
			})
		}
	}
}

func TestEvictionInsideOneHugeAppend(t *testing.T) {
	s := newStore(10, 3)
	s.Append(batch(0, 1000))
	v := s.Snapshot()
	if v.End != 1000 || v.Len() < 10 || v.Len() > 10+8+8 {
		t.Fatalf("view [%d,%d)", v.First, v.End)
	}
	if v.At(999).Seq != 999 || v.At(v.First).Seq != v.First {
		t.Fatal("bad entries after huge append")
	}
}

func TestDefaultChunkEviction(t *testing.T) {
	size := 1 << chunkBits
	max := 8 * size // large enough to get the default chunk size
	s := New(max)
	s.Append(batch(0, max+size))
	if s.Snapshot().First != 0 {
		t.Fatal("evicted too early")
	}
	s.Append(batch(max+size, 1))
	v := s.Snapshot()
	if v.First != size || v.End != max+size+1 {
		t.Fatalf("view [%d,%d)", v.First, v.End)
	}
	if v.At(size-1) != nil || v.At(size) == nil {
		t.Fatal("eviction boundary wrong")
	}
}

func TestNegativeMaxRowsIsUnlimited(t *testing.T) {
	s := newStore(-5, 1)
	s.Append(batch(0, 50))
	if v := s.Snapshot(); v.First != 0 || v.Len() != 50 {
		t.Fatalf("view [%d,%d)", v.First, v.End)
	}
}

// TestSnapshotStableAfterAppendAndEviction: an old view keeps returning the
// same entries even after the store moves on and evicts them.
func TestSnapshotStableAfterAppendAndEviction(t *testing.T) {
	s := newStore(4, 2)
	s.Append(batch(0, 6)) // partial last chunk
	old := s.Snapshot()
	want := make([]*parse.Entry, 0, old.Len())
	for seq := old.First; seq < old.End; seq++ {
		want = append(want, old.At(seq))
	}
	for i := 0; i < 50; i++ {
		s.Append(batch(6+i*3, 3))
	}
	cur := s.Snapshot()
	if cur.First <= old.End {
		t.Fatalf("expected the old range to be evicted, cur.First=%d", cur.First)
	}
	for i, seq := 0, old.First; seq < old.End; i, seq = i+1, seq+1 {
		if got := old.At(seq); got != want[i] {
			t.Fatalf("old view At(%d) changed", seq)
		}
		if cur.At(seq) != nil {
			t.Fatalf("current view At(%d) should be evicted", seq)
		}
	}
	if old.At(old.End) != nil {
		t.Fatal("old view must not see later appends")
	}
}

func TestStatsCounts(t *testing.T) {
	s := newStore(3, 1)
	s.Append([]*parse.Entry{
		mk(5, "b", parse.LevelError),
		mk(1, "a", parse.LevelInfo),
		mk(9, "", parse.LevelInfo),
		mk(3, "b", parse.LevelWarn),
	})
	s.Append(batch(100, 10))
	st := s.Stats()
	if st.Total != 14 {
		t.Fatalf("Total=%d", st.Total)
	}
	if st.Levels[parse.LevelInfo] != 12 || st.Levels[parse.LevelError] != 1 || st.Levels[parse.LevelWarn] != 1 {
		t.Fatalf("levels %v", st.Levels)
	}
	if len(st.Sources) != 2 || st.Sources[0] != (SourceStat{"b", 2}) || st.Sources[1] != (SourceStat{"a", 11}) {
		t.Fatalf("sources %+v", st.Sources)
	}
	if !st.MinT.Equal(t0.Add(time.Second)) || !st.MaxT.Equal(t0.Add(109*time.Second)) {
		t.Fatalf("time range %v..%v", st.MinT, st.MaxT)
	}
	if st.Dropped == 0 {
		t.Fatal("expected eviction")
	}
	// Stats returns a copy.
	st.Sources[0].Count = 999
	st.Levels[0] = 999
	if s.Stats().Sources[0].Count != 2 || s.Stats().Levels[0] == 999 {
		t.Fatal("Stats leaked internal state")
	}
}

func TestFieldsEmpty(t *testing.T) {
	s := New(0)
	s.Append(batch(0, 3))
	if fs := s.Fields(5); len(fs) != 0 {
		t.Fatalf("Fields = %+v", fs)
	}
}

func TestLooksNumeric(t *testing.T) {
	for v, want := range map[string]bool{
		"": false, "0": true, "-1": true, "1.5": true, "-0.5": true, ".5": true,
		"1.2.3": false, "1-": false, "--1": false, "1e5": false, "abc": false, "-": true,
	} {
		if got := looksNumeric(v); got != want {
			t.Errorf("looksNumeric(%q) = %v, want %v", v, got, want)
		}
	}
}

// TestConcurrentReadersAndWriters runs several writers and many readers
// under -race. Readers check every view is internally consistent.
func TestConcurrentReadersAndWriters(t *testing.T) {
	s := newStore(50, 3)
	const writers, perWriter, readers = 4, 2000, 8
	var wg sync.WaitGroup
	var stop atomic.Bool
	var bad atomic.Value
	for r := 0; r < readers; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lastEnd, lastFirst := 0, 0
			for !stop.Load() {
				v := s.Snapshot()
				if v.End < lastEnd || v.First < lastFirst || v.First > v.End {
					bad.Store(fmt.Sprintf("view went backwards: [%d,%d) after [%d,%d)", v.First, v.End, lastFirst, lastEnd))
					return
				}
				lastEnd, lastFirst = v.End, v.First
				for seq := v.First; seq < v.End; seq++ {
					e := v.At(seq)
					if e == nil || e.Seq != seq {
						bad.Store(fmt.Sprintf("At(%d) inconsistent", seq))
						return
					}
					_ = e.Raw
				}
				if v.At(v.End) != nil || v.At(v.First-1) != nil {
					bad.Store("At outside view returned entry")
					return
				}
				st := s.Stats()
				if st.Total < v.End {
					bad.Store("Stats.Total behind snapshot")
					return
				}
			}
		}()
	}
	var ww sync.WaitGroup
	for w := 0; w < writers; w++ {
		ww.Add(1)
		go func(w int) {
			defer ww.Done()
			for i := 0; i < perWriter; i += 7 {
				n := 7
				if i+n > perWriter {
					n = perWriter - i
				}
				es := make([]*parse.Entry, n)
				for j := range es {
					es[j] = mk(i+j, fmt.Sprintf("w%d", w), parse.LevelInfo)
				}
				s.Append(es)
			}
		}(w)
	}
	ww.Wait()
	stop.Store(true)
	wg.Wait()
	if msg := bad.Load(); msg != nil {
		t.Fatal(msg)
	}
	st := s.Stats()
	if st.Total != writers*perWriter {
		t.Fatalf("Total=%d want %d", st.Total, writers*perWriter)
	}
	for _, src := range st.Sources {
		if src.Count != perWriter {
			t.Fatalf("source %s count %d", src.Name, src.Count)
		}
	}
}

func BenchmarkAppend(b *testing.B) {
	s := New(1_000_000)
	es := batch(0, 1024)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.Append(es)
	}
}

// A small -max-lines limit must evict without first buffering a full
// 65,536-row chunk on top of it.
func TestSmallMaxRowsEvicts(t *testing.T) {
	st := New(100)
	for i := 0; i < 60000; i++ {
		st.Append([]*parse.Entry{{Raw: "x", Msg: "x"}})
	}
	v := st.Snapshot()
	if v.First == 0 {
		t.Fatal("nothing evicted")
	}
	if v.Len() < 100 || v.Len() > 100+64 {
		t.Fatalf("kept %d rows, want 100..164", v.Len())
	}
	if e := v.At(v.End - 1); e == nil || e.Seq != 59999 {
		t.Fatalf("last entry %+v", e)
	}
}

func TestBitsFor(t *testing.T) {
	cases := map[int]uint{0: chunkBits, -5: chunkBits, 1: 6, 100: 6, 1024: 7, 5_000_000: chunkBits, 1 << 19: chunkBits}
	for n, want := range cases {
		if got := bitsFor(n); got != want {
			t.Errorf("bitsFor(%d) = %d, want %d", n, got, want)
		}
	}
}
