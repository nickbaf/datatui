package ui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nickbaf/datatui/internal/parse"
)

// A config file that could not be read at startup must not be overwritten
// (and its other settings lost) when a role is changed in the app.
func TestRolesSaveKeepsCorruptConfig(t *testing.T) {
	h, cfg := rolesHarness(t, sevLines(40))
	os.MkdirAll(filepath.Dir(cfg), 0o755)
	body := "{\"theme\":\"dark\", \"roles\": {\"level\": [\"sev\"]}, oops}\n"
	os.WriteFile(cfg, []byte(body), 0o644)
	h.run(h.m.setRole(parse.RoleLevel, "sev", true))
	h.settle()
	if b, _ := os.ReadFile(cfg); string(b) != body {
		t.Fatalf("corrupt config overwritten:\n%s", b)
	}
	if !h.m.toastErr || !strings.Contains(h.m.toast, "could not save field roles") {
		t.Errorf("toast %q err=%v", h.m.toast, h.m.toastErr)
	}
	if !parse.IsRoleKey(parse.RoleLevel, "sev") {
		t.Error("role not applied")
	}
}

// Saves run as concurrent commands; one that finishes late must not write
// older roles over newer ones.
func TestRolesSavesInOrder(t *testing.T) {
	h, cfg := rolesHarness(t, sevLines(40))
	parse.SetRoleKeys([]string{"sev"}, nil, nil)
	first := h.m.saveRoles()
	parse.SetRoleKeys([]string{"worker"}, nil, nil)
	second := h.m.saveRoles()
	// The newer save happens to finish first.
	second()
	first()
	if r := readConfig(t, cfg); !slices.Equal(r.Level, []string{"worker"}) {
		t.Fatalf("config has stale roles %q, want [worker]", r.Level)
	}
}

// Keys that saving would change (surrounding spaces are trimmed) must not
// be offered: the role would silently never apply.
func TestRoleItemsUntrimmedKey(t *testing.T) {
	h, _ := rolesHarness(t, sevLines(4))
	if items := h.m.roleItems(" sev ", parse.RoleNone); len(items) != 0 {
		t.Fatalf("offered roles for a key with spaces: %d items", len(items))
	}
}
