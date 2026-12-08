package source

import (
	"bufio"
	"container/heap"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nickbaf/datatui/internal/parse"
)

// MergedFiles reads several files once (no follow) and sends their lines
// merged in timestamp order, so that the newest rows of the table really are
// the newest lines across all files rather than whichever file finished
// loading last. Lines without a timestamp of their own keep the time of the
// line before them in the same file (also as their arrival time), so they
// stay next to their neighbours.
// Each file is assumed to be roughly in time order already (log files are).
type MergedFiles struct {
	Paths []string
}

func (m MergedFiles) Name() string {
	names := make([]string, len(m.Paths))
	for i, p := range m.Paths {
		names[i] = filepath.Base(p)
	}
	return strings.Join(names, ", ")
}

// mergeLine is one line with its sort key.
type mergeLine struct {
	text string
	key  time.Time
}

// mergeHead is the next unsent line of one file.
type mergeHead struct {
	line mergeLine
	file int
	ch   <-chan mergeLine
}

type mergeHeap []mergeHead

func (h mergeHeap) Len() int { return len(h) }
func (h mergeHeap) Less(i, j int) bool {
	if !h[i].line.key.Equal(h[j].line.key) {
		return h[i].line.key.Before(h[j].line.key)
	}
	return h[i].file < h[j].file // stable across files for equal times
}
func (h mergeHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *mergeHeap) Push(x any)   { *h = append(*h, x.(mergeHead)) }
func (h *mergeHeap) Pop() any {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}

func (m MergedFiles) Run(parent context.Context, sink Sink) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	type opened struct {
		fh   *os.File
		name string
	}
	var files []opened
	defer func() {
		for _, f := range files {
			f.fh.Close()
		}
	}()
	for _, p := range m.Paths {
		name := filepath.Base(p)
		fh, err := os.Open(p)
		if err != nil {
			sink.Event(Event{Source: name, Text: err.Error(), Err: true})
			continue
		}
		files = append(files, opened{fh, name})
	}
	// One reader per file parses ahead (in parallel) to find timestamps.
	errs := make(chan error, len(files))
	chans := make([]chan mergeLine, len(files))
	for i, f := range files {
		ch := make(chan mergeLine, 1024)
		chans[i] = ch
		go func(r io.Reader, ch chan<- mergeLine) {
			defer close(ch)
			var last time.Time
			br := bufio.NewReaderSize(r, 256*1024)
			var ls lineSplitter
			emit := func(b []byte) {
				text := string(b)
				if e := parse.Parse(text, "", time.Time{}); e.HasTime {
					last = e.Time
				}
				select {
				case ch <- mergeLine{text, last}:
				case <-ctx.Done():
				}
			}
			err := ls.readFrom(ctx, br, emit)
			ls.flush(emit)
			if errors.Is(err, io.EOF) {
				err = nil
			}
			errs <- err
		}(f.fh, ch)
	}
	h := make(mergeHeap, 0, len(files))
	for i, ch := range chans {
		if l, ok := <-ch; ok {
			h = append(h, mergeHead{l, i, ch})
		}
	}
	heap.Init(&h)
	for h.Len() > 0 {
		if ctx.Err() != nil {
			break
		}
		top := &h[0]
		// An untimed line is stamped with its neighbour's time rather than
		// "now", so later time sorting keeps it next to that neighbour.
		at := top.line.key
		if at.IsZero() {
			at = time.Now()
		}
		sink.Line(Line{Text: top.line.text, Source: files[top.file].name, At: at})
		if l, ok := <-top.ch; ok {
			top.line = l
			heap.Fix(&h, 0)
		} else {
			heap.Pop(&h)
		}
	}
	cancel()
	var first error
	for range files {
		if err := <-errs; err != nil && first == nil && !errors.Is(err, context.Canceled) {
			first = err
		}
	}
	if err := parent.Err(); err != nil {
		return err
	}
	return first
}
