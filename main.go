// datatui — explore JSON logs from Kubernetes, Docker, files or pipes.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/term"

	"github.com/nickbaf/datatui/internal/config"
	"github.com/nickbaf/datatui/internal/ingest"
	"github.com/nickbaf/datatui/internal/parse"
	"github.com/nickbaf/datatui/internal/patterns"
	"github.com/nickbaf/datatui/internal/source"
	"github.com/nickbaf/datatui/internal/store"
	"github.com/nickbaf/datatui/internal/ui"
)

// version is set by -ldflags -X main.version (Makefile, goreleaser). A plain
// `go install ...@vX` has no ldflags, so resolveVersion falls back to the
// module version Go stamps into the binary.
var version = "dev"

func resolveVersion(ldflags string, readBuildInfo func() (*debug.BuildInfo, bool)) string {
	if ldflags != "dev" {
		return ldflags
	}
	if bi, ok := readBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return ldflags
}

const usage = `datatui — a log explorer for the terminal

USAGE
  kubectl logs -f deploy/api | datatui        read from a pipe
  datatui app.log other.jsonl [-f]            open files (-f keeps following)
  datatui k8s                                 pick context, namespace and pods
  datatui k8s -n payments -l app=api          tail matching pods (like stern)
  datatui docker [container...]               tail local Docker containers

COMMON FLAGS
  -q FILTER       start with a filter, e.g. -q 'level>=warn -msg:health'
  --max-lines N   keep at most N lines in memory (default 5000000)
  --no-splash     skip the startup logo (or set DATATUI_NO_SPLASH=1)
                  DATATUI_NO_LOGO=1 hides the faded logo image in the sidebar
                  corner (shown only in kitty and Ghostty)

FIELD ROLES (when level, time or message detection misses a field)
  --level-field KEYS   fields that hold the level, e.g. --level-field sev
  --time-field KEYS    fields that hold the time, e.g. --time-field when
  --msg-field KEYS     fields that hold the message, e.g. --msg-field text2
                       KEYS is comma-separated; nested JSON keys use dots
                       (log.sev). These override the saved roles for this run
                       only. Roles chosen in the app (right-click a field →
                       Use as level) are saved to the config file:
                       $DATATUI_CONFIG, or datatui/config.json in your user
                       config directory.

K8S FLAGS
  --context NAME  kube context (default: current)
  -n NAMESPACE    namespace (default: from context) · -A all namespaces
  -l SELECTOR     label selector, e.g. app=api,tier!=cache
  --pod REGEX     only pods whose name matches
  -c CONTAINER    only this container
  --since 10m     how far back to start (0 = all) · --tail N lines per container (k8s: 0 = only new)

Inside the app press ? for help.
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "datatui:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	sub := ""
	if len(args) > 0 && (args[0] == "k8s" || args[0] == "kube" || args[0] == "docker") {
		sub, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("datatui", flag.ContinueOnError)
	// Errors go back to main, which prints them once with a short hint; only
	// -h prints the full usage.
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	q := fs.String("q", "", "initial filter")
	maxLines := fs.Int("max-lines", 5_000_000, "max lines kept in memory")
	follow := fs.Bool("f", false, "follow files")
	showVersion := fs.Bool("version", false, "print version")
	noSplash := fs.Bool("no-splash", false, "skip the startup logo")
	kctx := fs.String("context", "", "kube context")
	ns := fs.String("n", "", "namespace")
	fs.StringVar(ns, "namespace", "", "namespace")
	allNS := fs.Bool("A", false, "all namespaces")
	sel := fs.String("l", "", "label selector")
	fs.StringVar(sel, "selector", "", "label selector")
	podRe := fs.String("pod", "", "pod name regex")
	container := fs.String("c", "", "container")
	since := fs.Duration("since", 10*time.Minute, "start this far back")
	tail := fs.Int64("tail", -1, "lines per container to start with")
	levelField := fs.String("level-field", "", "fields that hold the level")
	timeField := fs.String("time-field", "", "fields that hold the time")
	msgField := fs.String("msg-field", "", "fields that hold the message")

	// Allow flags after positional args: datatui app.log -f
	var pos []string
	rest := args
	for len(rest) > 0 {
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fmt.Fprint(os.Stderr, usage)
				return nil
			}
			return fmt.Errorf("%w (see datatui -h)", err)
		}
		rest = fs.Args()
		if len(rest) > 0 {
			pos = append(pos, rest[0])
			rest = rest[1:]
		}
	}
	if *showVersion {
		fmt.Println("datatui", resolveVersion(version, debug.ReadBuildInfo))
		return nil
	}

	opts := ui.Options{Filter: *q, Version: version, Splash: !*noSplash && !envTrue("DATATUI_NO_SPLASH")}
	opts.Logo = ui.LogoSupported(os.Getenv) && term.IsTerminal(os.Stdout.Fd())
	setFlags := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })
	applyRoles(&opts, setFlags, *levelField, *timeField, *msgField)
	var srcs []source.Source
	switch sub {
	case "k8s", "kube":
		k := &source.K8s{Context: *kctx, Namespace: *ns, AllNS: *allNS, Selector: *sel, Container: *container, Since: k8sSince(*since), Tail: *tail}
		if *podRe != "" {
			re, err := regexp.Compile(*podRe)
			if err != nil {
				return fmt.Errorf("--pod: %w", err)
			}
			k.PodRe = re
		}
		k.Pods = pos
		if k.Selector != "" || k.PodRe != nil || len(k.Pods) > 0 {
			srcs = append(srcs, k)
			title := "k8s"
			if k.Context != "" {
				title += " " + k.Context
			}
			title += " › " + nonEmpty(k.Namespace, "default ns")
			if k.Selector != "" {
				title += " › " + k.Selector
			}
			opts.Title = title
		} else {
			opts.Picker = &ui.Picker{Kind: "k8s", K8s: k}
		}
	case "docker":
		d := &source.Docker{Containers: pos, Since: dockerSince(*since), Tail: *tail}
		if len(pos) > 0 {
			srcs = append(srcs, d)
			opts.Title = "docker › " + strings.Join(pos, ", ")
		} else {
			opts.Picker = &ui.Picker{Kind: "docker", Docker: d}
		}
	default:
		for _, p := range pos {
			if _, err := os.Stat(p); err != nil {
				return err
			}
		}
		if len(pos) > 1 && !*follow {
			// Read once: merge the files by timestamp so rows are in time
			// order across files, not grouped by which file loaded last.
			srcs = append(srcs, source.MergedFiles{Paths: pos})
		} else {
			for _, p := range pos {
				srcs = append(srcs, source.File{Path: p, Follow: *follow})
			}
		}
		if len(pos) > 0 {
			opts.Title = fileTitle(pos)
		}
		if !term.IsTerminal(os.Stdin.Fd()) {
			srcs = append(srcs, source.Stdin{})
			if opts.Title == "" {
				opts.Title = "stdin"
			}
		}
		if len(srcs) == 0 {
			fmt.Fprint(os.Stderr, usage)
			return nil
		}
	}
	opts.Sources = srcs

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := store.New(*maxLines)
	miner := patterns.NewMiner(0.5)
	pipe := ingest.New(st, miner)
	m := ui.New(ctx, st, miner, pipe, opts)
	var popts []tea.ProgramOption
	if opts.Logo {
		popts = append(popts, tea.WithFilter(ui.LogoFilter))
	}
	p := tea.NewProgram(m, popts...)
	// Bubble Tea handles SIGINT and SIGTERM. Quit the same way on SIGHUP
	// (kill -HUP, tmux kill-pane) and SIGQUIT so the terminal is restored
	// instead of the runtime killing the process mid alt-screen.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGHUP, syscall.SIGQUIT)
	go func() {
		for {
			select {
			case <-sigs:
				p.Quit()
			case <-ctx.Done():
				return
			}
		}
	}()
	_, err := p.Run()
	signal.Stop(sigs)
	// Stop the sources, then let the pipeline drain and its loop exit.
	cancel()
	pipe.Close()
	return friendlyErr(err)
}

// applyRoles loads the saved field roles and applies them, with any
// --level-field, --time-field or --msg-field flags taking their place for
// this run. A missing config file is fine; a bad one is reported in the app
// (never fatal) and ignored.
func applyRoles(opts *ui.Options, set map[string]bool, level, tim, msg string) {
	var roles config.Roles
	path, err := config.Path()
	if err != nil {
		opts.Warning = "field roles will not be saved: " + err.Error()
	} else {
		opts.ConfigPath = path
		c, err := config.Load(path)
		if err != nil {
			opts.Warning = "config ignored: " + err.Error()
		}
		roles = c.Roles
	}
	if set["level-field"] {
		roles.Level, opts.RolesFromFlags = config.SplitKeys(level), true
	}
	if set["time-field"] {
		roles.Time, opts.RolesFromFlags = config.SplitKeys(tim), true
	}
	if set["msg-field"] {
		roles.Msg, opts.RolesFromFlags = config.SplitKeys(msg), true
	}
	parse.SetRoleKeys(roles.Level, roles.Time, roles.Msg)
}

// dockerSince turns --since into docker's spelling. docker reads "0s" as
// "from now"; its word for the whole history is "0".
func dockerSince(d time.Duration) string {
	if d <= 0 {
		return "0"
	}
	return d.String()
}

// k8sSince maps --since 0 to source.K8s's "all history" (negative), matching
// docker; a zero K8s.Since means the 10m default.
func k8sSince(d time.Duration) time.Duration {
	if d <= 0 {
		return -1
	}
	return d
}

// fileTitle names the opened files by their base name: the header has little
// room and the directory part of a long path would hide the file name.
func fileTitle(paths []string) string {
	names := make([]string, len(paths))
	for i, p := range paths {
		names[i] = filepath.Base(p)
	}
	return strings.Join(names, ", ")
}

// friendlyErr explains the common "no terminal" failure (cron, CI, ssh
// without -t) instead of only showing the library's raw message.
func friendlyErr(err error) error {
	if err == nil {
		return nil
	}
	if msg := err.Error(); strings.Contains(msg, "TTY") || strings.Contains(msg, "/dev/tty") {
		return fmt.Errorf("no terminal available; datatui needs an interactive terminal (%w)", err)
	}
	return err
}

// envTrue reports whether an on/off environment variable is switched on
// (anything but empty, 0, false, no or off).
func envTrue(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "", "0", "false", "no", "off":
		return false
	}
	return true
}

func nonEmpty(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
