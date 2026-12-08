//go:build !windows

package source

import (
	"os"
	"os/exec"
	"syscall"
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
func stopGroup(p *os.Process, kill bool) {
	sig := syscall.SIGTERM
	if kill {
		sig = syscall.SIGKILL
	}
	// The group id is the leader's pid (Setsid). A group with no members
	// left gives ESRCH, which is fine.
	_ = syscall.Kill(-p.Pid, sig)
}
