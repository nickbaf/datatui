package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func tail(n int64) *int64 { return &n }

func sampleFavorites() []Favorite {
	return []Favorite{
		{Name: "api", Kind: KindK8s, Context: "prod", Namespace: "payments", Selector: "app=api", PodRegex: "^api-", Container: "app", Since: "1h", Tail: tail(0), Filter: "level>=warn"},
		{Name: "all prod", Kind: KindK8s, Context: "prod", AllNamespaces: true, Pods: []string{"a", "b"}},
		{Name: "web", Kind: KindDocker, Containers: []string{"web", "db"}, Since: "0"},
		{Name: "app", Kind: KindFiles, Paths: []string{"/var/log/a.log", "/var/log/b.log"}, Follow: true},
		{Name: "tail-api", Kind: KindCommand, Command: "kubectl logs -f deploy/api -n prod"},
		{Name: "argv", Kind: KindCommand, Argv: []string{"stern", "api"}},
	}
}

func TestFavoritesRoundTripKeepsRolesAndUnknownKeys(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(p, []byte(`{"theme":"dark","roles":{"level":["sev"],"time":[],"msg":[]},"future":{"x":[1,2]}}`), 0o644)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range sampleFavorites() {
		if replaced, err := c.PutFavorite(f); err != nil || replaced {
			t.Fatalf("put %s: %v %v", f.Name, replaced, err)
		}
	}
	if err := Save(p, c); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Warnings) != 0 {
		t.Fatalf("warnings %v", got.Warnings)
	}
	want := sampleFavorites()
	if len(got.Favorites) != len(want) {
		t.Fatalf("got %d favorites", len(got.Favorites))
	}
	for i := range want {
		a, _ := json.Marshal(want[i])
		b, _ := json.Marshal(got.Favorites[i])
		if string(a) != string(b) {
			t.Errorf("favorite %d:\n got %s\nwant %s", i, b, a)
		}
	}
	if !slices.Equal(got.Roles.Level, []string{"sev"}) {
		t.Errorf("roles lost: %+v", got.Roles)
	}
	b, _ := os.ReadFile(p)
	for _, w := range []string{`"theme": "dark"`, `"future"`, `"x"`, `"allNamespaces": true`, `"tail": 0`} {
		if !strings.Contains(string(b), w) {
			t.Errorf("file lacks %s:\n%s", w, b)
		}
	}
	// Saving roles again (what the app does) keeps the favorites.
	got.Roles.Msg = []string{"text2"}
	if err := Save(p, got); err != nil {
		t.Fatal(err)
	}
	again, _ := Load(p)
	if len(again.Favorites) != len(want) || !slices.Equal(again.Roles.Msg, []string{"text2"}) {
		t.Fatalf("after a roles save: %d favorites, roles %+v", len(again.Favorites), again.Roles)
	}
}

// Favorites this version cannot use are skipped with a warning, and kept in
// the file when it is saved again, as are unknown keys inside a favorite.
func TestFavoritesSkippedButKept(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	body := `{"favorites":[
		{"name":"ok","kind":"files","paths":["/a.log"],"color":"red"},
		{"name":"new","kind":"loki","url":"http://x"},
		{"kind":"files","paths":["/b.log"]},
		{"name":"OK","kind":"docker"},
		{"name":"empty","kind":"files","paths":[" "]},
		{"name":"nocmd","kind":"command"},
		"just a string",
		{"name":"bad type","kind":"files","paths":"nope"},
		{"name":"  @spaced\tname\u0007 ","kind":"docker"}
	]}`
	os.WriteFile(p, []byte(body), 0o644)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range c.Favorites {
		names = append(names, f.Name)
	}
	if !slices.Equal(names, []string{"ok", "spaced name"}) {
		t.Fatalf("names %q", names)
	}
	if len(c.Warnings) != 7 {
		t.Fatalf("warnings %d: %q", len(c.Warnings), c.Warnings)
	}
	joined := strings.Join(c.Warnings, "\n")
	for _, w := range []string{`unknown kind "loki"`, "no name", "used twice", "no paths", "no command", "not an object"} {
		if !strings.Contains(joined, w) {
			t.Errorf("warnings lack %q:\n%s", w, joined)
		}
	}
	c.RemoveFavorite("spaced name")
	if err := Save(p, c); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	for _, w := range []string{`"color": "red"`, `"loki"`, `"url"`, `"just a string"`, `"/b.log"`, `"nope"`} {
		if !strings.Contains(string(b), w) {
			t.Errorf("file lost %s:\n%s", w, b)
		}
	}
	if strings.Contains(string(b), "spaced") {
		t.Errorf("removed favorite still in file:\n%s", b)
	}
	again, err := Load(p)
	if err != nil || len(again.Favorites) != 1 || len(again.Warnings) != 7 {
		t.Fatalf("reload: %d favorites, %d warnings, %v", len(again.Favorites), len(again.Warnings), err)
	}
}

func TestBadFavoritesKeyIsCorrupt(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"object": `{"favorites":{"name":"x"}}`,
		"number": `{"favorites":3}`,
		"string": `{"favorites":"x"}`,
	} {
		p := filepath.Join(dir, name+".json")
		os.WriteFile(p, []byte(body), 0o644)
		if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "favorites") {
			t.Errorf("%s: %v", name, err)
		}
		// Update never rewrites a file it cannot read.
		if _, err := Update(p, func(c *Config) error { _, err := c.PutFavorite(sampleFavorites()[0]); return err }); err == nil {
			t.Errorf("%s: update succeeded", name)
		}
		if b, _ := os.ReadFile(p); string(b) != body {
			t.Errorf("%s: corrupt file rewritten: %s", name, b)
		}
	}
	p := filepath.Join(dir, "null.json")
	os.WriteFile(p, []byte(`{"favorites":null}`), 0o644)
	if c, err := Load(p); err != nil || len(c.Favorites) != 0 {
		t.Errorf("null favorites: %+v %v", c, err)
	}
}

func TestSanitizeName(t *testing.T) {
	for in, want := range map[string]string{
		"  api  ":                  "api",
		"@api":                     "api",
		"@@ api":                   "api",
		"my\tapi\nprod":            "my api prod",
		"a\x00b\x1bc\u200bd\u202e": "abcd",
		"":                         "",
		"\x07\x08":                 "",
		"\xff\xfeok":               "ok",
		strings.Repeat("é", 100):   strings.Repeat("é", MaxNameLen),
		"prod / api":               "prod / api",
	} {
		if got := SanitizeName(in); got != want {
			t.Errorf("SanitizeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPutRemoveRename(t *testing.T) {
	var c Config
	f := Favorite{Name: " api ", Kind: KindFiles, Paths: []string{"/a"}}
	if r, err := c.PutFavorite(f); err != nil || r {
		t.Fatal(r, err)
	}
	if c.Favorites[0].Name != "api" {
		t.Fatalf("name not trimmed: %q", c.Favorites[0].Name)
	}
	// Same name in another case replaces in place.
	f2 := Favorite{Name: "API", Kind: KindDocker}
	if r, err := c.PutFavorite(f2); err != nil || !r || len(c.Favorites) != 1 || c.Favorites[0].Kind != KindDocker {
		t.Fatalf("replace: %v %v %+v", r, err, c.Favorites)
	}
	if _, err := c.PutFavorite(Favorite{Name: "\x01", Kind: KindDocker}); err == nil {
		t.Error("control-only name accepted")
	}
	if _, err := c.PutFavorite(Favorite{Name: "x", Kind: "nope"}); err == nil {
		t.Error("unknown kind accepted")
	}
	c.PutFavorite(Favorite{Name: "web", Kind: KindDocker})
	if err := c.RenameFavorite("api", "WEB"); err == nil {
		t.Error("rename onto an existing name")
	}
	if err := c.RenameFavorite("api", "  "); err == nil {
		t.Error("rename to empty")
	}
	if err := c.RenameFavorite("nope", "x"); err == nil {
		t.Error("rename of a missing favorite")
	}
	if err := c.RenameFavorite("api", "Api"); err != nil || c.Favorites[0].Name != "Api" {
		t.Errorf("rename to another case: %v %q", err, c.Favorites[0].Name)
	}
	if _, ok := c.Favorite("@api"); !ok {
		t.Error("lookup with @ and other case")
	}
	if !c.RemoveFavorite("API") || c.RemoveFavorite("API") || len(c.Favorites) != 1 {
		t.Errorf("remove: %+v", c.Favorites)
	}
}

// Concurrent updates from one process, serialized by the caller (as the app
// does), never lose a favorite.
func TestUpdateSerialized(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			mu.Lock()
			defer mu.Unlock()
			_, err := Update(p, func(c *Config) error {
				_, err := c.PutFavorite(Favorite{Name: string(rune('a' + i)), Kind: KindDocker})
				return err
			})
			if err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	c, err := Load(p)
	if err != nil || len(c.Favorites) != 20 {
		t.Fatalf("%d favorites, %v", len(c.Favorites), err)
	}
}

// FuzzLoadFavorites: any config file loads without panicking, and whatever
// loads saves and loads back to the same favorites and warnings.
func FuzzLoadFavorites(f *testing.F) {
	f.Add(`{"favorites":[{"name":"a","kind":"files","paths":["/x"]}]}`)
	f.Add(`{"favorites":[{"name":"a","kind":"k8s","tail":-1,"pods":["p"],"zzz":{}}, {"name":"A","kind":"docker"}]}`)
	f.Add(`{"favorites":[null, 1, "s", [], {"name":"\u0000"}, {"name":"x","kind":"command","argv":[""]}]}`)
	f.Add(`{"favorites":[{"name":"x","kind":"command","command":"echo hi","tail":"nope"}]}`)
	f.Add(`{"roles":{"level":["sev"]},"favorites":[],"other":true}`)
	f.Add(`{"favorites":{}}`)
	f.Add(`[`)
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, body string) {
		p := filepath.Join(dir, "in.json")
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		c, err := Load(p)
		if err != nil {
			return
		}
		for _, fv := range c.Favorites {
			if fv.Name == "" || fv.Name != SanitizeName(fv.Name) {
				t.Fatalf("unclean name %q", fv.Name)
			}
		}
		out := filepath.Join(dir, "out.json")
		if err := Save(out, c); err != nil {
			t.Fatal(err)
		}
		c2, err := Load(out)
		if err != nil {
			t.Fatalf("saved file does not load: %v", err)
		}
		if len(c2.Favorites) != len(c.Favorites) || len(c2.Warnings) != len(c.Warnings) {
			t.Fatalf("round trip: %d/%d favorites, %d/%d warnings", len(c2.Favorites), len(c.Favorites), len(c2.Warnings), len(c.Warnings))
		}
		for i := range c.Favorites {
			a, _ := json.Marshal(c.Favorites[i])
			b, _ := json.Marshal(c2.Favorites[i])
			if string(a) != string(b) {
				t.Fatalf("favorite %d changed:\n%s\n%s", i, a, b)
			}
		}
	})
}
