package source

import (
	"context"
	"encoding/json"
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
	out, err := exec.CommandContext(ctx, dockerBin, "ps", "--format", "{{json .}}").Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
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
	names := d.Containers
	if len(names) == 0 {
		cs, err := DockerContainers(ctx)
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
			cmd := exec.CommandContext(ctx, dockerBin, append(args, name)...)
			// Don't let a child that keeps the pipe open hang Wait forever.
			cmd.WaitDelay = 2 * time.Second
			pr, pw := io.Pipe()
			cmd.Stdout, cmd.Stderr = pw, pw
			if err := cmd.Start(); err != nil {
				sink.Event(Event{Source: name, Text: err.Error(), Err: true})
				return
			}
			go func() { pw.CloseWithError(cmd.Wait()) }()
			// Return as soon as ctx ends, even if a grandchild keeps the
			// process's output open.
			stop := context.AfterFunc(ctx, func() { pr.CloseWithError(ctx.Err()) })
			defer stop()
			readLines(ctx, pr, func(text string) {
				at := time.Now()
				if t, rest, ok := splitTimestamp(text); ok {
					at, text = t, rest
				}
				sink.Line(Line{Text: text, Source: name, At: at})
			})
			// Unblock the copier if we stopped early (ctx done or read error).
			pr.Close()
			sink.Event(Event{Source: name, Text: "log stream ended"})
		}(n)
	}
	sink.Event(Event{Source: "docker", Text: fmt.Sprintf("following %d containers", len(names))})
	wg.Wait()
	return nil
}
