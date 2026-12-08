package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Command runs a program and reads its output as logs: a "log sink" such as
// `kubectl logs -f deploy/api`, `stern api` or any shell pipeline.
//
// Lines from both stdout and stderr become rows (tools often log to stderr),
// each stream split into lines on its own so the two never mix within a line.
// When the program fails, its exit status and last stderr line are reported
// as an error event. The program runs in its own process group (its own
// session on Unix, so it cannot read from or write to the terminal), with no
// stdin; when ctx ends the whole group is stopped, children included.
type Command struct {
	Label string   // source name shown in the app ("" = the program's name)
	Shell string   // command line run with `sh -c` (`cmd /c` on Windows)
	Argv  []string // program and arguments, run directly when Shell is ""

	grace   time.Duration // time between the polite stop and the kill (0 = 1s)
	started func(pid int) // test hook: called with the pid once running
}

// Name is the source name: Label, or the first word of the command.
func (c *Command) Name() string {
	if c.Label != "" {
		return c.Label
	}
	words := c.Argv
	if c.Shell != "" {
		words = strings.Fields(c.Shell)
	}
	if len(words) == 0 {
		return "command"
	}
	w := words[0]
	if i := strings.LastIndexAny(w, `/\`); i >= 0 && i < len(w)-1 {
		w = w[i+1:]
	}
	return w
}

// String is the command as it would be typed.
func (c *Command) String() string {
	if c.Shell != "" {
		return c.Shell
	}
	return strings.Join(c.Argv, " ")
}

func (c *Command) build() (*exec.Cmd, error) {
	if strings.TrimSpace(c.Shell) != "" {
		return shellCommand(c.Shell), nil
	}
	if len(c.Argv) == 0 || c.Argv[0] == "" {
		return nil, errors.New("no command to run")
	}
	return exec.Command(c.Argv[0], c.Argv[1:]...), nil
}

func (c *Command) Run(ctx context.Context, sink Sink) error {
	name := c.Name()
	cmd, err := c.build()
	if err != nil {
		sink.Event(Event{Source: name, Text: err.Error(), Err: true})
		return nil
	}
	cmd.Stdin = nil // /dev/null: the terminal belongs to the app
	ownGroup(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		sink.Event(Event{Source: name, Text: err.Error(), Err: true})
		return nil
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		sink.Event(Event{Source: name, Text: err.Error(), Err: true})
		return nil
	}
	if err := cmd.Start(); err != nil {
		sink.Event(Event{Source: name, Text: "cannot start: " + err.Error(), Err: true})
		return nil
	}
	done := track(cmd.Process)
	defer func() {
		untrack(cmd.Process)
		close(done)
	}()
	if c.started != nil {
		c.started(cmd.Process.Pid)
	}
	grace := c.grace
	if grace <= 0 {
		grace = time.Second
	}
	// On cancel: ask the whole group to stop, kill it after the grace
	// period, and finally stop reading even if something that escaped the
	// group still holds the pipes open.
	var closeOnce sync.Once
	closePipes := func() {
		closeOnce.Do(func() {
			stdout.Close()
			stderr.Close()
		})
	}
	// Once the program has been waited for, its pid may be reused by an
	// unrelated process, so nothing is signalled after exited is closed.
	exited := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		stopGroup(cmd.Process, false)
		select {
		case <-exited:
			return
		case <-time.After(grace):
		}
		stopGroup(cmd.Process, true)
		select {
		case <-exited:
		case <-time.After(grace):
			closePipes()
		}
	})
	defer stop()

	errTail := &tailBuf{max: 2048}
	var wg sync.WaitGroup
	read := func(r io.Reader, tail *tailBuf) {
		defer wg.Done()
		_ = readLines(ctx, r, func(text string) {
			if tail != nil {
				_, _ = tail.Write([]byte(text + "\n")) // tailBuf never fails
			}
			sink.Line(Line{Text: text, Source: name, At: time.Now()})
		})
	}
	wg.Add(2)
	go read(stdout, nil)
	go read(stderr, errTail)
	wg.Wait()
	closePipes()
	werr := cmd.Wait()
	// The program has ended, but something it started in the background
	// (with its output sent elsewhere, so the pipes closed) may still be
	// running in its group. Stop that too: it must not outlive datatui.
	stopLeftovers(cmd.Process, grace)
	close(exited)
	if ctx.Err() != nil {
		return nil // stopped by us: nothing to report
	}
	var ee *exec.ExitError
	switch {
	case werr == nil:
		sink.Event(Event{Source: name, Text: "command finished"})
	case errors.As(werr, &ee):
		msg := "command " + exitText(ee)
		if last := errTail.lastLine(); last != "" {
			msg += ": " + last
		}
		sink.Event(Event{Source: name, Text: msg, Err: true})
	default:
		sink.Event(Event{Source: name, Text: "command failed: " + werr.Error(), Err: true})
	}
	return nil
}

// exitText describes how a process ended: "exited with status 2", or
// "killed by signal: terminated".
func exitText(ee *exec.ExitError) string {
	if code := ee.ExitCode(); code >= 0 {
		return fmt.Sprintf("exited with status %d", code)
	}
	return "ended: " + ee.Error()
}

// running holds the commands still running, so StopCommands can stop them
// before the program exits (cancelling a context alone does not wait).
var running = struct {
	sync.Mutex
	m map[*os.Process]chan struct{}
}{m: map[*os.Process]chan struct{}{}}

// track registers a started process; the returned channel is closed when
// its Run returns.
func track(p *os.Process) chan struct{} {
	ch := make(chan struct{})
	running.Lock()
	running.m[p] = ch
	running.Unlock()
	return ch
}

func untrack(p *os.Process) {
	running.Lock()
	delete(running.m, p)
	running.Unlock()
}

// StopCommands stops every running Command and its children: politely
// first, then, for those still running after grace, by force. Call it on
// the way out after cancelling the sources' context, so no process is left
// behind when the program exits.
func StopCommands(grace time.Duration) {
	running.Lock()
	procs := make(map[*os.Process]chan struct{}, len(running.m))
	for p, ch := range running.m {
		procs[p] = ch
	}
	running.Unlock()
	if len(procs) == 0 {
		return
	}
	for p := range procs {
		stopGroup(p, false)
	}
	deadline := time.After(grace)
	for p, ch := range procs {
		select {
		case <-ch:
			delete(procs, p)
		case <-deadline:
		}
	}
	for p := range procs {
		stopGroup(p, true)
	}
}
