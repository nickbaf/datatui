//go:build windows

package source

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

func shellCommand(line string) *exec.Cmd {
	cmd := exec.Command("cmd")
	// cmd.exe parses its own command line; pass the line through untouched.
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: "/c " + line}
	return cmd
}

// ownGroup starts the command in a new process group.
func ownGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= syscall.CREATE_NEW_PROCESS_GROUP
}

// stopGroup ends the command and every process it started (taskkill /T).
func stopGroup(p *os.Process, kill bool) {
	if err := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(p.Pid)).Run(); err != nil {
		_ = p.Kill()
	}
}

// stopLeftovers does nothing on Windows: once the program has ended its
// pid may be reused, so taskkill /T cannot safely find what it left behind.
func stopLeftovers(*os.Process, time.Duration) {}
