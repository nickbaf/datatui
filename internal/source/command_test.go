//go:build !windows

package source

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func runCommand(t *testing.T, c *Command) *recSink {
	t.Helper()
	sink := &recSink{}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.Run(ctx, sink); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ctx.Err() != nil {
		t.Fatal("command did not finish in time")
	}
	return sink
}

func TestCommandShellLines(t *testing.T) {
	sink := runCommand(t, &Command{Shell: `printf 'one\r\ntwo\n'; echo '{"level":"info","msg":"three"}'; printf 'no newline'`})
	want := []string{"one", "two", `{"level":"info","msg":"three"}`, "no newline"}
	if got := sink.Texts(); !equalStrings(got, want) {
		t.Fatalf("lines %q, want %q", got, want)
	}
	for _, l := range sink.Lines() {
		if l.Source != "printf" || l.At.IsZero() {
			t.Fatalf("line %+v", l)
		}
	}
	if !sink.hasEvent("command finished") {
		t.Errorf("events %+v", sink.Events())
	}
	for _, e := range sink.Events() {
		if e.Err {
			t.Errorf("error event on success: %+v", e)
		}
	}
}

func TestCommandArgv(t *testing.T) {
	sink := runCommand(t, &Command{Label: "echoer", Argv: []string{"/bin/echo", "a b", "c"}})
	if got := sink.Texts(); !equalStrings(got, []string{"a b c"}) {
		t.Fatalf("lines %q", got)
	}
	if l := sink.Lines()[0]; l.Source != "echoer" {
		t.Fatalf("source %q", l.Source)
	}
}

// stderr lines are shown too, and a failing command reports its status and
// its last stderr line as an error event.
func TestCommandStderrAndExitStatus(t *testing.T) {
	sink := runCommand(t, &Command{Shell: `echo out; echo 'error: deployments.apps "api" not found' >&2; exit 3`})
	got := strings.Join(sink.Texts(), "|")
	if !strings.Contains(got, "out") || !strings.Contains(got, `error: deployments.apps "api" not found`) {
		t.Fatalf("lines %q", got)
	}
	var ev *Event
	for _, e := range sink.Events() {
		if e.Err {
			ev = &e
		}
	}
	if ev == nil {
		t.Fatalf("no error event: %+v", sink.Events())
	}
	if !strings.Contains(ev.Text, "exited with status 3") || !strings.Contains(ev.Text, `"api" not found`) || ev.Source != "echo" {
		t.Fatalf("event %+v", ev)
	}
}

// stdout and stderr are split into lines separately: a partial stdout line
// is never glued to a stderr line.
func TestCommandStreamsDoNotMix(t *testing.T) {
	sink := runCommand(t, &Command{Shell: `printf 'part'; sleep 0.05; echo ERR >&2; sleep 0.05; echo ial`})
	got := sink.Texts()
	if !equalStrings(got, []string{"ERR", "partial"}) {
		t.Fatalf("lines %q", got)
	}
}

func TestCommandBadProgram(t *testing.T) {
	sink := runCommand(t, &Command{Argv: []string{filepath.Join(t.TempDir(), "no-such-tool")}})
	if len(sink.Events()) != 1 || !sink.Events()[0].Err || !strings.Contains(sink.Events()[0].Text, "cannot start") {
		t.Fatalf("events %+v", sink.Events())
	}
	sink = runCommand(t, &Command{})
	if len(sink.Events()) != 1 || !sink.Events()[0].Err {
		t.Fatalf("empty command: %+v", sink.Events())
	}
	// A shell command that is not found exits 127 with sh's message.
	sink = runCommand(t, &Command{Shell: "definitely-not-a-command-xyz"})
	if !sink.hasEvent("status 127") {
		t.Fatalf("events %+v", sink.Events())
	}
}

// The command gets no stdin: a program that reads it sees EOF at once
// instead of stealing the terminal.
func TestCommandNoStdin(t *testing.T) {
	sink := runCommand(t, &Command{Shell: `cat; echo done`})
	if got := sink.Texts(); !equalStrings(got, []string{"done"}) {
		t.Fatalf("lines %q", got)
	}
}

// Cancelling stops the whole process group, children included, and Run
// returns promptly without an error event.
func TestCommandCancelKillsGroup(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	// The loop's sleep is a child of the shell; a background child also
	// ignores SIGTERM, so it has to be killed.
	script := `echo $$ > ` + pidFile + `; (trap '' TERM; while true; do sleep 0.05; done) & while true; do echo tick; sleep 0.05; done`
	c := &Command{Shell: script, grace: 200 * time.Millisecond}
	pids := make(chan int, 1)
	c.started = func(pid int) { pids <- pid }
	sink := &recSink{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx, sink) }()
	waitFor(t, "ticks", func() bool { return len(sink.Lines()) >= 3 })
	pid := <-pids
	b, _ := os.ReadFile(pidFile)
	if got, _ := strconv.Atoi(strings.TrimSpace(string(b))); got != pid {
		t.Fatalf("shell pid %d, started hook %d", got, pid)
	}
	if err := syscall.Kill(-pid, 0); err != nil {
		t.Fatalf("process group not running: %v", err)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	waitFor(t, "process group to be gone", func() bool {
		return errors.Is(syscall.Kill(-pid, 0), syscall.ESRCH)
	})
	for _, e := range sink.Events() {
		if e.Err {
			t.Errorf("error event after cancel: %+v", e)
		}
	}
}

func TestCommandName(t *testing.T) {
	for _, c := range []struct {
		cmd  Command
		want string
	}{
		{Command{Shell: "kubectl logs -f deploy/api"}, "kubectl"},
		{Command{Argv: []string{"/usr/local/bin/stern", "api"}}, "stern"},
		{Command{Label: "api", Shell: "x"}, "api"},
		{Command{}, "command"},
		{Command{Shell: "   "}, "command"},
	} {
		if got := c.cmd.Name(); got != c.want {
			t.Errorf("%+v: Name = %q, want %q", c.cmd, got, c.want)
		}
	}
	if s := (&Command{Argv: []string{"a", "b"}}).String(); s != "a b" {
		t.Errorf("String = %q", s)
	}
}

// StopCommands (called on the way out) stops running commands and their
// children even when nobody cancelled their context.
func TestStopCommands(t *testing.T) {
	StopCommands(time.Second) // nothing running: returns at once
	c := &Command{Shell: `trap '' TERM; while true; do echo tick; sleep 0.05; done`}
	pids := make(chan int, 1)
	c.started = func(pid int) { pids <- pid }
	sink := &recSink{}
	done := make(chan struct{})
	go func() { c.Run(context.Background(), sink); close(done) }()
	waitFor(t, "ticks", func() bool { return len(sink.Lines()) >= 2 })
	pid := <-pids
	start := time.Now()
	StopCommands(300 * time.Millisecond) // the shell ignores SIGTERM: killed after the grace
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after StopCommands")
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("StopCommands took %v", took)
	}
	waitFor(t, "process group to be gone", func() bool {
		return errors.Is(syscall.Kill(-pid, 0), syscall.ESRCH)
	})
	running.Lock()
	n := len(running.m)
	running.Unlock()
	if n != 0 {
		t.Errorf("%d commands still tracked", n)
	}
}
