package ingest

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/nickbaf/datatui/internal/parse"
	"github.com/nickbaf/datatui/internal/patterns"
	"github.com/nickbaf/datatui/internal/source"
	"github.com/nickbaf/datatui/internal/store"
)

// Role changes that overlap (a second Reparse starts while the first runs,
// and the first is cancelled half way), with eviction and a live stream:
// the end state uses only the last roles and the last miner.
func TestOverlappingReparses(t *testing.T) {
	t.Cleanup(func() { parse.SetRoleKeys(nil, nil, nil) })
	st := store.New(3000)
	p := newPipeline(st, patterns.NewMiner(0.5), config{window: 2 * time.Millisecond, tick: time.Millisecond, batchCap: 256, queue: 2048})
	stop := make(chan struct{})
	var wg sync.WaitGroup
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
				if i%200 == 0 {
					time.Sleep(time.Millisecond)
				}
			}
		}(src)
	}
	for st.Snapshot().Len() < 2000 {
		time.Sleep(time.Millisecond)
	}
	for round := 0; round < 5; round++ {
		parse.SetRoleKeys([]string{"src"}, nil, nil) // not a level: no effect but a new table
		ctx, cancel := context.WithCancel(context.Background())
		var rw sync.WaitGroup
		rw.Add(2)
		go func() { defer rw.Done(); _ = p.Reparse(ctx, nil) }()
		time.Sleep(time.Duration(round) * time.Millisecond)
		cancel()
		parse.SetRoleKeys([]string{"sev"}, nil, []string{"text2"})
		var err error
		go func() { defer rw.Done(); err = p.Reparse(context.Background(), nil) }()
		rw.Wait()
		if err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	wg.Wait()
	p.Close()
	v := st.Snapshot()
	nPat := p.Miner().Len()
	for q := v.First; q < v.End; q++ {
		e := v.At(q)
		if e.Seq != q || !e.RolesCurrent() {
			t.Fatalf("seq %d: Seq %d current %v", q, e.Seq, e.RolesCurrent())
		}
		if got, want := e.Level, wantLevel(e, true); got != want {
			t.Fatalf("seq %d level %v want %v", q, got, want)
		}
		if e.Pattern < 0 || int(e.Pattern) >= nPat {
			t.Fatalf("seq %d pattern %d of %d", q, e.Pattern, nPat)
		}
	}
}
