package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nickbaf/datatui/internal/config"
)

// Flags before @name: `datatui -q err @api` opens the favorite instead of
// looking for a file called "@api". After --, @x is a file name.
func TestParseCLIFavoriteAfterFlags(t *testing.T) {
	c, err := parseCLI([]string{"-q", "err", "--no-splash", "@api"})
	if err != nil || c.fav != "api" || c.q != "err" || !c.set["q"] || len(c.pos) != 0 {
		t.Fatalf("%+v %v", c, err)
	}
	if _, err := parseCLI([]string{"-f", "@api"}); err == nil {
		t.Error("-f with @api: no error")
	}
	if _, err := parseCLI([]string{"-q", "x", "@api", "b.log"}); err == nil {
		t.Error("@api with a file: no error")
	}
	c, err = parseCLI([]string{"-q", "x", "--", "@odd.log"})
	if err != nil || c.fav != "" || len(c.pos) != 1 || c.pos[0] != "@odd.log" {
		t.Fatalf("after --: %+v %v", c, err)
	}
	c, err = parseCLI([]string{"a.log", "@b.log"})
	if err != nil || c.fav != "" || len(c.pos) != 2 {
		t.Fatalf("second file: %+v %v", c, err)
	}
}

// `datatui fav add --force api -- ...` (the flag before the name) must not
// save a favorite named "--force" (or "-q"...): the name comes first, and
// --force is understood before it too.
func TestFavAddFlagBeforeName(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.json")
	t.Setenv(config.EnvPath, cfg)
	t.Chdir(dir)
	os.WriteFile(filepath.Join(dir, "api"), []byte("x\n"), 0o644) // a file named like the favorite
	os.WriteFile(filepath.Join(dir, "app.log"), []byte("x\n"), 0o644)

	runFavOK(t, "add", "api", "--", "docker")
	out := runFavOK(t, "add", "--force", "api", "--", "app.log")
	if !strings.Contains(out, "Replaced favorite @api") {
		t.Fatalf("--force before the name: %q", out)
	}
	for _, args := range [][]string{
		{"add", "-q", "--", "docker"},
		{"add", "-f", "api", "--", "app.log"},
		{"add", "--", "docker"},
	} {
		var o, e bytes.Buffer
		if err := runFav(args, &o, &e); err == nil {
			t.Errorf("fav %q: no error (%s)", args, o.String())
		}
	}
	c, err := config.Load(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Favorites) != 1 || c.Favorites[0].Name != "api" || c.Favorites[0].Kind != config.KindFiles {
		t.Fatalf("favorites %+v", c.Favorites)
	}
}

func TestFavAddRefusesFavoriteAfterFlags(t *testing.T) {
	t.Setenv(config.EnvPath, filepath.Join(t.TempDir(), "config.json"))
	var o, e bytes.Buffer
	err := runFav([]string{"add", "x", "--", "-q", "err", "@api"}, &o, &e)
	if err == nil || !strings.Contains(err.Error(), "another favorite") {
		t.Fatalf("err %v", err)
	}
}
