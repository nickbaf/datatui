package source

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Docker tails logs of local containers through the docker CLI, so it works
// with any context the CLI is configured for (Docker Desktop, colima, remote).
type Docker struct {
	Containers []string // names or ids; empty = all running
	Since      string   // docker logs --since value, e.g. "10m"; "0" = all history ("" = 10m)
	Tail       int64    // lines per container to start with (<= 0 = all within Since)
	Bin        string   // docker CLI to run ("" = docker on PATH)
}

func (d *Docker) Name() string { return "docker" }

// ContainerInfo describes a running container.
type ContainerInfo struct {
	ID     string `json:"ID"`
	Names  string `json:"Names"`
	Image  string `json:"Image"`
	Status string `json:"Status"`
}

// dockerBin is the docker CLI to run; tests point it at a fake script.
var dockerBin = "docker"

// DockerContainers lists running containers.
func DockerContainers(ctx context.Context) ([]ContainerInfo, error) {
	return listContainers(ctx, dockerBin)
}

func listContainers(ctx context.Context, bin string) ([]ContainerInfo, error) {
	out, err := exec.CommandContext(ctx, bin, "ps", "--format", "{{json .}}").Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return nil, fmt.Errorf("docker ps: %s", strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, err
	}
	var res []ContainerInfo
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		var ci ContainerInfo
		if json.Unmarshal([]byte(line), &ci) == nil {
			res = append(res, ci)
		}
	}
	return res, nil
}

func (d *Docker) Run(ctx context.Context, sink Sink) error {
	bin := d.Bin
	if bin == "" {
		bin = dockerBin
	}
	names := d.Containers
	if len(names) == 0 {
		cs, err := listContainers(ctx, bin)
		if err != nil {
			sink.Event(Event{Source: "docker", Text: err.Error(), Err: true})
			return err
		}
		for _, c := range cs {
			names = append(names, c.Names)
		}
	}
	if len(names) == 0 {
		sink.Event(Event{Source: "docker", Text: "no running containers", Err: true})
		return nil
	}
	since := d.Since
	if since == "" {
		since = "10m"
	}
	var wg sync.WaitGroup
	for _, n := range names {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			args := []string{"logs", "-f", "--timestamps", "--since", since}
			if d.Tail > 0 {
				args = append(args, "--tail", strconv.FormatInt(d.Tail, 10))
			}
			cmd := exec.CommandContext(ctx, bin, append(args, name)...)
			// Don't let a child that keeps the pipe open hang Wait forever.
			cmd.WaitDelay = 2 * time.Second
			pr, pw := io.Pipe()
			// stderr still shows as log rows (containers log there), but keep
			// its tail so a failing "docker logs" can be reported as an error.
			errTail := &tailBuf{max: 512}
			cmd.Stdout, cmd.Stderr = pw, io.MultiWriter(errTail, pw)
			if err := cmd.Start(); err != nil {
				sink.Event(Event{Source: name, Text: err.Error(), Err: true})
				return
			}
			go func() { pw.CloseWithError(cmd.Wait()) }()
			// Return as soon as ctx ends, even if a grandchild keeps the
			// process's output open.
			stop := context.AfterFunc(ctx, func() { pr.CloseWithError(ctx.Err()) })
			defer stop()
			err := readLines(ctx, pr, func(text string) {
				at := time.Now()
				if t, rest, ok := splitTimestamp(text); ok {
					at, text = t, rest
				}
				sink.Line(Line{Text: text, Source: name, At: at})
			})
			// Unblock the copier if we stopped early (ctx done or read error).
			pr.Close()
			if err != nil && ctx.Err() == nil {
				msg := "docker logs: " + err.Error()
				if last := errTail.lastLine(); last != "" {
					msg = "docker logs: " + last + " (" + err.Error() + ")"
				}
				sink.Event(Event{Source: name, Text: msg, Err: true})
				return
			}
			sink.Event(Event{Source: name, Text: "log stream ended"})
		}(n)
	}
	sink.Event(Event{Source: "docker", Text: fmt.Sprintf("following %d containers", len(names))})
	wg.Wait()
	return nil
}

// tailBuf keeps the last max bytes written to it. It is written by the
// exec copier goroutine and read after the process exits.
type tailBuf struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (t *tailBuf) Write(p []byte) (int, error) {
	t.mu.Lock()
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = append(t.b[:0], t.b[len(t.b)-t.max:]...)
	}
	t.mu.Unlock()
	return len(p), nil
}

// lastLine returns the last non-empty line written, trimmed.
func (t *tailBuf) lastLine() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines := strings.Split(strings.TrimSpace(string(t.b)), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
