package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nickbaf/datatui/internal/config"
	"github.com/nickbaf/datatui/internal/parse"
	"github.com/nickbaf/datatui/internal/ui"
)

// TestMain points the config file at a temporary path so tests never read
// or write the user's real config.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "datatui-cfg-*")
	if err != nil {
		panic(err)
	}
	os.Setenv(config.EnvPath, filepath.Join(dir, "config.json"))
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func TestApplyRoles(t *testing.T) {
	t.Cleanup(func() { parse.SetRoleKeys(nil, nil, nil) })
	cfg := filepath.Join(t.TempDir(), "config.json")
	t.Setenv(config.EnvPath, cfg)
	if err := config.Save(cfg, config.Config{Roles: config.Roles{Level: []string{"sev"}, Msg: []string{"text2"}}}); err != nil {
		t.Fatal(err)
	}

	var o ui.Options
	applyRoles(&o, map[string]bool{}, "", "", "")
	l, tm, m := parse.RoleKeys()
	if !slices.Equal(l, []string{"sev"}) || tm != nil || !slices.Equal(m, []string{"text2"}) || o.RolesFromFlags || o.ConfigPath != cfg || o.Warning != "" {
		t.Fatalf("from config: %q %q %q %+v", l, tm, m, o)
	}

	// Flags replace the saved keys of their role, for this run only.
	o = ui.Options{}
	applyRoles(&o, map[string]bool{"level-field": true, "time-field": true}, "lvl2, log.sev", "when", "")
	l, tm, m = parse.RoleKeys()
	if !slices.Equal(l, []string{"lvl2", "log.sev"}) || !slices.Equal(tm, []string{"when"}) || !slices.Equal(m, []string{"text2"}) || !o.RolesFromFlags {
		t.Fatalf("flags: %q %q %q %+v", l, tm, m, o)
	}
	// An empty flag clears the role.
	applyRoles(&o, map[string]bool{"msg-field": true}, "", "", "")
	if _, _, m = parse.RoleKeys(); m != nil {
		t.Fatalf("empty --msg-field: %q", m)
	}

	// A corrupt file warns and is ignored.
	os.WriteFile(cfg, []byte("{"), 0o644)
	o = ui.Options{}
	applyRoles(&o, map[string]bool{}, "", "", "")
	if l, _, _ = parse.RoleKeys(); l != nil || o.Warning == "" {
		t.Fatalf("corrupt: %q warning %q", l, o.Warning)
	}
}
