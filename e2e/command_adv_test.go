//go:build !windows

package e2e

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A hostile command: it ignores SIGTERM, starts grandchildren (one of
// them also deaf to SIGTERM), floods huge lines and binary bytes. Quitting
// datatui still returns promptly, restores the terminal and leaves none of
// its processes running.
func TestHostileCommandStopsOnQuit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	script := `echo $$ > ` + pidFile + `; trap '' TERM; ` +
		`(trap '' TERM; while true; do sleep 0.05; done) & ` +
		`(while true; do head -c 300000 /dev/zero | tr '\0' x; echo; sleep 0.05; done) & ` +
		`while true; do printf '\000\001\377\033[2J binary\n'; echo '{"level":"info","msg":"hostile tick"}'; sleep 0.05; done`
	tm := start(t, startOpts{}, "cmd", script)
	tm.waitText(uiTimeout, "hostile tick")
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if pid <= 0 || syscall.Kill(-pid, 0) != nil {
		t.Fatalf("command not running (pid %d)", pid)
	}
	t.Cleanup(func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
	start := time.Now()
	tm.send("q")
	if code := tm.wait(exitTimeout); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	if took := time.Since(start); took > 6*time.Second {
		t.Errorf("quitting took %v", took)
	}
	tm.assertRestored()
	deadline := time.Now().Add(5 * time.Second)
	for !errors.Is(syscall.Kill(-pid, 0), syscall.ESRCH) {
		if time.Now().After(deadline) {
			t.Fatal("the command's processes outlived datatui")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A command that exits at once but leaves a background child with its
// output sent elsewhere: the child must not keep running after the command
// is reported finished (and so after datatui quits).
func TestCommandLeftoverChildStopped(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	tm := start(t, startOpts{}, "cmd", `sleep 60 >/dev/null 2>&1 & echo $! > `+pidFile+`; echo '{"level":"info","msg":"launched"}'`)
	tm.waitText(uiTimeout, "launched")
	var child int
	for deadline := time.Now().Add(5 * time.Second); child == 0 && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		b, _ := os.ReadFile(pidFile)
		child, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	if child <= 0 {
		t.Fatal("no child pid")
	}
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
	tm.send("q")
	if code := tm.wait(exitTimeout); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !errors.Is(syscall.Kill(child, 0), syscall.ESRCH) {
		if time.Now().After(deadline) {
			t.Fatal("the background child outlived datatui")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
