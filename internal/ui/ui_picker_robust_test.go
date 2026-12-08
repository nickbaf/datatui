package ui

import (
	"fmt"
	"math/rand"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/nickbaf/datatui/internal/source"
)

// TestPickerRandomEvents drives the picker (and the log view it hands over
// to) with random input.
func TestPickerRandomEvents(t *testing.T) {
	for seed := int64(1); seed <= 6; seed++ {
		f := defaultCluster()
		kinds := []*Picker{{Kind: "k8s"}, {Kind: "docker"}, {Kind: "k8s", K8s: &source.K8s{Context: "prod"}}}
		ph := newPickerHarness(t, f, kinds[seed%3], 100, 30)
		r := rand.New(rand.NewSource(seed))
		events := 300
		if raceEnabled {
			events = 120
		}
		for i := 0; i < events; i++ {
			var msgs []tea.Msg
			switch p := r.Intn(100); {
			case p < 55:
				msgs = []tea.Msg{randKey(r)}
			case p < 85:
				msgs = randMouse(r, ph.m.w, ph.m.h)
			case p < 92:
				sz := sizes[r.Intn(len(sizes))]
				msgs = []tea.Msg{tea.WindowSizeMsg{Width: sz[0], Height: sz[1]}}
			case p < 96:
				msgs = []tea.Msg{tea.PasteMsg{Content: "pa\x1b[2Jy"}}
			default:
				msgs = []tea.Msg{tickMsg(time.Now())}
			}
			for _, msg := range msgs {
				_, c := ph.m.Update(msg)
				ph.run(c)
				checkView(t, ph.m, fmt.Sprintf("seed %d event %d %s", seed, i, describe(msg)))
				ph.m.quitting = false
			}
		}
	}
}

// FuzzEvents feeds one fuzzed log line and replays a fuzzed event script.
func FuzzEvents(f *testing.F) {
	f.Add("plain line", int64(1))
	f.Add(`{"level":"error","msg":"boom \u001b[2J","user":"日本"}`, int64(2))
	f.Add("level=warn msg=\"x\" \x1b]0;t\x07", int64(3))
	f.Add("\x00\xff\xfe", int64(4))
	f.Fuzz(func(t *testing.T, line string, seed int64) {
		h := newDirect(t, 90, 24, 0, "")
		h.feed("src", line, line+" again", "other "+line)
		h.settle()
		r := rand.New(rand.NewSource(seed))
		m := h.m
		for i := 0; i < 40; i++ {
			var msgs []tea.Msg
			switch r.Intn(4) {
			case 0, 1:
				msgs = []tea.Msg{randKey(r)}
			case 2:
				msgs = randMouse(r, m.w, m.h)
			default:
				m.statsAt = time.Time{}
				msgs = []tea.Msg{tickMsg(time.Now())}
			}
			for _, msg := range msgs {
				_, c := m.Update(msg)
				h.run(c)
				m.quitting = false
				checkView(t, m, fmt.Sprintf("event %d %s", i, describe(msg)))
			}
		}
	})
}
