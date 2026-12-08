//go:build !windows

package source

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// A command that exits at once but leaves a background child behind (its
// output sent elsewhere, so the pipes close) must not leave that child
// running: it is in the command's process group and would outlive datatui.
func TestCommandExitStopsLeftoverChildren(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	c := &Command{Shell: `sleep 30 >/dev/null 2>&1 & echo $! > ` + pidFile + `; echo started`, grace: 200 * time.Millisecond}
	sink := runCommand(t, c)
	if !sink.hasEvent("command finished") {
		t.Fatalf("events %+v", sink.Events())
	}
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	child, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if child <= 0 {
		t.Fatalf("pid file %q", b)
	}
	defer syscall.Kill(child, syscall.SIGKILL)
	waitFor(t, "leftover child to be gone", func() bool {
		return errors.Is(syscall.Kill(child, 0), syscall.ESRCH)
	})
}

// After a cancel, once the command has ended and Run has returned, no
// signal may be sent to its (by then reaped, reusable) process id.
func TestCommandNoSignalAfterRunReturns(t *testing.T) {
	var mu syncCounter
	orig := signalGroup
	signalGroup = func(pid int, kill bool) {
		mu.add(kill)
		orig(pid, kill)
	}
	defer func() { signalGroup = orig }()
	c := &Command{Shell: `while true; do echo tick; sleep 0.05; done`, grace: 100 * time.Millisecond}
	sink := &recSink{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx, sink); close(done) }()
	waitFor(t, "ticks", func() bool { return len(sink.Lines()) >= 2 })
	cancel()
	<-done
	before := mu.kills()
	time.Sleep(400 * time.Millisecond)
	if after := mu.kills(); after != before {
		t.Fatalf("%d SIGKILL(s) sent to the group after Run returned", after-before)
	}
}

type syncCounter struct {
	mu sync.Mutex
	n  int
}

func (c *syncCounter) add(kill bool) {
	c.mu.Lock()
	if kill {
		c.n++
	}
	c.mu.Unlock()
}

func (c *syncCounter) kills() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}
