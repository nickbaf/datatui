package source

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeLog(t *testing.T, dir, name string, lines []string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func jl(sec int, msg string) string {
	ts := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC).Add(time.Duration(sec) * time.Second)
	return fmt.Sprintf(`{"ts":%q,"msg":%q}`, ts.Format(time.RFC3339), msg)
}

// Files of very different sizes come out interleaved in time order, not one
// file after the other.
func TestMergedFilesTimeOrder(t *testing.T) {
	dir := t.TempDir()
	var big, small []string
	for i := 0; i < 5000; i++ {
		big = append(big, jl(i, fmt.Sprintf("big %d", i)))
	}
	for i := 0; i < 5000; i += 100 {
		small = append(small, jl(i, fmt.Sprintf("small %d", i)))
	}
	a := writeLog(t, dir, "big.log", big)
	b := writeLog(t, dir, "small.log", small)
	var s recSink
	if err := (MergedFiles{Paths: []string{a, b}}).Run(context.Background(), &s); err != nil {
		t.Fatal(err)
	}
	ls := s.Lines()
	if len(ls) != len(big)+len(small) {
		t.Fatalf("got %d lines", len(ls))
	}
	// The last lines must include the newest line of the small file.
	last := ls[len(ls)-1]
	if last.Text != big[len(big)-1] {
		t.Fatalf("last line %q", last.Text)
	}
	seenSmallLate := false
	for _, l := range ls[len(ls)-200:] {
		if l.Source == "small.log" {
			seenSmallLate = true
		}
	}
	if !seenSmallLate {
		t.Fatal("small file's newest lines are not near the end")
	}
	// Timestamps never go backwards.
	prev := ""
	for _, l := range ls {
		ts := l.Text[7:27]
		if ts < prev {
			t.Fatalf("out of order: %s after %s", ts, prev)
		}
		prev = ts
	}
}

// Lines without a timestamp stay right after the line before them, and a
// missing file is reported without stopping the others.
func TestMergedFilesUntimedAndMissing(t *testing.T) {
	dir := t.TempDir()
	a := writeLog(t, dir, "a.log", []string{jl(0, "a0"), "  stack frame 1", "  stack frame 2", jl(10, "a10")})
	b := writeLog(t, dir, "b.log", []string{jl(5, "b5")})
	var s recSink
	err := (MergedFiles{Paths: []string{a, filepath.Join(dir, "nope.log"), b}}).Run(context.Background(), &s)
	if err != nil {
		t.Fatal(err)
	}
	got := s.Texts()
	want := []string{jl(0, "a0"), "  stack frame 1", "  stack frame 2", jl(5, "b5"), jl(10, "a10")}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	if !s.hasEvent("no such file") {
		t.Fatalf("missing-file event not sent: %+v", s.Events())
	}
}

// Cancelling stops the merge promptly and leaves no reader goroutines stuck.
func TestMergedFilesCancel(t *testing.T) {
	dir := t.TempDir()
	var lines []string
	for i := 0; i < 50000; i++ {
		lines = append(lines, jl(i, "x"))
	}
	a := writeLog(t, dir, "a.log", lines)
	b := writeLog(t, dir, "b.log", lines)
	ctx, cancel := context.WithCancel(context.Background())
	n := 0
	sink := sinkFunc(func(Line) {
		n++
		if n == 100 {
			cancel()
		}
	})
	done := make(chan error, 1)
	go func() { done <- (MergedFiles{Paths: []string{a, b}}).Run(ctx, sink) }()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop after cancel")
	}
	if n > 200 {
		t.Fatalf("sent %d lines after cancel", n)
	}
}

func TestMergedFilesName(t *testing.T) {
	if got := (MergedFiles{Paths: []string{"/x/a.log", "b.log"}}).Name(); got != "a.log, b.log" {
		t.Fatalf("Name = %q", got)
	}
}

type sinkFunc func(Line)

func (f sinkFunc) Line(l Line) { f(l) }
func (f sinkFunc) Event(Event) {}

// Untimed lines carry the previous line's time as their arrival time.
func TestMergedFilesUntimedArrival(t *testing.T) {
	dir := t.TempDir()
	a := writeLog(t, dir, "a.log", []string{"no time yet", jl(3, "a3"), "  frame"})
	b := writeLog(t, dir, "b.log", []string{jl(4, "b4")})
	var s recSink
	if err := (MergedFiles{Paths: []string{a, b}}).Run(context.Background(), &s); err != nil {
		t.Fatal(err)
	}
	ls := s.Lines()
	want3 := time.Date(2026, 1, 1, 10, 0, 3, 0, time.UTC)
	if len(ls) != 4 || ls[0].Text != "no time yet" || ls[2].Text != "  frame" || !ls[2].At.Equal(want3) {
		t.Fatalf("lines %+v", ls)
	}
	if time.Since(ls[0].At) > time.Minute {
		t.Fatalf("first untimed line should get the current time, got %v", ls[0].At)
	}
}
