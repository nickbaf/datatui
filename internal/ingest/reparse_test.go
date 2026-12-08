package ingest

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nickbaf/datatui/internal/parse"
	"github.com/nickbaf/datatui/internal/patterns"
	"github.com/nickbaf/datatui/internal/source"
	"github.com/nickbaf/datatui/internal/store"
)

// sevLine has a level only in "sev", which the built-in detection misses,
// and a message only in "text2".
func sevLine(src string, i int) string {
	sev := "I"
	if i%5 == 0 {
		sev = "E"
	}
	return fmt.Sprintf(`{"time":"2025-01-02T03:04:05Z","sev":%q,"text2":"job %d of kind %d finished","src":%q,"i":%d}`, sev, i, i%3, src, i)
}

func wantLevel(e *parse.Entry, custom bool) parse.Level {
	switch {
	case !custom:
		return parse.LevelNone
	case strings.Contains(e.Raw, `"sev":"E"`):
		return parse.LevelError
	}
	return parse.LevelInfo
}

// Re-parsing while sources keep appending and readers keep reading must be
// race free (go test -race), keep every sequence number, leave no entry
// parsed with the old roles, and give every entry a pattern of the new miner.
func TestReparseWhileIngesting(t *testing.T) {
	for _, maxRows := range []int{0, 5000} {
		t.Run(fmt.Sprint("max", maxRows), func(t *testing.T) {
			t.Cleanup(func() { parse.SetRoleKeys(nil, nil, nil) })
			st := store.New(maxRows)
			p := newPipeline(st, patterns.NewMiner(0.5), config{window: 5 * time.Millisecond, tick: time.Millisecond, batchCap: 512, queue: 4096})
			stop := make(chan struct{})
			var wg sync.WaitGroup
			var sent atomic.Int64
			// Two sources, so the reorder window holds lines back too.
			for _, src := range []string{"a", "b"} {
				wg.Add(1)
				go func(src string) {
					defer wg.Done()
					for i := 0; ; i++ {
						select {
						case <-stop:
							return
						default:
						}
						p.Line(source.Line{Text: sevLine(src, i), Source: src, At: t0})
						sent.Add(1)
						if i%256 == 0 {
							time.Sleep(time.Millisecond)
						}
					}
				}(src)
			}
			var readers sync.WaitGroup
			var reads atomic.Int64
			for r := 0; r < 3; r++ {
				readers.Add(1)
				go func() {
					defer readers.Done()
					for {
						select {
						case <-stop:
							return
						default:
						}
						v := st.Snapshot()
						for seq := v.First; seq < v.End; seq++ {
							e := v.At(seq)
							if e == nil || e.Seq != seq {
								t.Errorf("seq %d: entry %v", seq, e)
								return
							}
							_ = e.Fields()
							_, _ = e.Get("sev")
							_ = e.Level
							_ = e.Pattern
						}
						reads.Add(1)
					}
				}()
			}
			for st.Snapshot().Len() < 3000 {
				time.Sleep(time.Millisecond)
			}
			roles := [][]string{{"sev"}, nil, {"sev"}}
			for _, r := range roles {
				if r != nil {
					parse.SetRoleKeys(r, nil, []string{"text2"})
				} else {
					parse.SetRoleKeys(nil, nil, nil)
				}
				calls := 0
				if err := p.Reparse(context.Background(), func(done, total int) {
					calls++
					if done > total || done < 0 {
						t.Errorf("progress %d/%d", done, total)
					}
				}); err != nil {
					t.Fatal(err)
				}
				if calls == 0 {
					t.Error("no progress reported")
				}
			}
			close(stop)
			wg.Wait()
			p.Close()
			readers.Wait()
			if reads.Load() == 0 {
				t.Fatal("readers never finished a pass")
			}
			v := st.Snapshot()
			if maxRows == 0 && int64(v.End) != sent.Load() {
				t.Fatalf("stored %d of %d lines", v.End, sent.Load())
			}
			mn := p.Miner()
			nPat := mn.Len()
			var levels [parse.LevelFatal + 1]int
			for seq := v.First; seq < v.End; seq++ {
				e := v.At(seq)
				if e.Seq != seq {
					t.Fatalf("seq %d has Seq %d", seq, e.Seq)
				}
				if !e.RolesCurrent() {
					t.Fatalf("seq %d parsed with old roles", seq)
				}
				if got, want := e.Level, wantLevel(e, true); got != want {
					t.Fatalf("seq %d level %v want %v (%s)", seq, got, want, e.Raw)
				}
				if e.Msg == "" {
					t.Fatalf("seq %d has no message", seq)
				}
				if e.Pattern < 0 || int(e.Pattern) >= nPat {
					t.Fatalf("seq %d pattern %d of %d", seq, e.Pattern, nPat)
				}
				levels[e.Level]++
			}
			stats := st.Stats()
			if maxRows == 0 && stats.Levels != levels {
				t.Errorf("store level counts %v, entries %v", stats.Levels, levels)
			}
			if nPat > 20 {
				t.Errorf("%d patterns for one message shape", nPat)
			}
		})
	}
}

// A cancelled re-parse changes nothing.
func TestReparseCancelled(t *testing.T) {
	t.Cleanup(func() { parse.SetRoleKeys(nil, nil, nil) })
	st := store.New(0)
	m := patterns.NewMiner(0.5)
	p := newPipeline(st, m, fast)
	for i := 0; i < 2000; i++ {
		p.Line(source.Line{Text: sevLine("a", i), Source: "a", At: t0})
	}
	p.Close()
	before := all(st)
	parse.SetRoleKeys([]string{"sev"}, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.Reparse(ctx, nil); err == nil {
		t.Fatal("cancelled re-parse returned nil")
	}
	after := all(st)
	for i := range before {
		if before[i] != after[i] {
			t.Fatalf("entry %d replaced by a cancelled re-parse", i)
		}
	}
	if p.Miner() != m {
		t.Fatal("miner replaced by a cancelled re-parse")
	}
	// Uncancelled: entries are new objects, the old ones are untouched.
	if err := p.Reparse(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	after = all(st)
	for i := range before {
		if before[i] == after[i] || before[i].Level != parse.LevelNone || after[i].Level == parse.LevelNone {
			t.Fatalf("entry %d: before %v after %v", i, before[i].Level, after[i].Level)
		}
	}
	if p.Miner() == m || p.Miner().Len() == 0 {
		t.Fatal("miner not replaced")
	}
}
