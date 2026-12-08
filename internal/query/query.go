// Package query implements the filter language:
//
//	error                 free text anywhere in the line (case-insensitive)
//	"db timeout"          quoted phrase
//	/time(out|d out)/     regular expression on the whole line
//	level:error,warn      field contains value (comma = OR)
//	user_id=42            field equals value exactly
//	latency_ms>500        numeric comparison (>, >=, <, <=)
//	level>=warn           level comparison
//	time>=2024-01-02T10:00:00Z
//	path:/^\/api/         regex on a field
//	-msg:health           any term can be negated with a leading '-'
//	has:trace_id          field exists
//	"a:b"=x               quote a key that has spaces or : = < > in it
//
// All terms must match (AND). Text and key:value are case-insensitive
// (Unicode-aware); key=value is exact. Regexes are case-insensitive unless
// they contain an upper-case letter outside an escape like \W or \p{Lu}.
// Half-typed input is forgiving: a lone "-" or "" matches everything and an
// unterminated "phrase is treated as closed. Lines without a level never
// satisfy level comparisons.
package query

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nickbaf/datatui/internal/parse"
)

// Op is a comparison operator.
type Op uint8

const (
	OpText     Op = iota // free text
	OpRegex              // /re/ on raw
	OpContains           // key:value
	OpEquals             // key=value
	OpGT
	OpGE
	OpLT
	OpLE
	OpFieldRegex // key:/re/
	OpHas        // has:key
)

// Term is one condition.
type Term struct {
	Raw    string // the text as typed, used for chips
	Neg    bool
	Key    string
	Op     Op
	Values []string // lower-cased for contains/text
	re     *regexp.Regexp
	num    float64
	tm     time.Time
	lvl    parse.Level
	kind   cmpKind
}

type cmpKind uint8

const (
	cmpNum cmpKind = iota
	cmpTime
	cmpLevel
	cmpString
)

// Query is a list of terms joined by AND.
type Query struct {
	Terms []Term
}

// Empty reports whether the query has no terms.
func (q *Query) Empty() bool { return q == nil || len(q.Terms) == 0 }

// Parse compiles the filter text.
func Parse(s string) (*Query, error) {
	q := &Query{}
	for _, tok := range tokenize(s) {
		t, err := parseTerm(tok)
		if err != nil {
			return q, err
		}
		q.Terms = append(q.Terms, t)
	}
	return q, nil
}

// tokenize splits on spaces, keeping quoted strings and /regex/ together.
func tokenize(s string) []string {
	var out []string
	var b strings.Builder
	inQ, inRe := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && (inQ || inRe) && i+1 < len(s):
			b.WriteByte(c)
			i++
			b.WriteByte(s[i])
		case c == '"' && !inRe:
			inQ = !inQ
			b.WriteByte(c)
		case c == '/' && !inQ && (inRe || b.Len() == 0 || strings.HasSuffix(b.String(), ":") || b.String() == "-"):
			inRe = !inRe
			b.WriteByte(c)
		case c == ' ' && !inQ && !inRe:
			if b.Len() > 0 {
				out = append(out, b.String())
				b.Reset()
			}
		default:
			b.WriteByte(c)
		}
	}
	if b.Len() > 0 {
		out = append(out, b.String())
	}
	return out
}

// unquote strips surrounding double quotes and resolves Go-style escapes.
// Escapes that are not valid Go are kept literally (so "C:\path" works). A
// value with an opening quote but no closing one (the user is still typing)
// is treated as if it were closed.
func unquote(s string) string {
	if len(s) == 0 || s[0] != '"' {
		return s
	}
	if len(s) >= 2 && s[len(s)-1] == '"' && !escapedAt(s, len(s)-1) {
		if u, err := strconv.Unquote(s); err == nil {
			return u
		}
		return s[1 : len(s)-1]
	}
	if u, err := strconv.Unquote(s + `"`); err == nil {
		return u
	}
	return s[1:]
}

// closingQuote returns the index of the first unescaped '"' after the
// opening one at s[0], or -1.
func closingQuote(s string) int {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			return i
		}
	}
	return -1
}

// escapedAt reports whether s[i] is preceded by an odd number of backslashes.
func escapedAt(s string, i int) bool {
	n := 0
	for j := i - 1; j >= 0 && s[j] == '\\'; j-- {
		n++
	}
	return n%2 == 1
}

func isRegexLit(s string) bool { return len(s) >= 2 && s[0] == '/' && s[len(s)-1] == '/' }

func compileRe(s string) (*regexp.Regexp, error) {
	body := s[1 : len(s)-1]
	// Smart case: case-insensitive unless the pattern has upper-case letters.
	if !hasUpperLiteral(body) {
		body = "(?i)" + body
	}
	return regexp.Compile(body)
}

// hasUpperLiteral reports whether a regex body contains an upper-case letter
// that is not part of an escape such as \D, \S, \W, \B, \pL or \p{Lu}.
func hasUpperLiteral(body string) bool {
	for i := 0; i < len(body); i++ {
		c := body[i]
		if c == '\\' && i+1 < len(body) {
			i++
			switch body[i] {
			case 'p', 'P', 'x':
				if i+1 < len(body) && body[i+1] == '{' {
					if end := strings.IndexByte(body[i:], '}'); end >= 0 {
						i += end
					}
				} else if body[i] == 'x' {
					i += 2 // \xHH
				} else {
					i++ // one-letter class like \pL
				}
			}
			continue
		}
		if c < utf8.RuneSelf {
			if c >= 'A' && c <= 'Z' {
				return true
			}
			continue
		}
		r, n := utf8.DecodeRuneInString(body[i:])
		if unicode.IsUpper(r) {
			return true
		}
		i += n - 1
	}
	return false
}

func parseTerm(tok string) (Term, error) {
	t := Term{Raw: tok}
	if strings.HasPrefix(tok, "-") && len(tok) > 1 {
		t.Neg = true
		tok = tok[1:]
	}
	if isRegexLit(tok) {
		re, err := compileRe(tok)
		if err != nil {
			return t, fmt.Errorf("bad regex %s: %w", tok, err)
		}
		t.Op, t.re = OpRegex, re
		return t, nil
	}
	// A quoted key, as in "a:b"=x or "user id":42, lets keys contain spaces
	// and operator characters.
	start, qkey := 0, ""
	if tok[0] == '"' {
		if end := closingQuote(tok); end > 0 && end+1 < len(tok) && strings.IndexByte(":=<>", tok[end+1]) >= 0 {
			start, qkey = end+1, unquote(tok[:end+1])
		}
	}
	if tok == "-" || (tok[0] == '"' && start == 0) {
		// A lone "-" or an empty phrase is a term still being typed: it
		// matches everything, negated or not.
		t.Op = OpText
		t.Values = []string{strings.ToLower(unquote(tok))}
		if tok == "-" {
			t.Values[0] = ""
		}
		if t.Values[0] == "" {
			t.Neg = false
		}
		return t, nil
	}
	// Find the first operator outside of quotes.
	idx, op, oplen := -1, OpText, 0
	for i := start; i < len(tok); i++ {
		c := tok[i]
		if c == '"' || c == '/' {
			break
		}
		if c == ':' {
			idx, op, oplen = i, OpContains, 1
			break
		}
		if c == '=' {
			idx, op, oplen = i, OpEquals, 1
			break
		}
		if c == '>' || c == '<' {
			idx, oplen = i, 1
			ge := i+1 < len(tok) && tok[i+1] == '='
			if ge {
				oplen = 2
			}
			switch {
			case c == '>' && ge:
				op = OpGE
			case c == '>':
				op = OpGT
			case ge:
				op = OpLE
			default:
				op = OpLT
			}
			break
		}
	}
	if idx <= 0 {
		t.Op = OpText
		t.Values = []string{strings.ToLower(unquote(tok))}
		return t, nil
	}
	t.Key = tok[:idx]
	if start > 0 {
		t.Key = qkey
	}
	val := tok[idx+oplen:]
	t.Op = op
	switch op {
	case OpContains:
		if t.Key == "has" && start == 0 {
			t.Op, t.Key = OpHas, unquote(val)
			return t, nil
		}
		if isRegexLit(val) {
			re, err := compileRe(val)
			if err != nil {
				return t, fmt.Errorf("bad regex %s: %w", val, err)
			}
			t.Op, t.re = OpFieldRegex, re
			return t, nil
		}
		for _, v := range splitComma(val) {
			t.Values = append(t.Values, strings.ToLower(unquote(v)))
		}
		if t.Key == "level" || t.Key == "lvl" {
			// level:err should match "error"; normalize spellings.
			for i, v := range t.Values {
				if l := parse.ParseLevel(v); l != parse.LevelNone {
					t.Values[i] = l.Name()
				}
			}
		}
	case OpEquals:
		for _, v := range splitComma(val) {
			t.Values = append(t.Values, unquote(v))
		}
	default:
		val = unquote(val)
		t.Values = []string{val}
		switch {
		case t.Key == "level" || t.Key == "lvl":
			t.kind, t.lvl = cmpLevel, parse.ParseLevel(val)
			if t.lvl == parse.LevelNone {
				return t, fmt.Errorf("unknown level %q", val)
			}
		case t.Key == "time":
			tm, err := parseTimeArg(val)
			if err != nil {
				return t, err
			}
			t.kind, t.tm = cmpTime, tm
		default:
			if f, err := strconv.ParseFloat(val, 64); err == nil {
				t.kind, t.num = cmpNum, f
			} else {
				t.kind = cmpString
			}
		}
	}
	return t, nil
}

func splitComma(s string) []string {
	if strings.HasPrefix(s, "\"") {
		return []string{s}
	}
	parts := strings.Split(s, ",")
	out := parts[:0]
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return []string{""}
	}
	return out
}

func parseTimeArg(s string) (time.Time, error) {
	for _, l := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.ParseInLocation(l, s, time.Local); err == nil {
			return t, nil
		}
	}
	for _, l := range []string{"15:04:05", "15:04"} {
		if t, err := time.ParseInLocation(l, s, time.Local); err == nil {
			now := time.Now()
			return time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.Local), nil
		}
	}
	return time.Time{}, fmt.Errorf("bad time %q", s)
}

// Match reports whether e satisfies every term.
func (q *Query) Match(e *parse.Entry) bool {
	if q == nil {
		return true
	}
	for i := range q.Terms {
		if q.Terms[i].match(e) == q.Terms[i].Neg {
			return false
		}
	}
	return true
}

// containsFold reports whether hay contains lowerNeedle ignoring case.
// lowerNeedle must already be lower-cased with strings.ToLower.
func containsFold(hay, lowerNeedle string) bool {
	if lowerNeedle == "" {
		return true
	}
	if asciiContainsFold(hay, lowerNeedle) {
		return true
	}
	// Non-ASCII text can fold differently (Ä→ä, K→k): fall back to a full
	// Unicode lower-casing of the haystack. The lower-case of pure ASCII is
	// ASCII, so an ASCII haystack never needs it.
	if isASCII(hay) {
		return false
	}
	return strings.Contains(strings.ToLower(hay), lowerNeedle)
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// asciiContainsFold is the allocation-free fast path: it folds only A-Z.
func asciiContainsFold(hay, lowerNeedle string) bool {
	n := len(lowerNeedle)
	for i := 0; i+n <= len(hay); i++ {
		j := 0
		for ; j < n; j++ {
			c := hay[i+j]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c != lowerNeedle[j] {
				break
			}
		}
		if j == n {
			return true
		}
	}
	return false
}

func (t *Term) match(e *parse.Entry) bool {
	switch t.Op {
	case OpText:
		return containsFold(e.Raw, t.Values[0])
	case OpRegex:
		return t.re.MatchString(e.Raw)
	case OpHas:
		_, ok := e.Get(t.Key)
		return ok
	}
	isCmp := t.Op >= OpGT && t.Op <= OpLE
	if isCmp && t.kind == cmpTime {
		return compareInt(e.Time.Compare(t.tm), t.Op)
	}
	if isCmp && t.kind == cmpLevel {
		// A line without a level is neither above nor below any level.
		if e.Level == parse.LevelNone {
			return false
		}
		return compareInt(cmp(int(e.Level), int(t.lvl)), t.Op)
	}
	v, ok := e.Get(t.Key)
	if !ok {
		return false
	}
	switch t.Op {
	case OpContains:
		for _, want := range t.Values {
			if containsFold(v, want) {
				return true
			}
		}
		return false
	case OpEquals:
		for _, want := range t.Values {
			if v == want {
				return true
			}
		}
		return false
	case OpFieldRegex:
		return t.re.MatchString(v)
	}
	if t.kind == cmpNum {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsNaN(f) || math.IsNaN(t.num) {
			return false
		}
		switch {
		case f < t.num:
			return compareInt(-1, t.Op)
		case f > t.num:
			return compareInt(1, t.Op)
		}
		return compareInt(0, t.Op)
	}
	return compareInt(strings.Compare(v, t.Values[0]), t.Op)
}

func cmp(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func compareInt(c int, op Op) bool {
	switch op {
	case OpGT:
		return c > 0
	case OpGE:
		return c >= 0
	case OpLT:
		return c < 0
	case OpLE:
		return c <= 0
	}
	return false
}

// Highlights returns the lower-cased plain-text needles and regexes that
// should be highlighted in displayed lines (non-negated text terms only).
func (q *Query) Highlights() ([]string, []*regexp.Regexp) {
	if q == nil {
		return nil, nil
	}
	var words []string
	var res []*regexp.Regexp
	for _, t := range q.Terms {
		if t.Neg {
			continue
		}
		switch t.Op {
		case OpText:
			if t.Values[0] != "" {
				words = append(words, t.Values[0])
			}
		case OpRegex:
			res = append(res, t.re)
		}
	}
	return words, res
}

// QuoteKey returns a field key quoted when needed, so that
// QuoteKey(key) + "=" + Quote(val) always parses back to that key and value.
func QuoteKey(k string) string {
	if k == "has" || strings.ContainsAny(k, "/\\") {
		return strconv.Quote(k)
	}
	return Quote(k)
}

// Quote returns v quoted if it contains spaces or special characters.
func Quote(v string) string {
	if v == "" || strings.ContainsAny(v, " \t\",:=<>") || strings.HasPrefix(v, "/") || strings.HasPrefix(v, "-") {
		return strconv.Quote(v)
	}
	return v
}

// Join builds a filter string from terms.
func Join(terms []string) string { return strings.Join(terms, " ") }
