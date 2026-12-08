package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nickbaf/datatui/internal/config"
	"github.com/nickbaf/datatui/internal/parse"
)

// sevLines is a log whose level is only in "sev", which the built-in
// detection does not know: every 4th line is an error, every 4th+1 a warning.
func sevLines(n int) []string {
	out := make([]string, n)
	for i := range out {
		sev := "I"
		switch i % 4 {
		case 0:
			sev = "E"
		case 1:
			sev = "W"
		}
		out[i] = fmt.Sprintf(`{"ts":"2026-01-02T10:%02d:%02dZ","sev":%q,"msg":"job %d done","worker":"w%d","count":%d}`, i/60%60, i%60, sev, i, i%3, i%4)
	}
	return out
}

// rolesHarness is a harness whose role changes are saved to a temporary
// config file. The global role keys are reset when the test ends.
func rolesHarness(t *testing.T, lines []string) (*harness, string) {
	t.Helper()
	t.Cleanup(func() { parse.SetRoleKeys(nil, nil, nil) })
	h := newDirect(t, 150, 44, 0, "")
	cfg := filepath.Join(t.TempDir(), "datatui", "config.json")
	h.m.opts.ConfigPath = cfg
	h.feedSettle("", lines...)
	h.settle()
	return h, cfg
}

// menuPick runs the open menu item whose label starts with prefix.
func (h *harness) menuPick(t *testing.T, prefix string) {
	t.Helper()
	if h.m.menu == nil {
		t.Fatalf("no menu open (looking for %q)", prefix)
	}
	for i, it := range h.m.menu.items {
		if strings.HasPrefix(it.label, prefix) {
			h.m.menu.sel = i
			h.press("enter")
			h.settle()
			return
		}
	}
	t.Fatalf("menu has no %q: %q", prefix, menuLabels(h.m))
}

func readConfig(t *testing.T, path string) config.Roles {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("config not written: %v", err)
	}
	c, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return c.Roles
}

func TestUseFieldAsLevel(t *testing.T) {
	h, cfg := rolesHarness(t, sevLines(200))
	if strings.Contains(h.screen(), " ERR ") || h.m.storeStats.Levels[parse.LevelError] != 0 {
		t.Fatal("levels detected before the role was set")
	}
	// Right-click the sev field in the sidebar → Use as level.
	h.singleZone(h.mustZone(zSidebarField, "sev"), true)
	h.menuPick(t, "Use as level")
	if l, _, _ := parse.RoleKeys(); len(l) != 1 || l[0] != "sev" {
		t.Fatalf("role keys %q", l)
	}
	if h.m.reparsing {
		t.Fatal("re-parse did not finish")
	}
	if !strings.Contains(h.m.toast, "level now read from sev") || !strings.Contains(h.m.toast, "200 lines updated") {
		t.Errorf("toast %q", h.m.toast)
	}
	s := h.screen()
	for _, want := range []string{"LEVELS", " ERR ", " WRN ", " INF "} {
		if !strings.Contains(s, want) {
			t.Errorf("screen missing %q", want)
		}
	}
	if got := h.m.stats.levels[parse.LevelError]; got != 50 {
		t.Errorf("sidebar errors %d, want 50", got)
	}
	errs := 0
	for _, c := range h.m.stats.hist.err {
		errs += c
	}
	if errs != 50 {
		t.Errorf("histogram errors %d, want 50", errs)
	}
	// sev is no longer a field (it is the level now).
	if _, ok := h.zoneOf(zSidebarField, "sev"); ok {
		t.Error("sev still listed as a field")
	}
	h.run(h.m.setFilterText("level:error"))
	h.settle()
	if len(h.m.matches) != 50 {
		t.Fatalf("level:error matches %d, want 50", len(h.m.matches))
	}
	if r := readConfig(t, cfg); len(r.Level) != 1 || r.Level[0] != "sev" {
		t.Fatalf("config roles %+v", r)
	}

	// The detail pane says where the level came from, and its level row
	// offers to stop using the field.
	h.m.showDetail = true
	h.settle()
	if !strings.Contains(h.screen(), "← sev") {
		t.Errorf("detail pane does not show the level's field:\n%s", h.screen())
	}
	h.singleZone(h.zonesOf(zDetailField)[0], true)
	h.menuPick(t, "Stop using sev as level")
	if l, _, _ := parse.RoleKeys(); len(l) != 0 {
		t.Fatalf("role keys after stop %q", l)
	}
	if r := readConfig(t, cfg); len(r.Level) != 0 {
		t.Fatalf("config roles after stop %+v", r)
	}
	h.run(h.m.setFilterText(""))
	h.settle()
	if h.m.storeStats.Levels[parse.LevelError] != 0 {
		t.Error("levels left after stopping")
	}
}

// Every field menu offers the roles, with the current one marked.
func TestRoleMenusEverywhere(t *testing.T) {
	h, _ := rolesHarness(t, sevLines(60))
	h.m.showDetail = true
	h.m.expanded["worker"] = true
	h.m.columns, h.m.colsTouched = []string{"worker"}, true
	h.settle()
	has := func(where string, want ...string) {
		t.Helper()
		got := strings.Join(menuLabels(h.m), "|")
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("%s menu %q lacks %q", where, got, w)
			}
		}
		h.press("esc")
	}
	roles := []string{"Use as level", "Use as time", "Use as message"}
	// Detail pane field.
	for _, z := range h.zonesOf(zDetailField) {
		if fs := h.m.detailFields(); z.i < len(fs) && fs[z.i].Key == "worker" {
			h.singleZone(z, true)
			has("detail", roles...)
			break
		}
	}
	// Sidebar value.
	h.singleZone(h.zonesOf(zSidebarValue)[0], true)
	has("sidebar value", roles...)
	// Table cell of a field column.
	l := h.m.layout()
	x := -1
	for _, c := range h.m.tableCols(l.tableW) {
		if c.key == "worker" {
			x = l.tableX + 1 + c.x + 1
		}
	}
	h.single(x, h.rowY(t, "job 59 done"), true)
	has("cell", roles...)

	// Mark worker as the message: menus show it as current.
	h.run(h.m.setRole(parse.RoleMsg, "worker", true))
	h.settle()
	if !parse.IsRoleKey(parse.RoleMsg, "worker") {
		t.Fatal("worker not the message")
	}
	if h.m.hasColumn("worker") {
		t.Error("a field used as the message is still a column")
	}
	// Its values are the message now; the message column offers to stop.
	h.single(h.m.layout().tableX+h.m.layout().tableW-4, h.rowY(t, "w2"), true)
	has("message cell", "Stop using worker as message")
	// The keyboard opens the same menus.
	h.m.focus = focusDetail
	h.m.detailSel = 0
	h.press("m")
	if h.m.menu == nil {
		t.Fatal("m did not open the detail menu")
	}
	h.press("esc")
	// Palette: reset.
	h.press("ctrl+p")
	h.typeText("reset field roles")
	h.press("enter")
	h.settle()
	if parse.IsRoleKey(parse.RoleMsg, "worker") {
		t.Error("palette reset did not reset")
	}
}

func TestRoleHintLevel(t *testing.T) {
	h, _ := rolesHarness(t, sevLines(120))
	s := h.screen()
	if !strings.Contains(s, "use sev as the level?") {
		t.Fatalf("no level hint:\n%s", s)
	}
	// count (0..3) reads as syslog levels but is a number: never a hint.
	if strings.Contains(s, "use count as") {
		t.Error("numeric field suggested as a level")
	}
	// A wide sidebar has room for the whole sentence.
	h.m.sidebarW = 50
	if !strings.Contains(h.screen(), "sev looks like a level — use it?") {
		t.Errorf("wide sidebar hint:\n%s", h.screen())
	}
	h.m.sidebarW = 30
	// Dismiss with ×: gone, roles unchanged.
	h.singleZone(h.mustZone(zSidebarHintClose, "sev"), false)
	if strings.Contains(h.screen(), "use sev as the level?") {
		t.Fatal("hint not dismissed")
	}
	if l, _, _ := parse.RoleKeys(); len(l) != 0 {
		t.Fatalf("dismiss set a role: %q", l)
	}
	// Bring it back and click it: the role is applied and the hint is gone.
	h.m.hintOff = nil
	h.settle()
	h.singleZone(h.mustZone(zSidebarHint, "sev"), false)
	h.settle()
	if !parse.IsRoleKey(parse.RoleLevel, "sev") {
		t.Fatal("clicking the hint did not apply the role")
	}
	if strings.Contains(h.screen(), "as the level?") {
		t.Error("hint still shown after applying it")
	}
	if h.m.stats.levels[parse.LevelError] != 30 {
		t.Errorf("errors %d", h.m.stats.levels[parse.LevelError])
	}
}

func TestRoleHintTime(t *testing.T) {
	var lines []string
	for i := 0; i < 80; i++ {
		lines = append(lines, fmt.Sprintf(`{"when":"2024-05-01 10:%02d:00","level":"info","msg":"tick %d","n":%d}`, i%60, i, 1714557600+i))
	}
	h, _ := rolesHarness(t, lines)
	s := h.screen()
	if !strings.Contains(s, "use when as the time?") {
		t.Fatalf("no time hint:\n%s", s)
	}
	if strings.Contains(s, "use n as") {
		t.Error("a number without a time-like name suggested as the time")
	}
	h.m.focus = focusSidebar
	for i, it := range h.m.buildSidebar() {
		if it.kind == zSidebarHint {
			h.m.sideSel = i
		}
	}
	h.press("enter")
	h.settle()
	if !parse.IsRoleKey(parse.RoleTime, "when") {
		t.Fatal("enter on the hint did not apply it")
	}
	e := h.m.st.Snapshot().At(0)
	if !e.HasTime || e.Time.Year() != 2024 {
		t.Fatalf("time not read from when: %v %v", e.Time, e.HasTime)
	}
}

// No hint when lines already have levels, or for keys that are roles.
func TestRoleHintQuiet(t *testing.T) {
	var lines []string
	for i := 0; i < 80; i++ {
		lines = append(lines, fmt.Sprintf(`{"ts":"2026-01-02T10:00:%02dZ","level":"info","sev":"E","msg":"m %d"}`, i%60, i))
	}
	h, _ := rolesHarness(t, lines)
	if strings.Contains(h.screen(), " as the ") {
		t.Fatalf("hint shown although lines have levels:\n%s", h.screen())
	}
}

// Roles from command line flags are not saved.
func TestRolesFromFlagsNotSaved(t *testing.T) {
	h, cfg := rolesHarness(t, sevLines(40))
	h.m.opts.RolesFromFlags = true
	h.run(h.m.setRole(parse.RoleLevel, "sev", true))
	h.settle()
	if _, err := os.Stat(cfg); err == nil {
		t.Fatal("config written although roles came from flags")
	}
	if !strings.Contains(h.m.toast, "not saved") {
		t.Errorf("toast %q", h.m.toast)
	}
}

// A config that cannot be written is reported, not fatal.
func TestRolesSaveError(t *testing.T) {
	h, _ := rolesHarness(t, sevLines(40))
	blocker := filepath.Join(t.TempDir(), "file")
	os.WriteFile(blocker, nil, 0o644)
	h.m.opts.ConfigPath = filepath.Join(blocker, "config.json")
	h.run(h.m.setRole(parse.RoleLevel, "sev", true))
	h.settle()
	if !h.m.toastErr || !strings.Contains(h.m.toast, "could not save field roles") {
		t.Fatalf("toast %q err=%v", h.m.toast, h.m.toastErr)
	}
	if !parse.IsRoleKey(parse.RoleLevel, "sev") || h.m.storeStats.Levels[parse.LevelError] == 0 {
		t.Fatal("role not applied after a save error")
	}
}

func TestStartupWarningToast(t *testing.T) {
	m := New(t.Context(), nil, nil, nil, Options{Warning: "config ignored: bad"})
	if !m.toastErr || m.toast != "config ignored: bad" {
		t.Fatalf("toast %q", m.toast)
	}
}

// A second role change while a re-parse runs supersedes it.
func TestRoleChangeSupersedes(t *testing.T) {
	h, _ := rolesHarness(t, sevLines(300))
	c1 := h.m.setRole(parse.RoleLevel, "sev", true)
	id1 := h.m.reparseID
	c2 := h.m.setRole(parse.RoleMsg, "worker", true)
	if h.m.reparseID == id1 {
		t.Fatal("no new re-parse")
	}
	h.run(c1)
	h.run(c2)
	h.settle()
	if h.m.reparsing {
		t.Fatal("still re-parsing")
	}
	e := h.m.st.Snapshot().At(0)
	if e.Level != parse.LevelError || !strings.HasPrefix(e.Msg, "w") {
		t.Fatalf("entry level %v msg %q", e.Level, e.Msg)
	}
}
