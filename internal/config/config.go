// Package config reads and writes datatui's settings file: a small JSON
// document at os.UserConfigDir()/datatui/config.json, or at the path in the
// DATATUI_CONFIG environment variable. It holds the field roles and the
// favorites.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// EnvPath names the environment variable that overrides the file's path.
const EnvPath = "DATATUI_CONFIG"

// Roles lists, per role, the keys preferred for it (see parse.SetRoleKeys).
type Roles struct {
	Level []string `json:"level"`
	Time  []string `json:"time"`
	Msg   []string `json:"msg"`
}

// Empty reports whether no role has a preferred key.
func (r Roles) Empty() bool { return len(r.Level) == 0 && len(r.Time) == 0 && len(r.Msg) == 0 }

// Config is the settings file. Keys this version does not know are kept
// when the file is saved again.
type Config struct {
	Roles     Roles
	Favorites []Favorite
	// Warnings lists favorites that were skipped while loading (an unknown
	// kind, no name…). They stay in the file but are not offered.
	Warnings []string

	skippedFavs []json.RawMessage // kept as read, written back after Favorites
	hadFavs     bool              // the file had a "favorites" key
	other       map[string]json.RawMessage
}

// Path returns where the settings file lives.
func Path() (string, error) {
	if p := strings.TrimSpace(os.Getenv(EnvPath)); p != "" {
		return p, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("no config directory: %w", err)
	}
	return filepath.Join(dir, "datatui", "config.json"), nil
}

// Load reads the settings file. A missing file is not an error: it gives the
// empty configuration. A file that cannot be read or parsed gives the empty
// configuration and an error, so callers can warn and carry on.
func Load(path string) (Config, error) {
	var c Config
	b, err := readFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, fmt.Errorf("reading %s: %w", path, err)
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return c, nil
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		return c, fmt.Errorf("%s is not valid JSON: %w", path, err)
	}
	if raw, ok := top["roles"]; ok {
		var r Roles
		if err := json.Unmarshal(raw, &r); err != nil {
			return Config{}, fmt.Errorf("%s: bad \"roles\": %w", path, err)
		}
		c.Roles = Roles{Level: clean(r.Level), Time: clean(r.Time), Msg: clean(r.Msg)}
		delete(top, "roles")
	}
	if raw, ok := top["favorites"]; ok {
		favs, skipped, warns, err := loadFavorites(raw)
		if err != nil {
			return Config{}, fmt.Errorf("%s: bad \"favorites\": %w", path, err)
		}
		c.Favorites, c.skippedFavs, c.Warnings, c.hadFavs = favs, skipped, warns, true
		delete(top, "favorites")
	}
	if len(top) > 0 {
		c.other = top
	}
	return c, nil
}

// maxSize is the largest settings file Load reads.
const maxSize = 1 << 20

// readFile reads a regular file of at most maxSize bytes. Anything else (a
// FIFO or a device would block or never end) is an error.
func readFile(path string) ([]byte, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err == nil && len(b) > maxSize {
		err = fmt.Errorf("too large (over %d bytes)", maxSize)
	}
	return b, err
}

func clean(in []string) []string {
	out := []string{}
	for _, k := range in {
		if k = strings.TrimSpace(k); k != "" {
			out = append(out, k)
		}
	}
	return out
}

// Save writes the settings file atomically: to a temporary file in the same
// directory, then renamed over the old one, so a crash never leaves a half
// written file. The directory is created if needed.
func Save(path string, c Config) error {
	top := map[string]any{}
	for k, v := range c.other {
		top[k] = v
	}
	nz := func(s []string) []string {
		if s == nil {
			return []string{}
		}
		return s
	}
	top["roles"] = Roles{Level: nz(c.Roles.Level), Time: nz(c.Roles.Time), Msg: nz(c.Roles.Msg)}
	if len(c.Favorites) > 0 || len(c.skippedFavs) > 0 || c.hadFavs {
		favs := make([]any, 0, len(c.Favorites)+len(c.skippedFavs))
		for _, f := range c.Favorites {
			favs = append(favs, f)
		}
		for _, r := range c.skippedFavs {
			favs = append(favs, r)
		}
		top["favorites"] = favs
	}
	b, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	// Write through a symlink (a config kept with dotfiles, say) to the
	// file it points to, rather than replacing the link.
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	} else if fi, lerr := os.Lstat(path); lerr == nil && fi.Mode()&fs.ModeSymlink != 0 {
		// A dangling link: write to where it points.
		if dest, rerr := os.Readlink(path); rerr == nil {
			if !filepath.IsAbs(dest) {
				dest = filepath.Join(filepath.Dir(path), dest)
			}
			path = dest
		}
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".config-*.json")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(b)
	if serr := f.Sync(); err == nil {
		err = serr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("saving %s: %w", path, err)
	}
	return nil
}

// SplitKeys splits a comma-separated list of keys, dropping empty ones.
func SplitKeys(s string) []string {
	var out []string
	for _, k := range strings.Split(s, ",") {
		if k = strings.TrimSpace(k); k != "" {
			out = append(out, k)
		}
	}
	return out
}
