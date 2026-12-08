//go:build !windows

package e2e

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/hinshun/vt10x"
)

const (
	uiTimeout   = 10 * time.Second
	exitTimeout = 5 * time.Second
)

var shownRe = regexp.MustCompile(`(\S+) lines · (\S+) shown`)

// counts returns the "N lines · M shown" pair from the status bar.
func counts(screen string) (lines, shown string) {
	m := shownRe.FindStringSubmatch(screen)
	if m == nil {
		return "", ""
	}
	return m[1], m[2]
}

func waitCounts(tm *term, timeout time.Duration, lines, shown string) string {
	tm.t.Helper()
	return tm.waitScreen("status "+lines+" lines · "+shown+" shown", timeout, func(s string) bool {
		l, sh := counts(s)
		return l == lines && sh == shown
	})
}

func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// (1) Piped JSON: rows and the lines counter appear; q quits with 0 and the
// terminal is restored.
func TestStdinRowsAndQuit(t *testing.T) {
	t.Parallel()
	tm := start(t, startOpts{stdin: strings.NewReader(jsonLines(50, 10))})
	s := waitCounts(tm, uiTimeout, "50", "50")
	for _, want := range []string{"request 49 handled", "ERR", "INF", "stdin"} {
		if !strings.Contains(s, want) {
			t.Errorf("screen missing %q", want)
		}
	}
	tm.send("q")
	if code := tm.wait(exitTimeout); code != 0 {
		t.Fatalf("exit code %d, want 0", code)
	}
	tm.assertRestored()
}

// (2) A file opened with -q level:error counts only errors.
func TestFileWithInitialFilter(t *testing.T) {
	t.Parallel()
	p := writeFile(t, "app.log", jsonLines(1000, 10))
	tm := start(t, startOpts{}, p, "-q", "level:error")
	s := waitCounts(tm, uiTimeout, "1.0k", "100")
	if strings.Contains(s, " INF ") {
		t.Errorf("info rows visible with level:error filter")
	}
	if !strings.Contains(s, " ERR ") {
		t.Errorf("no error rows visible")
	}
	if !strings.Contains(s, "level:error") {
		t.Errorf("filter bar does not show the initial filter")
	}
	tm.send("q")
	if code := tm.wait(exitTimeout); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	tm.assertRestored()
}

// Flags may also come after the file names.
func TestFlagsAfterPositional(t *testing.T) {
	t.Parallel()
	p := writeFile(t, "app.log", jsonLines(30, 3))
	tm := start(t, startOpts{}, "-q", "level:error", p)
	waitCounts(tm, uiTimeout, "30", "10")
	tm.send("q")
	tm.wait(exitTimeout)

	tm = start(t, startOpts{}, p, "-q", "level:error")
	waitCounts(tm, uiTimeout, "30", "10")
	tm.send("q")
	tm.wait(exitTimeout)
}

// startNoUI runs the binary with the pty as stdin (like a user typing the
// command at a shell) but stdout/stderr captured, for commands that should
// print and exit without starting the UI.
func startNoUI(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer ptmx.Close()
	defer tty.Close()
	cmd := exec.Command(binPath, args...)
	cmd.Dir = t.TempDir()
	cmd.Stdin = tty
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err = <-done:
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("%v did not exit; stdout=%q stderr=%q", args, out.String(), errb.String())
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return out.String(), errb.String(), code
}

// (3) --help and -h print usage and exit 0 without starting the UI. (With
// no arguments at all the start screen opens; see favorites_test.go.)
func TestHelpAndNoArgs(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"--help"}, {"-help"}, {"-h"}} {
		t.Run(strings.Join(append([]string{"args"}, args...), "_"), func(t *testing.T) {
			out, errOut, code := startNoUI(t, args...)
			if code != 0 {
				t.Fatalf("exit %d; stderr=%q", code, errOut)
			}
			all := out + errOut
			for _, want := range []string{"USAGE", "datatui k8s", "-q FILTER"} {
				if !strings.Contains(all, want) {
					t.Errorf("usage missing %q; got %q", want, all)
				}
			}
			if strings.Contains(all, "\x1b[?1049h") {
				t.Errorf("UI started for %v", args)
			}
		})
	}
}

// Help works with no terminal anywhere (e.g. in CI or a pipe).
func TestHelpWithoutAnyTTY(t *testing.T) {
	t.Parallel()
	out, errOut, code := runPlain(t, strings.NewReader(""), "--help")
	if code != 0 || !strings.Contains(out+errOut, "USAGE") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, out, errOut)
	}
}

// (4) -version prints the version baked in at build time.
func TestVersion(t *testing.T) {
	t.Parallel()
	for _, flag := range []string{"-version", "--version"} {
		out, errOut, code := runPlain(t, nil, flag)
		if code != 0 {
			t.Fatalf("%s: exit %d stderr=%q", flag, code, errOut)
		}
		if strings.TrimSpace(out) != "datatui e2e-test" {
			t.Errorf("%s: got %q", flag, out)
		}
	}
}

// (5) A missing file fails fast with a clear error and no UI.
func TestNonexistentFile(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "nope.log")
	out, errOut, code := runPlain(t, nil, missing)
	if code == 0 {
		t.Fatalf("exit 0 for missing file; stdout=%q stderr=%q", out, errOut)
	}
	if !strings.Contains(errOut, "datatui:") || !strings.Contains(errOut, "nope.log") {
		t.Errorf("stderr should name the file: %q", errOut)
	}
	if strings.Contains(out+errOut, "\x1b[?1049h") {
		t.Errorf("UI started for missing file")
	}
}

// Bad flags and bad flag values exit non-zero with a message.
func TestBadFlags(t *testing.T) {
	t.Parallel()
	cases := [][]string{
		{"--no-such-flag"},
		{"--max-lines", "lots"},
		{"k8s", "--pod", "("},
		{"docker", "--since", "yesterday"},
	}
	for _, args := range cases {
		out, errOut, code := runPlain(t, nil, args...)
		if code == 0 {
			t.Errorf("%v: exit 0; stdout=%q stderr=%q", args, out, errOut)
		}
		if !strings.Contains(errOut, "datatui:") {
			t.Errorf("%v: stderr lacks error prefix: %q", args, errOut)
		}
	}
}

// (6) When stdin closes the header shows END; the app keeps running.
func TestStdinEOFShowsEnd(t *testing.T) {
	t.Parallel()
	tm := start(t, startOpts{stdin: strings.NewReader(jsonLines(5, 0))})
	s := tm.waitText(uiTimeout, "END")
	if l, _ := counts(s); l != "5" {
		t.Errorf("lines = %q, want 5", l)
	}
	if strings.Contains(s, "LIVE") {
		t.Errorf("LIVE badge still shown after EOF")
	}
	tm.send("q")
	if code := tm.wait(exitTimeout); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

// While stdin is open the badge says LIVE, and new lines keep arriving.
func TestStdinStaysLive(t *testing.T) {
	t.Parallel()
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	tm := start(t, startOpts{stdin: pr})
	if _, err := pw.WriteString(jsonLines(3, 0)); err != nil {
		t.Fatal(err)
	}
	s := waitCounts(tm, uiTimeout, "3", "3")
	if !strings.Contains(s, "LIVE") {
		t.Errorf("LIVE badge missing while stdin is open")
	}
	if _, err := pw.WriteString(`{"level":"warn","msg":"late arrival"}` + "\n"); err != nil {
		t.Fatal(err)
	}
	tm.waitText(uiTimeout, "late arrival", "4 lines")
	_ = pw.Close()
	tm.waitText(uiTimeout, "END")
	tm.send("q")
	tm.wait(exitTimeout)
	tm.assertRestored()
}

// Empty stdin still opens the UI and quits cleanly.
func TestEmptyStdin(t *testing.T) {
	t.Parallel()
	tm := start(t, startOpts{stdin: strings.NewReader("")})
	tm.waitText(uiTimeout, "END")
	tm.send("q")
	if code := tm.wait(exitTimeout); code != 0 {
		t.Fatalf("exit %d", code)
	}
	tm.assertRestored()
}

// (7) ctrl+c quits cleanly — also from inside the filter bar.
func TestCtrlCQuits(t *testing.T) {
	t.Parallel()
	for _, inFilter := range []bool{false, true} {
		tm := start(t, startOpts{stdin: strings.NewReader(jsonLines(20, 5))})
		waitCounts(tm, uiTimeout, "20", "20")
		if inFilter {
			tm.send("/")
			tm.typeSlow("level")
			time.Sleep(50 * time.Millisecond)
		}
		tm.send("\x03")
		if code := tm.wait(exitTimeout); code != 0 {
			t.Fatalf("inFilter=%v: exit %d", inFilter, code)
		}
		tm.assertRestored()
	}
}

// Typing a filter in the UI narrows the rows; esc + clearing restores them.
func TestTypeFilterInteractively(t *testing.T) {
	t.Parallel()
	tm := start(t, startOpts{stdin: strings.NewReader(jsonLines(100, 4))})
	waitCounts(tm, uiTimeout, "100", "100")
	tm.send("/")
	tm.typeSlow("level:error")
	tm.send("\r")
	s := waitCounts(tm, uiTimeout, "100", "25")
	if strings.Contains(s, " INF ") {
		t.Errorf("info rows visible after filtering")
	}
	// Edit the filter: select all with ctrl+u (clear line) then a new query.
	tm.send("/")
	tm.send("\x15")
	tm.typeSlow("-level:error")
	tm.send("\r")
	waitCounts(tm, uiTimeout, "100", "75")
	tm.send("q")
	if code := tm.wait(exitTimeout); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

// Mixed input: JSON, logfmt and plain text lines all show up.
func TestMixedFormats(t *testing.T) {
	t.Parallel()
	in := `{"level":"info","msg":"json line"}` + "\n" +
		`level=warn msg="logfmt line" user=7` + "\n" +
		"just some plain text\n" +
		"\n" +
		`{"broken json` + "\n"
	tm := start(t, startOpts{stdin: strings.NewReader(in)})
	tm.waitText(uiTimeout, "json line", "logfmt line", "just some plain text", "END")
	tm.send("q")
	if code := tm.wait(exitTimeout); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

// -f follows a file: lines appended later appear.
func TestFollowFile(t *testing.T) {
	t.Parallel()
	p := writeFile(t, "live.log", jsonLines(3, 0))
	tm := start(t, startOpts{}, p, "-f")
	waitCounts(tm, uiTimeout, "3", "3")
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"level":"error","msg":"appended later"}` + "\n")
	_ = f.Close()
	s := tm.waitText(uiTimeout, "appended later")
	if l, _ := counts(s); l != "4" {
		t.Errorf("lines = %q, want 4", l)
	}
	tm.send("q")
	tm.wait(exitTimeout)
}

// Without -f a file is read once and the badge shows END.
func TestFileNoFollowEnds(t *testing.T) {
	t.Parallel()
	// Absolute temp path: the title shows the base name, so the file name
	// stays visible even when the directory part is long.
	p := writeFile(t, "once.log", jsonLines(7, 0))
	tm := start(t, startOpts{}, p)
	s := tm.waitText(uiTimeout, "END")
	waitCounts(tm, uiTimeout, "7", "7")
	if !strings.Contains(s, "once.log") {
		t.Errorf("title does not show the file name:\n%s", s)
	}
	tm.send("q")
	tm.wait(exitTimeout)
}

// Several files at once are merged.
func TestMultipleFiles(t *testing.T) {
	t.Parallel()
	a := writeFile(t, "a.log", `{"level":"info","msg":"from file a"}`+"\n")
	b := writeFile(t, "b.log", `{"level":"info","msg":"from file b"}`+"\n")
	tm := start(t, startOpts{}, a, b)
	tm.waitText(uiTimeout, "from file a", "from file b")
	waitCounts(tm, uiTimeout, "2", "2")
	tm.send("q")
	tm.wait(exitTimeout)
}

// Resizing the terminal re-renders at the new size.
func TestResize(t *testing.T) {
	t.Parallel()
	tm := start(t, startOpts{stdin: strings.NewReader(jsonLines(40, 0))})
	waitCounts(tm, uiTimeout, "40", "40")
	const cols, rows = 80, 20
	tm.mu.Lock()
	tm.vt.Resize(cols, rows)
	tm.mu.Unlock()
	if err := pty.Setsize(tm.ptmx, &pty.Winsize{Rows: rows, Cols: cols}); err != nil {
		t.Fatal(err)
	}
	_ = tm.cmd.Process.Signal(syscall.SIGWINCH)
	tm.waitScreen("status bar on the last row of a 20-row screen", uiTimeout, func(s string) bool {
		ls := strings.Split(strings.TrimRight(s, "\n"), "\n")
		return len(ls) == rows && strings.Contains(ls[rows-1], "40 lines")
	})
	tm.send("q")
	if code := tm.wait(exitTimeout); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

// The help overlay opens with ? and closes with any key.
func TestHelpOverlay(t *testing.T) {
	t.Parallel()
	tm := start(t, startOpts{stdin: strings.NewReader(jsonLines(5, 0))})
	waitCounts(tm, uiTimeout, "5", "5")
	before := tm.screen()
	tm.send("?")
	tm.waitScreen("help overlay", uiTimeout, func(s string) bool {
		return s != before && strings.Count(s, "filter") > strings.Count(before, "filter")
	})
	tm.send("x")
	waitCounts(tm, uiTimeout, "5", "5")
	tm.send("q")
	if code := tm.wait(exitTimeout); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

// Killing the program with SIGTERM still restores the terminal.
func TestSIGTERMRestores(t *testing.T) {
	t.Parallel()
	tm := start(t, startOpts{stdin: strings.NewReader(jsonLines(5, 0))})
	waitCounts(tm, uiTimeout, "5", "5")
	_ = tm.cmd.Process.Signal(syscall.SIGTERM)
	tm.wait(exitTimeout)
	tm.assertRestored()
}

// (8) A 200k-line file loads and a filter applies within a generous bound.
func TestLargeFile(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("large file test skipped in -short mode")
	}
	p := writeFile(t, "big.log", jsonLines(200_000, 10))
	t0 := time.Now()
	tm := start(t, startOpts{}, p)
	waitCounts(tm, 30*time.Second, "200k", "200k")
	loaded := time.Since(t0)
	t.Logf("200k lines loaded in %v", loaded)

	t1 := time.Now()
	tm.send("/")
	tm.typeSlow("level:error")
	tm.send("\r")
	waitCounts(tm, 20*time.Second, "200k", "20k")
	t.Logf("filter applied in %v", time.Since(t1))

	// The UI stays responsive: scroll to the top and back.
	tm.send("g")
	tm.send("G")
	tm.send("q")
	if code := tm.wait(10 * time.Second); code != 0 {
		t.Fatalf("exit %d", code)
	}
	tm.assertRestored()
}

// Piped input with no terminal at all (cron, CI, `ssh host cmd | datatui`
// without -t) must fail fast with an error instead of hanging.
func TestPipeWithoutTerminalFails(t *testing.T) {
	t.Parallel()
	cmd := exec.Command(binPath)
	cmd.Dir = t.TempDir()
	cmd.Stdin = strings.NewReader(jsonLines(3, 0))
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	// New session, no controlling terminal: /dev/tty cannot be opened.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatalf("exit 0 without a terminal; stdout=%q stderr=%q", out.String(), errb.String())
		}
		if !strings.Contains(errb.String(), "datatui:") || !strings.Contains(errb.String(), "interactive terminal") {
			t.Errorf("no friendly error message: stderr=%q", errb.String())
		}
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("hung without a terminal; stdout=%q stderr=%q", out.String(), errb.String())
	}
}

// The emulator agrees with our screen reader for a trivial sequence; guards
// against a vt10x upgrade silently breaking every other test.
func TestScreenReaderSanity(t *testing.T) {
	t.Parallel()
	vt := vt10x.New(vt10x.WithSize(10, 2))
	_, _ = vt.Write([]byte("\x1b[2J\x1b[Hhi\x1b[2;3Hyo"))
	if got, want := screenText(vt), "hi\n  yo\n"; got != want {
		t.Fatalf("screenText = %q, want %q", got, want)
	}
}
