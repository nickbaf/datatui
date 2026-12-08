package source

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeDocker installs a shell script as the docker binary for the test. The
// script sees its arguments in "$@"; it records each invocation in a log
// file whose path is returned.
func fakeDocker(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake docker is a shell script")
	}
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	script := "#!/bin/sh\necho \"$@\" >> '" + calls + "'\n" + body + "\n"
	bin := filepath.Join(dir, "docker")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	old := dockerBin
	dockerBin = bin
	t.Cleanup(func() { dockerBin = old })
	return calls
}

func readCalls(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

const fakePS = `
if [ "$1" = ps ]; then
  echo '{"ID":"abc123","Names":"web","Image":"nginx:1","Status":"Up 2 minutes"}'
  echo 'not json'
  echo ''
  echo '{"ID":"def456","Names":"db","Image":"postgres:16","Status":"Up 1 hour"}'
  exit 0
fi`

const fakeLogs = `
if [ "$1" = logs ]; then
  for last; do :; done
  echo "2024-05-01T10:00:00.000000001Z hello from $last"
  echo "plain line from $last"
  echo "2024-05-01T10:00:02Z bye from $last" 1>&2
  exit 0
fi`

func TestDockerContainers(t *testing.T) {
	fakeDocker(t, fakePS)
	cs, err := DockerContainers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 2 || cs[0].ID != "abc123" || cs[0].Names != "web" || cs[0].Image != "nginx:1" || cs[1].Names != "db" || cs[1].Status != "Up 1 hour" {
		t.Fatalf("containers = %+v", cs)
	}
}

func TestDockerContainersEmpty(t *testing.T) {
	fakeDocker(t, "exit 0")
	cs, err := DockerContainers(context.Background())
	if err != nil || len(cs) != 0 {
		t.Fatalf("cs=%v err=%v", cs, err)
	}
}

func TestDockerContainersError(t *testing.T) {
	fakeDocker(t, "echo 'Cannot connect to the Docker daemon' 1>&2; exit 1")
	_, err := DockerContainers(context.Background())
	if err == nil || !strings.Contains(err.Error(), "Cannot connect to the Docker daemon") {
		t.Fatalf("err = %v", err)
	}
}

func TestDockerContainersMissingBinary(t *testing.T) {
	old := dockerBin
	dockerBin = filepath.Join(t.TempDir(), "no-such-docker")
	t.Cleanup(func() { dockerBin = old })
	if _, err := DockerContainers(context.Background()); err == nil {
		t.Fatal("expected error")
	}
	s := &recSink{}
	if err := (&Docker{}).Run(context.Background(), s); err == nil {
		t.Fatal("expected Run error")
	}
	if ev := s.Events(); len(ev) != 1 || !ev[0].Err {
		t.Fatalf("events = %+v", ev)
	}
}

func TestDockerRunAllContainers(t *testing.T) {
	calls := fakeDocker(t, fakePS+fakeLogs)
	s := &recSink{}
	if err := (&Docker{}).Run(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	byName := map[string][]Line{}
	for _, l := range s.Lines() {
		byName[l.Source] = append(byName[l.Source], l)
	}
	for _, n := range []string{"web", "db"} {
		ls := byName[n]
		if len(ls) != 3 {
			t.Fatalf("%s: %d lines: %+v", n, len(ls), ls)
		}
		texts := map[string]Line{}
		for _, l := range ls {
			texts[l.Text] = l
		}
		hello, ok := texts["hello from "+n]
		if !ok || !hello.At.Equal(time.Date(2024, 5, 1, 10, 0, 0, 1, time.UTC)) {
			t.Fatalf("%s: hello line %+v", n, hello)
		}
		if _, ok := texts["plain line from "+n]; !ok {
			t.Fatalf("%s: missing plain line: %+v", n, ls)
		}
		bye, ok := texts["bye from "+n] // stderr is captured too
		if !ok || !bye.At.Equal(time.Date(2024, 5, 1, 10, 0, 2, 0, time.UTC)) {
			t.Fatalf("%s: bye line %+v", n, bye)
		}
	}
	if !s.hasEvent("following 2 containers") || !s.hasEvent("log stream ended") {
		t.Fatalf("events = %+v", s.Events())
	}
	var logCalls []string
	for _, c := range readCalls(t, calls) {
		if strings.HasPrefix(c, "logs") {
			logCalls = append(logCalls, c)
		}
	}
	if len(logCalls) != 2 {
		t.Fatalf("log calls = %q", logCalls)
	}
	for _, c := range logCalls {
		if !strings.HasPrefix(c, "logs -f --timestamps --since 10m ") {
			t.Fatalf("log call = %q", c)
		}
	}
}

func TestDockerRunNamedContainers(t *testing.T) {
	calls := fakeDocker(t, fakeLogs+"\necho unexpected >&2; exit 3")
	s := &recSink{}
	if err := (&Docker{Containers: []string{"api"}, Since: "1h"}).Run(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	got := readCalls(t, calls)
	if len(got) != 1 || got[0] != "logs -f --timestamps --since 1h api" {
		t.Fatalf("calls = %q (ps must not run when names are given)", got)
	}
	if n := len(s.Lines()); n != 3 {
		t.Fatalf("lines = %+v", s.Lines())
	}
}

func TestDockerRunNoContainers(t *testing.T) {
	fakeDocker(t, "exit 0")
	s := &recSink{}
	if err := (&Docker{}).Run(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if ev := s.Events(); len(ev) != 1 || !ev[0].Err || ev[0].Text != "no running containers" {
		t.Fatalf("events = %+v", ev)
	}
}

func TestDockerRunPsError(t *testing.T) {
	fakeDocker(t, "echo 'permission denied' >&2; exit 1")
	s := &recSink{}
	if err := (&Docker{}).Run(context.Background(), s); err == nil {
		t.Fatal("expected error")
	}
	if !s.hasEvent("permission denied") {
		t.Fatalf("events = %+v", s.Events())
	}
}

func TestDockerRunCancelStopsFollowing(t *testing.T) {
	// "docker logs -f" never exits on its own; a child (sleep) also holds the
	// output pipe open, which must not keep Run from returning.
	fakeDocker(t, `echo "2024-05-01T10:00:00Z started"; sleep 30; echo never`)
	s := &recSink{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- (&Docker{Containers: []string{"a", "b"}}).Run(ctx, s) }()
	waitFor(t, "first lines", func() bool { return len(s.Lines()) == 2 })
	start := time.Now()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("stop took %v", d)
	}
	for _, l := range s.Lines() {
		if l.Text == "never" {
			t.Fatal("got output after cancel")
		}
	}
}

func TestDockerLongLineDoesNotEndStream(t *testing.T) {
	// One line over the 4 MiB limit must be truncated, not end the stream.
	fakeDocker(t, `head -c 5000000 /dev/zero | tr '\0' x; echo; echo after`)
	s := &recSink{}
	if err := (&Docker{Containers: []string{"c"}}).Run(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	ls := s.Lines()
	if len(ls) != 2 || len(ls[0].Text) != maxLine || ls[1].Text != "after" {
		var lens []int
		for _, l := range ls {
			lens = append(lens, len(l.Text))
		}
		t.Fatalf("line lengths = %v", lens)
	}
}

func TestDockerName(t *testing.T) {
	if (&Docker{}).Name() != "docker" {
		t.Fatal("name")
	}
}
