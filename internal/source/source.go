// Package source produces raw log lines from stdin, files, Kubernetes pods
// and Docker containers.
package source

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

// Line is one raw line with where it came from.
type Line struct {
	Text   string
	Source string
	At     time.Time
}

// Event is a status message from a source (connected, error, new pod...).
type Event struct {
	Source string
	Text   string
	Err    bool
}

// Sink receives lines and events. Implementations must be safe for
// concurrent use.
type Sink interface {
	Line(Line)
	Event(Event)
}

// Source is anything that can stream lines into a sink until ctx is done.
type Source interface {
	Name() string
	Run(ctx context.Context, sink Sink) error
}

const maxLine = 4 << 20 // 4 MiB lines; longer lines are truncated

// scanInto sends every line of r to sink, stamped with the arrival time.
func scanInto(ctx context.Context, r io.Reader, name string, sink Sink) error {
	return readLines(ctx, r, func(text string) {
		sink.Line(Line{Text: text, Source: name, At: time.Now()})
	})
}

// Stdin reads lines from standard input.
type Stdin struct{}

func (Stdin) Name() string { return "stdin" }

func (Stdin) Run(ctx context.Context, sink Sink) error {
	err := scanInto(ctx, os.Stdin, "", sink)
	sink.Event(Event{Source: "stdin", Text: "input closed"})
	return err
}

// File reads a file and optionally follows it as it grows (like tail -F):
// copytruncate-style truncation restarts from the top, and rename-style
// rotation finishes the old file and then switches to the new one.
type File struct {
	Path   string
	Follow bool

	poll time.Duration // follow-mode poll interval (0 = 200ms)
}

func (f File) Name() string { return filepath.Base(f.Path) }

func (f File) Run(ctx context.Context, sink Sink) error {
	name := f.Name()
	fh, err := os.Open(f.Path)
	if err != nil {
		sink.Event(Event{Source: name, Text: err.Error(), Err: true})
		return err
	}
	defer func() { fh.Close() }()
	poll := f.poll
	if poll <= 0 {
		poll = 200 * time.Millisecond
	}
	r := bufio.NewReaderSize(fh, 256*1024)
	var ls lineSplitter
	emit := func(b []byte) {
		sink.Line(Line{Text: string(b), Source: name, At: time.Now()})
	}
	for {
		if err := ls.readFrom(ctx, r, emit); !errors.Is(err, io.EOF) {
			return err
		}
		if !f.Follow {
			ls.flush(emit)
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
		st, serr := os.Stat(f.Path)
		if serr != nil {
			continue // rotated away and not recreated yet
		}
		cur, cerr := fh.Stat()
		switch {
		case cerr == nil && !os.SameFile(st, cur):
			nfh, oerr := os.Open(f.Path)
			if oerr != nil {
				continue
			}
			// Finish whatever was written to the old file before switching.
			if err := ls.readFrom(ctx, r, emit); !errors.Is(err, io.EOF) {
				nfh.Close()
				return err
			}
			ls.flush(emit)
			fh.Close()
			fh = nfh
			r.Reset(fh)
			ls.reset()
			sink.Event(Event{Source: name, Text: "file rotated, reopened"})
		case st.Size() < ls.n:
			if _, err := fh.Seek(0, io.SeekStart); err != nil {
				sink.Event(Event{Source: name, Text: err.Error(), Err: true})
				return err
			}
			r.Reset(fh)
			ls.reset()
			sink.Event(Event{Source: name, Text: "file truncated, reading from start"})
		}
	}
}
