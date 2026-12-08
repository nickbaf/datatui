//go:build !windows

package e2e

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/hinshun/vt10x"
)

const (
	termCols = 120
	termRows = 32
)

// binPath is the datatui binary built once for the whole package.
var binPath string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "datatui-e2e-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e: tempdir:", err)
		os.Exit(1)
	}
	binPath = filepath.Join(dir, "datatui")
	// Never read or write the user's real config: every run of the binary
	// inherits this (tests that need their own set it per command).
	if err := os.Setenv("DATATUI_CONFIG", filepath.Join(dir, "config.json")); err != nil {
		fmt.Fprintln(os.Stderr, "e2e: setenv:", err)
		os.Exit(1)
	}
	build := exec.Command("go", "build", "-ldflags", "-X main.version=e2e-test", "-o", binPath, "..")
	build.Stdout, build.Stderr = os.Stdout, os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "e2e: go build failed:", err)
		_ = os.RemoveAll(dir)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// term is a running datatui inside a pseudo-terminal.
type term struct {
	t    *testing.T
	cmd  *exec.Cmd
	ptmx *os.File

	mu  sync.Mutex
	vt  vt10x.Terminal
	raw bytes.Buffer // every byte the program wrote to the tty

	readDone chan struct{}
	waitDone chan struct{}
	waitErr  error
}

type startOpts struct {
	// stdin, when non-nil, is connected to the program's stdin through a pipe
	// (so the program sees a non-TTY stdin and reads keys from /dev/tty).
	// When nil the pty itself is stdin.
	stdin io.Reader
	// keepStdinOpen leaves the stdin pipe open after stdin is drained, so the
	// program never sees EOF until the test ends.
	keepStdinOpen bool
	// dir is the working directory (default: a fresh temp dir).
	dir string
	// splash keeps the startup splash. Off by default (DATATUI_NO_SPLASH=1)
	// so tests see the app at once.
	splash bool
	// env is added to the environment (after the defaults, so it wins).
	env []string
}

// start launches the binary with args inside a fixed-size pty.
func start(t *testing.T, o startOpts, args ...string) *term {
	t.Helper()
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Fatalf("pty.Open: %v", err)
	}
	if err := pty.Setsize(ptmx, &pty.Winsize{Rows: termRows, Cols: termCols}); err != nil {
		t.Fatalf("pty.Setsize: %v", err)
	}

	cmd := exec.Command(binPath, args...)
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor", "NO_COLOR=", "LANG=en_US.UTF-8", "DATATUI_NO_LOGO=1")
	if o.splash {
		cmd.Env = append(cmd.Env, "DATATUI_NO_SPLASH=")
	} else {
		cmd.Env = append(cmd.Env, "DATATUI_NO_SPLASH=1")
	}
	cmd.Env = append(cmd.Env, o.env...)
	cmd.Dir = o.dir
	if cmd.Dir == "" {
		cmd.Dir = t.TempDir()
	}
	cmd.Stdout, cmd.Stderr = tty, tty
	var stdinW io.WriteCloser
	if o.stdin != nil {
		pr, pw, err := os.Pipe()
		if err != nil {
			t.Fatalf("pipe: %v", err)
		}
		cmd.Stdin = pr
		stdinW = pw
		defer pr.Close()
	} else {
		cmd.Stdin = tty
	}
	// New session with the pty as controlling terminal, so /dev/tty works.
	// Ctty is a file descriptor number in the child: stdout (1) is the tty.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 1}

	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", binPath, err)
	}
	_ = tty.Close() // the child holds its own copy

	tm := &term{
		t:        t,
		cmd:      cmd,
		ptmx:     ptmx,
		readDone: make(chan struct{}),
		waitDone: make(chan struct{}),
	}
	// Terminal replies (DA, cursor position…) go back to the program.
	tm.vt = vt10x.New(vt10x.WithSize(termCols, termRows), vt10x.WithWriter(ptmx))

	go func() {
		defer close(tm.readDone)
		buf := make([]byte, 32<<10)
		for {
			n, err := ptmx.Read(buf)
			if n > 0 {
				tm.mu.Lock()
				tm.raw.Write(buf[:n])
				_, _ = tm.vt.Write(buf[:n])
				tm.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		tm.waitErr = cmd.Wait()
		close(tm.waitDone)
	}()
	if stdinW != nil {
		go func() {
			_, _ = io.Copy(stdinW, o.stdin)
			if !o.keepStdinOpen {
				_ = stdinW.Close()
			}
		}()
		if o.keepStdinOpen {
			t.Cleanup(func() { _ = stdinW.Close() })
		}
	}

	t.Cleanup(func() {
		select {
		case <-tm.waitDone:
		default:
			_ = cmd.Process.Kill()
			<-tm.waitDone
		}
		_ = ptmx.Close()
		if t.Failed() {
			t.Logf("final screen:\n%s", tm.screen())
		}
	})
	return tm
}

// screen returns the emulated screen as text, one line per row, trailing
// spaces trimmed.
func (tm *term) screen() string {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return screenText(tm.vt)
}

func screenText(vt vt10x.Terminal) string {
	vt.Lock()
	defer vt.Unlock()
	cols, rows := vt.Size()
	var b strings.Builder
	for y := 0; y < rows; y++ {
		var line strings.Builder
		for x := 0; x < cols; x++ {
			c := vt.Cell(x, y).Char
			if c == 0 {
				c = ' '
			}
			line.WriteRune(c)
		}
		b.WriteString(strings.TrimRight(line.String(), " "))
		b.WriteByte('\n')
	}
	return b.String()
}

// rawOutput returns a copy of everything written to the tty so far.
func (tm *term) rawOutput() []byte {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return bytes.Clone(tm.raw.Bytes())
}

// waitScreen polls until cond(screen) is true or the timeout passes.
func (tm *term) waitScreen(what string, timeout time.Duration, cond func(string) bool) string {
	tm.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		s := tm.screen()
		if cond(s) {
			return s
		}
		select {
		case <-tm.waitDone:
			// Give the reader a moment to flush the final bytes, then check once more.
			time.Sleep(50 * time.Millisecond)
			if s := tm.screen(); cond(s) {
				return s
			}
			tm.t.Fatalf("program exited (%v) while waiting for %s; screen:\n%s", tm.waitErr, what, tm.screen())
		default:
		}
		if time.Now().After(deadline) {
			tm.t.Fatalf("timed out after %v waiting for %s; screen:\n%s", timeout, what, s)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// waitText waits until the screen contains every one of subs.
func (tm *term) waitText(timeout time.Duration, subs ...string) string {
	tm.t.Helper()
	return tm.waitScreen(fmt.Sprintf("%q", subs), timeout, func(s string) bool {
		for _, sub := range subs {
			if !strings.Contains(s, sub) {
				return false
			}
		}
		return true
	})
}

// send writes raw bytes (keys) to the program.
func (tm *term) send(s string) {
	tm.t.Helper()
	if _, err := tm.ptmx.Write([]byte(s)); err != nil {
		tm.t.Fatalf("write to pty: %v", err)
	}
}

// typeSlow types s one key at a time so each rune is its own key event.
func (tm *term) typeSlow(s string) {
	tm.t.Helper()
	for _, r := range s {
		tm.send(string(r))
		time.Sleep(5 * time.Millisecond)
	}
}

// wait waits for the program to exit and returns its exit code.
func (tm *term) wait(timeout time.Duration) int {
	tm.t.Helper()
	select {
	case <-tm.waitDone:
	case <-time.After(timeout):
		tm.t.Fatalf("program did not exit within %v; screen:\n%s", timeout, tm.screen())
	}
	// Drain whatever is left in the pty so rawOutput is complete. The child
	// is gone, so the read ends with EIO (Linux) or keeps returning nothing
	// (macOS); don't block on it forever.
	select {
	case <-tm.readDone:
	case <-time.After(300 * time.Millisecond):
	}
	var ee *exec.ExitError
	switch {
	case tm.waitErr == nil:
		return 0
	case errors.As(tm.waitErr, &ee):
		return ee.ExitCode()
	default:
		tm.t.Fatalf("wait: %v", tm.waitErr)
		return -1
	}
}

// assertRestored checks the program left the terminal usable: alt screen
// exited and cursor shown again, after the last time they were changed.
func (tm *term) assertRestored() {
	tm.t.Helper()
	raw := tm.rawOutput()
	enter := bytes.LastIndex(raw, []byte("\x1b[?1049h"))
	leave := bytes.LastIndex(raw, []byte("\x1b[?1049l"))
	if enter < 0 {
		tm.t.Fatalf("program never entered the alt screen")
	}
	if leave < enter {
		tm.t.Errorf("alt screen not exited (last enter at %d, last leave at %d)", enter, leave)
	}
	hide := bytes.LastIndex(raw, []byte("\x1b[?25l"))
	show := bytes.LastIndex(raw, []byte("\x1b[?25h"))
	if hide >= 0 && show < hide {
		tm.t.Errorf("cursor left hidden (last hide at %d, last show at %d)", hide, show)
	}
	tm.mu.Lock()
	mode := tm.vt.Mode()
	tm.mu.Unlock()
	if mode&vt10x.ModeAltScreen != 0 {
		tm.t.Errorf("emulator still in alt screen after exit")
	}
	// Mouse tracking must be off again or the user's shell gets garbage.
	for _, m := range []string{"1000", "1002", "1003", "1006"} {
		on := bytes.LastIndex(raw, []byte("\x1b[?"+m+"h"))
		off := bytes.LastIndex(raw, []byte("\x1b[?"+m+"l"))
		if on >= 0 && off < on {
			tm.t.Errorf("mouse mode %s left enabled", m)
		}
	}
}

// runPlain runs the binary without a TTY and returns stdout, stderr, exit code.
func runPlain(t *testing.T, stdin io.Reader, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(binPath, args...)
	cmd.Dir = t.TempDir()
	cmd.Stdin = stdin
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	done := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	go func() { done <- cmd.Wait() }()
	var err error
	select {
	case err = <-done:
	case <-time.After(15 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("%v did not exit; stdout=%q stderr=%q", args, out.String(), errb.String())
	}
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("run: %v", err)
	}
	return out.String(), errb.String(), code
}

// jsonLines makes n deterministic JSON log lines; every errEvery-th is an error.
func jsonLines(n, errEvery int) string {
	var b strings.Builder
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for i := 0; i < n; i++ {
		lvl := "info"
		if errEvery > 0 && i%errEvery == 0 {
			lvl = "error"
		}
		fmt.Fprintf(&b, `{"ts":%q,"level":%q,"msg":"request %d handled","service":"api","status":%d}`+"\n",
			base.Add(time.Duration(i)*time.Millisecond).Format(time.RFC3339Nano), lvl, i, 200+i%3)
	}
	return b.String()
}
