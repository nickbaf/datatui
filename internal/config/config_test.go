package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPathFromEnv(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.json")
	t.Setenv(EnvPath, p)
	if got, err := Path(); err != nil || got != p {
		t.Fatalf("Path = %q, %v", got, err)
	}
	t.Setenv(EnvPath, "")
	if got, err := Path(); err == nil && !strings.HasSuffix(got, filepath.Join("datatui", "config.json")) {
		t.Fatalf("default path %q", got)
	}
}

func TestLoadSaveRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "dir", "config.json")
	c, err := Load(p)
	if err != nil || !c.Roles.Empty() {
		t.Fatalf("missing file: %+v %v", c, err)
	}
	c.Roles = Roles{Level: []string{"sev", "log.sev"}, Msg: []string{"text2"}}
	if err := Save(p, c); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), `"roles"`) || !strings.Contains(string(b), `"time": []`) {
		t.Errorf("file:\n%s", b)
	}
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Roles.Level, []string{"sev", "log.sev"}) || len(got.Roles.Time) != 0 || !slices.Equal(got.Roles.Msg, []string{"text2"}) {
		t.Fatalf("round trip %+v", got.Roles)
	}
	// No temporary files are left behind.
	ents, _ := os.ReadDir(filepath.Dir(p))
	if len(ents) != 1 {
		t.Errorf("dir has %d entries", len(ents))
	}
}

func TestUnknownKeysKept(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(p, []byte(`{"theme":"dark","roles":{"level":["a"," ",""]}}`), 0o644)
	c, err := Load(p)
	if err != nil || !slices.Equal(c.Roles.Level, []string{"a"}) {
		t.Fatalf("%+v %v", c, err)
	}
	c.Roles.Time = []string{"when"}
	if err := Save(p, c); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), `"theme": "dark"`) || !strings.Contains(string(b), `"when"`) {
		t.Errorf("file:\n%s", b)
	}
}

func TestCorruptConfig(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"garbage":    "{not json",
		"array":      `[1,2]`,
		"bad roles":  `{"roles":{"level":"sev"}}`,
		"roles null": `{"roles":7}`,
		"binary":     "\x00\xff\xfe",
	} {
		p := filepath.Join(dir, strings.ReplaceAll(name, " ", "_")+".json")
		os.WriteFile(p, []byte(body), 0o644)
		c, err := Load(p)
		if err == nil {
			t.Errorf("%s: no error", name)
		}
		if !c.Roles.Empty() {
			t.Errorf("%s: roles %+v", name, c.Roles)
		}
		if !strings.Contains(err.Error(), p) {
			t.Errorf("%s: error does not name the file: %v", name, err)
		}
	}
	// Empty file and a directory in the way.
	p := filepath.Join(dir, "empty.json")
	os.WriteFile(p, nil, 0o644)
	if _, err := Load(p); err != nil {
		t.Errorf("empty file: %v", err)
	}
	if _, err := Load(dir); err == nil {
		t.Error("directory: no error")
	}
	if err := Save(filepath.Join(p, "x.json"), Config{}); err == nil {
		t.Error("save under a file: no error")
	}
}

func TestSplitKeys(t *testing.T) {
	if got := SplitKeys(" sev, ,log.sev,"); !slices.Equal(got, []string{"sev", "log.sev"}) {
		t.Fatalf("%q", got)
	}
	if SplitKeys("") != nil {
		t.Fatal("empty")
	}
}
