package ui

import "math/rand/v2"

// Taglines are datatui's slogans. One is picked at random each time the app
// starts and shown under the splash logo.
var Taglines = []string{
	"Tail it. Filter it. Fix it.",
	"Grep less. See more.",
	"Your logs, finally readable.",
	"Point, click, find the bug.",
	"Logs at the speed of thought.",
}

// pickTagline returns a random tagline, decorated for the splash.
func pickTagline() string {
	return "~ " + Taglines[rand.IntN(len(Taglines))] + " ~"
}
