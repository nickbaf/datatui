// Package e2e holds end-to-end tests that build the datatui binary and drive
// it inside a real pseudo-terminal, reading the screen through a VT emulator.
//
// The tests only run on Unix-like systems (they need a pty). Run them with:
//
//	go test ./e2e/            # everything
//	go test -short ./e2e/     # skip the heavy 200k-line scenario
package e2e
