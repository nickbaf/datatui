//go:build !windows

package e2e

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
)

// kittyAPC matches one complete kitty graphics command.
var kittyAPC = regexp.MustCompile(`\x1b_G[a-zA-Z0-9=,]*(?:;[A-Za-z0-9+/=]*)?\x1b\\`)

// In a terminal that says it is Ghostty, the corner logo is sent as
// well-formed kitty graphics commands, drawn with placeholder cells, deleted
// before the alternate screen is left, and the app works as usual.
func TestCornerLogoGhostty(t *testing.T) {
	t.Parallel()
	p := writeFile(t, "app.log", jsonLines(200, 10))
	tm := start(t, startOpts{env: []string{"TERM_PROGRAM=ghostty", "DATATUI_NO_LOGO=", "TMUX=", "STY="}}, p)
	tm.waitText(uiTimeout, "request 199 handled")
	tm.waitScreen("logo placeholders", uiTimeout, func(string) bool {
		return bytes.Contains(tm.rawOutput(), []byte("\U0010EEEE"))
	})
	tm.send("q")
	if code := tm.wait(exitTimeout); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	tm.assertRestored()

	raw := tm.rawOutput()
	// Every graphics command is complete (no torn or nested sequences).
	if n, m := bytes.Count(raw, []byte("\x1b_G")), len(kittyAPC.FindAll(raw, -1)); n != m || n < 3 {
		t.Fatalf("%d graphics commands started, %d well-formed", n, m)
	}
	cmds := kittyAPC.FindAll(raw, -1)
	if !bytes.HasPrefix(cmds[0], []byte("\x1b_Ga=t,f=100,t=d,i=218,q=2,m=1;")) {
		t.Errorf("first command is not the image upload: %.60q", cmds[0])
	}
	// Terminals keep images per screen: the upload must come after the
	// switch to the alternate screen, or the image never shows.
	if up, alt := bytes.Index(raw, cmds[0]), bytes.Index(raw, []byte("\x1b[?1049h")); alt < 0 || up < alt {
		t.Errorf("image sent before entering the alt screen (upload at %d, alt screen at %d)", up, alt)
	}
	var place, del int
	for _, c := range cmds {
		s := string(c)
		switch {
		case strings.HasPrefix(s, "\x1b_Ga=p,U=1,i=218,p=1,"):
			place++
		case s == "\x1b_Ga=d,d=I,i=218,q=2\x1b\\":
			del = bytes.Index(raw, c)
		}
	}
	if place == 0 {
		t.Errorf("no virtual placement created")
	}
	leave := bytes.LastIndex(raw, []byte("\x1b[?1049l"))
	if del <= 0 || del > leave {
		t.Errorf("image not deleted before leaving the alt screen (delete at %d, leave at %d)", del, leave)
	}
	// Placeholder cells are drawn in the image id colour.
	if !bytes.Contains(raw, []byte("38;5;218m\U0010EEEE")) {
		t.Errorf("placeholders not drawn in the image id colour")
	}
}

// DATATUI_NO_LOGO=1 (set for every other e2e test) sends nothing.
func TestCornerLogoOptOut(t *testing.T) {
	t.Parallel()
	p := writeFile(t, "app.log", jsonLines(50, 10))
	tm := start(t, startOpts{env: []string{"TERM_PROGRAM=ghostty", "DATATUI_NO_LOGO=1"}}, p)
	tm.waitText(uiTimeout, "request 49 handled")
	tm.send("q")
	if code := tm.wait(exitTimeout); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	if raw := tm.rawOutput(); bytes.Contains(raw, []byte("\x1b_G")) || bytes.Contains(raw, []byte("\U0010EEEE")) {
		t.Fatalf("logo sent despite DATATUI_NO_LOGO=1")
	}
}
