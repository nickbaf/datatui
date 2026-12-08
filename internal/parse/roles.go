package parse

import (
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Role is what a field supplies to an entry: its time, level or message.
type Role uint8

const (
	RoleNone Role = iota
	RoleTime
	RoleLevel
	RoleMsg
)

// Roles lists the roles a field can be given, in menu order.
var Roles = [...]Role{RoleLevel, RoleTime, RoleMsg}

// String is the role's name as shown to users.
func (r Role) String() string {
	switch r {
	case RoleTime:
		return "time"
	case RoleLevel:
		return "level"
	case RoleMsg:
		return "message"
	}
	return ""
}

// The key kinds are the roles, so a classified key maps straight to a role.
const (
	keyOther = int8(RoleNone)
	keyTime  = int8(RoleTime)
	keyLevel = int8(RoleLevel)
	keyMsg   = int8(RoleMsg)
)

// MaxRoleKeys is how many preferred keys each role keeps; more are dropped.
const MaxRoleKeys = 32

// keyBuf is the size of the stack buffer keys are lower-cased into for a
// table lookup. Preferred keys longer than this are compared one by one.
const keyBuf = 64

type keyInfo struct{ kind, idx int8 }

type longKey struct {
	key string
	ki  keyInfo
}

// roleTable says which keys supply time, level and message. Each kind has
// one ordered list: the user's preferred keys first, then the built-in ones.
// An entry stores, per kind, the index in that list of the key it used, plus
// the id of the table, so the key can be hidden from its fields without
// storing it. Tables are immutable once registered.
type roleTable struct {
	id     uint8
	sig    string
	keys   map[string]keyInfo // ASCII lower-case key -> kind and index
	long   []longKey          // preferred keys longer than keyBuf
	maxLen int                // longest key; longer keys are never special
	custom [4]int8            // preferred keys per kind: index < custom[kind]
	names  [4][]string        // preferred keys per kind, as given
}

// Tables live in a small ring indexed by the id stored in each entry. Slot 0
// is the built-in table and is never replaced, so a zero Entry is valid.
// Every role change re-parses all stored lines, so only recent tables are in
// use; an old slot is reused only after 255 further distinct changes.
var (
	tablesMu sync.Mutex
	tables   [256]atomic.Pointer[roleTable]
	nextSlot = 1
	current  atomic.Pointer[roleTable]
)

func init() {
	rt := buildTable(nil, nil, nil)
	tables[0].Store(rt)
	current.Store(rt)
}

func tableAt(id uint8) *roleTable {
	if rt := tables[id].Load(); rt != nil {
		return rt
	}
	return tables[0].Load()
}

// normKeys trims, drops empty and duplicate (case-insensitively) keys and
// caps the list. seen holds keys already taken by an earlier role.
func normKeys(in []string, seen map[string]bool) []string {
	var out []string
	for _, k := range in {
		k = strings.TrimSpace(k)
		lk := asciiLower(k)
		if k == "" || seen[lk] || len(out) >= MaxRoleKeys {
			continue
		}
		seen[lk] = true
		out = append(out, k)
	}
	return out
}

func asciiLower(s string) string {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c >= 'A' && c <= 'Z' {
			b := []byte(s)
			for j := i; j < len(b); j++ {
				if c := b[j]; c >= 'A' && c <= 'Z' {
					b[j] = c + 'a' - 'A'
				}
			}
			return string(b)
		}
	}
	return s
}

// equalFoldASCII compares two strings ignoring ASCII case only, the same
// folding the key lookup uses.
func equalFoldASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		x, y := a[i], b[i]
		if x >= 'A' && x <= 'Z' {
			x += 'a' - 'A'
		}
		if y >= 'A' && y <= 'Z' {
			y += 'a' - 'A'
		}
		if x != y {
			return false
		}
	}
	return true
}

// buildTable makes an unregistered table. A key named for several roles
// keeps the first one, in the order level, time, message.
func buildTable(level, tim, msg []string) *roleTable {
	seen := map[string]bool{}
	rt := &roleTable{keys: map[string]keyInfo{}}
	rt.names[RoleLevel] = normKeys(level, seen)
	rt.names[RoleTime] = normKeys(tim, seen)
	rt.names[RoleMsg] = normKeys(msg, seen)
	var sig strings.Builder
	add := func(k string, ki keyInfo) {
		lk := asciiLower(k)
		if len(lk) > rt.maxLen {
			rt.maxLen = len(lk)
		}
		if len(lk) > keyBuf {
			for _, l := range rt.long {
				if l.key == lk {
					return
				}
			}
			rt.long = append(rt.long, longKey{lk, ki})
			return
		}
		if _, dup := rt.keys[lk]; !dup {
			rt.keys[lk] = ki
		}
	}
	builtin := [4][]string{RoleTime: timeKeys, RoleLevel: levelKeys, RoleMsg: msgKeys}
	// Preferred keys of every role go in before any built-in key, so naming
	// a built-in key of one role (say "level") for another role moves it.
	for _, r := range Roles {
		for i, k := range rt.names[r] {
			add(k, keyInfo{int8(r), int8(i)})
		}
		rt.custom[r] = int8(len(rt.names[r]))
		sig.WriteString(r.String())
		sig.WriteByte(0)
		for _, k := range rt.names[r] {
			sig.WriteString(asciiLower(k))
			sig.WriteByte(0)
		}
	}
	for _, r := range [...]Role{RoleTime, RoleLevel, RoleMsg} {
		for i, k := range builtin[r] {
			add(k, keyInfo{int8(r), rt.custom[r] + int8(i)})
		}
	}
	rt.sig = sig.String()
	return rt
}

// newTable builds and registers a table, reusing a registered one with the
// same keys.
func newTable(level, tim, msg []string) *roleTable {
	rt := buildTable(level, tim, msg)
	tablesMu.Lock()
	defer tablesMu.Unlock()
	for i := range tables {
		if t := tables[i].Load(); t != nil && t.sig == rt.sig {
			return t
		}
	}
	cur := current.Load()
	for nextSlot == 0 || (cur != nil && nextSlot == int(cur.id)) {
		nextSlot = (nextSlot + 1) % len(tables)
	}
	rt.id = uint8(nextSlot)
	nextSlot = (nextSlot + 1) % len(tables)
	tables[rt.id].Store(rt)
	return rt
}

// SetRoleKeys sets the keys preferred for the level, the time and the
// message of structured lines (JSON and logfmt). They are looked for before
// the built-in key lists, match case-insensitively (ASCII), and may be
// dotted paths into nested JSON objects ("log.sev"). A preferred level or
// time whose value is not a recognisable level or timestamp is ignored for
// that line, which then falls back to the built-in keys and keeps the value
// as an ordinary field. Lines parsed earlier keep the roles they were parsed
// with; re-parse them (Entry.Reparse) to apply the change. Safe for
// concurrent use with Parse.
func SetRoleKeys(level, tim, msg []string) {
	current.Store(newTable(level, tim, msg))
}

// RoleKeys returns the preferred keys set by SetRoleKeys.
func RoleKeys() (level, tim, msg []string) {
	rt := current.Load()
	return clone(rt.names[RoleLevel]), clone(rt.names[RoleTime]), clone(rt.names[RoleMsg])
}

func clone(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return append([]string(nil), s...)
}

// IsRoleKey reports whether key is one of the preferred keys of role.
func IsRoleKey(role Role, key string) bool {
	rt := current.Load()
	if role == RoleNone || int(role) >= len(rt.names) {
		return false
	}
	for _, k := range rt.names[role] {
		if equalFoldASCII(k, key) {
			return true
		}
	}
	return false
}

// classify returns the kind of key and its index in that kind's list. It
// does not allocate.
func (rt *roleTable) classify(k string) (int8, int8) {
	if len(k) == 0 || len(k) > rt.maxLen {
		return keyOther, -1
	}
	if len(k) > keyBuf {
		for _, l := range rt.long {
			if equalFoldASCII(l.key, k) {
				return l.ki.kind, l.ki.idx
			}
		}
		return keyOther, -1
	}
	var buf [keyBuf]byte
	b := buf[:len(k)]
	for i := 0; i < len(k); i++ {
		c := k[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b[i] = c
	}
	if ki, ok := rt.keys[string(b)]; ok {
		return ki.kind, ki.idx
	}
	return keyOther, -1
}

// prefer reports whether key index i of kind should replace the key the
// entry already uses (cur, -1 for none): any key beats none, and a preferred
// key beats a built-in one or a preferred key listed after it. Between
// built-in keys the first in the line wins.
func (rt *roleTable) prefer(kind, i, cur int8) bool {
	if cur < 0 {
		return true
	}
	return i < rt.custom[kind] && i < cur
}

// RoleKey returns the key in the line that supplied role (as spelled in the
// line), or "" when the value did not come from a field. It allocates; use
// it for display.
func (e *Entry) RoleKey(role Role) string {
	var want int8
	switch role {
	case RoleTime:
		want = e.tk
	case RoleLevel:
		want = e.lk
	case RoleMsg:
		want = e.mk
	default:
		return ""
	}
	if want < 0 {
		return ""
	}
	rt := tableAt(e.rv)
	found := ""
	visit := func(k, _ string, _ bool) bool {
		if kind, i := rt.classify(k); kind == int8(role) && i == want {
			found = strings.Clone(k)
			return false
		}
		return true
	}
	switch e.Format {
	case FormatJSON:
		walkJSON(e.Raw[e.jsonAt:], visit)
	case FormatLogfmt:
		walkLogfmt(strings.TrimLeft(e.Raw, " \t"), visit)
	}
	return found
}

// Reparse parses the entry's line again with the current role keys and
// returns a new entry with the same sequence number; e is not changed. The
// arrival time is not kept, so a line that loses its timestamp gets the
// time it had before.
func (e *Entry) Reparse() *Entry {
	n := Parse(e.Raw, e.Source, e.Time)
	n.Seq = e.Seq
	return n
}

// RolesCurrent reports whether the entry was parsed with the current role
// keys.
func (e *Entry) RolesCurrent() bool { return tableAt(e.rv) == current.Load() }

// ParseTime reads a timestamp value the way time fields are read: an epoch
// number or one of the known layouts.
func ParseTime(s string) (time.Time, bool) { return parseTime(s) }
