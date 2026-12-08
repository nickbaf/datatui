package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Favorite kinds.
const (
	KindK8s     = "k8s"
	KindDocker  = "docker"
	KindFiles   = "files"
	KindCommand = "command"
)

// Kinds lists the favorite kinds this version understands.
var Kinds = []string{KindK8s, KindDocker, KindFiles, KindCommand}

// Favorite is a saved way of opening logs: a set of sources and an optional
// filter. It is one flat JSON object; "kind" says which of the other keys
// apply. Keys this version does not know are kept when the file is saved.
//
//	{"name": "api", "kind": "k8s", "context": "prod", "namespace": "payments",
//	 "selector": "app=api", "filter": "level>=warn"}
type Favorite struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Filter string `json:"filter,omitempty"`

	// k8s
	Context       string   `json:"context,omitempty"`
	Namespace     string   `json:"namespace,omitempty"`
	AllNamespaces bool     `json:"allNamespaces,omitempty"`
	Selector      string   `json:"selector,omitempty"`
	PodRegex      string   `json:"podRegex,omitempty"`
	Pods          []string `json:"pods,omitempty"`
	Container     string   `json:"container,omitempty"`

	// k8s and docker. Since is a duration such as "10m"; "0" means all
	// history and "" the default (10m). Tail is the number of lines per
	// container to start with (nil = the default).
	Since string `json:"since,omitempty"`
	Tail  *int64 `json:"tail,omitempty"`

	// docker: container names or ids (empty = every running container).
	Containers []string `json:"containers,omitempty"`

	// files
	Paths  []string `json:"paths,omitempty"`
	Follow bool     `json:"follow,omitempty"`

	// command: a shell command line (run with sh -c, or cmd /c on
	// Windows), or an argv run directly. Its output is read as logs.
	Command string   `json:"command,omitempty"`
	Argv    []string `json:"argv,omitempty"`

	extra map[string]json.RawMessage // keys this version does not know
}

// knownFavoriteKeys are the JSON keys of Favorite's fields, lower-cased:
// encoding/json matches keys to fields without regard to case, so any
// spelling of these ("podregex", "Paths") is a field, not an unknown key.
var knownFavoriteKeys = map[string]bool{
	"name": true, "kind": true, "filter": true, "context": true, "namespace": true,
	"allnamespaces": true, "selector": true, "podregex": true, "pods": true,
	"container": true, "since": true, "tail": true, "containers": true,
	"paths": true, "follow": true, "command": true, "argv": true,
}

func knownFavoriteKey(k string) bool {
	if knownFavoriteKeys[strings.ToLower(k)] {
		return true
	}
	for known := range knownFavoriteKeys {
		if strings.EqualFold(k, known) { // Unicode folding, as encoding/json does ("ſince")
			return true
		}
	}
	return false
}

// favoriteFields has Favorite's fields without its methods, for plain JSON.
type favoriteFields Favorite

// MarshalJSON writes the known fields plus any unknown keys read earlier.
func (f Favorite) MarshalJSON() ([]byte, error) {
	b, err := json.Marshal(favoriteFields(f))
	if err != nil || len(f.extra) == 0 {
		return b, err
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		return nil, err
	}
	for k, v := range f.extra {
		if !knownFavoriteKey(k) {
			top[k] = v
		}
	}
	return json.Marshal(top)
}

// UnmarshalJSON reads the known fields and keeps the others.
func (f *Favorite) UnmarshalJSON(b []byte) error {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		return err
	}
	if top == nil {
		return errors.New("not an object")
	}
	var ff favoriteFields
	if err := json.Unmarshal(b, &ff); err != nil {
		return err
	}
	*f = Favorite(ff)
	for k, v := range top {
		if !knownFavoriteKey(k) {
			if f.extra == nil {
				f.extra = map[string]json.RawMessage{}
			}
			f.extra[k] = v
		}
	}
	return nil
}

// MaxNameLen is the longest favorite name, in characters.
const MaxNameLen = 64

// SanitizeName makes s usable as a favorite name: control characters are
// dropped, runs of spaces become one space, a leading "@" (the command line
// spelling) is removed, the ends are trimmed and the length is capped. The
// result may be empty, which is not a valid name.
func SanitizeName(s string) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	var b strings.Builder
	space := false
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			space = true
			continue
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(r)
	}
	out := strings.TrimLeft(b.String(), "@ ")
	if utf8.RuneCountInString(out) > MaxNameLen {
		out = strings.TrimSpace(string([]rune(out)[:MaxNameLen]))
	}
	return out
}

// SameName reports whether two favorite names are the same. Names are
// compared without regard to case, so "API" and "api" cannot both exist.
func SameName(a, b string) bool { return strings.EqualFold(a, b) }

// Validate checks a favorite and cleans what can be cleaned (the name,
// empty list entries). It returns an error for a favorite that cannot be
// used: no name, an unknown kind, or no files or command where they are
// required.
func (f *Favorite) Validate() error {
	f.Name = SanitizeName(f.Name)
	if f.Name == "" {
		return errors.New("no name")
	}
	f.Pods, f.Containers, f.Paths = clean(f.Pods), clean(f.Containers), clean(f.Paths)
	switch f.Kind {
	case KindK8s, KindDocker:
	case KindFiles:
		if len(f.Paths) == 0 {
			return errors.New("no paths")
		}
	case KindCommand:
		if strings.TrimSpace(f.Command) == "" && len(clean(f.Argv)) == 0 {
			return errors.New("no command or argv")
		}
	default:
		return fmt.Errorf("unknown kind %q", f.Kind)
	}
	return nil
}

// loadFavorites reads the "favorites" array. Entries that cannot be used
// are skipped with a warning but kept in raw, so saving the file again does
// not lose what a newer version (or a hand edit) put there.
func loadFavorites(raw json.RawMessage) (favs []Favorite, skipped []json.RawMessage, warns []string, err error) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil, nil, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, nil, nil, err
	}
	for i, it := range items {
		if t := bytes.TrimSpace(it); len(t) == 0 || t[0] != '{' {
			skipped = append(skipped, it)
			warns = append(warns, fmt.Sprintf("favorite %d skipped: not an object", i+1))
			continue
		}
		var f Favorite
		if err := json.Unmarshal(it, &f); err != nil {
			skipped = append(skipped, it)
			warns = append(warns, fmt.Sprintf("favorite %d skipped: %v", i+1, err))
			continue
		}
		label := SanitizeName(f.Name)
		if label == "" {
			label = fmt.Sprintf("%d", i+1)
		}
		if err := f.Validate(); err != nil {
			skipped = append(skipped, it)
			warns = append(warns, fmt.Sprintf("favorite %q skipped: %v", label, err))
			continue
		}
		if dup := indexOf(favs, f.Name); dup >= 0 {
			skipped = append(skipped, it)
			warns = append(warns, fmt.Sprintf("favorite %q skipped: the name is used twice", label))
			continue
		}
		favs = append(favs, f)
	}
	return favs, skipped, warns, nil
}

func indexOf(favs []Favorite, name string) int {
	for i, f := range favs {
		if SameName(f.Name, name) {
			return i
		}
	}
	return -1
}

// Favorite returns the favorite with this name (see SameName).
func (c *Config) Favorite(name string) (Favorite, bool) {
	if i := indexOf(c.Favorites, SanitizeName(name)); i >= 0 {
		return c.Favorites[i], true
	}
	return Favorite{}, false
}

// PutFavorite adds f, or replaces the favorite with the same name in place.
// It reports whether one was replaced.
func (c *Config) PutFavorite(f Favorite) (replaced bool, err error) {
	if err := f.Validate(); err != nil {
		return false, err
	}
	if i := indexOf(c.Favorites, f.Name); i >= 0 {
		f.extra = c.Favorites[i].extra
		c.Favorites[i] = f
		return true, nil
	}
	c.Favorites = append(c.Favorites, f)
	return false, nil
}

// RemoveFavorite deletes the favorite with this name and reports whether
// there was one.
func (c *Config) RemoveFavorite(name string) bool {
	i := indexOf(c.Favorites, SanitizeName(name))
	if i < 0 {
		return false
	}
	c.Favorites = append(c.Favorites[:i:i], c.Favorites[i+1:]...)
	return true
}

// RenameFavorite gives a favorite a new name, which must not be taken by
// another one.
func (c *Config) RenameFavorite(old, name string) error {
	i := indexOf(c.Favorites, SanitizeName(old))
	if i < 0 {
		return fmt.Errorf("no favorite named %q", old)
	}
	name = SanitizeName(name)
	if name == "" {
		return errors.New("the name is empty")
	}
	if j := indexOf(c.Favorites, name); j >= 0 && j != i {
		return fmt.Errorf("a favorite named %q already exists", c.Favorites[j].Name)
	}
	c.Favorites[i].Name = name
	return nil
}

// Update loads the settings file, lets change modify it and saves it. A
// file that cannot be read is left alone (its other settings would be
// lost) and its error returned; so is an error from change. Callers in one
// process must serialize calls themselves.
func Update(path string, change func(c *Config) error) (Config, error) {
	c, err := Load(path)
	if err != nil {
		return c, err
	}
	if err := change(&c); err != nil {
		return c, err
	}
	return c, Save(path, c)
}
