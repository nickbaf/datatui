package parse

import (
	"strconv"
	"unicode/utf8"
	"unsafe"
)

// walkJSON visits every leaf of a JSON object without allocating for the
// common case. Nested objects are flattened to dotted keys. Arrays are
// returned as their raw JSON text. fn gets the key, the value and whether
// the value is a string that still contains escape sequences. The key passed
// for nested fields lives in a scratch buffer and is only valid during fn.
// It returns false if the text is not a well-formed object.
func walkJSON(s string, fn func(key, val string, escaped bool) bool) bool {
	var buf [128]byte
	w := jwalker{s: s, fn: fn, kb: buf[:0]}
	w.ws()
	if w.i >= len(w.s) || w.s[w.i] != '{' {
		return false
	}
	ok := w.object(0)
	return ok || w.stopped
}

type jwalker struct {
	s       string
	i       int
	fn      func(key, val string, escaped bool) bool
	kb      []byte
	stopped bool
	// lookup mode (fn == nil): find one key without allocating.
	target   string
	found    string
	foundEsc bool
	ok       bool
}

// findJSON returns the value of one (possibly dotted) key.
func findJSON(s, key string) (string, bool, bool) {
	var buf [128]byte
	w := jwalker{s: s, kb: buf[:0], target: key}
	w.ws()
	if w.i >= len(w.s) || w.s[w.i] != '{' {
		return "", false, false
	}
	w.object(0)
	return w.found, w.foundEsc, w.ok
}

func (w *jwalker) call(key, val string, esc bool) bool {
	if w.fn == nil {
		if key == w.target {
			w.found, w.foundEsc, w.ok = val, esc, true
			return false
		}
		return true
	}
	return w.fn(key, val, esc)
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
// (without quotes) and whether it contains escapes.
func (w *jwalker) str() (string, bool, bool) {
	if w.i >= len(w.s) || w.s[w.i] != '"' {
		return "", false, false
	}
	start := w.i + 1
	esc := false
	for j := start; j < len(w.s); j++ {
		switch w.s[j] {
		case '\\':
			esc = true
			j++
		case '"':
			w.i = j + 1
			return w.s[start:j], esc, true
		}
	}
	return "", false, false
}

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

func (w *jwalker) object(prefixLen int) bool {
	w.i++ // {
	w.ws()
	if w.i < len(w.s) && w.s[w.i] == '}' {
		w.i++
		if prefixLen > 0 {
			// Empty nested object: report it so it is not lost.
			if !w.emit(prefixLen, "{}", false) {
				return false
			}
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
		// Build the full key in the scratch buffer.
		w.kb = w.kb[:prefixLen]
		if prefixLen > 0 {
			w.kb = append(w.kb, '.')
		}
		w.kb = append(w.kb, k...)
		kl := len(w.kb)
		switch w.s[w.i] {
		case '{':
			if !w.object(kl) {
				return false
			}
		case '"':
			v, esc, ok := w.str()
			if !ok {
				return false
			}
			if !w.emitKey(prefixLen, k, kl, v, esc) {
				return false
			}
		default:
			v, ok := w.skipValue()
			if !ok {
				return false
			}
			if !w.emitKey(prefixLen, k, kl, v, false) {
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

func (w *jwalker) emitKey(prefixLen int, k string, kl int, v string, esc bool) bool {
	if prefixLen == 0 {
		// Top-level key: pass the substring of the input (no copy).
		if !w.call(k, v, esc) {
			w.stopped = true
			return false
		}
		return true
	}
	return w.emit(kl, v, esc)
}

func (w *jwalker) emit(kl int, v string, esc bool) bool {
	key := unsafe.String(unsafe.SliceData(w.kb), kl)
	if !w.call(key, v, esc) {
		w.stopped = true
		return false
	}
	return true
}

// unescape decodes a JSON string body (without quotes).
func unescape(s string) string {
	if u, err := strconv.Unquote(`"` + s + `"`); err == nil {
		return u
	}
	// Fallback for escapes strconv does not know (\/).
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' || i+1 >= len(s) {
			b = append(b, c)
			continue
		}
		i++
		switch s[i] {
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
		case 'u':
			if i+4 < len(s) {
				if n, err := strconv.ParseUint(s[i+1:i+5], 16, 32); err == nil {
					b = utf8.AppendRune(b, rune(n))
					i += 4
					continue
				}
			}
			b = append(b, 'u')
		default:
			b = append(b, s[i])
		}
	}
	return string(b)
}

// walkLogfmt visits key=value pairs. It returns false if the line does not
// look like logfmt (fewer than two pairs or garbage between them).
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
			for j < n && s[j] != '"' {
				if s[j] == '\\' {
					esc = true
					j++
				}
				j++
			}
			if j >= n {
				return false
			}
			val = s[i+1 : j]
			i = j + 1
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
