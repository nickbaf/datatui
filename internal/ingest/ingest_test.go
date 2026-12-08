package ingest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nickbaf/datatui/internal/parse"
	"github.com/nickbaf/datatui/internal/patterns"
	"github.com/nickbaf/datatui/internal/source"
	"github.com/nickbaf/datatui/internal/store"
)

var t0 = time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)

var fast = config{window: 15 * time.Millisecond, tick: 2 * time.Millisecond, batchCap: 64, queue: 32}

// fake is a source that sends fixed lines, then optionally fails or waits
// for cancellation.
type fake struct {
	name  string
	lines []string
	err   error
	block bool
	pause time.Duration // sleep between lines
}

func (f *fake) Name() string { return f.name }

func (f *fake) Run(ctx context.Context, sink source.Sink) error {
	for _, l := range f.lines {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		sink.Line(source.Line{Text: l, Source: f.name, At: t0})
		if f.pause > 0 {
			time.Sleep(f.pause)
		}
	}
	if f.block {
		<-ctx.Done()
		return ctx.Err()
	}
	return f.err
}

func jsonLine(src string, i int, at time.Time) string {
	return fmt.Sprintf(`{"time":%q,"msg":"req %d done","src":%q,"i":%d}`, at.Format(time.RFC3339Nano), i, src, i)
}

func all(st *store.Store) []*parse.Entry {
	v := st.Snapshot()
	out := make([]*parse.Entry, 0, v.Len())
	for seq := v.First; seq < v.End; seq++ {
		out = append(out, v.At(seq))
	}
	return out
}

func wait(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out")
	}
}

func TestSingleSourceOrderPreservedExactly(t *testing.T) {
	st := store.New(0)
	p := newPipeline(st, patterns.NewMiner(0.5), fast)
	// Timestamps deliberately go backwards: a single source must not be
	// reordered.
	var lines []string
	for i := 0; i < 1000; i++ {
		lines = append(lines, jsonLine("a", i, t0.Add(time.Duration(-i)*time.Second)))
	}
	wait(t, p.Start(context.Background(), &fake{name: "a", lines: lines}))
	p.Close()
	es := all(st)
	if len(es) != len(lines) {
		t.Fatalf("got %d entries want %d", len(es), len(lines))
	}
	for i, e := range es {
		if e.Raw != lines[i] || e.Seq != i {
			t.Fatalf("entry %d = %q (seq %d)", i, e.Raw, e.Seq)
		}
		if e.Pattern < 0 {
			t.Fatalf("entry %d has no pattern", i)
		}
	}
}

func TestMultiSourceExactlyOnceAndTimeOrdered(t *testing.T) {
	st := store.New(0)
	p := newPipeline(st, nil, config{window: time.Hour, tick: time.Millisecond, batchCap: 50, queue: 16})
	const nsrc, per = 5, 400
	var srcs []source.Source
	want := map[string]bool{}
	for s := 0; s < nsrc; s++ {
		name := fmt.Sprintf("pod-%d", s)
		var lines []string
		for i := 0; i < per; i++ {
			// Interleaved, each source in its own time order.
			l := jsonLine(name, i, t0.Add(time.Duration(i*nsrc+s)*time.Millisecond))
			lines = append(lines, l)
			want[l] = true
		}
		srcs = append(srcs, &fake{name: name, lines: lines})
	}
	wait(t, p.Start(context.Background(), srcs...))
	p.Close() // window is an hour: everything is released here, sorted
	es := all(st)
	if len(es) != nsrc*per {
		t.Fatalf("got %d entries want %d", len(es), nsrc*per)
	}
	seen := map[string]bool{}
	for _, e := range es {
		if !want[e.Raw] {
			t.Fatalf("unexpected line %q", e.Raw)
		}
		if seen[e.Raw] {
			t.Fatalf("duplicate line %q", e.Raw)
		}
		seen[e.Raw] = true
		if !e.HasTime {
			t.Fatalf("time not parsed from %q", e.Raw)
		}
	}
	// Each source's own lines keep their order. (Global order is only
	// guaranteed once a second source has been seen; the first source may
	// pass straight through before that.)
	last := map[string]int{}
	for _, e := range es {
		i := 0
		v, _ := e.Get("i")
		fmt.Sscanf(v, "%d", &i)
		if prev, ok := last[e.Source]; ok && i != prev+1 {
			t.Fatalf("source %s: line %d after %d", e.Source, i, prev)
		}
		last[e.Source] = i
	}
}

// mux is one source that emits lines for several pods, like a k8s source
// tailing many containers. Its line order is given; Source varies per line.
type mux struct{ lines []source.Line }

func (m *mux) Name() string { return "mux" }
func (m *mux) Run(ctx context.Context, sink source.Sink) error {
	for _, l := range m.lines {
		sink.Line(l)
	}
	return nil
}

func TestInterleavedPodsComeOutTimeOrdered(t *testing.T) {
	for _, cfg := range []config{
		{window: time.Hour, tick: time.Millisecond, batchCap: 50, queue: 16},
		{window: time.Hour, tick: time.Hour, batchCap: 8192, queue: 65536},
		{window: time.Hour, tick: time.Millisecond, batchCap: 1, queue: 1},
	} {
		st := store.New(0)
		p := newPipeline(st, patterns.NewMiner(0.5), cfg)
		var lines []source.Line
		const pods, per = 4, 300
		// Pods are interleaved in chunks of 50, newest pod first, so the
		// arrival order is far from time order.
		for i := 0; i < per; i += 50 {
			for pod := pods - 1; pod >= 0; pod-- {
				name := fmt.Sprintf("pod-%d", pod)
				for j := i; j < i+50; j++ {
					at := t0.Add(time.Duration(j*pods+pod) * time.Millisecond)
					lines = append(lines, source.Line{Text: jsonLine(name, j, at), Source: name, At: t0})
				}
			}
		}
		wait(t, p.Start(context.Background(), &mux{lines: lines}))
		p.Close()
		es := all(st)
		if len(es) != len(lines) {
			t.Fatalf("got %d want %d", len(es), len(lines))
		}
		// The very first chunk (pod-3) may pass straight through before
		// pod-2 is seen; everything after it must be in time order.
		for i := 51; i < len(es); i++ {
			if es[i].Time.Before(es[i-1].Time) {
				t.Fatalf("batchCap %d: entry %d out of order", cfg.batchCap, i)
			}
		}
	}
}

// TestMultiSourceAcrossBatches: two slow sources whose lines never share a
// batch must still be recognised as multi-source and reordered.
func TestMultiSourceAcrossBatches(t *testing.T) {
	st := store.New(0)
	p := newPipeline(st, nil, config{window: time.Hour, tick: time.Millisecond, batchCap: 1, queue: 1})
	ctx := context.Background()
	// b's line is older than a's but arrives later, in a separate batch.
	wait(t, p.Start(ctx, &fake{name: "a", lines: []string{jsonLine("a", 0, t0.Add(time.Second))}}))
	time.Sleep(5 * time.Millisecond)
	wait(t, p.Start(ctx, &fake{name: "b", lines: []string{jsonLine("b", 1, t0)}}))
	p.Close()
	es := all(st)
	if len(es) != 2 {
		t.Fatalf("got %d entries", len(es))
	}
	// a was appended before b was seen; from then on reordering applies.
	// The point is b's line is not lost and nothing is duplicated.
	if es[0].Source != "a" || es[1].Source != "b" {
		t.Fatalf("order %s,%s", es[0].Source, es[1].Source)
	}

	// Now with three slow batches: a, b, then a older line from a. After b
	// switched to multi mode, the two held lines are released in time order.
	st = store.New(0)
	p = newPipeline(st, nil, config{window: time.Hour, tick: time.Millisecond, batchCap: 1, queue: 1})
	wait(t, p.Start(ctx, &fake{name: "a", lines: []string{jsonLine("a", 0, t0)}}))
	time.Sleep(5 * time.Millisecond)
	wait(t, p.Start(ctx, &fake{name: "b", lines: []string{jsonLine("b", 1, t0.Add(2*time.Second))}}))
	time.Sleep(5 * time.Millisecond)
	wait(t, p.Start(ctx, &fake{name: "a", lines: []string{jsonLine("a", 2, t0.Add(time.Second))}}))
	p.Close()
	es = all(st)
	if len(es) != 3 {
		t.Fatalf("got %d entries", len(es))
	}
	got := []string{es[0].Source, es[1].Source, es[2].Source}
	if strings.Join(got, ",") != "a,a,b" {
		t.Fatalf("order %v, want a,a,b (held lines sorted by time)", got)
	}
}

// TestReorderWindowReleasesWithoutClose: with a short window, held lines
// are released by the ticker on their own, sorted by time.
func TestReorderWindowReleasesWithoutClose(t *testing.T) {
	st := store.New(0)
	// The window is wide enough that the whole burst is held together even
	// on a slow -race run, so it comes out as one sorted release.
	p := newPipeline(st, nil, config{window: 200 * time.Millisecond, tick: 2 * time.Millisecond, batchCap: 64, queue: 1024})
	defer p.Close()
	var lines []source.Line
	for i := 0; i < 100; i++ {
		src := "a"
		if i%2 == 1 {
			src = "b"
		}
		// Reverse time order within the burst.
		lines = append(lines, source.Line{Text: jsonLine(src, i, t0.Add(time.Duration(100-i)*time.Millisecond)), Source: src, At: t0})
	}
	for _, l := range lines {
		p.Line(l)
	}
	deadline := time.Now().Add(5 * time.Second)
	for st.Stats().Total < len(lines) {
		if time.Now().After(deadline) {
			t.Fatalf("only %d of %d released", st.Stats().Total, len(lines))
		}
		time.Sleep(time.Millisecond)
	}
	es := all(st)
	// The first line goes straight through (only one source seen so far).
	// Everything after it was held and released in time order.
	for i := 2; i < len(es); i++ {
		if es[i].Time.Before(es[i-1].Time) {
			t.Fatalf("entry %d out of order", i)
		}
	}
}

func TestHugeBatchesAndEmptyLines(t *testing.T) {
	st := store.New(0)
	m := patterns.NewMiner(0.5)
	p := New(st, m) // default config: batchCap 8192, parallel parsing
	const n = 20000
	lines := make([]string, n)
	for i := range lines {
		switch i % 5 {
		case 0:
			lines[i] = ""
		case 1:
			lines[i] = "   \t"
		case 2:
			lines[i] = "\r\n"
		default:
			lines[i] = fmt.Sprintf("plain line %d", i)
		}
	}
	wait(t, p.Start(context.Background(), &fake{name: "big", lines: lines}))
	p.Close()
	es := all(st)
	if len(es) != n {
		t.Fatalf("got %d want %d", len(es), n)
	}
	for i, e := range es {
		if e.Raw != strings.TrimRight(lines[i], "\r\n") {
			t.Fatalf("entry %d raw %q want %q", i, e.Raw, lines[i])
		}
		if int(e.Pattern) >= m.Len() || e.Pattern < 0 {
			t.Fatalf("entry %d bad pattern %d", i, e.Pattern)
		}
	}
}

func TestSourceErrorsBecomeEvents(t *testing.T) {
	st := store.New(0)
	p := newPipeline(st, nil, fast)
	defer p.Close()
	ctx := context.Background()
	done := p.Start(ctx,
		&fake{name: "ok", lines: []string{"x"}},
		&fake{name: "bad", lines: []string{"y"}, err: errors.New("boom")},
		&fake{name: "bad2", err: errors.New("no such pod")},
	)
	wait(t, done)
	ev := p.Events()
	sort.Slice(ev, func(i, j int) bool { return ev[i].Source < ev[j].Source })
	if len(ev) != 2 || ev[0] != (source.Event{Source: "bad", Text: "boom", Err: true}) || ev[1] != (source.Event{Source: "bad2", Text: "no such pod", Err: true}) {
		t.Fatalf("events %+v", ev)
	}
	if len(p.Events()) != 0 {
		t.Fatal("Events should clear")
	}
	p.Close()
	if st.Stats().Total != 2 {
		t.Fatalf("lines from failing source lost: %d", st.Stats().Total)
	}
}

func TestCancelledSourcesNoErrorEvent(t *testing.T) {
	p := newPipeline(store.New(0), nil, fast)
	defer p.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := p.Start(ctx, &fake{name: "a", block: true}, &fake{name: "b", block: true})
	select {
	case <-done:
		t.Fatal("blocking sources finished early")
	case <-time.After(5 * time.Millisecond):
	}
	cancel()
	wait(t, done)
	if ev := p.Events(); len(ev) != 0 {
		t.Fatalf("cancellation should not report errors: %+v", ev)
	}
}

func TestStartNoSources(t *testing.T) {
	p := newPipeline(store.New(0), nil, fast)
	defer p.Close()
	wait(t, p.Start(context.Background()))
}

func TestEventsRingCap(t *testing.T) {
	p := newPipeline(store.New(0), nil, fast)
	defer p.Close()
	for i := 0; i < maxEvents+57; i++ {
		p.Event(source.Event{Source: "s", Text: fmt.Sprint(i)})
	}
	ev := p.Events()
	if len(ev) != maxEvents {
		t.Fatalf("len %d", len(ev))
	}
	for i, e := range ev {
		if e.Text != fmt.Sprint(i+57) {
			t.Fatalf("event %d = %q", i, e.Text)
		}
	}
	if p.Events() != nil {
		t.Fatal("not cleared")
	}
}

func TestConcurrentEvents(t *testing.T) {
	p := newPipeline(store.New(0), nil, fast)
	defer p.Close()
	var wg sync.WaitGroup
	total := 0
	var mu sync.Mutex
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				p.Event(source.Event{Text: "e"})
				if i%10 == 0 {
					n := len(p.Events())
					mu.Lock()
					total += n
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	total += len(p.Events())
	if total > 800 || total < maxEvents {
		t.Fatalf("total events %d", total)
	}
}

func TestCloseIdempotentAndLineAfterCloseDoesNotBlock(t *testing.T) {
	st := store.New(0)
	p := newPipeline(st, nil, config{window: time.Hour, tick: time.Hour, batchCap: 1000, queue: 4})
	for i := 0; i < 4; i++ {
		p.Line(source.Line{Text: fmt.Sprint(i), Source: "a", At: t0})
	}
	p.Close()
	p.Close()
	if st.Stats().Total != 4 {
		t.Fatalf("queued lines not flushed on Close: %d", st.Stats().Total)
	}
	done := make(chan struct{})
	go func() {
		for i := 0; i < 100; i++ { // more than the queue holds
			p.Line(source.Line{Text: "late", Source: "a"})
		}
		close(done)
	}()
	wait(t, done)
}

// TestBackpressure: with a tiny queue and many concurrent producers every
// line still arrives exactly once.
func TestBackpressureManyProducers(t *testing.T) {
	st := store.New(0)
	p := newPipeline(st, nil, config{window: 5 * time.Millisecond, tick: time.Millisecond, batchCap: 7, queue: 1})
	var srcs []source.Source
	const nsrc, per = 16, 300
	for s := 0; s < nsrc; s++ {
		var lines []string
		for i := 0; i < per; i++ {
			lines = append(lines, fmt.Sprintf("s%d-%d", s, i))
		}
		srcs = append(srcs, &fake{name: fmt.Sprintf("s%d", s), lines: lines})
	}
	wait(t, p.Start(context.Background(), srcs...))
	p.Close()
	es := all(st)
	if len(es) != nsrc*per {
		t.Fatalf("got %d want %d", len(es), nsrc*per)
	}
	seen := map[string]bool{}
	for i, e := range es {
		if seen[e.Raw] {
			t.Fatalf("duplicate %q", e.Raw)
		}
		seen[e.Raw] = true
		if e.Seq != i {
			t.Fatalf("seq %d at %d", e.Seq, i)
		}
	}
	// Per-source arrival order survives when timestamps tie (stable sort).
	last := map[string]int{}
	for _, e := range es {
		var s, i int
		fmt.Sscanf(e.Raw, "s%d-%d", &s, &i)
		k := fmt.Sprint(s)
		if prev, ok := last[k]; ok && i != prev+1 {
			t.Fatalf("source %s: %d after %d", k, i, prev)
		}
		last[k] = i
	}
}

// Regression: several files of very different sizes, opened at once, used to
// end up grouped by whichever file finished loading last. Read through
// source.MergedFiles they land in the store in time order across files.
func TestMergedFilesStoreInTimeOrder(t *testing.T) {
	dir := t.TempDir()
	var paths []string
	for f, n := range []int{20000, 2000, 200} {
		var b strings.Builder
		step := 20000 / n
		for i := 0; i < n; i++ {
			b.WriteString(jsonLine(fmt.Sprint("f", f), i, t0.Add(time.Duration(i*step)*time.Millisecond)))
			b.WriteByte('\n')
		}
		p := filepath.Join(dir, fmt.Sprintf("f%d.log", f))
		if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	st := store.New(0)
	p := newPipeline(st, nil, fast)
	wait(t, p.Start(context.Background(), source.MergedFiles{Paths: paths}))
	p.Close()
	es := all(st)
	if len(es) != 22200 {
		t.Fatalf("stored %d lines", len(es))
	}
	for i := 1; i < len(es); i++ {
		if es[i].Time.Before(es[i-1].Time) {
			t.Fatalf("row %d (%v) before row %d (%v)", i, es[i].Time, i-1, es[i-1].Time)
		}
	}
	srcs := map[string]bool{}
	for _, e := range es[len(es)-30:] {
		srcs[e.Source] = true
	}
	if len(srcs) < 2 {
		t.Fatalf("last 30 rows all from %v", srcs)
	}
}
