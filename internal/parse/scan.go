package parse

import (
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"
)

// maxDepth is how deep nested objects are flattened. Anything deeper is
// reported as the raw JSON text of the object at that depth, which keeps the
// recursion (and the dotted keys) bounded on hostile input.
const maxDepth = 64

// walkJSON visits every leaf of a JSON object without allocating for the
// common case. Nested objects are flattened to dotted keys. Arrays are
// returned as their raw JSON text. fn gets the key, the value and whether
// the value is a string that still needs decoding with unescape (it has
// escape sequences or invalid UTF-8). The key passed for nested fields lives
// in a scratch buffer and is only valid during fn.
// It returns false if the text is not a single well-formed object (trailing
// whitespace is allowed), unless fn stopped the walk early.
func walkJSON(s string, fn func(key, val string, escaped bool) bool) bool {
	w := jwalker{s: s, fn: fn}
	w.ws()
	if w.i >= len(w.s) || w.s[w.i] != '{' {
		return false
	}
	if !w.object(0, 1) {
		return w.stopped
	}
	w.ws()
	return w.i == len(w.s)
}

type jwalker struct {
	s       string
	i       int
	fn      func(key, val string, escaped bool) bool
	kb      []byte // dotted key of the current nested object
	stopped bool
	// lookup mode (fn == nil): find one key without allocating.
	target   string
	found    string
	foundEsc bool
	ok       bool
}

// findJSON returns the value of one (possibly dotted) key: the value, whether
// it needs unescape, and whether it was found. The first occurrence wins.
func findJSON(s, key string) (string, bool, bool) {
	w := jwalker{s: s, target: key}
	w.ws()
	if w.i >= len(w.s) || w.s[w.i] != '{' {
		return "", false, false
	}
	w.object(0, 1)
	return w.found, w.foundEsc, w.ok
}

func (w *jwalker) call(key, val string, esc bool) bool {
	var ok bool
	if w.fn == nil {
		ok = true
		if key == w.target {
			w.found, w.foundEsc, w.ok = val, esc, true
			ok = false
		}
	} else {
		ok = w.fn(key, val, esc)
	}
	if !ok {
		w.stopped = true
	}
	return ok
}

func (w *jwalker) ws() {
	for w.i < len(w.s) {
		switch w.s[w.i] {
		case ' ', '\t', '\n', '\r':
			w.i++
		default:
			return
		}
	}
}

// str parses a string starting at the opening quote and returns its contents
// (without quotes) and whether it needs unescape: it contains escapes or
// bytes that are not valid UTF-8.
func (w *jwalker) str() (string, bool, bool) {
	if w.i >= len(w.s) || w.s[w.i] != '"' {
		return "", false, false
	}
	start := w.i + 1
	esc, high := false, false
	for j := start; j < len(w.s); j++ {
		switch c := w.s[j]; {
		case c == '\\':
			esc = true
			j++
		case c == '"':
			w.i = j + 1
			v := w.s[start:j]
			if high && !esc && !utf8.ValidString(v) {
				esc = true
			}
			return v, esc, true
		case c >= utf8.RuneSelf:
			high = true
		}
	}
	return "", false, false
}

// skipValue skips any value and returns its raw text.
func (w *jwalker) skipValue() (string, bool) {
	start := w.i
	if w.i >= len(w.s) {
		return "", false
	}
	switch c := w.s[w.i]; c {
	case '"':
		if _, _, ok := w.str(); !ok {
			return "", false
		}
	case '{', '[':
		depth := 0
		for w.i < len(w.s) {
			switch w.s[w.i] {
			case '"':
				if _, _, ok := w.str(); !ok {
					return "", false
				}
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					w.i++
					return w.s[start:w.i], true
				}
			}
			w.i++
		}
		return "", false
	default:
		for w.i < len(w.s) {
			c := w.s[w.i]
			if c == ',' || c == '}' || c == ']' || c == ' ' || c == '\t' || c == '\n' || c == '\r' {
				break
			}
			w.i++
		}
		if w.i == start {
			return "", false
		}
	}
	return w.s[start:w.i], true
}

// object walks the object at w.i. prefixLen is the length of the dotted key
// in w.kb that names it; depth is its nesting level (1 for the top level).
// Keys of nested objects are always joined with a dot, even when empty.
func (w *jwalker) object(prefixLen, depth int) bool {
	w.i++ // {
	w.ws()
	if w.i < len(w.s) && w.s[w.i] == '}' {
		w.i++
		if depth > 1 {
			// Empty nested object: report it so it is not lost.
			return w.emit(prefixLen, "{}", false)
		}
		return true
	}
	for {
		w.ws()
		k, kesc, ok := w.str()
		if !ok {
			return false
		}
		if kesc {
			k = unescape(k)
		}
		w.ws()
		if w.i >= len(w.s) || w.s[w.i] != ':' {
			return false
		}
		w.i++
		w.ws()
		if w.i >= len(w.s) {
			return false
		}
		switch c := w.s[w.i]; {
		case c == '{' && depth < maxDepth:
			// Build the full key in the scratch buffer. It is only
			// allocated for lines that have nested objects.
			w.kb = w.kb[:prefixLen]
			if depth > 1 {
				w.kb = append(w.kb, '.')
			}
			w.kb = append(w.kb, k...)
			if !w.object(len(w.kb), depth+1) {
				return false
			}
		case c == '"':
			v, esc, ok := w.str()
			if !ok {
				return false
			}
			if !w.leaf(prefixLen, depth, k, v, esc) {
				return false
			}
		default:
			v, ok := w.skipValue()
			if !ok {
				return false
			}
			if !w.leaf(prefixLen, depth, k, v, false) {
				return false
			}
		}
		w.ws()
		if w.i >= len(w.s) {
			return false
		}
		switch w.s[w.i] {
		case ',':
			w.i++
		case '}':
			w.i++
			return true
		default:
			return false
		}
	}
}

// leaf reports key k (inside the object named by w.kb[:prefixLen]) = v.
func (w *jwalker) leaf(prefixLen, depth int, k, v string, esc bool) bool {
	if depth == 1 {
		// Top-level key: pass the substring of the input (no copy).
		return w.call(k, v, esc)
	}
	w.kb = append(append(w.kb[:prefixLen], '.'), k...)
	return w.emit(len(w.kb), v, esc)
}

func (w *jwalker) emit(kl int, v string, esc bool) bool {
	return w.call(unsafe.String(unsafe.SliceData(w.kb), kl), v, esc)
}

// unescape decodes a JSON string body (without quotes). For valid JSON it
// returns exactly what encoding/json would: escapes are decoded, UTF-16
// surrogate pairs are joined, and lone surrogates and invalid UTF-8 bytes
// become U+FFFD. It also understands the extra escapes Go's %q produces
// (\a \v \xHH \UHHHHHHHH \ooo), which logfmt writers use. Unknown escapes
// keep the escaped character. The result is always valid UTF-8.
func unescape(s string) string {
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s); {
		c := s[i]
		if c >= utf8.RuneSelf {
			r, size := utf8.DecodeRuneInString(s[i:])
			if r == utf8.RuneError && size == 1 {
				b = utf8.AppendRune(b, utf8.RuneError)
			} else {
				b = append(b, s[i:i+size]...)
			}
			i += size
			continue
		}
		if c != '\\' || i+1 >= len(s) {
			b = append(b, c)
			i++
			continue
		}
		e := s[i+1]
		i += 2
		switch e {
		case 'n':
			b = append(b, '\n')
		case 't':
			b = append(b, '\t')
		case 'r':
			b = append(b, '\r')
		case 'b':
			b = append(b, '\b')
		case 'f':
			b = append(b, '\f')
		case 'a':
			b = append(b, '\a')
		case 'v':
			b = append(b, '\v')
		case 'u':
			r, ok := hexRune(s, i, 4)
			if !ok {
				b = append(b, 'u')
				continue
			}
			i += 4
			if utf16.IsSurrogate(r) {
				// Join a surrogate pair; anything else is U+FFFD.
				if i+1 < len(s) && s[i] == '\\' && s[i+1] == 'u' {
					if r2, ok := hexRune(s, i+2, 4); ok {
						if d := utf16.DecodeRune(r, r2); d != utf8.RuneError {
							b = utf8.AppendRune(b, d)
							i += 6
							continue
						}
					}
				}
				r = utf8.RuneError
			}
			b = utf8.AppendRune(b, r)
		case 'U':
			r, ok := hexRune(s, i, 8)
			if !ok {
				b = append(b, 'U')
				continue
			}
			i += 8
			b = utf8.AppendRune(b, r) // invalid runes become U+FFFD
		case 'x':
			r, ok := hexRune(s, i, 2)
			if !ok {
				b = append(b, 'x')
				continue
			}
			i += 2
			b = utf8.AppendRune(b, r)
		case '0', '1', '2', '3':
			if i+1 < len(s) && isOctal(s[i]) && isOctal(s[i+1]) {
				b = utf8.AppendRune(b, rune(e-'0')<<6|rune(s[i]-'0')<<3|rune(s[i+1]-'0'))
				i += 2
				continue
			}
			b = append(b, e)
		default:
			// \" \\ \/ and anything unknown: keep the character. A
			// non-ASCII character is decoded on the next round.
			if e >= utf8.RuneSelf {
				i--
				continue
			}
			b = append(b, e)
		}
	}
	return string(b)
}

func isOctal(c byte) bool { return c >= '0' && c <= '7' }

// hexRune reads n hex digits at s[i:].
func hexRune(s string, i, n int) (rune, bool) {
	if i+n > len(s) {
		return 0, false
	}
	var r rune
	for _, c := range []byte(s[i : i+n]) {
		switch {
		case c >= '0' && c <= '9':
			c -= '0'
		case c >= 'a' && c <= 'f':
			c -= 'a' - 10
		case c >= 'A' && c <= 'F':
			c -= 'A' - 10
		default:
			return 0, false
		}
		r = r<<4 | rune(c)
	}
	return r, true
}

// walkLogfmt visits key=value pairs. It returns false if the line does not
// look like logfmt (fewer than two pairs or garbage between them). If fn
// stops the walk early it returns true.
func walkLogfmt(s string, fn func(key, val string, escaped bool) bool) bool {
	pairs := 0
	i, n := 0, len(s)
	for i < n {
		for i < n && s[i] == ' ' {
			i++
		}
		if i >= n {
			break
		}
		ks := i
		for i < n && s[i] != '=' && s[i] != ' ' {
			i++
		}
		if i >= n || s[i] != '=' || i == ks {
			return false
		}
		key := s[ks:i]
		i++
		var val string
		esc := false
		if i < n && s[i] == '"' {
			j := i + 1
			high := false
			for j < n && s[j] != '"' {
				switch {
				case s[j] == '\\':
					esc = true
					j++
				case s[j] >= utf8.RuneSelf:
					high = true
				}
				j++
			}
			if j >= n {
				return false
			}
			val = s[i+1 : j]
			if high && !esc && !utf8.ValidString(val) {
				esc = true // quoted values are always decoded to valid UTF-8
			}
			i = j + 1
			if i < n && s[i] != ' ' {
				return false // garbage right after the closing quote
			}
		} else {
			vs := i
			for i < n && s[i] != ' ' {
				i++
			}
			val = s[vs:i]
		}
		pairs++
		if fn != nil && !fn(key, val, esc) {
			return true
		}
	}
	return pairs >= 2
}
