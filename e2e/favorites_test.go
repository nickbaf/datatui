//go:build !windows

package e2e

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fav runs `datatui fav args...` with its own config file.
func fav(t *testing.T, cfg string, args ...string) string {
	t.Helper()
	cmd := exec.Command(binPath, append([]string{"fav"}, args...)...)
	cmd.Env = append(os.Environ(), "DATATUI_CONFIG="+cfg)
	cmd.Dir = t.TempDir()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("fav %q: %v\n%s", args, err, out)
	}
	return string(out)
}

// With no arguments and a terminal on stdin, datatui opens the start
// screen; picking a file favorite there shows its lines.
func TestLauncherOpensFileFavorite(t *testing.T) {
	t.Parallel()
	cfg := filepath.Join(t.TempDir(), "config.json")
	p := writeFile(t, "app.log", jsonLines(40, 4))
	fav(t, cfg, "add", "applog", "--", p)
	fav(t, cfg, "add", "other", "--", "docker", "web")

	tm := start(t, startOpts{env: []string{"DATATUI_CONFIG=" + cfg}})
	s := tm.waitText(uiTimeout, "datatui — open logs", "★ applog", "★ other", "Kubernetes…", "Open file…")
	if strings.Contains(s, "USAGE") {
		t.Fatalf("usage shown instead of the launcher:\n%s", s)
	}
	tm.send("\r") // applog is first
	waitCounts(tm, uiTimeout, "40", "40")
	s = tm.screen()
	if !strings.Contains(s, "applog") {
		t.Errorf("title is not the favorite's name:\n%s", s)
	}
	tm.send("q")
	if code := tm.wait(exitTimeout); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	tm.assertRestored()
}

// @name opens a favorite directly, and -q replaces its saved filter.
func TestAtNameOpensFavorite(t *testing.T) {
	t.Parallel()
	cfg := filepath.Join(t.TempDir(), "config.json")
	p := writeFile(t, "app.log", jsonLines(30, 3))
	fav(t, cfg, "add", "app", "--", p, "-q", "level:error")
	if out := fav(t, cfg, "list"); !strings.Contains(out, "@app") || !strings.Contains(out, "filter: level:error") {
		t.Fatalf("list: %s", out)
	}
	tm := start(t, startOpts{env: []string{"DATATUI_CONFIG=" + cfg}}, "@app")
	waitCounts(tm, uiTimeout, "30", "10")
	tm.send("q")
	tm.wait(exitTimeout)

	tm = start(t, startOpts{env: []string{"DATATUI_CONFIG=" + cfg}}, "@app", "-q", "")
	waitCounts(tm, uiTimeout, "30", "30")
	tm.send("q")
	tm.wait(exitTimeout)

	// A favorite whose file is gone opens and reports it, not a crash.
	os.Remove(p)
	tm = start(t, startOpts{env: []string{"DATATUI_CONFIG=" + cfg}}, "@app")
	tm.waitText(uiTimeout, "app.log: open ") // the path is long: the toast may be cut before the reason
	tm.send("q")
	if code := tm.wait(exitTimeout); code != 0 {
		t.Fatalf("exit code %d", code)
	}
}

// A command favorite streams the command's output, and quitting stops the
// command and everything it started.
func TestCommandFavoriteStopsOnQuit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.json")
	pidFile := filepath.Join(dir, "pid")
	script := `echo $$ > ` + pidFile + `; while true; do echo '{"level":"info","msg":"tick from sh"}'; sleep 0.1; done`
	fav(t, cfg, "add", "ticker", "--", "cmd", script)
	tm := start(t, startOpts{env: []string{"DATATUI_CONFIG=" + cfg}})
	tm.waitText(uiTimeout, "★ ticker")
	tm.send("\r")
	tm.waitText(uiTimeout, "tick from sh")
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if pid <= 0 || syscall.Kill(-pid, 0) != nil {
		t.Fatalf("command not running (pid %d)", pid)
	}
	tm.send("q")
	if code := tm.wait(exitTimeout); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !errors.Is(syscall.Kill(-pid, 0), syscall.ESRCH) {
		if time.Now().After(deadline) {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			t.Fatal("the command outlived datatui")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Save as favorite from the palette, then find it on the start screen.
func TestSaveFavoriteFromPalette(t *testing.T) {
	t.Parallel()
	cfg := filepath.Join(t.TempDir(), "config.json")
	p := writeFile(t, "svc.log", jsonLines(20, 5))
	tm := start(t, startOpts{env: []string{"DATATUI_CONFIG=" + cfg}}, p)
	waitCounts(tm, uiTimeout, "20", "20")
	tm.send("\x10") // ctrl+p
	tm.typeSlow("save as fav")
	tm.send("\r")
	tm.waitText(uiTimeout, "Save as favorite", "svc.log")
	tm.send("\x15") // ctrl+u
	tm.typeSlow("svc")
	tm.send("\r")
	tm.waitText(uiTimeout, "saved favorite @svc")
	tm.send("q")
	tm.wait(exitTimeout)
	if out := fav(t, cfg, "list"); !strings.Contains(out, "@svc") || !strings.Contains(out, "files · svc.log") {
		t.Fatalf("list: %s", out)
	}
}
