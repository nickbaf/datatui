package ui

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/nickbaf/datatui/internal/config"
	"github.com/nickbaf/datatui/internal/ingest"
	"github.com/nickbaf/datatui/internal/parse"
	"github.com/nickbaf/datatui/internal/patterns"
	"github.com/nickbaf/datatui/internal/source"
	"github.com/nickbaf/datatui/internal/store"
)

// favHarness is a model started on the launcher (or with sources), with a
// temporary config file and the sources it starts recorded.
type favHarness struct {
	*harness
	cfg     string
	started []source.Source
}

func writeConfig(t *testing.T, favs []config.Favorite, extra string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.json")
	if extra != "" {
		if err := os.WriteFile(p, []byte(extra), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if favs != nil {
		_, err := config.Update(p, func(c *config.Config) error {
			for _, f := range favs {
				if _, err := c.PutFavorite(f); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return p
}

// newFavHarness builds a model like main does: favorites loaded from cfg.
// With hook set, started sources are recorded instead of run.
func newFavHarness(t *testing.T, cfg string, opts Options, hook bool) *favHarness {
	t.Helper()
	c, err := config.Load(cfg)
	if err != nil {
		opts.Warning = "config ignored: " + err.Error()
	}
	opts.ConfigPath = cfg
	opts.Favorites = c.Favorites
	if len(c.Warnings) > 0 {
		opts.Warning = strings.Join(c.Warnings, "; ")
	}
	st := store.New(0)
	miner := patterns.NewMiner(0.5)
	pipe := ingest.New(st, miner)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	m := New(ctx, st, miner, pipe, opts)
	fh := &favHarness{harness: &harness{t: t, m: m}, cfg: cfg}
	if hook {
		m.startHook = func(srcs ...source.Source) { fh.started = append(fh.started, srcs...) }
	}
	fh.send(tea.WindowSizeMsg{Width: 120, Height: 34})
	fh.run(m.Init())
	checkView(t, m, "init")
	return fh
}

func (fh *favHarness) saved() config.Config {
	fh.t.Helper()
	c, err := config.Load(fh.cfg)
	if err != nil {
		fh.t.Fatal(err)
	}
	return c
}

func (fh *favHarness) savedNames() []string {
	var out []string
	for _, f := range fh.saved().Favorites {
		out = append(out, f.Name)
	}
	return out
}

func (fh *favHarness) launcherLabels() []string {
	var out []string
	for _, it := range fh.m.launcher.items(fh.m) {
		out = append(out, it.label)
	}
	return out
}

func threeFavorites(dir string) []config.Favorite {
	return []config.Favorite{
		{Name: "app", Kind: config.KindFiles, Paths: []string{filepath.Join(dir, "app.log")}, Filter: "level:error"},
		{Name: "tail-api", Kind: config.KindCommand, Command: "kubectl logs -f deploy/api"},
		{Name: "web", Kind: config.KindDocker, Containers: []string{"web"}},
	}
}

func TestLauncherEmptyState(t *testing.T) {
	fh := newFavHarness(t, filepath.Join(t.TempDir(), "config.json"), Options{Launcher: true}, true)
	s := fh.screen()
	for _, w := range []string{"datatui — open logs", "FAVORITES", "No favorites yet", "Save as favorite", "datatui fav add", "Kubernetes…", "Docker…", "Open file…"} {
		if !strings.Contains(s, w) {
			t.Errorf("empty launcher lacks %q:\n%s", w, s)
		}
	}
	if fh.m.mode != modeLauncher {
		t.Fatal("not on the launcher")
	}
	// d on an action does nothing.
	fh.key("d")
	if fh.m.prompt != nil {
		t.Fatal("delete prompt for an action")
	}
	fh.key("q")
	if !fh.m.quitting {
		t.Fatal("q did not quit")
	}
}

func TestLauncherKeysOpenFavorite(t *testing.T) {
	dir := t.TempDir()
	cfg := writeConfig(t, threeFavorites(dir), "")
	fh := newFavHarness(t, cfg, Options{Launcher: true}, true)
	s := fh.screen()
	for _, w := range []string{"FAVORITES (3)", "★ app", "files · app.log · filter: level:error", "cmd · kubectl logs -f deploy/api", "docker · web"} {
		if !strings.Contains(s, w) {
			t.Errorf("launcher lacks %q:\n%s", w, s)
		}
	}
	if got := fh.launcherLabels(); !slices.Equal(got, []string{"app", "tail-api", "web", "Kubernetes…", "Docker…", "Open file…"}) {
		t.Fatalf("items %q", got)
	}
	fh.key("j")
	fh.key("down")
	fh.key("k")
	if fh.m.launcher.cursor != 1 {
		t.Fatalf("cursor %d", fh.m.launcher.cursor)
	}
	fh.key("up")
	fh.key("up") // stays at the top
	if fh.m.launcher.cursor != 0 {
		t.Fatalf("cursor %d", fh.m.launcher.cursor)
	}
	fh.key("G")
	if fh.m.launcher.cursor != 5 {
		t.Fatalf("G: cursor %d", fh.m.launcher.cursor)
	}
	fh.key("g")
	fh.key("enter")
	checkView(t, fh.m, "opened")
	if fh.m.mode != modeLogs || fh.m.launcher != nil || fh.m.title != "app" || fh.m.favName != "app" {
		t.Fatalf("mode %v title %q", fh.m.mode, fh.m.title)
	}
	want := []source.Source{source.File{Path: filepath.Join(dir, "app.log")}}
	if !reflect.DeepEqual(fh.started, want) {
		t.Fatalf("started %#v", fh.started)
	}
	if fh.m.filter.String() != "level:error" {
		t.Fatalf("filter %q", fh.m.filter.String())
	}
}

// -q given on the command line wins over the favorite's filter.
func TestLauncherFlagFilterWins(t *testing.T) {
	cfg := writeConfig(t, threeFavorites(t.TempDir()), "")
	fh := newFavHarness(t, cfg, Options{Launcher: true, Filter: "timeout"}, true)
	fh.key("enter")
	if fh.m.filter.String() != "timeout" {
		t.Fatalf("filter %q", fh.m.filter.String())
	}
}

func TestLauncherTypeToFilter(t *testing.T) {
	cfg := writeConfig(t, threeFavorites(t.TempDir()), "")
	fh := newFavHarness(t, cfg, Options{Launcher: true}, true)
	fh.key("/")
	fh.typeText("we") // "w" and "e" are not commands while searching
	if got := fh.launcherLabels(); !slices.Equal(got, []string{"web", "Kubernetes…", "Docker…", "Open file…"}) {
		t.Fatalf("filtered %q", got)
	}
	if !strings.Contains(fh.screen(), "⌕ we") {
		t.Errorf("search text not shown:\n%s", fh.screen())
	}
	// Matching the description too.
	fh.key("esc")
	if fh.m.launcher.filter.String() != "" || fh.m.launcher.filtering {
		t.Fatal("esc did not clear the search")
	}
	fh.key("/")
	fh.typeText("kubectl")
	if got := fh.launcherLabels(); got[0] != "tail-api" || len(got) != 4 {
		t.Fatalf("by description %q", got)
	}
	fh.typeText("zzz")
	if !strings.Contains(fh.screen(), "no favorite matches") {
		t.Errorf("no-match hint missing:\n%s", fh.screen())
	}
	for range "kubectlzzz" {
		fh.key("backspace")
	}
	fh.key("backspace") // on an empty search: stop searching
	if fh.m.launcher.filtering {
		t.Fatal("still searching")
	}
	fh.key("/")
	fh.typeText("web")
	fh.key("enter")
	if len(fh.started) != 1 {
		t.Fatalf("started %v", fh.started)
	}
	if d, ok := fh.started[0].(*source.Docker); !ok || !slices.Equal(d.Containers, []string{"web"}) {
		t.Fatalf("started %#v", fh.started[0])
	}
}

func TestLauncherEscQuits(t *testing.T) {
	fh := newFavHarness(t, writeConfig(t, threeFavorites(t.TempDir()), ""), Options{Launcher: true}, true)
	fh.key("esc")
	if !fh.m.quitting {
		t.Fatal("esc did not quit")
	}
}

func TestLauncherDeleteWithConfirm(t *testing.T) {
	cfg := writeConfig(t, threeFavorites(t.TempDir()), `{"roles":{"level":["sev"],"time":[],"msg":[]},"theme":"dark"}`)
	fh := newFavHarness(t, cfg, Options{Launcher: true}, true)
	fh.key("j") // tail-api
	fh.key("d")
	if fh.m.prompt == nil || !strings.Contains(fh.screen(), "Delete favorite?") || !strings.Contains(fh.screen(), "@tail-api") {
		t.Fatalf("no confirm:\n%s", fh.screen())
	}
	checkView(t, fh.m, "confirm")
	fh.key("n")
	if fh.m.prompt != nil || len(fh.savedNames()) != 3 {
		t.Fatalf("n: prompt %v names %q", fh.m.prompt, fh.savedNames())
	}
	fh.key("delete")
	fh.key("esc")
	if len(fh.savedNames()) != 3 || fh.m.quitting {
		t.Fatalf("esc: names %q quitting %v", fh.savedNames(), fh.m.quitting)
	}
	fh.key("d")
	fh.key("y")
	if got := fh.savedNames(); !slices.Equal(got, []string{"app", "web"}) {
		t.Fatalf("after delete %q", got)
	}
	if got := fh.launcherLabels(); !slices.Equal(got[:2], []string{"app", "web"}) {
		t.Fatalf("launcher %q", got)
	}
	if !strings.Contains(fh.m.toast, "deleted favorite @tail-api") {
		t.Errorf("toast %q", fh.m.toast)
	}
	c := fh.saved()
	if !slices.Equal(c.Roles.Level, []string{"sev"}) {
		t.Errorf("roles lost: %+v", c.Roles)
	}
	if b, _ := os.ReadFile(cfg); !strings.Contains(string(b), "theme") {
		t.Error("unknown key lost")
	}
	// Enter confirms too.
	fh.key("d")
	fh.key("enter")
	if len(fh.savedNames()) != 1 {
		t.Fatalf("enter: %q", fh.savedNames())
	}
}

func TestLauncherMouse(t *testing.T) {
	cfg := writeConfig(t, threeFavorites(t.TempDir()), "")
	fh := newFavHarness(t, cfg, Options{Launcher: true}, true)
	// Wheel moves the selection.
	fh.send(tea.MouseWheelMsg{X: 60, Y: 10, Button: tea.MouseWheelDown})
	if fh.m.launcher.cursor != 3 {
		t.Fatalf("wheel: cursor %d", fh.m.launcher.cursor)
	}
	fh.send(tea.MouseWheelMsg{X: 60, Y: 10, Button: tea.MouseWheelUp})
	if fh.m.launcher.cursor != 0 {
		t.Fatalf("wheel up: cursor %d", fh.m.launcher.cursor)
	}
	// Right-click a favorite: Open, Rename…, Delete….
	x, y, ok := fh.find("★ tail-api")
	if !ok {
		t.Fatalf("no tail-api row:\n%s", fh.screen())
	}
	fh.click(x+3, y, true)
	if fh.m.menu == nil || fh.m.launcher.cursor != 1 {
		t.Fatalf("menu %+v cursor %d", fh.m.menu, fh.m.launcher.cursor)
	}
	var labels []string
	for _, it := range fh.m.menu.items {
		labels = append(labels, it.label)
	}
	if !slices.Equal(labels, []string{"Open", "Rename…", "Delete…"}) {
		t.Fatalf("menu %q", labels)
	}
	checkView(t, fh.m, "menu")
	// Rename from the menu.
	mx, my, _ := fh.find("Rename…")
	fh.click(mx, my, false)
	if fh.m.prompt == nil || fh.m.prompt.in.String() != "tail-api" {
		t.Fatalf("rename prompt %+v", fh.m.prompt)
	}
	fh.send(keyMsg("ctrl+u"))
	fh.typeText("WEB") // taken (names ignore case)
	fh.key("enter")
	if fh.m.prompt == nil || !strings.Contains(fh.m.prompt.err, "already exists") {
		t.Fatalf("duplicate rename accepted: %+v", fh.m.prompt)
	}
	fh.send(keyMsg("ctrl+u"))
	fh.typeText("api logs")
	fh.key("enter")
	if got := fh.savedNames(); !slices.Equal(got, []string{"app", "api logs", "web"}) {
		t.Fatalf("after rename %q", got)
	}
	// Right-click → Delete… → click Yes.
	x, y, _ = fh.find("★ web")
	fh.click(x+3, y, true)
	mx, my, _ = fh.find("Delete…")
	fh.click(mx, my, false)
	bx, by, ok := fh.find(" Yes ")
	if !ok || fh.m.prompt == nil {
		t.Fatalf("no confirm:\n%s", fh.screen())
	}
	fh.click(bx+1, by, false)
	if got := fh.savedNames(); !slices.Equal(got, []string{"app", "api logs"}) {
		t.Fatalf("after delete %q", got)
	}
	// A click outside a menu closes it; a click outside a prompt cancels.
	x, y, _ = fh.find("★ app")
	fh.click(x+3, y, true)
	fh.click(0, 0, false)
	if fh.m.menu != nil {
		t.Fatal("menu still open")
	}
	fh.key("d")
	fh.click(0, 0, false)
	if fh.m.prompt != nil || len(fh.savedNames()) != 2 {
		t.Fatal("click outside did not cancel")
	}
	// A left click opens.
	x, y, _ = fh.find("★ app")
	fh.click(x+3, y, false)
	if fh.m.mode != modeLogs || len(fh.started) != 1 {
		t.Fatalf("click did not open: mode %v started %v", fh.m.mode, fh.started)
	}
}

func TestLauncherKeyboardMenu(t *testing.T) {
	fh := newFavHarness(t, writeConfig(t, threeFavorites(t.TempDir()), ""), Options{Launcher: true}, true)
	fh.key("m")
	if fh.m.menu == nil {
		t.Fatal("m did not open the menu")
	}
	fh.key("1") // Open
	if fh.m.mode != modeLogs || len(fh.started) != 1 {
		t.Fatal("menu Open did not open")
	}
}

func TestLauncherPickerAndBack(t *testing.T) {
	f := defaultCluster()
	f.install(t)
	fh := newFavHarness(t, writeConfig(t, threeFavorites(t.TempDir()), ""), Options{Launcher: true}, true)
	fh.key("G")
	fh.key("k")
	fh.key("k") // Kubernetes…
	fh.key("enter")
	if fh.m.mode != modePicker || fh.m.opts.Picker == nil || fh.m.opts.Picker.Kind != "k8s" {
		t.Fatalf("mode %v", fh.m.mode)
	}
	if !strings.Contains(fh.screen(), "Pick a cluster context") {
		t.Fatalf("screen:\n%s", fh.screen())
	}
	// esc at the first step goes back to the launcher, not out of the app.
	fh.key("esc")
	if fh.m.quitting || fh.m.mode != modeLauncher || fh.m.opts.Picker != nil {
		t.Fatalf("esc: quitting %v mode %v", fh.m.quitting, fh.m.mode)
	}
	checkView(t, fh.m, "back")
	// Docker… then pick a container.
	fh.key("j")
	fh.key("enter")
	if fh.m.mode != modePicker || fh.m.opts.Picker.Kind != "docker" {
		t.Fatalf("docker: mode %v", fh.m.mode)
	}
	fh.key("enter") // the highlighted one
	if fh.m.mode != modeLogs || len(fh.started) != 1 {
		t.Fatalf("docker start: mode %v started %v", fh.m.mode, fh.started)
	}
	d := fh.started[0].(*source.Docker)
	if !slices.Equal(d.Containers, []string{"web"}) || d.Tail != -1 {
		t.Fatalf("docker %+v", d)
	}
	// Pick, then save: the picked containers become the favorite.
	fh.m.runAction("favorite")
	fh.send(keyMsg("ctrl+u"))
	fh.typeText("picked")
	fh.key("enter")
	c := fh.saved()
	if f, ok := c.Favorite("picked"); !ok || f.Kind != config.KindDocker || !slices.Equal(f.Containers, []string{"web"}) {
		t.Fatalf("saved %+v", f)
	}
}

func TestLauncherOpenFile(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "logs"), 0o755)
	os.WriteFile(filepath.Join(dir, "logs", "app.log"), []byte("x\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "logs", "api.log"), []byte("x\n"), 0o644)
	fh := newFavHarness(t, filepath.Join(t.TempDir(), "config.json"), Options{Launcher: true}, true)
	fh.key("G") // Open file…
	fh.key("enter")
	if fh.m.launcher.open == nil || !strings.Contains(fh.screen(), "Open a file") {
		t.Fatalf("screen:\n%s", fh.screen())
	}
	fh.key("enter")
	if !strings.Contains(fh.m.launcher.open.err, "type the path") {
		t.Fatalf("err %q", fh.m.launcher.open.err)
	}
	fh.send(tea.PasteMsg{Content: filepath.Join(dir, "lo")})
	fh.key("tab")
	if got := fh.m.launcher.open.in.String(); got != filepath.Join(dir, "logs")+"/" {
		t.Fatalf("tab: %q", got)
	}
	fh.key("tab")
	if got := fh.m.launcher.open.cands; len(got) != 2 {
		t.Fatalf("cands %q", got)
	}
	// Both names start with "ap": that much is completed already.
	if got := fh.m.launcher.open.in.String(); got != filepath.Join(dir, "logs", "ap") {
		t.Fatalf("common prefix: %q", got)
	}
	s := fh.screen()
	if !strings.Contains(s, "api.log") || !strings.Contains(s, "app.log") {
		t.Fatalf("candidates not shown:\n%s", s)
	}
	fh.typeText("x")
	fh.key("enter")
	if !strings.Contains(fh.m.launcher.open.err, "no such file") {
		t.Fatalf("err %q", fh.m.launcher.open.err)
	}
	fh.key("backspace")
	fh.typeText("p")
	fh.key("tab")
	// Click the follow toggle off, then open.
	x, y, _ := fh.find("keep following")
	fh.click(x, y, false)
	if fh.m.launcher.open.follow {
		t.Fatal("follow still on")
	}
	fh.send(keyMsg("ctrl+t"))
	fh.send(keyMsg("ctrl+t"))
	fh.key("enter")
	want := []source.Source{source.File{Path: filepath.Join(dir, "logs", "app.log")}}
	if !reflect.DeepEqual(fh.started, want) || fh.m.title != "app.log" {
		t.Fatalf("started %#v title %q input %+v", fh.started, fh.m.title, fh.m.launcher.open)
	}
}

func TestLauncherOpenFileBack(t *testing.T) {
	fh := newFavHarness(t, filepath.Join(t.TempDir(), "config.json"), Options{Launcher: true}, true)
	fh.key("G")
	fh.key("enter")
	fh.key("esc")
	if fh.m.launcher.open != nil || fh.m.quitting {
		t.Fatal("esc did not go back")
	}
}

func TestCompletePath(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"alpha.log", "alpine.log", ".hidden"} {
		os.WriteFile(filepath.Join(dir, n), nil, 0o644)
	}
	os.Mkdir(filepath.Join(dir, "beta"), 0o755)
	sep := string(filepath.Separator)
	cases := []struct {
		in, want string
		n        int
	}{
		{dir + sep + "al", dir + sep + "alp", 2},
		{dir + sep + "alph", dir + sep + "alpha.log", 0},
		{dir + sep + "b", dir + sep + "beta" + sep, 0},
		{dir + sep + "z", dir + sep + "z", 0},
		{dir + sep + ".h", dir + sep + ".hidden", 0},
		{dir + sep, dir + sep, 3}, // hidden files are left out
		{filepath.Join(dir, "missing") + sep + "x", filepath.Join(dir, "missing") + sep + "x", 0},
	}
	for _, c := range cases {
		got, cands := completePath(c.in)
		if got != c.want || len(cands) != c.n {
			t.Errorf("completePath(%q) = %q, %q; want %q with %d", c.in, got, cands, c.want, c.n)
		}
	}
}

// Favorites the file has but this version cannot use are reported.
func TestLauncherWarnsAboutSkipped(t *testing.T) {
	cfg := writeConfig(t, nil, `{"favorites":[{"name":"x","kind":"loki"},{"name":"ok","kind":"docker"}]}`)
	fh := newFavHarness(t, cfg, Options{Launcher: true}, true)
	s := fh.screen()
	if !strings.Contains(s, `unknown kind "loki"`) || !strings.Contains(s, "★ ok") {
		t.Fatalf("screen:\n%s", s)
	}
	// Deleting the usable one keeps the unknown one in the file.
	fh.key("d")
	fh.key("y")
	b, _ := os.ReadFile(cfg)
	if !strings.Contains(string(b), "loki") || strings.Contains(string(b), `"ok"`) {
		t.Fatalf("file:\n%s", b)
	}
}

// ---------- saving ----------

// saveAs runs "Save as favorite…" through the palette and types name.
func (fh *favHarness) saveAs(name string) {
	fh.t.Helper()
	fh.send(keyMsg("ctrl+p"))
	fh.typeText("save as fav")
	fh.key("enter")
	if fh.m.prompt == nil {
		fh.t.Fatalf("no prompt; toast %q", fh.m.toast)
	}
	if name != "" {
		fh.send(keyMsg("ctrl+u"))
		fh.typeText(name)
	}
	fh.key("enter")
}

func TestSaveFavoriteFiles(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.log"), filepath.Join(dir, "b.log")
	os.WriteFile(a, []byte(`{"level":"error","msg":"boom"}`+"\n"), 0o644)
	os.WriteFile(b, []byte(`{"level":"info","msg":"ok"}`+"\n"), 0o644)
	cfg := writeConfig(t, nil, `{"roles":{"level":["sev"],"time":[],"msg":[]}}`)
	fh := newFavHarness(t, cfg, Options{Sources: []source.Source{source.MergedFiles{Paths: []string{a, b}}}, Filter: "level:error"}, false)
	waitUntil(t, "lines", func() bool { fh.settle(); return fh.m.total == 2 })

	fh.send(keyMsg("ctrl+p"))
	fh.typeText("save as fav")
	fh.key("enter")
	p := fh.m.prompt
	if p == nil || p.in.String() != "a.log +1" || !strings.Contains(fh.screen(), "files · a.log, b.log · filter: level:error") {
		t.Fatalf("prompt %+v\n%s", p, fh.screen())
	}
	checkView(t, fh.m, "save prompt")
	fh.send(keyMsg("ctrl+u"))
	fh.key("enter")
	if fh.m.prompt == nil || fh.m.prompt.err == "" {
		t.Fatal("empty name accepted")
	}
	fh.typeText("  my   logs ")
	fh.key("enter")
	c := fh.saved()
	if len(c.Favorites) != 1 {
		t.Fatalf("favorites %+v", c.Favorites)
	}
	f := c.Favorites[0]
	if f.Name != "my logs" || f.Kind != config.KindFiles || !slices.Equal(f.Paths, []string{a, b}) || f.Filter != "level:error" || f.Follow {
		t.Fatalf("saved %+v", f)
	}
	if !slices.Equal(c.Roles.Level, []string{"sev"}) {
		t.Errorf("roles lost %+v", c.Roles)
	}
	if !strings.Contains(fh.m.toast, "saved favorite @my logs") || !strings.Contains(fh.m.toast, "'@my logs'") {
		t.Errorf("toast %q", fh.m.toast)
	}

	// Saving again under the same name asks first; the default is now
	// the favorite's own name.
	fh.run(fh.m.setFilterText("level:info"))
	fh.send(keyMsg("ctrl+p"))
	fh.typeText("save as fav")
	fh.key("enter")
	if fh.m.prompt.in.String() != "my logs" {
		t.Fatalf("default %q", fh.m.prompt.in.String())
	}
	fh.key("enter")
	if fh.m.prompt == nil || !strings.Contains(fh.screen(), "Replace favorite?") {
		t.Fatalf("no overwrite confirm:\n%s", fh.screen())
	}
	fh.key("n")
	if f := fh.saved().Favorites[0]; f.Filter != "level:error" {
		t.Fatalf("replaced without consent: %+v", f)
	}
	fh.saveAs("MY LOGS")
	fh.key("y")
	c = fh.saved()
	if len(c.Favorites) != 1 || c.Favorites[0].Filter != "level:info" || c.Favorites[0].Name != "MY LOGS" {
		t.Fatalf("after replace %+v", c.Favorites)
	}
}

// fakeDockerBin writes a docker CLI stand-in that prints two lines.
func fakeDockerBin(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake docker is a shell script")
	}
	bin := filepath.Join(t.TempDir(), "docker")
	script := "#!/bin/sh\necho '2026-01-02T10:00:00Z {\"level\":\"info\",\"msg\":\"from docker\"}'\necho '2026-01-02T10:00:01Z {\"level\":\"warn\",\"msg\":\"again\"}'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestSaveFavoriteDocker(t *testing.T) {
	bin := fakeDockerBin(t)
	cfg := filepath.Join(t.TempDir(), "config.json")
	d := &source.Docker{Containers: []string{"web", "db"}, Since: "1h0m0s", Tail: 100, Bin: bin}
	fh := newFavHarness(t, cfg, Options{Sources: []source.Source{d}}, false)
	waitUntil(t, "docker lines", func() bool { fh.settle(); return fh.m.total == 4 })
	if !strings.Contains(fh.screen(), "from docker") {
		t.Fatalf("screen:\n%s", fh.screen())
	}
	fh.saveAs("")
	c := fh.saved()
	if len(c.Favorites) != 1 {
		t.Fatalf("%+v", c.Favorites)
	}
	f := c.Favorites[0]
	if f.Name != "web,db" || f.Kind != config.KindDocker || !slices.Equal(f.Containers, []string{"web", "db"}) || f.Since != "1h0m0s" || f.Tail == nil || *f.Tail != 100 {
		t.Fatalf("saved %+v", f)
	}
	if b, _ := os.ReadFile(cfg); strings.Contains(string(b), bin) {
		t.Error("the docker binary path was saved")
	}
}

func TestSaveFavoriteK8s(t *testing.T) {
	p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "payments", Name: "api-1", Labels: map[string]string{"app": "api"}}}
	p.Spec.Containers = []corev1.Container{{Name: "app"}}
	p.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "app", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}
	cs := fake.NewClientset(p)
	cfg := filepath.Join(t.TempDir(), "config.json")
	k := &source.K8s{Client: cs, Context: "prod", Namespace: "payments", Selector: "app=api", Since: 10 * time.Minute, Tail: -1}
	fh := newFavHarness(t, cfg, Options{Sources: []source.Source{k}, Title: "k8s"}, false)
	waitUntil(t, "k8s lines", func() bool { fh.settle(); return fh.m.total >= 1 })
	if !strings.Contains(fh.screen(), "fake logs") {
		t.Fatalf("screen:\n%s", fh.screen())
	}
	fh.run(fh.m.setFilterText("-msg:health"))
	fh.saveAs("api")
	c := fh.saved()
	if len(c.Favorites) != 1 {
		t.Fatalf("%+v", c.Favorites)
	}
	f := c.Favorites[0]
	want := config.Favorite{Name: "api", Kind: config.KindK8s, Context: "prod", Namespace: "payments", Selector: "app=api", Filter: "-msg:health"}
	if f.Name != want.Name || f.Kind != want.Kind || f.Context != want.Context || f.Namespace != want.Namespace ||
		f.Selector != want.Selector || f.Filter != want.Filter || f.Since != "" || f.Tail != nil || len(f.Pods) != 0 {
		t.Fatalf("saved %+v", f)
	}
}

// A piped session cannot be saved: a toast says why and what to do.
func TestSaveFavoriteStdinRefused(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config.json")
	fh := newFavHarness(t, cfg, Options{Sources: []source.Source{source.Stdin{}}}, true)
	fh.m.runAction("favorite")
	if fh.m.prompt != nil || !fh.m.toastErr || !strings.Contains(fh.m.toast, "piped") || !strings.Contains(fh.m.toast, "cmd") {
		t.Fatalf("prompt %v toast %q", fh.m.prompt, fh.m.toast)
	}
	if _, err := os.Stat(cfg); err == nil {
		t.Error("config written")
	}
	// Nothing open at all.
	fh2 := newFavHarness(t, cfg, Options{}, true)
	fh2.m.runAction("favorite")
	if fh2.m.prompt != nil || !strings.Contains(fh2.m.toast, "nothing") {
		t.Fatalf("toast %q", fh2.m.toast)
	}
}

// A config file that cannot be read is never overwritten by a save.
func TestSaveFavoriteCorruptConfig(t *testing.T) {
	cfg := writeConfig(t, nil, `{"roles": nope`)
	fh := newFavHarness(t, cfg, Options{Sources: []source.Source{source.File{Path: "/x.log"}}}, true)
	fh.saveAs("x")
	if !fh.m.toastErr || !strings.Contains(fh.m.toast, "favorites:") {
		t.Fatalf("toast %q", fh.m.toast)
	}
	if b, _ := os.ReadFile(cfg); string(b) != `{"roles": nope` {
		t.Fatalf("rewritten: %q", b)
	}
}

// Favorite saves and field-role saves share one lock: run concurrently,
// neither overwrites the other's change.
func TestFavoriteAndRoleSavesSerialized(t *testing.T) {
	t.Cleanup(func() { parse.SetRoleKeys(nil, nil, nil) })
	for i := 0; i < 10; i++ {
		cfg := filepath.Join(t.TempDir(), "config.json")
		fh := newFavHarness(t, cfg, Options{Sources: []source.Source{source.File{Path: "/x.log"}}}, true)
		var cmds []tea.Cmd
		for j := 0; j < 5; j++ {
			cmds = append(cmds, fh.m.changeFavorites("", func(c *config.Config) error {
				_, err := c.PutFavorite(config.Favorite{Name: string(rune('a' + j)), Kind: config.KindDocker})
				return err
			}))
		}
		parse.SetRoleKeys([]string{"sev"}, nil, nil)
		cmds = append(cmds, fh.m.saveRoles())
		var wg sync.WaitGroup
		for _, c := range cmds {
			wg.Add(1)
			go func(c tea.Cmd) { defer wg.Done(); c() }(c)
		}
		wg.Wait()
		c := fh.saved()
		if len(c.Favorites) != 5 || !slices.Equal(c.Roles.Level, []string{"sev"}) {
			t.Fatalf("run %d: %d favorites, roles %+v", i, len(c.Favorites), c.Roles)
		}
		parse.SetRoleKeys(nil, nil, nil)
	}
}

func TestManageFavorites(t *testing.T) {
	cfg := writeConfig(t, threeFavorites(t.TempDir()), "")
	fh := newFavHarness(t, cfg, Options{Sources: []source.Source{source.File{Path: "/x.log"}}}, true)
	fh.m.runAction("favorites")
	if fh.m.menu == nil || len(fh.m.menu.items) != 3 {
		t.Fatalf("menu %+v", fh.m.menu)
	}
	checkView(t, fh.m, "manage")
	fh.key("2") // tail-api
	if fh.m.menu == nil || fh.m.menu.title != "@tail-api" {
		t.Fatalf("submenu %+v", fh.m.menu)
	}
	fh.key("2") // Delete…
	fh.key("y")
	if got := fh.savedNames(); !slices.Equal(got, []string{"app", "web"}) {
		t.Fatalf("names %q", got)
	}
	fh.m.runAction("favorites")
	fh.key("1")
	fh.key("1") // Rename…
	fh.send(keyMsg("ctrl+u"))
	fh.typeText("application")
	fh.key("enter")
	if got := fh.savedNames(); !slices.Equal(got, []string{"application", "web"}) {
		t.Fatalf("names %q", got)
	}
	// With none saved, a hint.
	fh2 := newFavHarness(t, filepath.Join(t.TempDir(), "c.json"), Options{}, true)
	fh2.m.runAction("favorites")
	if fh2.m.menu != nil || !strings.Contains(fh2.m.toast, "no favorites yet") {
		t.Fatalf("toast %q", fh2.m.toast)
	}
}

// Paste goes to whichever input is active.
func TestFavoritePaste(t *testing.T) {
	fh := newFavHarness(t, writeConfig(t, threeFavorites(t.TempDir()), ""), Options{Launcher: true}, true)
	fh.send(tea.PasteMsg{Content: "we\x1b[31m"})
	if fh.m.launcher.filter.String() != "we[31m" && fh.m.launcher.filter.String() != "we" {
		t.Logf("filter %q", fh.m.launcher.filter.String())
	}
	if !fh.m.launcher.filtering || !strings.HasPrefix(fh.m.launcher.filter.String(), "we") {
		t.Fatalf("paste into search: %q", fh.m.launcher.filter.String())
	}
	fh.key("esc")
	fh.key("d")
	fh.send(tea.PasteMsg{Content: "ignored"}) // a yes/no prompt has no text
	if fh.m.prompt == nil || fh.m.prompt.in.String() != "" {
		t.Fatal("paste into a yes/no prompt")
	}
	fh.key("esc")
	fh.key("r")
	fh.send(keyMsg("ctrl+u"))
	fh.send(tea.PasteMsg{Content: "pasted"})
	if fh.m.prompt.in.String() != "pasted" {
		t.Fatalf("rename paste %q", fh.m.prompt.in.String())
	}
}

// The launcher and its dialogs draw within any terminal size.
func TestLauncherSizes(t *testing.T) {
	fh := newFavHarness(t, writeConfig(t, threeFavorites(t.TempDir()), ""), Options{Launcher: true}, true)
	for _, sz := range [][2]int{{30, 8}, {40, 10}, {60, 14}, {200, 60}, {1, 1}, {31, 9}} {
		fh.send(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		checkView(t, fh.m, "list")
		fh.key("m")
		checkView(t, fh.m, "menu")
		fh.key("esc")
		fh.key("d")
		checkView(t, fh.m, "confirm")
		fh.key("esc")
		fh.key("G")
		fh.key("enter")
		checkView(t, fh.m, "open file")
		fh.key("esc")
		fh.key("g")
	}
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
