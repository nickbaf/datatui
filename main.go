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
	"github.com/nickbaf/datatui/internal/favorites"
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
  datatui                                     start screen: favorites, k8s, docker, a file
  kubectl logs -f deploy/api | datatui        read from a pipe
  datatui app.log other.jsonl [-f]            open files (-f keeps following)
  datatui k8s                                 pick context, namespace and pods
  datatui k8s -n payments -l app=api          tail matching pods (like stern)
  datatui docker [container...]               tail local Docker containers
  datatui cmd 'kubectl logs -f deploy/api'    run a command and read its output
  datatui @NAME [-q FILTER]                   open a saved favorite

FAVORITES
  Save what is open with ctrl+p → Save as favorite…, then pick it on the
  start screen or open it with datatui @NAME (-q replaces its filter).
  datatui fav list                            list favorites
  datatui fav add NAME [--force] -- ARGS      save ARGS (as you would pass them
                                              to datatui), e.g.
                                              datatui fav add api -- k8s -n prod -l app=api
  datatui fav rm NAME                         delete a favorite
  Favorites live in the config file (see below).

CMD
  One argument is a shell command line (sh -c); several are a program and
  its arguments. Flags for datatui go first: datatui cmd -q err -- stern api.
  stdout and stderr both become rows; the command stops when datatui quits.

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
	if len(args) > 0 && args[0] == "fav" {
		return runFav(args[1:], os.Stdout, os.Stderr)
	}
	c, err := parseCLI(args)
	if err != nil {
		return err
	}
	if c.help {
		fmt.Fprint(os.Stderr, usage)
		return nil
	}
	if c.version {
		fmt.Println("datatui", resolveVersion(version, debug.ReadBuildInfo))
		return nil
	}

	opts := ui.Options{Filter: c.q, Version: version, Splash: !c.noSplash && !envTrue("DATATUI_NO_SPLASH")}
	opts.Logo = ui.LogoSupported(os.Getenv) && term.IsTerminal(os.Stdout.Fd())
	applyRoles(&opts, c.set, c.levelField, c.timeField, c.msgField)
	favs := loadFavorites(&opts)
	stdinTTY := term.IsTerminal(os.Stdin.Fd())
	switch {
	case c.fav != "":
		f, ok := findFavorite(favs, c.fav)
		if !ok {
			return fmt.Errorf("no favorite named %q (see datatui fav list)", c.fav)
		}
		srcs, title, err := favorites.Sources(f)
		if err != nil {
			return err
		}
		opts.Sources, opts.Title = srcs, title
		if !c.set["q"] {
			opts.Filter = f.Filter
		}
	case c.sub == "" && len(c.pos) == 0 && stdinTTY:
		// Nothing to open: start on the launcher (favorites, k8s, docker,
		// a file).
		opts.Launcher = true
	default:
		srcs, title, picker, err := c.sources(!stdinTTY)
		if err != nil {
			return err
		}
		if len(srcs) == 0 && picker == nil {
			fmt.Fprint(os.Stderr, usage)
			return nil
		}
		opts.Sources, opts.Title, opts.Picker = srcs, title, picker
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := store.New(c.maxLines)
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
	_, err = p.Run()
	signal.Stop(sigs)
	// Stop the sources, then let the pipeline drain and its loop exit.
	cancel()
	// Commands (cmd, command favorites) are stopped here, before exiting:
	// cancelling alone does not wait, and they must not outlive datatui.
	source.StopCommands(2 * time.Second)
	pipe.Close()
	return friendlyErr(err)
}

// cli is the parsed command line.
type cli struct {
	sub string   // "", "k8s", "docker" or "cmd"
	fav string   // favorite name from @name
	pos []string // positional arguments (files, pods, containers, the command)
	set map[string]bool

	help, version, follow, noSplash, allNS bool
	q, kctx, ns, sel, podRe, container     string
	levelField, timeField, msgField        string
	maxLines                               int
	since                                  time.Duration
	tail                                   int64
}

// sourceFlags only make sense with a source given on the command line, not
// with @name (the favorite already says what to open).
var sourceFlags = []string{"f", "context", "n", "namespace", "A", "l", "selector", "pod", "c", "since", "tail"}

// parseCLI reads the command line without acting on it.
func parseCLI(args []string) (*cli, error) {
	c := &cli{set: map[string]bool{}}
	if len(args) > 0 {
		switch a := args[0]; {
		case a == "k8s" || a == "kube" || a == "docker" || a == "cmd":
			c.sub, args = a, args[1:]
			if c.sub == "kube" {
				c.sub = "k8s"
			}
		case strings.HasPrefix(a, "@"):
			c.fav, args = config.SanitizeName(a), args[1:]
			if c.fav == "" {
				return nil, errors.New("@ needs a favorite name, e.g. datatui @api (see datatui fav list)")
			}
		}
	}
	fs := flag.NewFlagSet("datatui", flag.ContinueOnError)
	// Errors go back to main, which prints them once with a short hint; only
	// -h prints the full usage.
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	fs.StringVar(&c.q, "q", "", "initial filter")
	fs.IntVar(&c.maxLines, "max-lines", 5_000_000, "max lines kept in memory")
	fs.BoolVar(&c.follow, "f", false, "follow files")
	fs.BoolVar(&c.version, "version", false, "print version")
	fs.BoolVar(&c.noSplash, "no-splash", false, "skip the startup logo")
	fs.StringVar(&c.kctx, "context", "", "kube context")
	fs.StringVar(&c.ns, "n", "", "namespace")
	fs.StringVar(&c.ns, "namespace", "", "namespace")
	fs.BoolVar(&c.allNS, "A", false, "all namespaces")
	fs.StringVar(&c.sel, "l", "", "label selector")
	fs.StringVar(&c.sel, "selector", "", "label selector")
	fs.StringVar(&c.podRe, "pod", "", "pod name regex")
	fs.StringVar(&c.container, "c", "", "container")
	fs.DurationVar(&c.since, "since", 10*time.Minute, "start this far back")
	fs.Int64Var(&c.tail, "tail", -1, "lines per container to start with")
	fs.StringVar(&c.levelField, "level-field", "", "fields that hold the level")
	fs.StringVar(&c.timeField, "time-field", "", "fields that hold the time")
	fs.StringVar(&c.msgField, "msg-field", "", "fields that hold the message")

	parse := func(a []string) error {
		if err := fs.Parse(a); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				c.help = true
				return nil
			}
			return fmt.Errorf("%w (see datatui -h)", err)
		}
		return nil
	}
	if c.sub == "cmd" {
		// Flags first; everything from the first non-flag (or after --)
		// is the command, untouched: datatui cmd -q err -- kubectl logs -f x
		if err := parse(args); err != nil {
			return nil, err
		}
		c.pos = fs.Args()
	} else {
		// Allow flags after positional args: datatui app.log -f
		rest := args
		for len(rest) > 0 && !c.help {
			before := rest
			if err := parse(rest); err != nil {
				return nil, err
			}
			rest = fs.Args()
			afterDashes := len(rest) < len(before) && before[len(before)-len(rest)-1] == "--"
			if len(rest) > 0 {
				// @name after flags (datatui -q err @api) is the favorite,
				// as it is first; after -- it is a file name.
				if c.sub == "" && c.fav == "" && len(c.pos) == 0 && !afterDashes && strings.HasPrefix(rest[0], "@") {
					if c.fav = config.SanitizeName(rest[0]); c.fav == "" {
						return nil, errors.New("@ needs a favorite name, e.g. datatui @api (see datatui fav list)")
					}
				} else {
					c.pos = append(c.pos, rest[0])
				}
				rest = rest[1:]
			}
		}
	}
	fs.Visit(func(f *flag.Flag) { c.set[f.Name] = true })
	if c.fav != "" && !c.help && !c.version {
		if len(c.pos) > 0 {
			return nil, fmt.Errorf("@%s opens a favorite; it takes no other files or names (got %q)", c.fav, c.pos[0])
		}
		for _, n := range sourceFlags {
			if c.set[n] {
				return nil, fmt.Errorf("-%s cannot be used with @%s: the favorite says what to open (change it with datatui fav add %s --force -- ...)", n, c.fav, c.fav)
			}
		}
	}
	if c.sub == "cmd" && len(c.pos) == 0 && !c.help && !c.version {
		return nil, errors.New("cmd needs a command, e.g. datatui cmd 'kubectl logs -f deploy/api' (see datatui -h)")
	}
	return c, nil
}

// sources builds what the command line asks to open. withStdin adds the
// standard input (when it is a pipe). picker is set when the k8s or docker
// picker should ask first.
func (c *cli) sources(withStdin bool) (srcs []source.Source, title string, picker *ui.Picker, err error) {
	switch c.sub {
	case "k8s":
		k := &source.K8s{Context: c.kctx, Namespace: c.ns, AllNS: c.allNS, Selector: c.sel, Container: c.container, Since: k8sSince(c.since), Tail: c.tail}
		if c.podRe != "" {
			re, err := regexp.Compile(c.podRe)
			if err != nil {
				return nil, "", nil, fmt.Errorf("--pod: %w", err)
			}
			k.PodRe = re
		}
		k.Pods = c.pos
		if k.Selector == "" && k.PodRe == nil && len(k.Pods) == 0 {
			return nil, "", &ui.Picker{Kind: "k8s", K8s: k}, nil
		}
		title = "k8s"
		if k.Context != "" {
			title += " " + k.Context
		}
		title += " › " + nonEmpty(k.Namespace, "default ns")
		if k.Selector != "" {
			title += " › " + k.Selector
		}
		return []source.Source{k}, title, nil, nil
	case "docker":
		d := &source.Docker{Containers: c.pos, Since: dockerSince(c.since), Tail: c.tail}
		if len(c.pos) == 0 {
			return nil, "", &ui.Picker{Kind: "docker", Docker: d}, nil
		}
		return []source.Source{d}, "docker › " + strings.Join(c.pos, ", "), nil, nil
	case "cmd":
		cmd := &source.Command{Argv: c.pos}
		if len(c.pos) == 1 {
			cmd = &source.Command{Shell: c.pos[0]}
		}
		return []source.Source{cmd}, "cmd › " + cmd.String(), nil, nil
	}
	for _, p := range c.pos {
		if _, err := os.Stat(p); err != nil {
			return nil, "", nil, err
		}
	}
	if len(c.pos) > 1 && !c.follow {
		// Read once: merge the files by timestamp so rows are in time
		// order across files, not grouped by which file loaded last.
		srcs = append(srcs, source.MergedFiles{Paths: c.pos})
	} else {
		for _, p := range c.pos {
			srcs = append(srcs, source.File{Path: p, Follow: c.follow})
		}
	}
	if len(c.pos) > 0 {
		title = fileTitle(c.pos)
	}
	if withStdin {
		srcs = append(srcs, source.Stdin{})
		if title == "" {
			title = "stdin"
		}
	}
	return srcs, title, nil, nil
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
