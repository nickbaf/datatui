// Package parse turns raw log lines (JSON, logfmt or plain text) into
// normalized entries with a time, a level, a message and ordered fields.
package parse

import (
	"strconv"
	"strings"
	"time"
)

// Level is a normalized severity.
type Level uint8

const (
	LevelNone Level = iota
	LevelTrace
	LevelDebug
	LevelInfo
	LevelWarn
	LevelError
	LevelFatal
)

var levelNames = [...]string{"", "TRC", "DBG", "INF", "WRN", "ERR", "FTL"}

func (l Level) Short() string { return levelNames[l] }

// ParseLevel maps the many spellings of a level to a Level.
func ParseLevel(s string) Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "trace", "trc", "10":
		return LevelTrace
	case "debug", "dbg", "d", "20", "7":
		return LevelDebug
	case "info", "inf", "i", "information", "informational", "notice", "30", "6", "5":
		return LevelInfo
	case "warn", "warning", "wrn", "w", "40", "4":
		return LevelWarn
	case "error", "err", "e", "eror", "50", "3":
		return LevelError
	case "fatal", "ftl", "critical", "crit", "panic", "emerg", "alert", "dpanic", "60", "2", "1", "0":
		return LevelFatal
	}
	return LevelNone
}

// Format is how a line was recognised.
type Format uint8

const (
	FormatPlain Format = iota
	FormatJSON
	FormatLogfmt
)

// Field is one key/value pair. Nested JSON objects are flattened with dots.
type Field struct {
	Key   string
	Value string
}

// Entry is one parsed log line. Only the line itself is stored; fields are
// read from it on demand, which keeps memory close to the size of the input.
type Entry struct {
	Seq     int
	Raw     string
	Source  string
	Msg     string
	Time    time.Time
	Pattern int32 // id of the message template this entry belongs to
	jsonAt  int32 // offset of the JSON object in Raw, or -1
	HasTime bool  // Time came from the line itself, not arrival time
	Level   Level
	Format  Format
	// Which keys were used for time/level/msg (index into the key lists,
	// -1 = none) so they are not repeated as fields.
	tk, lk, mk int8
}

// JSON returns the JSON object text, or "".
func (e *Entry) JSON() string {
	if e.jsonAt < 0 || e.Format != FormatJSON {
		return ""
	}
	return e.Raw[e.jsonAt:]
}

func (e *Entry) consumed(key string) bool {
	return (e.tk >= 0 && strings.EqualFold(key, timeKeys[e.tk])) ||
		(e.lk >= 0 && strings.EqualFold(key, levelKeys[e.lk])) ||
		(e.mk >= 0 && strings.EqualFold(key, msgKeys[e.mk]))
}

// EachField calls fn for every field except the ones used as time, level and
// message. The key may only be retained if copied (nested keys are reused).
func (e *Entry) EachField(fn func(key, val string) bool) {
	visit := func(k, v string, esc bool) bool {
		if e.consumed(k) {
			return true
		}
		if esc {
			v = unescape(v)
		}
		return fn(k, v)
	}
	switch e.Format {
	case FormatJSON:
		walkJSON(e.Raw[e.jsonAt:], visit)
	case FormatLogfmt:
		walkLogfmt(strings.TrimLeft(e.Raw, " \t"), visit)
	}
}

// Fields returns all fields (allocates; use for display, not hot loops).
func (e *Entry) Fields() []Field {
	var out []Field
	e.EachField(func(k, v string) bool {
		out = append(out, Field{strings.Clone(k), v})
		return true
	})
	return out
}

// NumFields counts the fields.
func (e *Entry) NumFields() int {
	n := 0
	e.EachField(func(string, string) bool { n++; return true })
	return n
}

// Get returns a field by key. Special keys: level, msg, source, time.
func (e *Entry) Get(key string) (string, bool) {
	switch key {
	case "level", "lvl":
		return e.Level.Name(), e.Level != LevelNone
	case "msg", "message":
		return e.Msg, true
	case "source", "src":
		return e.Source, e.Source != ""
	case "time":
		return e.Time.Format(time.RFC3339Nano), true
	}
	if e.Format == FormatJSON {
		if e.consumed(key) {
			return "", false
		}
		v, esc, ok := findJSON(e.Raw[e.jsonAt:], key)
		if esc {
			v = unescape(v)
		}
		return v, ok
	}
	var val string
	found := false
	e.EachField(func(k, v string) bool {
		if k == key {
			val, found = v, true
			return false
		}
		return true
	})
	return val, found
}

// Name is the long lower-case name of a level.
func (l Level) Name() string {
	switch l {
	case LevelTrace:
		return "trace"
	case LevelDebug:
		return "debug"
	case LevelInfo:
		return "info"
	case LevelWarn:
		return "warn"
	case LevelError:
		return "error"
	case LevelFatal:
		return "fatal"
	}
	return ""
}

var (
	timeKeys  = []string{"time", "ts", "timestamp", "@timestamp", "t", "datetime", "date", "eventTime", "logtime"}
	levelKeys = []string{"level", "lvl", "severity", "loglevel", "log.level", "levelname", "@level", "status_level"}
	msgKeys   = []string{"msg", "message", "@message", "event", "text", "log", "body"}
)

func indexFold(k string, set []string) int8 {
	for i, s := range set {
		if strings.EqualFold(k, s) {
			return int8(i)
		}
	}
	return -1
}

// Parse parses a single line. arrival is used when the line has no timestamp.
func Parse(raw, source string, arrival time.Time) *Entry {
	line := strings.TrimRight(raw, "\r\n")
	e := &Entry{Raw: line, Source: source, Time: arrival, jsonAt: -1, tk: -1, lk: -1, mk: -1}
	trimmed := strings.TrimLeft(line, " \t")
	lead := len(line) - len(trimmed)

	// JSON object, possibly with a prefix (e.g. "2024-01-01T.. stdout F {...}").
	if i := strings.IndexByte(trimmed, '{'); i >= 0 && strings.HasSuffix(strings.TrimRight(trimmed, " \t"), "}") {
		obj := trimmed[i:]
		if walkJSON(obj, e.sniff) {
			e.Format = FormatJSON
			e.jsonAt = int32(lead + i)
			if !e.HasTime && i > 0 {
				if t, ok := sniffTime(strings.Fields(trimmed[:i])); ok {
					e.Time, e.HasTime = t, true
				}
			}
			return e
		}
		e.tk, e.lk, e.mk, e.Msg, e.Level, e.HasTime, e.Time = -1, -1, -1, "", LevelNone, false, arrival
	}

	if walkLogfmt(trimmed, nil) {
		e.Format = FormatLogfmt
		walkLogfmt(trimmed, e.sniff)
		return e
	}

	// Plain text: find a leading timestamp and a level word, and keep the
	// rest as the message.
	e.Format = FormatPlain
	msg := trimmed
	if t, n, ok := leadingTime(msg); ok {
		e.Time, e.HasTime = t, true
		msg = strings.TrimLeft(msg[n:], " \t")
	}
	words := strings.Fields(msg)
	if len(words) > 5 {
		words = words[:5]
	}
	for i, w := range words {
		lw := strings.Trim(w, "[]():|<>")
		if l := ParseLevel(lw); l != LevelNone && len(lw) > 1 {
			e.Level = l
			if i == 0 {
				msg = strings.TrimLeft(msg[len(w):], " \t:-|")
			}
			break
		}
	}
	e.Msg = msg
	return e
}

// leadingTime finds a timestamp at the start of a line and its length.
func leadingTime(s string) (time.Time, int, bool) {
	sp := strings.IndexByte(s, ' ')
	if sp < 0 {
		sp = len(s)
	}
	if sp > 40 {
		return time.Time{}, 0, false
	}
	// Two words first ("2024-01-02 15:04:05.000"), then one.
	if sp < len(s) {
		sp2 := strings.IndexByte(s[sp+1:], ' ')
		if sp2 > 0 && sp2 < 25 {
			two := s[:sp+1+sp2]
			if t, ok := parseTime(strings.Trim(two, "[]")); ok {
				return t, len(two), true
			}
		}
	}
	if t, ok := parseTime(strings.Trim(s[:sp], "[]")); ok {
		return t, sp, true
	}
	return time.Time{}, 0, false
}

// sniff picks out time, level and message while walking the fields.
func (e *Entry) sniff(k, v string, esc bool) bool {
	if e.tk < 0 {
		if i := indexFold(k, timeKeys); i >= 0 {
			if t, ok := parseTime(v); ok {
				e.Time, e.HasTime, e.tk = t, true, i
				return true
			}
		}
	}
	if e.lk < 0 {
		if i := indexFold(k, levelKeys); i >= 0 {
			if l := ParseLevel(v); l != LevelNone {
				e.Level, e.lk = l, i
				return true
			}
		}
	}
	if e.mk < 0 {
		if i := indexFold(k, msgKeys); i >= 0 {
			if esc {
				v = unescape(v)
			}
			e.Msg, e.mk = v, i
		}
	}
	return true
}

var timeLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02T15:04:05.999999999Z0700",
	"2006-01-02 15:04:05.999999999Z07:00",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02T15:04:05.999999999",
	"2006-01-02 15:04:05,999",
	"2006/01/02 15:04:05",
	time.RFC1123Z,
	time.RFC1123,
	"02/Jan/2006:15:04:05 -0700",
	time.StampMilli,
}

func parseTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	if c := s[0]; c >= '0' && c <= '9' && !strings.ContainsAny(s, "-/: ") {
		// Unix epoch in s, ms, us or ns.
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			switch {
			case f > 1e17:
				return time.Unix(0, int64(f)), true
			case f > 1e14:
				return time.UnixMicro(int64(f)), true
			case f > 1e11:
				return time.UnixMilli(int64(f)), true
			case f > 1e8:
				sec := int64(f)
				return time.Unix(sec, int64((f-float64(sec))*1e9)), true
			}
		}
		return time.Time{}, false
	}
	for _, l := range timeLayouts {
		if t, err := time.Parse(l, s); err == nil {
			if t.Year() == 0 {
				now := time.Now()
				t = t.AddDate(now.Year(), 0, 0)
			}
			return t, true
		}
	}
	return time.Time{}, false
}

func sniffTime(words []string) (time.Time, bool) {
	if len(words) == 0 {
		return time.Time{}, false
	}
	w0 := strings.Trim(words[0], "[]")
	if t, ok := parseTime(w0); ok {
		return t, true
	}
	if len(words) > 1 {
		if t, ok := parseTime(w0 + " " + strings.Trim(words[1], "[]")); ok {
			return t, true
		}
	}
	return time.Time{}, false
}
