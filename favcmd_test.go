package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nickbaf/datatui/internal/config"
	"github.com/nickbaf/datatui/internal/source"
)

func TestParseCLIFavorite(t *testing.T) {
	c, err := parseCLI([]string{"@api", "-q", "level>=warn", "--no-splash", "--level-field", "sev"})
	if err != nil {
		t.Fatal(err)
	}
	if c.fav != "api" || c.q != "level>=warn" || !c.set["q"] || !c.noSplash || c.levelField != "sev" || c.sub != "" {
		t.Fatalf("%+v", c)
	}
	// Quoted names with spaces, and a filter override that is empty.
	c, err = parseCLI([]string{"@My Log", "-q", ""})
	if err != nil || c.fav != "My Log" || !c.set["q"] || c.q != "" {
		t.Fatalf("%+v %v", c, err)
	}
	for _, args := range [][]string{
		{"@"},
		{"@ "},
		{"@api", "other.log"},
		{"@api", "-f"},
		{"@api", "-n", "prod"},
		{"@api", "--since", "1h"},
		{"@api", "-l", "app=x"},
	} {
		if _, err := parseCLI(args); err == nil {
			t.Errorf("%q: no error", args)
		}
	}
	if c, err := parseCLI([]string{"@api", "-h"}); err != nil || !c.help {
		t.Errorf("-h with @: %+v %v", c, err)
	}
}

func TestParseCLICmd(t *testing.T) {
	c, err := parseCLI([]string{"cmd", "-q", "err", "kubectl logs -f deploy/api"})
	if err != nil {
		t.Fatal(err)
	}
	srcs, title, picker, err := c.sources(false)
	if err != nil || picker != nil || len(srcs) != 1 {
		t.Fatalf("%v %v %v", srcs, picker, err)
	}
	if cmd := srcs[0].(*source.Command); cmd.Shell != "kubectl logs -f deploy/api" || cmd.Argv != nil || c.q != "err" {
		t.Fatalf("%+v q=%q", cmd, c.q)
	}
	if !strings.Contains(title, "kubectl logs") {
		t.Errorf("title %q", title)
	}
	// After --, or from the first non-flag on, everything is the command
	// (its own -f and -n are not ours).
	for _, args := range [][]string{
		{"cmd", "--", "kubectl", "logs", "-f", "-n", "prod", "deploy/api"},
		{"cmd", "kubectl", "logs", "-f", "-n", "prod", "deploy/api"},
	} {
		c, err := parseCLI(args)
		if err != nil {
			t.Fatal(err)
		}
		srcs, _, _, _ := c.sources(false)
		if cmd := srcs[0].(*source.Command); !slices.Equal(cmd.Argv, []string{"kubectl", "logs", "-f", "-n", "prod", "deploy/api"}) || cmd.Shell != "" || c.follow {
			t.Fatalf("%q: %+v follow=%v", args, cmd, c.follow)
		}
	}
	if _, err := parseCLI([]string{"cmd"}); err == nil {
		t.Error("cmd without a command")
	}
	if _, err := parseCLI([]string{"cmd", "-q", "x"}); err == nil {
		t.Error("cmd with only flags")
	}
}

func TestParseCLISubcommands(t *testing.T) {
	c, err := parseCLI([]string{"kube", "-n", "prod", "-l", "app=api", "--since", "0"})
	if err != nil || c.sub != "k8s" {
		t.Fatalf("%+v %v", c, err)
	}
	srcs, _, picker, err := c.sources(false)
	if err != nil || picker != nil {
		t.Fatal(picker, err)
	}
	if k := srcs[0].(*source.K8s); k.Namespace != "prod" || k.Selector != "app=api" || k.Since >= 0 {
		t.Fatalf("%+v", k)
	}
	c, _ = parseCLI([]string{"docker"})
	if _, _, picker, _ := c.sources(false); picker == nil || picker.Kind != "docker" {
		t.Fatal("docker without names should ask")
	}
	c, _ = parseCLI([]string{"app.log", "-f"})
	if !c.follow || !slices.Equal(c.pos, []string{"app.log"}) {
		t.Fatalf("%+v", c)
	}
	if _, _, _, err := c.sources(false); err == nil {
		t.Error("missing file on the command line is an error")
	}
}

// runFavOK runs `datatui fav args...` and fails the test on an error.
func runFavOK(t *testing.T, args ...string) string {
	t.Helper()
	var out, errb bytes.Buffer
	if err := runFav(args, &out, &errb); err != nil {
		t.Fatalf("fav %q: %v (stderr %s)", args, err, errb.String())
	}
	return out.String() + errb.String()
}

func TestFavCommands(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.json")
	t.Setenv(config.EnvPath, cfg)
	os.WriteFile(cfg, []byte(`{"roles":{"level":["sev"],"time":[],"msg":[]},"theme":"dark"}`), 0o644)
	log := filepath.Join(dir, "app.log")
	os.WriteFile(log, []byte("x\n"), 0o644)
	t.Chdir(dir)

	if out := runFavOK(t, "list"); !strings.Contains(out, "No favorites yet") {
		t.Errorf("empty list: %q", out)
	}
	runFavOK(t, "add", "api", "--", "k8s", "--context", "prod", "-n", "payments", "-l", "app=api", "-q", "level>=warn")
	runFavOK(t, "add", "web", "--", "docker", "web", "db", "--tail", "5")
	runFavOK(t, "add", "app", "app.log", "-f") // -- is optional
	runFavOK(t, "add", "tail-api", "--", "cmd", "kubectl logs -f deploy/api -n prod")
	runFavOK(t, "add", "ns", "--", "k8s", "-n", "prod") // no pods named: every pod
	runFavOK(t, "add", "all", "--", "docker")
	out := runFavOK(t, "list")
	for _, w := range []string{"@api", "k8s · prod/payments · app=api · filter: level>=warn", "@web", "docker · web, db", "@app", "files · app.log · follow", "@tail-api", "cmd · kubectl logs -f deploy/api -n prod", "@ns", "all pods", "all running containers"} {
		if !strings.Contains(out, w) {
			t.Errorf("list lacks %q:\n%s", w, out)
		}
	}
	c, err := config.Load(cfg)
	if err != nil {
		t.Fatal(err)
	}
	app, _ := c.Favorite("app")
	if !slices.Equal(app.Paths, []string{log}) || !app.Follow {
		t.Errorf("app favorite %+v", app)
	}
	if web, _ := c.Favorite("web"); web.Tail == nil || *web.Tail != 5 {
		t.Errorf("web favorite %+v", web)
	}
	if !slices.Equal(c.Roles.Level, []string{"sev"}) {
		t.Errorf("roles lost: %+v", c.Roles)
	}
	if b, _ := os.ReadFile(cfg); !strings.Contains(string(b), `"theme"`) {
		t.Error("unknown key lost")
	}

	// A taken name needs --force.
	var o, e bytes.Buffer
	if err := runFav([]string{"add", "API", "--", "docker", "x"}, &o, &e); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Errorf("overwrite without --force: %v", err)
	}
	if out := runFavOK(t, "add", "API", "--force", "--", "docker", "x"); !strings.Contains(out, "Replaced") {
		t.Errorf("--force: %q", out)
	}
	c, _ = config.Load(cfg)
	if f, _ := c.Favorite("api"); f.Kind != config.KindDocker || len(c.Favorites) != 6 {
		t.Errorf("after replace: %+v (%d)", f, len(c.Favorites))
	}

	if out := runFavOK(t, "rm", "@web"); !strings.Contains(out, `"web"`) {
		t.Errorf("rm: %q", out)
	}
	for _, args := range [][]string{
		{"rm", "web"},
		{"rm"},
		{"add"},
		{"add", "x"},
		{"add", "x", "--"},
		{"add", " ", "--", "docker"},
		{"add", "x", "--", "@api"},
		{"add", "x", "--", "missing.log"},
		{"add", "x", "--", "k8s", "--pod", "("},
		{"add", "x", "--", "-h"},
		{"list", "extra"},
		{"frobnicate"},
	} {
		var o, e bytes.Buffer
		if err := runFav(args, &o, &e); err == nil {
			t.Errorf("fav %q: no error", args)
		}
	}
	var help bytes.Buffer
	if err := runFav(nil, &o, &help); err != nil || !strings.Contains(help.String(), "datatui fav add") {
		t.Errorf("fav help: %v %q", err, help.String())
	}

	// run() routes "fav" and reports a missing @name.
	if err := run([]string{"@nope"}); err == nil || !strings.Contains(err.Error(), "no favorite named") {
		t.Errorf("@nope: %v", err)
	}
}

// A corrupt config is never overwritten by fav add or rm.
func TestFavCorruptConfig(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config.json")
	t.Setenv(config.EnvPath, cfg)
	os.WriteFile(cfg, []byte(`{"roles": nope`), 0o644)
	var o, e bytes.Buffer
	if err := runFav([]string{"add", "x", "--", "docker", "web"}, &o, &e); err == nil {
		t.Error("add on a corrupt config succeeded")
	}
	if err := runFav([]string{"rm", "x"}, &o, &e); err == nil {
		t.Error("rm on a corrupt config succeeded")
	}
	if err := runFav([]string{"list"}, &o, &e); err == nil {
		t.Error("list on a corrupt config succeeded")
	}
	if b, _ := os.ReadFile(cfg); string(b) != `{"roles": nope` {
		t.Errorf("rewritten: %q", b)
	}
}

// Favorites with an unknown kind are listed as a warning, not an error.
func TestFavListWarnsAboutSkipped(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config.json")
	t.Setenv(config.EnvPath, cfg)
	os.WriteFile(cfg, []byte(`{"favorites":[{"name":"new","kind":"loki"},{"name":"ok","kind":"docker"}]}`), 0o644)
	out := runFavOK(t, "list")
	if !strings.Contains(out, `unknown kind "loki"`) || !strings.Contains(out, "@ok") {
		t.Errorf("%q", out)
	}
}
