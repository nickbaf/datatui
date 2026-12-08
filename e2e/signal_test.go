package e2e

import (
	"strings"
	"syscall"
	"testing"
)

// SIGHUP (kill -HUP, tmux kill-pane, ssh drop) and SIGQUIT also quit cleanly
// and restore the terminal instead of taking Go's default action.
func TestSIGHUPAndSIGQUITRestore(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGHUP, syscall.SIGQUIT} {
		t.Run(sig.String(), func(t *testing.T) {
			t.Parallel()
			tm := start(t, startOpts{stdin: strings.NewReader(jsonLines(5, 0)), keepStdinOpen: true})
			waitCounts(tm, uiTimeout, "5", "5")
			_ = tm.cmd.Process.Signal(sig)
			if code := tm.wait(exitTimeout); code != 0 {
				t.Errorf("exit %d", code)
			}
			tm.assertRestored()
		})
	}
}
