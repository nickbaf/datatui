//go:build !windows

package source

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

func shellCommand(line string) *exec.Cmd { return exec.Command("/bin/sh", "-c", line) }

// ownGroup starts the command in a new session: its own process group, with
// no controlling terminal, so it can neither read keys meant for the app nor
// be stopped for touching the terminal.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// stopGroup signals the command's whole process group: SIGTERM, or SIGKILL
// when kill is set.
func stopGroup(p *os.Process, kill bool) { signalGroup(p.Pid, kill) }

// signalGroup is stopGroup's system call (a variable so tests can watch it).
var signalGroup = func(pid int, kill bool) {
	sig := syscall.SIGTERM
	if kill {
		sig = syscall.SIGKILL
	}
	// The group id is the leader's pid (Setsid). A group with no members
	// left gives ESRCH, which is fine.
	_ = syscall.Kill(-pid, sig)
}

// stopLeftovers stops what is left of the group of a program that has
// ended and been waited for: SIGTERM, then SIGKILL for whatever is still
// there after grace. The group id stays reserved while the group has
// members, so this never reaches another program; an empty group gives
// ESRCH and nothing is sent.
func stopLeftovers(p *os.Process, grace time.Duration) {
	alive := func() bool { return !errors.Is(syscall.Kill(-p.Pid, 0), syscall.ESRCH) }
	if !alive() {
		return
	}
	signalGroup(p.Pid, false)
	for deadline := time.Now().Add(grace); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if !alive() {
			return
		}
	}
	signalGroup(p.Pid, true)
}
