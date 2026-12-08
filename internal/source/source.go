// Package source produces raw log lines from stdin, files, Kubernetes pods
// and Docker containers.
package source

import (
	"bufio"
	"context"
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

const maxLine = 4 << 20 // 4 MiB lines

func scanInto(ctx context.Context, r io.Reader, name string, sink Sink) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), maxLine)
	for sc.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		sink.Line(Line{Text: sc.Text(), Source: name, At: time.Now()})
	}
	return sc.Err()
}

// Stdin reads lines from standard input.
type Stdin struct{}

func (Stdin) Name() string { return "stdin" }

func (Stdin) Run(ctx context.Context, sink Sink) error {
	err := scanInto(ctx, os.Stdin, "", sink)
	sink.Event(Event{Source: "stdin", Text: "input closed"})
	return err
}

// File reads a file and optionally follows it as it grows (like tail -F).
type File struct {
	Path   string
	Follow bool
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
	r := bufio.NewReaderSize(fh, 256*1024)
	var partial []byte
	var offset int64
	for {
		chunk, err := r.ReadSlice('\n')
		offset += int64(len(chunk))
		if len(chunk) > 0 {
			if err == nil {
				line := chunk[:len(chunk)-1]
				if len(partial) > 0 {
					line = append(partial, line...)
					partial = partial[:0]
				}
				sink.Line(Line{Text: string(line), Source: name, At: time.Now()})
			} else {
				partial = append(partial, chunk...)
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == io.EOF {
			if !f.Follow {
				if len(partial) > 0 {
					sink.Line(Line{Text: string(partial), Source: name, At: time.Now()})
				}
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(200 * time.Millisecond):
			}
			// Detect truncation or rotation.
			if st, serr := os.Stat(f.Path); serr == nil {
				cur, _ := fh.Stat()
				if !os.SameFile(st, cur) || st.Size() < offset {
					if nfh, oerr := os.Open(f.Path); oerr == nil {
						fh.Close()
						fh = nfh
						r.Reset(fh)
						offset = 0
						partial = partial[:0]
						sink.Event(Event{Source: name, Text: "file rotated, reopened"})
					}
				}
			}
			continue
		}
		if err != nil {
			return err
		}
	}
}
