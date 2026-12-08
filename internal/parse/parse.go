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

func (l Level) Short() string {
	if int(l) >= len(levelNames) {
		return ""
	}
	return levelNames[l]
}

// lower writes the ASCII lower-case form of s into b and returns it, or
// returns nil if s does not fit.
func lower(b *[16]byte, s string) []byte {
	if len(s) > len(b) {
		return nil
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b[i] = c
	}
	return b[:len(s)]
}

// ParseLevel maps the many spellings of a level to a Level. It knows the
// usual names and abbreviations (log4j, zap, slog, serilog, syslog, GCP,
// java.util.logging, glog letters), the numeric levels of pino/bunyan
// (10..60) and syslog (0..7), and slog offsets such as "INFO+2". It does
// not allocate.
func ParseLevel(s string) Level {
	s = strings.TrimSpace(s)
	var buf [16]byte
	k := lower(&buf, s)
	if len(k) == 0 {
		return LevelNone
	}
	// slog style offsets: "INFO+2", "DEBUG-4".
	for j := 1; j < len(k)-1; j++ {
		if k[j] == '+' || k[j] == '-' {
			if isDigits(string(k[j+1:])) {
				k = k[:j]
			}
			break
		}
	}
	switch string(k) {
	case "trace", "trc", "verbose", "vrb", "finer", "finest", "10":
		return LevelTrace
	case "debug", "dbg", "d", "fine", "20", "7":
		return LevelDebug
	case "info", "inf", "i", "information", "informational", "notice", "30", "6", "5":
		return LevelInfo
	case "warn", "warning", "wrn", "w", "40", "4":
		return LevelWarn
	case "error", "err", "e", "eror", "severe", "50", "3":
		return LevelError
	case "fatal", "ftl", "f", "critical", "crit", "panic", "dpanic", "emerg", "emergency", "alert", "60", "2", "1", "0":
		return LevelFatal
	}
	return LevelNone
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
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

// consumed reports whether key is the one used for time, level or message.
// Keys match case-insensitively, so every spelling of that key is hidden.
func (e *Entry) consumed(key string) bool {
	if e.tk < 0 && e.lk < 0 && e.mk < 0 {
		return false
	}
	kind, i := classify(key)
	switch kind {
	case keyTime:
		return i == e.tk
	case keyLevel:
		return i == e.lk
	case keyMsg:
		return i == e.mk
	}
	return false
}

// EachField calls fn for every field except the ones used as time, level and
// message, in line order, until fn returns false. The key may only be
// retained if copied (nested keys are reused).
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

// Get returns a field by key. If a key occurs more than once the first one
// wins. A few names are special and win over a field of the same name when
// the entry has that value: level/lvl (the parsed level), msg/message (the
// message), source/src (where the line came from) and time (the time read
// from the line; arrival time does not count, so has:time finds lines
// without a timestamp).
func (e *Entry) Get(key string) (string, bool) {
	switch key {
	case "level", "lvl":
		if e.Level != LevelNone {
			return e.Level.Name(), true
		}
	case "msg", "message":
		// mk >= 0: the line has a message field, even if it is empty.
		if e.Msg != "" || e.mk >= 0 {
			return e.Msg, true
		}
	case "source", "src":
		if e.Source != "" {
			return e.Source, true
		}
	case "time":
		if e.HasTime {
			return e.Time.Format(time.RFC3339Nano), true
		}
	}
	switch e.Format {
	case FormatJSON:
		if e.consumed(key) {
			return "", false
		}
		v, esc, ok := findJSON(e.Raw[e.jsonAt:], key)
		if esc {
			v = unescape(v)
		}
		return v, ok
	case FormatLogfmt:
		if e.consumed(key) {
			return "", false
		}
		// Walk directly (not via EachField) so the callback stays on the
		// stack and a lookup does not allocate.
		var val string
		esc, found := false, false
		walkLogfmt(strings.TrimLeft(e.Raw, " \t"), func(k, v string, escaped bool) bool {
			if k == key {
				val, esc, found = v, escaped, true
				return false
			}
			return true
		})
		if esc {
			val = unescape(val)
		}
		return val, found
	}
	return "", false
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
	timeKeys  = []string{"time", "ts", "timestamp", "@timestamp", "t", "datetime", "date", "eventTime", "logtime", "timeMillis", "asctime", "time_local", "@t"}
	levelKeys = []string{"level", "lvl", "severity", "loglevel", "log.level", "levelname", "@level", "status_level", "level_name", "severity_text", "severityText", "@l"}
	msgKeys   = []string{"msg", "message", "@message", "event", "text", "log", "body", "@m", "@mt"}
)

const (
	keyOther = iota
	keyTime
	keyLevel
	keyMsg
)

type keyInfo struct{ kind, idx int8 }

// keyTable maps the lower-case form of every special key to its list and
// index, so a key is classified with one lookup.
var keyTable = func() map[string]keyInfo {
	m := map[string]keyInfo{}
	for kind, set := range [...][]string{keyTime: timeKeys, keyLevel: levelKeys, keyMsg: msgKeys} {
		for i, k := range set {
			lk := strings.ToLower(k)
			if _, dup := m[lk]; !dup {
				m[lk] = keyInfo{int8(kind), int8(i)}
			}
		}
	}
	return m
}()

func classify(k string) (int8, int8) {
	var buf [16]byte
	b := lower(&buf, k)
	if len(b) == 0 {
		return keyOther, -1
	}
	if ki, ok := keyTable[string(b)]; ok {
		return ki.kind, ki.idx
	}
	return keyOther, -1
}

// Parse parses a single line. arrival is used when the line has no timestamp.
func Parse(raw, source string, arrival time.Time) *Entry {
	line := strings.TrimRight(raw, "\r\n")
	e := &Entry{Raw: line, Source: source, Time: arrival, jsonAt: -1, tk: -1, lk: -1, mk: -1}
	trimmed := strings.TrimLeft(line, " \t")
	lead := len(line) - len(trimmed)

	// JSON object, possibly with a prefix (e.g. "2024-01-01T.. stdout F {...}").
	if i := strings.IndexByte(trimmed, '{'); i >= 0 && strings.HasSuffix(strings.TrimRight(trimmed, " \t\r\n"), "}") {
		if walkJSON(trimmed[i:], e.sniff) {
			e.Format = FormatJSON
			e.jsonAt = int32(lead + i)
			if i > 0 {
				e.plain(trimmed[:i], true)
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

	e.Format = FormatPlain
	e.plain(trimmed, false)
	return e
}

// plain reads a leading timestamp and a level word from text and keeps the
// rest as the message. For the text in front of a JSON object it only fills
// in what the object did not have. The stream/tag words container runtimes
// add ("stdout F") are dropped in front of an object and, in plain lines,
// after a leading timestamp (CRI log files).
func (e *Entry) plain(text string, prefix bool) {
	msg := text
	t, n, ok := leadingTime(msg)
	if ok {
		msg = strings.TrimLeft(msg[n:], " \t")
	}
	if prefix {
		msg = stripStream(msg, false)
	} else if ok {
		msg = stripStream(msg, true)
	}
	if !ok {
		// Access logs put the time after the client address.
		t, ok = accessLogTime(msg)
	}
	if ok && !e.HasTime {
		e.Time, e.HasTime = t, true
	}
	if l, kt, n, ok := klogHeader(msg, e.Time.Year()); ok {
		if !e.HasTime {
			e.Time, e.HasTime = kt, true
		}
		if e.Level == LevelNone {
			e.Level = l
		}
		msg = msg[n:]
	} else {
		msg = e.levelWord(msg)
	}
	if !prefix {
		e.Msg = msg
	} else if e.mk < 0 {
		e.Msg = strings.TrimRight(msg, " \t")
	}
}

// levelWord looks for a level among the first few words of msg, sets it if
// the entry has none, and returns msg without a leading level word.
func (e *Entry) levelWord(msg string) string {
	rest := msg
	for i := 0; i < 5; i++ {
		rest = strings.TrimLeft(rest, " \t")
		if rest == "" {
			break
		}
		w := rest
		if j := strings.IndexAny(rest, " \t"); j >= 0 {
			w, rest = rest[:j], rest[j:]
		} else {
			rest = ""
		}
		if l, cut := plainLevel(w); l != LevelNone {
			if e.Level == LevelNone {
				e.Level = l
			}
			if i == 0 {
				msg = strings.TrimLeft(msg[cut:], " \t:-|")
			}
			break
		}
	}
	return msg
}

// stripStream drops a leading CRI "stdout F" / "stderr P" pair. Unless
// needTag is set, a bare "stdout"/"stderr" word is dropped too.
func stripStream(s string, needTag bool) string {
	w, rest, _ := strings.Cut(s, " ")
	if w != "stdout" && w != "stderr" {
		return s
	}
	rest = strings.TrimLeft(rest, " ")
	if tag, after, _ := strings.Cut(rest, " "); tag == "F" || tag == "P" {
		return strings.TrimLeft(after, " ")
	}
	if needTag {
		return s
	}
	return rest
}

// klogHeader reads a klog/glog header ("I0102 15:04:05.000000 1234
// main.go:12] msg"), as written by Kubernetes components. It returns the
// level, the time (in year, which the header leaves out) and the length of
// the header including the space after "]".
func klogHeader(s string, year int) (Level, time.Time, int, bool) {
	// "Lmmdd hh:mm:ss" is fixed width.
	if len(s) < 16 || s[5] != ' ' || s[8] != ':' || s[11] != ':' {
		return LevelNone, time.Time{}, 0, false
	}
	var l Level
	switch s[0] {
	case 'I':
		l = LevelInfo
	case 'W':
		l = LevelWarn
	case 'E':
		l = LevelError
	case 'F':
		l = LevelFatal
	default:
		return LevelNone, time.Time{}, 0, false
	}
	num := func(i int) int {
		a, b := s[i], s[i+1]
		if a < '0' || a > '9' || b < '0' || b > '9' {
			return -1
		}
		return int(a-'0')*10 + int(b-'0')
	}
	mon, day, hh, mm, ss := num(1), num(3), num(6), num(9), num(12)
	if mon < 1 || mon > 12 || day < 1 || day > 31 || hh < 0 || hh > 23 || mm < 0 || mm > 59 || ss < 0 || ss > 59 {
		return LevelNone, time.Time{}, 0, false
	}
	i, nsec := 14, 0
	if s[i] == '.' {
		i++
		digits := 0
		for ; i < len(s) && s[i] >= '0' && s[i] <= '9'; i++ {
			if digits < 9 {
				nsec = nsec*10 + int(s[i]-'0')
				digits++
			}
		}
		if digits == 0 {
			return LevelNone, time.Time{}, 0, false
		}
		for ; digits < 9; digits++ {
			nsec *= 10
		}
	}
	// Spaces, the thread id, a space, then "file:line]".
	j := i
	for j < len(s) && s[j] == ' ' {
		j++
	}
	if j == i {
		return LevelNone, time.Time{}, 0, false
	}
	k := j
	for k < len(s) && s[k] >= '0' && s[k] <= '9' {
		k++
	}
	if k == j || k >= len(s) || s[k] != ' ' {
		return LevelNone, time.Time{}, 0, false
	}
	k++
	end := strings.IndexByte(s[k:], ']')
	if end <= 0 || strings.ContainsAny(s[k:k+end], " \t") {
		return LevelNone, time.Time{}, 0, false
	}
	n := k + end + 1
	if n < len(s) && s[n] == ' ' {
		n++
	}
	if year <= 1 {
		year = time.Now().Year()
	}
	t := time.Date(year, time.Month(mon), day, hh, mm, ss, nsec, time.UTC)
	if t.Day() != day {
		return LevelNone, time.Time{}, 0, false // no such day, e.g. 0231
	}
	return l, t, n, true
}

// accessLogTime finds the "[02/Jan/2006:15:04:05 -0700]" time of an
// Apache/nginx access log line, which comes after the client address and
// user fields.
func accessLogTime(s string) (time.Time, bool) {
	const n = len("[02/Jan/2006:15:04:05 -0700]")
	i := strings.IndexByte(s, '[')
	if i <= 0 || i > 64 || len(s)-i < n {
		return time.Time{}, false
	}
	c := s[i : i+n]
	if c[3] != '/' || c[7] != '/' || c[12] != ':' || c[21] != ' ' || c[n-1] != ']' || (c[22] != '+' && c[22] != '-') {
		return time.Time{}, false
	}
	t, err := time.Parse("02/Jan/2006:15:04:05 -0700", c[1:n-1])
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// coreLevels are level words common enough to trust in any case; other
// spellings in plain text must be upper case or decorated ("[crit]",
// "notice:") to count, so ordinary words in a message are not mistaken for
// levels.
func coreLevel(w string) bool {
	switch strings.ToLower(w) {
	case "trace", "debug", "info", "warn", "warning", "error", "fatal", "critical", "panic":
		return true
	}
	return false
}

// plainLevel reads a level from one word of plain text. It also returns how
// many bytes at the start of w to drop when the word leads the message.
// Besides bare and decorated level words it knows Python's
// "WARNING:logger:msg", Laravel's "env.ERROR:" and Apache's "[core:error]".
func plainLevel(w string) (Level, int) {
	// Python basicConfig: "LEVEL:logger:message", all one word.
	if c := strings.IndexByte(w, ':'); c > 1 && c < len(w)-1 && c <= 16 {
		if l := upperLevel(w[:c]); l != LevelNone {
			return l, c + 1
		}
	}
	lw := strings.Trim(w, "[]():|<>,")
	if len(lw) <= 1 || len(lw) > 32 || isDigits(lw) {
		return LevelNone, 0
	}
	if l := ParseLevel(lw); l != LevelNone {
		if len(lw) != len(w) || lw == strings.ToUpper(lw) || coreLevel(lw) {
			return l, len(w)
		}
		return LevelNone, 0
	}
	// Apache 2.4 error log: "[module:level]".
	if c := strings.LastIndexByte(lw, ':'); c >= 0 && w[0] == '[' && w[len(w)-1] == ']' {
		if l := wordLevel(lw[c+1:]); l != LevelNone {
			return l, len(w)
		}
	}
	// Laravel/Monolog: "local.ERROR:".
	if d := strings.LastIndexByte(lw, '.'); d > 0 {
		if l := upperLevel(lw[d+1:]); l != LevelNone {
			return l, len(w)
		}
	}
	return LevelNone, 0
}

// wordLevel is ParseLevel for a whole level word: single letters and
// numbers do not count.
func wordLevel(s string) Level {
	if len(s) <= 1 || isDigits(s) {
		return LevelNone
	}
	return ParseLevel(s)
}

// upperLevel is wordLevel for an upper-case word only.
func upperLevel(s string) Level {
	for i := 0; i < len(s); i++ {
		if s[i] >= 'a' && s[i] <= 'z' {
			return LevelNone
		}
	}
	return wordLevel(s)
}

// sniff picks out time, level and message while walking the fields.
func (e *Entry) sniff(k, v string, esc bool) bool {
	kind, i := classify(k)
	switch kind {
	case keyTime:
		if e.tk < 0 {
			if esc {
				v = unescape(v)
			}
			if t, ok := parseTime(v); ok {
				e.Time, e.HasTime, e.tk = t, true, i
			}
		}
	case keyLevel:
		if e.lk < 0 {
			if esc {
				v = unescape(v)
			}
			if l := ParseLevel(v); l != LevelNone {
				e.Level, e.lk = l, i
			}
		}
	case keyMsg:
		if e.mk < 0 {
			if esc {
				v = unescape(v)
			}
			// Docker's json-file driver keeps the newline in "log".
			e.Msg, e.mk = strings.TrimRight(v, "\r\n"), i
		}
	}
	return true
}

type timeLayout struct {
	layout string
	words  int  // space-separated words in the layout
	alpha  bool // starts with a letter (month or weekday name)
	// Shape hints used to skip layouts that cannot match without calling
	// time.Parse (whose failures allocate).
	lastZone byte // 'A': last word is a zone name, '+': a numeric offset
	zone     int8 // 1: the last word has a zone after the time, -1: none
	noColon  bool // date only
	local    bool // no zone in the layout: read in time.Local
}

func newLayout(l string) timeLayout {
	words := strings.Fields(l)
	last := words[len(words)-1]
	tl := timeLayout{layout: l, words: len(words), alpha: l[0] >= 'A' && l[0] <= 'Z', noColon: !strings.Contains(l, ":")}
	tl.local = !strings.Contains(l, "MST") && !strings.Contains(l, "-0700") && !strings.Contains(l, "Z07")
	switch {
	case last == "MST":
		tl.lastZone = 'A'
	case last == "-0700":
		tl.lastZone = '+'
	case strings.Contains(last, "Z07"):
		tl.zone = 1
	case strings.Contains(last, "05"):
		tl.zone = -1
	}
	return tl
}

// fits reports whether s could be in layout l.
func (l *timeLayout) fits(s string) bool {
	if !l.alpha {
		// Numeric layouts start with fixed-width fields: separators must line up.
		for i := 0; i < len(l.layout) && i < 11; i++ {
			switch c := l.layout[i]; c {
			case '-', '/', ':', ' ', 'T':
				if i >= len(s) || s[i] != c {
					return false
				}
			}
		}
	}
	if l.noColon {
		return strings.IndexByte(s, ':') < 0
	}
	last := s[strings.LastIndexByte(s, ' ')+1:]
	if last == "" {
		return false
	}
	switch l.lastZone {
	case 'A':
		// Zone abbreviations are short and upper case (UTC, CEST, +03).
		if c := last[0]; len(last) > 5 || !(c >= 'A' && c <= 'Z' || c == '+' || c == '-') {
			return false
		}
	case '+':
		if last[0] != '+' && last[0] != '-' {
			return false
		}
	}
	if l.zone != 0 {
		c := strings.IndexByte(last, ':')
		if c < 0 {
			return false
		}
		if strings.ContainsAny(last[c:], "Zz+-") != (l.zone == 1) {
			return false
		}
	}
	return true
}

// timeLayouts are tried longest first, so "2024-05-01 10:00:00" is not read
// as just a date. Layouts without a zone are read in local time, the same
// way the table shows times and time filters are read, so a time copied from
// a line filters that line and the time column matches the text. Fractional seconds
// are accepted after the seconds field by every layout.
var timeLayouts = func() []timeLayout {
	ls := []string{
		time.RFC1123Z,
		time.RFC1123,
		time.UnixDate,
		time.RubyDate,
		time.ANSIC,
		"2006-01-02 15:04:05.999999999 -0700 MST", // Go's time.Time.String
		"2006-01-02 15:04:05.999999999 -0700",
		"2006-01-02T15:04:05.999999999 -0700",
		time.Stamp, // syslog
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999Z0700",
		"2006-01-02 15:04:05.999999999",
		"2006/01/02 15:04:05.999999999",
		"02/Jan/2006:15:04:05 -0700", // Apache / nginx access logs
		time.RFC3339Nano,
		"2006-01-02T15:04:05.999999999Z0700",
		"2006-01-02T15:04:05.999999999",
		"2006-01-02",
	}
	out := make([]timeLayout, len(ls))
	for i, l := range ls {
		out[i] = newLayout(l)
	}
	return out
}()

// parseTime reads a timestamp field value: an epoch number or one of the
// known layouts.
func parseTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 64 {
		return time.Time{}, false
	}
	c := s[0]
	if c >= '0' && c <= '9' && strings.Trim(s, "0123456789.eE+") == "" {
		return parseEpoch(s)
	}
	words := countWords(s)
	for i := range timeLayouts {
		if l := &timeLayouts[i]; l.words == words {
			if t, ok := tryLayout(s, l); ok {
				// Year 1 is Go's zero time, a placeholder for "no time";
				// treat it as missing so the arrival time is used.
				if t.Year() <= 1 {
					return time.Time{}, false
				}
				return t, true
			}
		}
	}
	return time.Time{}, false
}

func countWords(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] != ' ' && (i == 0 || s[i-1] == ' ') {
			n++
		}
	}
	return n
}

// tryLayout parses s with one layout, after cheap checks that rule out most
// text without calling time.Parse.
func tryLayout(s string, l *timeLayout) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	c := s[0]
	if alpha := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z'); alpha != l.alpha {
		return time.Time{}, false
	}
	if !l.alpha && (c < '0' || c > '9') {
		return time.Time{}, false
	}
	if !strings.ContainsAny(s, "0123456789") || !l.fits(s) {
		return time.Time{}, false
	}
	var t time.Time
	var err error
	if l.local {
		t, err = time.ParseInLocation(l.layout, s, time.Local)
	} else {
		t, err = time.Parse(l.layout, s)
	}
	if err != nil {
		return time.Time{}, false
	}
	if t.Year() == 0 {
		// Layouts without a year (syslog): assume this year.
		t = t.AddDate(time.Now().Year(), 0, 0)
	}
	return t, true
}

// parseEpoch reads a Unix time in seconds, milliseconds, microseconds or
// nanoseconds, told apart by size (anything from 1973 to 2262). Integers keep
// full nanosecond precision; a fraction is a fraction of the unit.
func parseEpoch(s string) (time.Time, bool) {
	ip, frac, _ := strings.Cut(s, ".")
	if !isDigits(ip) || (frac != "" && !isDigits(frac)) || len(ip) > 19 {
		// Exponent form (1.7145576e9): float precision is all we can do.
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || f <= 1e8 || f >= 1e11 {
			return time.Time{}, false
		}
		sec := int64(f)
		return time.Unix(sec, int64((f-float64(sec))*1e9)), true
	}
	n, err := strconv.ParseInt(ip, 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	var unit, digits int64 // nanoseconds per unit, fraction digits that matter
	switch {
	case n > 1e17:
		unit, digits = 1, 0
	case n > 1e14:
		unit, digits = 1e3, 3
	case n > 1e11:
		unit, digits = 1e6, 6
	case n > 1e8:
		unit, digits = 1e9, 9
	default:
		return time.Time{}, false
	}
	perSec := 1e9 / unit
	nsec := (n % perSec) * unit
	if frac != "" && digits > 0 {
		if int64(len(frac)) > digits {
			frac = frac[:digits]
		}
		f, _ := strconv.ParseInt(frac, 10, 64)
		for i := int64(len(frac)); i < digits; i++ {
			f *= 10
		}
		nsec += f
	}
	return time.Unix(n/perSec, nsec), true
}

// leadingTime finds a timestamp at the start of a line (optionally in
// brackets) and returns it with the number of bytes it used.
func leadingTime(s string) (time.Time, int, bool) {
	// End offsets of the first few words, within the first 64 bytes. A tab
	// also ends a word (zap's console encoder separates with tabs).
	var ends [6]int
	n := 0
	for i := 0; i < len(s) && i <= 64 && n < len(ends); i++ {
		if s[i] == '\t' {
			break // a timestamp never spans a tab
		}
		if s[i] != ' ' && (i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t') {
			ends[n] = i + 1
			n++
		}
	}
	for i := range timeLayouts {
		l := &timeLayouts[i]
		if l.words > n {
			continue
		}
		end := ends[l.words-1]
		cand := strings.TrimSuffix(strings.TrimPrefix(s[:end], "["), "]")
		if t, ok := tryLayout(cand, l); ok {
			return t, end, true
		}
	}
	// A bare epoch number ("1714557600.123 msg").
	if n > 0 {
		w := strings.Trim(s[:ends[0]], "[]")
		if w != "" && w[0] >= '0' && w[0] <= '9' && strings.Trim(w, "0123456789.") == "" {
			if t, ok := parseEpoch(w); ok {
				return t, ends[0], true
			}
		}
	}
	return time.Time{}, 0, false
}
