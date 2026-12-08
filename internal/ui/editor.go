package ui

import (
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
)

// editor is a minimal single-line text editor.
type editor struct {
	text []rune
	pos  int
}

func (e *editor) String() string { return string(e.text) }

func (e *editor) Set(s string) {
	e.text = []rune(s)
	e.pos = len(e.text)
}

func (e *editor) insert(s string) {
	r := []rune(s)
	e.text = append(e.text[:e.pos], append(r, e.text[e.pos:]...)...)
	e.pos += len(r)
}

// wordStart returns the index where the word under the cursor begins.
func (e *editor) wordStart() int {
	i := e.pos
	for i > 0 && e.text[i-1] != ' ' {
		i--
	}
	return i
}

// CurrentWord is the token being typed.
func (e *editor) CurrentWord() string { return string(e.text[e.wordStart():e.pos]) }

// ReplaceWord replaces the token under the cursor.
func (e *editor) ReplaceWord(s string) {
	ws := e.wordStart()
	we := e.pos
	for we < len(e.text) && e.text[we] != ' ' {
		we++
	}
	rest := append([]rune(nil), e.text[we:]...)
	e.text = append(append(e.text[:ws], []rune(s)...), rest...)
	e.pos = ws + len([]rune(s))
}

// Handle processes a key; returns true if it changed the text.
func (e *editor) Handle(k tea.KeyPressMsg) (changed bool, handled bool) {
	switch k.String() {
	case "left", "ctrl+b":
		if e.pos > 0 {
			e.pos--
		}
		return false, true
	case "right", "ctrl+f":
		if e.pos < len(e.text) {
			e.pos++
		}
		return false, true
	case "home", "ctrl+a":
		e.pos = 0
		return false, true
	case "end", "ctrl+e":
		e.pos = len(e.text)
		return false, true
	case "alt+left", "ctrl+left", "alt+b":
		for e.pos > 0 && e.text[e.pos-1] == ' ' {
			e.pos--
		}
		for e.pos > 0 && e.text[e.pos-1] != ' ' {
			e.pos--
		}
		return false, true
	case "alt+right", "ctrl+right", "alt+f":
		for e.pos < len(e.text) && e.text[e.pos] == ' ' {
			e.pos++
		}
		for e.pos < len(e.text) && e.text[e.pos] != ' ' {
			e.pos++
		}
		return false, true
	case "backspace", "ctrl+h":
		if e.pos > 0 {
			e.text = append(e.text[:e.pos-1], e.text[e.pos:]...)
			e.pos--
			return true, true
		}
		return false, true
	case "delete", "ctrl+d":
		if e.pos < len(e.text) {
			e.text = append(e.text[:e.pos], e.text[e.pos+1:]...)
			return true, true
		}
		return false, true
	case "ctrl+u":
		e.text = e.text[e.pos:]
		e.pos = 0
		return true, true
	case "ctrl+k":
		e.text = e.text[:e.pos]
		return true, true
	case "ctrl+w", "alt+backspace":
		i := e.pos
		for i > 0 && e.text[i-1] == ' ' {
			i--
		}
		for i > 0 && e.text[i-1] != ' ' {
			i--
		}
		e.text = append(e.text[:i], e.text[e.pos:]...)
		e.pos = i
		return true, true
	case "space":
		e.insert(" ")
		return true, true
	}
	if k.Text != "" && k.Mod&^tea.ModShift == 0 {
		clean := strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, k.Text)
		if clean != "" {
			e.insert(clean)
			return true, true
		}
	}
	return false, false
}
