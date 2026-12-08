package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// JSON keys match fields without regard to case, so a hand-written
// "podregex" sets PodRegex. Such a key is a known field, not an unknown key
// to keep: kept, it would be written back next to "podRegex" and, sorting
// after it, win on the next load, so a replaced favorite would get its old
// value back.
func TestFavoriteKeyCaseVariantsAreNotKept(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(p, []byte(`{"favorites":[{"name":"api","kind":"k8s","podregex":"^old-","allnamespaces":true,"future":1}]}`), 0o644)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if f, _ := c.Favorite("api"); f.PodRegex != "^old-" || !f.AllNamespaces {
		t.Fatalf("hand-written keys not read: %+v", f)
	}
	if _, err := c.PutFavorite(Favorite{Name: "api", Kind: KindK8s, Selector: "app=api"}); err != nil {
		t.Fatal(err)
	}
	if err := Save(p, c); err != nil {
		t.Fatal(err)
	}
	c, err = Load(p)
	if err != nil {
		t.Fatal(err)
	}
	f, _ := c.Favorite("api")
	if f.PodRegex != "" || f.AllNamespaces || f.Selector != "app=api" {
		b, _ := os.ReadFile(p)
		t.Fatalf("replaced favorite came back with old values: %+v\n%s", f, b)
	}
	if _, ok := f.extra["future"]; !ok {
		t.Fatalf("unknown key lost: %+v", f.extra)
	}
}

// encoding/json folds case the Unicode way: "ſince" (long s) sets Since.
func TestFavoriteKeyUnicodeFoldIsKnown(t *testing.T) {
	var f Favorite
	if err := f.UnmarshalJSON([]byte(`{"name":"a","kind":"k8s","ſince":"1h"}`)); err != nil {
		t.Fatal(err)
	}
	if f.Since != "1h" {
		t.Skipf("encoding/json does not fold ſ here (Since=%q)", f.Since)
	}
	if len(f.extra) != 0 {
		t.Fatalf("a spelling of a known key was kept as unknown: %v", f.extra)
	}
}

// SanitizeName is idempotent, so a saved name is found again by the same
// spelling, and its result never starts with "@" or a space.
func FuzzSanitizeNameIdempotent(f *testing.F) {
	for _, s := range []string{"@api", " @ @x", "a\u200b b", strings.Repeat("é", 70) + " x", "\xff@a", "@ @b", strings.Repeat("a", 63) + " ́b"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		once := SanitizeName(s)
		if twice := SanitizeName(once); twice != once {
			t.Fatalf("SanitizeName(%q) = %q, then %q", s, once, twice)
		}
		if strings.HasPrefix(once, "@") || strings.HasPrefix(once, " ") || strings.HasSuffix(once, " ") {
			t.Fatalf("SanitizeName(%q) = %q", s, once)
		}
	})
}

// Whatever file Load accepts, saving it and loading it again gives the same
// favorites and skips the same number of entries: nothing is lost or
// changed by a save.
func FuzzConfigSaveRoundTrip(f *testing.F) {
	for _, s := range []string{
		`{"favorites":[{"name":"a","kind":"k8s","podregex":"x","x":1},{"name":"A","kind":"docker"},null,5]}`,
		`{"favorites":[{"name":"b","kind":"files","paths":["/x",""],"Paths":["/y"]}],"roles":null,"t":[1]}`,
		"{\"favorites\":[{\"name\":\" @c\u200b\",\"kind\":\"command\",\"argv\":[\"x\"],\"tail\":null}]}",
		`{"favorites":null}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		p := filepath.Join(t.TempDir(), "config.json")
		os.WriteFile(p, b, 0o644)
		c1, err := Load(p)
		if err != nil {
			return
		}
		if err := Save(p, c1); err != nil {
			t.Fatal(err)
		}
		c2, err := Load(p)
		if err != nil {
			saved, _ := os.ReadFile(p)
			t.Fatalf("saved file does not load: %v\n%s", err, saved)
		}
		j1, _ := json.Marshal(c1.Favorites)
		j2, _ := json.Marshal(c2.Favorites)
		if string(j1) != string(j2) || len(c1.skippedFavs) != len(c2.skippedFavs) {
			saved, _ := os.ReadFile(p)
			t.Fatalf("round trip changed favorites:\n%s\n%s\nskipped %d → %d\n%s", j1, j2, len(c1.skippedFavs), len(c2.skippedFavs), saved)
		}
	})
}
