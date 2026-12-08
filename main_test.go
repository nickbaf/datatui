package main

import (
	"errors"
	"strings"
	"testing"
)

func TestFileTitleUsesBaseNames(t *testing.T) {
	got := fileTitle([]string{"/var/folders/xx/yyyyyyyyyyyyyyyyyyyyyyyyyy/T/TestX/001/once.log", "rel/b.jsonl", "c.log"})
	if want := "once.log, b.jsonl, c.log"; got != want {
		t.Fatalf("fileTitle = %q, want %q", got, want)
	}
}

func TestFriendlyErr(t *testing.T) {
	if friendlyErr(nil) != nil {
		t.Fatal("nil error changed")
	}
	raw := errors.New("bubbletea: error opening TTY: bubbletea: could not open TTY: open /dev/tty: device not configured")
	got := friendlyErr(raw)
	if !strings.Contains(got.Error(), "needs an interactive terminal") || !errors.Is(got, raw) {
		t.Fatalf("friendlyErr = %v", got)
	}
	other := errors.New("boom")
	if friendlyErr(other) != other { //nolint:errorlint // identity: must be returned unchanged
		t.Fatal("unrelated error changed")
	}
}
