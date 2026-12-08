package ingest

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nickbaf/datatui/internal/parse"
	"github.com/nickbaf/datatui/internal/patterns"
	"github.com/nickbaf/datatui/internal/source"
	"github.com/nickbaf/datatui/internal/store"
)

// Serilog CLEF lines: time, level and message must be detected, and
// unrelated lines must not share a pattern.
func TestCLEFLinesGetDistinctPatterns(t *testing.T) {
	at := time.Unix(0, 0)
	a := parse.Parse(`{"@t":"2024-01-02T15:04:05Z","@m":"disk full on /var","@l":"Error"}`, "", at)
	b := parse.Parse(`{"@t":"2024-01-02T15:04:06Z","@m":"user alice logged in","@l":"Information"}`, "", at)
	if !a.HasTime || a.Level != parse.LevelError || a.Msg != "disk full on /var" {
		t.Fatalf("CLEF not recognised: HasTime=%v Level=%v Msg=%q", a.HasTime, a.Level, a.Msg)
	}
	m := patterns.NewMiner(0.5)
	pa := m.Add(patternText(a), a.Time, uint8(a.Level))
	pb := m.Add(patternText(b), b.Time, uint8(b.Level))
	if pa == pb {
		t.Fatalf("unrelated CLEF lines share pattern %d", pa)
	}
}

// JSON lines with no message key at all are grouped by their fields, not
// all collapsed into one empty pattern.
func TestNoMsgJSONGroupedByFields(t *testing.T) {
	st := store.New(100)
	m := patterns.NewMiner(0.5)
	p := newPipeline(st, m, config{window: time.Millisecond, tick: time.Millisecond, batchCap: 16, queue: 64})
	for _, l := range []string{
		`{"op":"disk_full","path":"/var"}`,
		`{"op":"disk_full","path":"/tmp"}`,
		`{"user":"alice","action":"login"}`,
	} {
		p.Line(source.Line{Text: l, Source: "s", At: t0})
	}
	p.Close()
	v := st.Snapshot()
	if v.Len() != 3 {
		t.Fatalf("got %d rows", v.Len())
	}
	var ids []int32
	for s := v.First; s < v.End; s++ {
		ids = append(ids, v.At(s).Pattern)
	}
	if ids[0] != ids[1] {
		t.Errorf("similar lines got patterns %v", ids)
	}
	if ids[0] == ids[2] {
		t.Errorf("unrelated lines share a pattern: %v (templates %q)", ids, m.Templates())
	}
}

// The miner must not keep evicted raw lines alive: neither through stored
// template tokens nor through its group keys, and not through one huge token.
func TestMinerDoesNotPinEvictedLines(t *testing.T) {
	st := store.New(200)
	m := patterns.NewMiner(0.5)
	p := newPipeline(st, m, config{window: time.Millisecond, tick: time.Millisecond, batchCap: 256, queue: 1024})
	pad := strings.Repeat("ab ", 34<<10)
	big := strings.Repeat("x", 100<<10)
	n := 0
	for a := 'a'; a <= 'z' && n < 3000; a++ {
		for b := 'a'; b <= 'z' && n < 3000; b++ {
			for c := 'a'; c <= 'z' && n < 3000; c++ {
				body := pad
				if n%2 == 1 {
					body = big
				}
				p.Line(source.Line{Text: fmt.Sprintf("w%c%c%c %s", a, b, c, body), Source: "s", At: t0})
				n++
			}
		}
	}
	p.Close()
	runtime.GC()
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	if ms.HeapAlloc > 64<<20 {
		t.Fatalf("heap %dMB retained with only %d rows live, %d clusters", ms.HeapAlloc>>20, st.Snapshot().Len(), m.Len())
	}
	runtime.KeepAlive(m)
	runtime.KeepAlive(p)
}
