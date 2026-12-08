package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Saving through a symlinked config (dotfile managers do this) must update
// the file it points to and keep the link.
func TestSaveKeepsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "dotfiles", "datatui.json")
	os.MkdirAll(filepath.Dir(target), 0o755)
	os.WriteFile(target, []byte(`{"theme":"dark"}`), 0o644)
	link := filepath.Join(dir, "config", "config.json")
	os.MkdirAll(filepath.Dir(link), 0o755)
	if err := os.Symlink(target, link); err != nil {
		t.Skip(err)
	}
	c, err := Load(link)
	if err != nil {
		t.Fatal(err)
	}
	c.Roles.Level = []string{"sev"}
	if err := Save(link, c); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(link)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink replaced by a regular file (%v)", err)
	}
	c, err = Load(target)
	if err != nil || !slices.Equal(c.Roles.Level, []string{"sev"}) {
		t.Fatalf("target not updated: %+v %v", c, err)
	}
	if b, _ := os.ReadFile(target); !strings.Contains(string(b), "dark") {
		t.Fatalf("other keys lost:\n%s", b)
	}
}

// A config path that is not a regular file (a FIFO, /dev/zero...) must not
// hang or exhaust memory at startup; neither must a huge file.
func TestLoadNotRegularOrHuge(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "fifo.json")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Skip(err)
	}
	done := make(chan error, 1)
	go func() { _, err := Load(fifo); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("fifo: no error")
		}
	case <-time.After(2 * time.Second):
		// Unblock the reader so the test can end.
		if f, err := os.OpenFile(fifo, os.O_WRONLY, 0); err == nil {
			f.Close()
		}
		t.Fatal("Load blocked on a FIFO")
	}
	huge := filepath.Join(dir, "huge.json")
	f, _ := os.Create(huge)
	f.Truncate(64 << 20)
	f.Close()
	if _, err := Load(huge); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("huge file: %v", err)
	}
}

// A link to a file that does not exist yet creates that file.
func TestSaveDanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "config.json")
	if err := os.Symlink("real.json", link); err != nil {
		t.Skip(err)
	}
	if err := Save(link, Config{Roles: Roles{Msg: []string{"text2"}}}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("link replaced")
	}
	if c, err := Load(filepath.Join(dir, "real.json")); err != nil || !slices.Equal(c.Roles.Msg, []string{"text2"}) {
		t.Fatalf("%+v %v", c, err)
	}
}
