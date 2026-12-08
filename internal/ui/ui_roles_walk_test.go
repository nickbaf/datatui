package ui

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// Random keyboard and mouse sequences around the role menus, hints and
// re-parses must not panic and must keep the view and selection valid.
func TestRoleRandomWalk(t *testing.T) {
	keys := []string{"m", "m", "x", "enter", "enter", "esc", "tab", "down", "up", "right", "left", "space", "d", "end", "home", "c", "ctrl+p", "backspace", "pgdown"}
	for seed := int64(1); seed <= 6; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			lines := sevLines(120)
			for i := range lines {
				if i%7 == 0 {
					lines[i] = fmt.Sprintf(`{"when":"2026-01-02T11:00:%02dZ","lvl2":"WARN","text2":"other %d","log":{"sev":"E"}, " sp ":"1", "":"empty"}`, i%60, i)
				}
			}
			h, _ := rolesHarness(t, lines)
			h.m.showDetail = true
			r := rand.New(rand.NewSource(seed))
			for step := 0; step < 150; step++ {
				switch n := r.Intn(11); {
				case n < 6:
					h.press(keys[r.Intn(len(keys))])
				case n < 8:
					x, y := r.Intn(h.m.w), r.Intn(h.m.h)
					h.send(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
					h.send(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseRight})
				case n < 9 || r.Intn(3) == 0:
					h.send(tea.WindowSizeMsg{Width: 20 + r.Intn(160), Height: 6 + r.Intn(50)})
				default:
					if r.Intn(2) == 0 {
						h.run(h.m.resetRoles())
					} else {
						h.feed("", lines[r.Intn(len(lines))])
					}
				}
				if h.m.menu != nil && r.Intn(2) == 0 {
					var roleItems []int
					for i, it := range h.m.menu.items {
						if strings.Contains(it.label, " as ") {
							roleItems = append(roleItems, i)
						}
					}
					if len(roleItems) > 0 {
						h.m.menu.sel = roleItems[r.Intn(len(roleItems))]
						h.press("enter")
					}
				}
				if h.m.palette != nil && r.Intn(3) == 0 {
					h.press("esc")
				}
				if h.m.quitting {
					t.Fatal("quit")
				}
				if step%10 == 0 {
					h.settle()
				}
				checkView(t, h.m, fmt.Sprintf("seed %d step %d", seed, step))
			}
			t.Logf("re-parses %d", h.m.reparseID)
		})
	}
}
