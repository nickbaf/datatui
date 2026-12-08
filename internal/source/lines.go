package source

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strings"
	"time"
)

// lineSplitter turns a byte stream into lines. Unlike bufio.Scanner it never
// gives up on an over-long line: anything past maxLine bytes is dropped and
// the (truncated) line is still delivered, so one giant line cannot end a
// whole stream. A trailing "\r" is stripped so CRLF input reads like LF.
type lineSplitter struct {
	partial []byte // bytes of the current, not yet terminated line
	n       int64  // bytes consumed from the reader since the last reset
}

// readFrom reads r until it returns an error (io.EOF included), handing each
// complete line to emit. A trailing unterminated line stays buffered; call
// flush to deliver it. It also stops with ctx.Err() once ctx is done.
func (ls *lineSplitter) readFrom(ctx context.Context, r *bufio.Reader, emit func([]byte)) error {
	for count := 0; ; count++ {
		if count&1023 == 1023 && ctx.Err() != nil {
			return ctx.Err()
		}
		chunk, err := r.ReadSlice('\n')
		ls.n += int64(len(chunk))
		if err == nil {
			line := chunk[:len(chunk)-1]
			if len(ls.partial) > 0 {
				ls.add(line)
				line = ls.partial
			}
			emit(trimCR(line))
			ls.partial = ls.partial[:0]
			continue
		}
		ls.add(chunk)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return err
	}
}

// add appends to the pending line, keeping at most maxLine bytes.
func (ls *lineSplitter) add(b []byte) {
	if room := maxLine - len(ls.partial); len(b) > room {
		b = b[:room]
	}
	ls.partial = append(ls.partial, b...)
}

// flush delivers a pending unterminated line, if any.
func (ls *lineSplitter) flush(emit func([]byte)) {
	if len(ls.partial) > 0 {
		emit(trimCR(ls.partial))
	}
	ls.partial = ls.partial[:0]
}

// reset forgets the pending line and the consumed byte count.
func (ls *lineSplitter) reset() {
	ls.partial = ls.partial[:0]
	ls.n = 0
}

func trimCR(b []byte) []byte {
	if n := len(b); n > 0 && b[n-1] == '\r' {
		return b[:n-1]
	}
	return b
}

// readLines delivers every line of r (including a final unterminated one) to
// emit. It returns nil at EOF, ctx.Err() if ctx ends first, or the read error.
func readLines(ctx context.Context, r io.Reader, emit func(string)) error {
	br := bufio.NewReaderSize(r, 64*1024)
	var ls lineSplitter
	e := func(b []byte) { emit(string(b)) }
	err := ls.readFrom(ctx, br, e)
	ls.flush(e)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// splitTimestamp strips the "RFC3339Nano timestamp + space" prefix that
// kubelet and `docker logs --timestamps` put in front of every line. ok is
// false (and text is s unchanged) when s has no such prefix.
func splitTimestamp(s string) (at time.Time, text string, ok bool) {
	const minLen = len("2006-01-02T15:04:05Z")
	const maxLen = len(time.RFC3339Nano)
	head := s
	if len(head) > maxLen+1 {
		head = head[:maxLen+1]
	}
	i := strings.IndexByte(head, ' ')
	if i < minLen {
		return time.Time{}, s, false
	}
	t, err := time.Parse(time.RFC3339Nano, s[:i])
	if err != nil {
		return time.Time{}, s, false
	}
	return t, s[i+1:], true
}
