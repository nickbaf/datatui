package ui

import (
	"image/color"

	"charm.land/lipgloss/v2"

	"github.com/nickbaf/datatui/internal/parse"
)

// Palette: calm dark theme with strong level colors.
var (
	cBg       = lipgloss.Color("#16181d")
	cPanel    = lipgloss.Color("#1d2027")
	cBorder   = lipgloss.Color("#2e323c")
	cText     = lipgloss.Color("#d7dae0")
	cDim      = lipgloss.Color("#7a8190")
	cFaint    = lipgloss.Color("#4b5162")
	cAccent   = lipgloss.Color("#7aa2f7")
	cAccent2  = lipgloss.Color("#bb9af7")
	cSel      = lipgloss.Color("#2b3550")
	cSelFocus = lipgloss.Color("#34426a")
	cHover    = lipgloss.Color("#232733")
	cMatch    = lipgloss.Color("#e0af68")
	cGood     = lipgloss.Color("#9ece6a")
	cChip     = lipgloss.Color("#2a2f3d")
	cChipNeg  = lipgloss.Color("#3d2a2f")

	levelColors = map[parse.Level]color.Color{
		parse.LevelNone:  lipgloss.Color("#4b5162"),
		parse.LevelTrace: lipgloss.Color("#565f89"),
		parse.LevelDebug: lipgloss.Color("#7dcfff"),
		parse.LevelInfo:  lipgloss.Color("#9ece6a"),
		parse.LevelWarn:  lipgloss.Color("#e0af68"),
		parse.LevelError: lipgloss.Color("#f7768e"),
		parse.LevelFatal: lipgloss.Color("#ff5f87"),
	}

	// Distinct colors for sources (pods/containers/files).
	sourceColors = []color.Color{
		lipgloss.Color("#7aa2f7"), lipgloss.Color("#bb9af7"), lipgloss.Color("#7dcfff"),
		lipgloss.Color("#73daca"), lipgloss.Color("#ff9e64"), lipgloss.Color("#c0caf5"),
		lipgloss.Color("#2ac3de"), lipgloss.Color("#e0af68"), lipgloss.Color("#9d7cd8"),
		lipgloss.Color("#b4f9f8"),
	}
)

func st() lipgloss.Style { return lipgloss.NewStyle() }

var (
	sText   = st().Foreground(cText)
	sDim    = st().Foreground(cDim)
	sFaint  = st().Foreground(cFaint)
	sAccent = st().Foreground(cAccent)
	sBold   = st().Foreground(cText).Bold(true)
	sMatch  = st().Foreground(lipgloss.Color("#16181d")).Background(cMatch)
	sHeader = st().Foreground(cDim).Bold(true)
	sKey    = st().Foreground(cAccent2)
	sTitle  = st().Foreground(cAccent).Bold(true)
)

func levelStyle(l parse.Level) lipgloss.Style {
	s := st().Foreground(levelColors[l])
	if l >= parse.LevelError {
		s = s.Bold(true)
	}
	return s
}

func sourceColor(i int) color.Color { return sourceColors[i%len(sourceColors)] }
