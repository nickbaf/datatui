package ui

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/nickbaf/datatui/internal/config"
)

// Every clickable launcher row is drawn where it can be clicked: a row cut
// off a short launcher box must not leave a click target on the border or
// on the blank lines below it.
func TestLauncherZonesOnlyOnDrawnRows(t *testing.T) {
	fh := newFavHarness(t, writeConfig(t, threeFavorites(t.TempDir()), ""), Options{Launcher: true}, true)
	for _, sz := range [][2]int{{30, 8}, {40, 9}, {60, 10}, {80, 12}, {80, 14}, {120, 34}} {
		fh.send(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		lines := strings.Split(fh.screen(), "\n")
		its := fh.m.launcher.items(fh.m)
		for _, z := range fh.zonesOf(zLaunchItem) {
			if z.y < 0 || z.y >= len(lines) {
				t.Fatalf("%v: zone for %q at row %d is off screen", sz, its[z.i].label, z.y)
			}
			want := its[z.i].label
			if r := []rune(want); len(r) > 6 {
				want = string(r[:6])
			}
			if !strings.Contains(lines[z.y], want) {
				t.Fatalf("%v: zone for %q at row %d, but that row reads %q\n%s", sz, its[z.i].label, z.y, lines[z.y], fh.screen())
			}
		}
	}
}

// A random walk over the launcher and its dialogs (keys, clicks anywhere,
// right-clicks, wheel, resizes down to 1x1, pastes) never panics and always
// draws within the terminal. Sources are recorded, not run; when one is
// opened the walk starts over on a fresh launcher.
func TestLauncherRandomWalk(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "app.log"), []byte(`{"level":"info","msg":"x"}`+"\n"), 0o644)
	for i := 0; i < 300; i++ {
		os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%03d.log", i)), nil, 0o644)
	}
	os.Mkdir(filepath.Join(dir, "sub"), 0o755)
	os.Mkdir(filepath.Join(dir, "locked"), 0o000)
	t.Cleanup(func() { os.Chmod(filepath.Join(dir, "locked"), 0o755) })
	t.Chdir(dir)
	favs := append(threeFavorites(dir),
		config.Favorite{Name: "ünï \"q\" 'x' $(rm -rf /)", Kind: config.KindCommand, Command: "true"},
		config.Favorite{Name: strings.Repeat("長", 64), Kind: config.KindDocker})
	keys := []string{"up", "down", "j", "k", "g", "G", "pgup", "pgdown", "enter", "esc", "/", "a", "p", "x", "backspace",
		"d", "r", "m", "y", "n", "tab", "ctrl+t", "q", "1", "2", "home", "end", "delete", "left", "right"}
	sizes := [][2]int{{1, 1}, {2, 3}, {30, 8}, {31, 9}, {40, 12}, {80, 24}, {120, 34}, {300, 100}}
	rng := rand.New(rand.NewPCG(1, 2))
	cfg := writeConfig(t, favs, "")
	fh := newFavHarness(t, cfg, Options{Launcher: true}, true)
	for step := 0; step < 4000; step++ {
		if fh.m.launcher == nil || fh.m.quitting || fh.m.mode == modeLogs {
			fh = newFavHarness(t, cfg, Options{Launcher: true}, true)
		}
		switch r := rng.IntN(20); {
		case r < 12:
			k := keys[rng.IntN(len(keys))]
			if k == "q" && rng.IntN(4) != 0 {
				k = "s"
			}
			fh.key(k)
		case r < 16:
			fh.click(rng.IntN(fh.m.w+4)-2, rng.IntN(fh.m.h+4)-2, rng.IntN(2) == 0)
		case r < 17:
			fh.wheel(rng.IntN(fh.m.w+1), rng.IntN(fh.m.h+1), rng.IntN(2) == 0)
		case r < 18:
			sz := sizes[rng.IntN(len(sizes))]
			fh.send(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		case r < 19:
			fh.send(tea.PasteMsg{Content: []string{"locked/", "sub/", "f1", "../", "\x1b[31m\n\t", "/nonexistent/x"}[rng.IntN(6)]})
		default:
			if fh.m.prompt != nil && fh.m.prompt.input {
				fh.send(tea.PasteMsg{Content: strings.Repeat("@", rng.IntN(3)) + "API"})
			}
		}
		checkView(t, fh.m, fmt.Sprintf("step %d", step))
	}
}

// Names that share only the first byte of a character ("é" and "è" both
// start with 0xC3) complete to the common prefix of whole characters: a cut
// character would turn into U+FFFD in the input and match nothing after.
func TestCompletePathMultibytePrefix(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"café-é.log", "café-è.log"} {
		os.WriteFile(filepath.Join(dir, n), nil, 0o644)
	}
	sep := string(filepath.Separator)
	got, cands := completePath(dir + sep + "caf")
	if got != dir+sep+"café-" || len(cands) != 2 {
		t.Fatalf("completePath = %q, %q", got, cands)
	}
	fh := newFavHarness(t, writeConfig(t, nil, ""), Options{Launcher: true}, true)
	fh.key("G")
	fh.key("enter") // Open file…
	fh.send(tea.PasteMsg{Content: dir + sep + "café-"})
	fh.key("tab")
	if in := fh.m.launcher.open.in.String(); in != dir+sep+"café-" || fh.m.launcher.open.err != "" || len(fh.m.launcher.open.cands) != 2 {
		t.Fatalf("input %q err %q cands %q", in, fh.m.launcher.open.err, fh.m.launcher.open.cands)
	}
}
