package source

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func appendFile(t *testing.T, path, content string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(content); err != nil {
		t.Fatal(err)
	}
}

func runFile(t *testing.T, content string) *recSink {
	t.Helper()
	p := filepath.Join(t.TempDir(), "app.log")
	writeFile(t, p, content)
	s := &recSink{}
	if err := (File{Path: p}).Run(context.Background(), s); err != nil {
		t.Fatalf("Run: %v", err)
	}
	return s
}

func TestFileReadAll(t *testing.T) {
	s := runFile(t, "a\nb\n\nc\n")
	if got := s.Texts(); !equalStrings(got, []string{"a", "b", "", "c"}) {
		t.Fatalf("lines = %q", got)
	}
	for _, l := range s.Lines() {
		if l.Source != "app.log" || l.At.IsZero() {
			t.Fatalf("bad line metadata: %+v", l)
		}
	}
}

func TestFileName(t *testing.T) {
	if n := (File{Path: filepath.Join("var", "log", "x.log")}).Name(); n != "x.log" {
		t.Fatalf("Name = %q", n)
	}
}

func TestFileEmpty(t *testing.T) {
	if got := runFile(t, "").Texts(); len(got) != 0 {
		t.Fatalf("lines = %q", got)
	}
}

func TestFileFinalLineWithoutNewline(t *testing.T) {
	if got := runFile(t, "a\nlast").Texts(); !equalStrings(got, []string{"a", "last"}) {
		t.Fatalf("lines = %q", got)
	}
}

func TestFileCRLF(t *testing.T) {
	got := runFile(t, "a\r\nb\r\n\r\nc\r").Texts()
	if !equalStrings(got, []string{"a", "b", "", "c"}) {
		t.Fatalf("lines = %q", got)
	}
}

func TestFileLongLines(t *testing.T) {
	mid := strings.Repeat("x", 300*1024) // > 256KB reader buffer
	huge := strings.Repeat("y", maxLine+12345)
	s := runFile(t, "first\n"+mid+"\n"+huge+"\nafter\n"+mid)
	got := s.Texts()
	if len(got) != 5 {
		t.Fatalf("got %d lines", len(got))
	}
	if got[0] != "first" || got[1] != mid || got[3] != "after" || got[4] != mid {
		t.Fatalf("unexpected lines (lens %d %d %d %d)", len(got[0]), len(got[1]), len(got[3]), len(got[4]))
	}
	if got[2] != huge[:maxLine] {
		t.Fatalf("huge line len = %d, want truncated to %d", len(got[2]), maxLine)
	}
}

func TestFileMissing(t *testing.T) {
	s := &recSink{}
	err := (File{Path: filepath.Join(t.TempDir(), "nope.log")}).Run(context.Background(), s)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v", err)
	}
	ev := s.Events()
	if len(ev) != 1 || !ev[0].Err || ev[0].Source != "nope.log" {
		t.Fatalf("events = %+v", ev)
	}
}

// startFollow runs a following File in the background; the returned func
// cancels it and returns Run's error.
func startFollow(t *testing.T, path string) (*recSink, func() error) {
	t.Helper()
	s := &recSink{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- File{Path: path, Follow: true, poll: 5 * time.Millisecond}.Run(ctx, s) }()
	stop := func() error {
		cancel()
		select {
		case err := <-done:
			return err
		case <-time.After(2 * time.Second):
			t.Fatal("Run did not stop after cancel")
			return nil
		}
	}
	t.Cleanup(func() { cancel() })
	return s, stop
}

func waitLines(t *testing.T, s *recSink, want ...string) {
	t.Helper()
	waitFor(t, "lines "+strings.Join(want, ","), func() bool { return equalStrings(s.Texts(), want) })
}

func TestFileFollowAppend(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f.log")
	writeFile(t, p, "one\n")
	s, stop := startFollow(t, p)
	waitLines(t, s, "one")
	appendFile(t, p, "two\nthr")
	waitLines(t, s, "one", "two")
	time.Sleep(20 * time.Millisecond) // the partial "thr" must not be emitted yet
	if got := s.Texts(); len(got) != 2 {
		t.Fatalf("partial line emitted early: %q", got)
	}
	appendFile(t, p, "ee\n")
	waitLines(t, s, "one", "two", "three")
	if err := stop(); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestFileFollowTruncate(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f.log")
	writeFile(t, p, "old line one\nold line two\n")
	s, stop := startFollow(t, p)
	waitLines(t, s, "old line one", "old line two")
	// copytruncate: same inode, emptied in place, then new writes.
	if err := os.Truncate(p, 0); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "truncate event", func() bool { return s.hasEvent("truncated") })
	appendFile(t, p, "new\n")
	waitLines(t, s, "old line one", "old line two", "new")
	stop()
}

func TestFileFollowRenameRotation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("cannot rename an open file on windows")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "f.log")
	writeFile(t, p, "a\n")
	s, stop := startFollow(t, p)
	waitLines(t, s, "a")
	// logrotate "create": rename, then a fresh file under the old name. The
	// line written to the old file after the rename must not be lost.
	if err := os.Rename(p, p+".1"); err != nil {
		t.Fatal(err)
	}
	appendFile(t, p+".1", "late\ntail")
	writeFile(t, p, "fresh\n")
	waitFor(t, "rotate event", func() bool { return s.hasEvent("rotated") })
	waitLines(t, s, "a", "late", "tail", "fresh")
	appendFile(t, p, "more\n")
	waitLines(t, s, "a", "late", "tail", "fresh", "more")
	stop()
}

func TestFileFollowMissingThenRecreated(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("cannot remove an open file on windows")
	}
	p := filepath.Join(t.TempDir(), "f.log")
	writeFile(t, p, "a\n")
	s, stop := startFollow(t, p)
	waitLines(t, s, "a")
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond) // several polls with the path missing
	writeFile(t, p, "b\n")
	waitLines(t, s, "a", "b")
	stop()
}

func TestFileFollowCancelPrompt(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f.log")
	writeFile(t, p, "")
	s := &recSink{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	// Default (200ms) poll: cancel must not wait for it.
	go func() { done <- File{Path: p, Follow: true}.Run(ctx, s) }()
	time.Sleep(20 * time.Millisecond)
	start := time.Now()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
		if d := time.Since(start); d > 150*time.Millisecond {
			t.Fatalf("stop took %v", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop")
	}
}

func TestFileCancelDuringLargeRead(t *testing.T) {
	p := filepath.Join(t.TempDir(), "big.log")
	writeFile(t, p, strings.Repeat("line\n", 200000))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := &recSink{}
	err := File{Path: p}.Run(ctx, s)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if n := len(s.Lines()); n >= 200000 {
		t.Fatalf("read all %d lines despite cancel", n)
	}
}

func TestScanInto(t *testing.T) {
	huge := strings.Repeat("z", maxLine+10)
	in := "a\r\nb\n\n" + huge + "\nlast"
	for name, r := range map[string]io.Reader{
		"plain":    strings.NewReader(in),
		"onebyte":  iotest.OneByteReader(strings.NewReader(in)),
		"halfread": iotest.HalfReader(strings.NewReader(in)),
	} {
		t.Run(name, func(t *testing.T) {
			s := &recSink{}
			if err := scanInto(context.Background(), r, "src", s); err != nil {
				t.Fatal(err)
			}
			got := s.Texts()
			want := []string{"a", "b", "", huge[:maxLine], "last"}
			if !equalStrings(got, want) {
				t.Fatalf("got %d lines, want %d", len(got), len(want))
			}
			for _, l := range s.Lines() {
				if l.Source != "src" || l.At.IsZero() {
					t.Fatalf("bad metadata %+v", l)
				}
			}
		})
	}
}

func TestScanIntoReadError(t *testing.T) {
	boom := errors.New("boom")
	r := io.MultiReader(strings.NewReader("a\npart"), iotest.ErrReader(boom))
	s := &recSink{}
	if err := scanInto(context.Background(), r, "", s); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if got := s.Texts(); !equalStrings(got, []string{"a", "part"}) {
		t.Fatalf("lines = %q", got)
	}
}

func TestScanIntoCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := &recSink{}
	err := scanInto(ctx, strings.NewReader(strings.Repeat("x\n", 5000)), "", s)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestSplitTimestamp(t *testing.T) {
	cases := []struct {
		in, text string
		ok       bool
		at       string
	}{
		{"2024-05-01T10:20:30.123456789Z hello world", "hello world", true, "2024-05-01T10:20:30.123456789Z"},
		{"2024-05-01T10:20:30Z hi", "hi", true, "2024-05-01T10:20:30Z"},
		{"2024-05-01T10:20:30.5+02:00 x", "x", true, "2024-05-01T08:20:30.5Z"},
		{"2024-05-01T10:20:30.123456789-07:00 x", "x", true, "2024-05-01T17:20:30.123456789Z"},
		{"2024-05-01T10:20:30Z ", "", true, "2024-05-01T10:20:30Z"},
		{"2024-05-01T10:20:30.123456789Z  two spaces", " two spaces", true, "2024-05-01T10:20:30.123456789Z"},
		{"hello world", "hello world", false, ""},
		{"", "", false, ""},
		{"2024-05-01T10:20:30Z", "2024-05-01T10:20:30Z", false, ""}, // no space
		{"2024-05-01 10:20:30 x", "2024-05-01 10:20:30 x", false, ""},
		{"2024-13-01T10:20:30Z bad month", "2024-13-01T10:20:30Z bad month", false, ""},
		{"not-a-timestamp-but-long-enough x", "not-a-timestamp-but-long-enough x", false, ""},
		{`{"ts":"2024-05-01T10:20:30Z","msg":"x y"}`, `{"ts":"2024-05-01T10:20:30Z","msg":"x y"}`, false, ""},
		{"2024-05-01T10:20:30.12345678901234567890Z x", "2024-05-01T10:20:30.12345678901234567890Z x", false, ""}, // too long
	}
	for _, c := range cases {
		at, text, ok := splitTimestamp(c.in)
		if ok != c.ok || text != c.text {
			t.Errorf("splitTimestamp(%q) = %q,%v want %q,%v", c.in, text, ok, c.text, c.ok)
			continue
		}
		if ok {
			want, _ := time.Parse(time.RFC3339Nano, c.at)
			if !at.Equal(want) {
				t.Errorf("splitTimestamp(%q) at = %v want %v", c.in, at, want)
			}
		} else if !at.IsZero() {
			t.Errorf("splitTimestamp(%q) returned non-zero time on failure", c.in)
		}
	}
}

func FuzzSplitTimestamp(f *testing.F) {
	for _, s := range []string{"2024-05-01T10:20:30.123456789Z hello", "2024-05-01T10:20:30Z x", "x y", "", " ", "2024-05-01T10:20:30+02:00 z"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		at, text, ok := splitTimestamp(s)
		if !ok {
			if text != s || !at.IsZero() {
				t.Fatalf("failure must return input unchanged")
			}
			return
		}
		if !strings.HasSuffix(s, text) || len(text) >= len(s) {
			t.Fatalf("text %q is not a proper suffix of %q", text, s)
		}
		if s[len(s)-len(text)-1] != ' ' {
			t.Fatalf("prefix not followed by space")
		}
	})
}

func FuzzReadLines(f *testing.F) {
	for _, s := range []string{"", "a", "a\n", "a\r\nb", "\n\n", "x\ry\n", "\r"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		var got []string
		if err := readLines(context.Background(), iotest.OneByteReader(strings.NewReader(s)), func(l string) { got = append(got, l) }); err != nil {
			t.Fatal(err)
		}
		// Reference: split on \n, drop one trailing \r per line, drop the
		// empty piece after a final \n.
		var want []string
		if s != "" {
			parts := strings.Split(s, "\n")
			if parts[len(parts)-1] == "" {
				parts = parts[:len(parts)-1]
			}
			for _, p := range parts {
				p = strings.TrimSuffix(p, "\r")
				want = append(want, p)
			}
		}
		if !equalStrings(got, want) {
			t.Fatalf("readLines(%q) = %q want %q", s, got, want)
		}
	})
}
