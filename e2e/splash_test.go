//go:build !windows

package e2e

import (
	"strings"
	"testing"
	"time"
)

// splashArt is a piece of assets/brand/splash.txt. The tagline under it is
// picked at random from these on each start (see internal/ui/taglines.go).
const splashArt = "▀██████░"

var splashTaglines = []string{
	"Tail it. Filter it. Fix it.",
	"Grep less. See more.",
	"Your logs, finally readable.",
	"Point, click, find the bug.",
	"Logs at the speed of thought.",
}

// hasTagline reports whether any of the taglines is on screen.
func hasTagline(s string) bool {
	for _, t := range splashTaglines {
		if strings.Contains(s, t) {
			return true
		}
	}
	return false
}

// The splash shows the logo first, then gives way to the app on its own,
// while the data loads underneath.
func TestSplashShowsThenEnds(t *testing.T) {
	t.Parallel()
	p := writeFile(t, "app.log", jsonLines(200, 10))
	began := time.Now()
	tm := start(t, startOpts{splash: true}, p)
	s := tm.waitScreen("the splash", uiTimeout, func(s string) bool { return hasTagline(s) && strings.Contains(s, splashArt) })
	if !strings.Contains(s, "e2e-test") {
		t.Errorf("splash does not show the version:\n%s", s)
	}
	if strings.Contains(s, "request 199 handled") {
		t.Errorf("app visible under the logo while it holds:\n%s", s)
	}
	// Hold 1.5s + dissolve 0.7s; allow a little for slow CI machines.
	tm.waitScreen("the splash to end", 2600*time.Millisecond+time.Second, func(s string) bool {
		return !hasTagline(s) && strings.Contains(s, "request 199 handled")
	})
	if d := time.Since(began); d < 1500*time.Millisecond {
		t.Errorf("splash ended after %v, before its 1.5s hold", d)
	}
	// The tagline is gone before the last cells finish flying; give the
	// dissolve time to end so the next key reaches the app.
	time.Sleep(500 * time.Millisecond)
	if s := tm.screen(); strings.Contains(s, splashArt) || hasTagline(s) {
		t.Errorf("splash still on screen:\n%s", s)
	}
	waitCounts(tm, uiTimeout, "200", "200")
	tm.send("q")
	if code := tm.wait(exitTimeout); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	tm.assertRestored()
}

// A key skips the splash at once and is not also acted on.
func TestSplashKeySkips(t *testing.T) {
	t.Parallel()
	p := writeFile(t, "app.log", jsonLines(50, 10))
	tm := start(t, startOpts{splash: true}, p)
	tm.waitScreen("the splash", uiTimeout, hasTagline)
	skipped := time.Now()
	tm.send("q") // would quit the app
	tm.waitScreen("the app after skipping", time.Second, func(s string) bool {
		return !hasTagline(s) && strings.Contains(s, "request 49 handled")
	})
	if d := time.Since(skipped); d > 900*time.Millisecond {
		t.Errorf("skip took %v", d)
	}
	select {
	case <-tm.waitDone:
		t.Fatal("the key that skipped the splash also quit the app")
	case <-time.After(200 * time.Millisecond):
	}
	tm.send("q")
	if code := tm.wait(exitTimeout); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	tm.assertRestored()
}

// --no-splash goes straight to the app even when the env does not ask.
func TestNoSplashFlag(t *testing.T) {
	t.Parallel()
	p := writeFile(t, "app.log", jsonLines(20, 10))
	tm := start(t, startOpts{splash: true}, p, "--no-splash")
	s := tm.waitText(uiTimeout, "request 19 handled")
	if hasTagline(s) {
		t.Errorf("splash shown with --no-splash:\n%s", s)
	}
	tm.send("q")
	if code := tm.wait(exitTimeout); code != 0 {
		t.Fatalf("exit code %d", code)
	}
}
