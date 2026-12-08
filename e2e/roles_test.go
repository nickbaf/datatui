//go:build !windows

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// sevLog is a log whose level is only in "sev" (every 5th line an error),
// which automatic detection does not read.
func sevLog(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		sev := "I"
		if i%5 == 0 {
			sev = "E"
		}
		fmt.Fprintf(&b, `{"ts":"2026-01-02T03:04:%02dZ","sev":%q,"msg":"job %d done"}`+"\n", i%60, sev, i)
	}
	return b.String()
}

// --level-field makes a custom field the level for this run without saving
// it to the config file.
func TestLevelFieldFlag(t *testing.T) {
	t.Parallel()
	cfg := filepath.Join(t.TempDir(), "config.json")
	p := writeFile(t, "app.log", sevLog(100))
	tm := start(t, startOpts{env: []string{"DATATUI_CONFIG=" + cfg}}, p, "--level-field", "sev", "-q", "level:error")
	s := waitCounts(tm, uiTimeout, "100", "20")
	if !strings.Contains(s, " ERR ") || strings.Contains(s, " INF ") {
		t.Errorf("rows do not show the level read from sev:\n%s", s)
	}
	tm.send("q")
	if code := tm.wait(exitTimeout); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	tm.assertRestored()
	if _, err := os.Stat(cfg); err == nil {
		t.Error("--level-field was saved to the config file")
	}
}

// Roles saved in the config file are used at startup.
func TestRolesFromConfig(t *testing.T) {
	t.Parallel()
	cfg := writeFile(t, "config.json", `{"roles":{"level":["sev"],"time":[],"msg":[]}}`)
	p := writeFile(t, "app.log", sevLog(50))
	tm := start(t, startOpts{env: []string{"DATATUI_CONFIG=" + cfg}}, p, "-q", "level:error")
	waitCounts(tm, uiTimeout, "50", "10")
	tm.send("q")
	if code := tm.wait(exitTimeout); code != 0 {
		t.Fatalf("exit code %d", code)
	}
}

// A corrupt config file is reported in the app and otherwise ignored.
func TestCorruptConfigWarns(t *testing.T) {
	t.Parallel()
	cfg := writeFile(t, "config.json", `{"roles": nope`)
	p := writeFile(t, "app.log", sevLog(30))
	tm := start(t, startOpts{env: []string{"DATATUI_CONFIG=" + cfg}}, p)
	tm.waitScreen("config warning", uiTimeout, func(s string) bool {
		return strings.Contains(s, "config ignored") && strings.Contains(s, "job 29 done")
	})
	tm.send("q")
	if code := tm.wait(exitTimeout); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	if b, _ := os.ReadFile(cfg); string(b) != `{"roles": nope` {
		t.Errorf("corrupt config was rewritten: %q", b)
	}
}
