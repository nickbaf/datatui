<p align="center">
  <img src="assets/brand/logo-wordmark.svg" width="560" alt="datatui: a cartoon CRT monitor in red sneakers inspecting logs with a magnifying glass, next to the word datatui">
</p>

<p align="center">
  <img src="assets/brand/taglines.svg" width="560" alt="Tail it. Filter it. Fix it."><br>
  A fast, mouse-friendly log explorer for the terminal. Point it at Kubernetes, Docker, a file or a pipe.
</p>

<p align="center">
  <a href="https://github.com/nickbaf/datatui/actions/workflows/ci.yml"><img src="https://github.com/nickbaf/datatui/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/nickbaf/datatui/actions/workflows/codeql.yml"><img src="https://github.com/nickbaf/datatui/actions/workflows/codeql.yml/badge.svg" alt="CodeQL"></a>
  <a href="https://github.com/nickbaf/datatui/releases"><img src="https://img.shields.io/github/v/release/nickbaf/datatui?sort=semver" alt="Release"></a>
  <a href="https://pkg.go.dev/github.com/nickbaf/datatui"><img src="https://pkg.go.dev/badge/github.com/nickbaf/datatui.svg" alt="Go Reference"></a>
  <a href="https://goreportcard.com/report/github.com/nickbaf/datatui"><img src="https://goreportcard.com/badge/github.com/nickbaf/datatui" alt="Go Report Card"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue.svg" alt="MIT License"></a>
  <a href="https://buymeacoffee.com/nikobaf"><img src="https://img.shields.io/badge/buy%20me%20a%20coffee-ffdd00?logo=buymeacoffee&logoColor=black" alt="Buy me a coffee"></a>
</p>

<p align="center">
  <img src="assets/screenshots/hero.png" alt="datatui showing 311k log lines from eight pods, with a volume histogram, sources, levels, fields and a log table">
</p>

## It really is this easy

```sh
kubectl logs -f deploy/api | datatui     # anything you can pipe
datatui app.log other.jsonl              # one or more files (-f keeps following)
datatui k8s                              # pick context, namespace and pods
datatui docker                           # pick local containers
datatui                                  # start screen: your favorites, k8s, docker or a file
```

That is the whole setup. No config file, no index, no server. JSON and logfmt
fields are found automatically, plain text works too, and everything can be
done with the mouse or the keyboard. Press `?` inside the app for help.

datatui opens with a short logo splash while your logs load. Any key or click
skips it, and `--no-splash` (or `DATATUI_NO_SPLASH=1`) turns it off.

<p align="center">
  <img src="assets/demo/demo.gif" alt="Demo: the logo splash dissolves into the app, then open logs, type a filter, drag to zoom, group into patterns, hide a noisy pattern, open the detail pane">
</p>

## Install

**Go** (1.27 or newer):

```sh
go install github.com/nickbaf/datatui@latest
```

**Prebuilt binaries** for Linux, macOS and Windows (amd64 and arm64) are on the
[releases page](https://github.com/nickbaf/datatui/releases).

**Homebrew:**

```sh
brew install nickbaf/tap/datatui
```

**From source:**

```sh
git clone https://github.com/nickbaf/datatui && cd datatui
make build            # -> bin/datatui
make demo             # try it on generated logs
```

## What you get

### Fields become columns

JSON keys are detected as lines arrive. Short, useful fields become columns,
and the rest are listed in the sidebar with their top values. Click a value to
filter on it. Right-click to exclude it, add it as a column or copy it. Nested
JSON is flattened, so `error.type` is just another field.

Plain-text lines get their level and time picked out too, in the common
shapes: Kubernetes klog headers (`E0102 15:04:05.000000 ...`), Python
`logging`, Laravel and Apache error-log levels, zap's tab-separated console
output, Apache and nginx access-log times, and container runtime (CRI)
prefixes. Serilog's compact JSON keys (`@t`, `@l`, `@m`, `@mt`) are read as
time, level and message.

<p align="center"><img src="assets/screenshots/menu.png" width="85%" alt="Right-click menu on a field value"></p>

### A histogram you can drag

The strip at the top shows log volume over time, with errors in red and
warnings in amber. Drag across it to zoom into a time range, click to jump
there, press `z` to zoom back out.

<p align="center"><img src="assets/screenshots/zoom.png" width="85%" alt="Dragging across the histogram to zoom into a time range"></p>

### Filters you can see

Type `/` and start typing: the table filters live. Tab completes field names
and values. Every term becomes a chip; click a chip to flip include and
exclude, or its `×` to remove it. Matches are highlighted.

<p align="center"><img src="assets/screenshots/filter.png" width="85%" alt="Filter chips with highlighted matches"></p>
<p align="center"><img src="assets/screenshots/autocomplete.png" width="85%" alt="Autocomplete suggesting values for service:"></p>

### 311,000 lines, nine patterns

Press `p` and similar messages collapse into templates such as
`connection to <*> failed: timeout after <*>`, with counts.
Show only one pattern, or hide the noisy ones with a single key.

<p align="center"><img src="assets/screenshots/patterns.png" width="85%" alt="Patterns view grouping log messages into templates"></p>

### Every detail, one key away

Press `enter` for the detail pane: every field, plus the pretty-printed JSON.
Click any field there to filter on it.

<p align="center"><img src="assets/screenshots/detail.png" width="85%" alt="Detail pane with fields and pretty JSON"></p>

### Kubernetes and Docker built in

`datatui k8s` walks you through context, namespace and pods, then tails them
like `stern`, picking up new pods as they start. `datatui docker` does the
same for local containers. Lines from every source are merged in time order.

<p align="center"><img src="assets/screenshots/k8s.png" width="85%" alt="Kubernetes pod picker"></p>
<p align="center"><img src="assets/screenshots/k8s-live.png" width="85%" alt="Live tail of several Kubernetes pods"></p>

### Fast

About 2 million lines load in roughly 2 seconds and filter in under a quarter
of a second. Fields are read lazily and without copying, parsing runs in
parallel, and `--max-lines` caps memory (default 5,000,000 lines).

### Favorites

Save what you are looking at and come back to it in one step. Open any
logs, press `ctrl+p` and pick **Save as favorite…**: the sources (pods,
containers, files or a command) and the current filter are saved under a
name you choose. Next time, run `datatui` with no arguments and pick it from
the start screen, or open it directly with `datatui @name`.

```sh
datatui @api                       # open the favorite "api"
datatui @api -q 'level>=warn'      # same sources, a different filter
datatui fav list                   # what is saved
datatui fav add api -- k8s --context prod -n payments -l app=api
datatui fav add web -- docker web db
datatui fav add app -- -f /var/log/app.log
datatui fav add tail -- cmd 'kubectl logs -f deploy/api -n prod'
datatui fav rm web
```

`fav add NAME -- ARGS` takes the same arguments you would give datatui
(`--force` replaces a favorite that already has the name). A Kubernetes
favorite without `-l`, `--pod` or pod names follows every pod in the
namespace; a Docker favorite without names follows every running container.

**A command as a source.** `datatui cmd '...'` runs a command and reads its
output, so anything that prints logs can be a favorite: `kubectl logs -f`,
`stern`, `journalctl -f`, `ssh host tail -F ...` or your own pipeline. One
argument is a shell command line (`sh -c`, `cmd /c` on Windows); several are
a program and its arguments. Both stdout and stderr become rows, a failing
command shows its exit status and last error line, and the command and
everything it started are stopped when datatui quits. It gets no terminal of
its own, so a command that asks for a password or a login will fail rather
than wait; log in first.

Logs piped into datatui cannot be saved (there is nothing to run again):
save the command instead, as above.

**The start screen** lists your favorites with a short description
(`k8s · prod/payments · app=api`), then *Kubernetes…*, *Docker…* and *Open
file…* (type a path; `tab` completes). Use `↑↓` or `j k` and `enter`, `/` to
search, `d` to delete (it asks first), `r` to rename, `q` to quit, or the
mouse: click to open, wheel to scroll, right-click for Open, Rename and
Delete. *Manage favorites…* in the command palette renames and deletes them
while logs are open.

Favorites are kept in the same `config.json` as the field roles (see
[below](#when-detection-gets-it-wrong)), one object per favorite with a
`kind` of `k8s`, `docker`, `files` or `command`:

```json
{"favorites": [
  {"name": "api", "kind": "k8s", "context": "prod", "namespace": "payments",
   "selector": "app=api", "filter": "level>=warn"},
  {"name": "web", "kind": "docker", "containers": ["web", "db"]},
  {"name": "app", "kind": "files", "paths": ["/var/log/app.log"], "follow": true},
  {"name": "tail", "kind": "command", "command": "kubectl logs -f deploy/api -n prod"}
]}
```

Other keys: `allNamespaces`, `podRegex`, `pods`, `container`, `since`
(`"1h"`, `"0"` for all history) and `tail` for `k8s` (`since` and `tail` also
for `docker`), and `argv` (a list) instead of `command`. Names are unique
(ignoring case). A favorite this version does not understand is skipped with
a warning and left in the file untouched.

## Filter language

| You type | It means |
|---|---|
| `timeout` | text anywhere in the line (case-insensitive) |
| `"db timeout"` | exact phrase |
| `/time.?out/` | regular expression (case-sensitive if it has capitals) |
| `level:error,warn` | field contains any of the values |
| `user_id=42` | field equals exactly |
| `latency_ms>500` | number comparison (`>` `>=` `<` `<=`) |
| `level>=warn` | warnings and worse |
| `time>=10:30` | time range (the histogram writes these for you) |
| `-pod:canary` | a leading `-` excludes |
| `has:trace_id` | field exists |
| `"user id"=42` | quote a key that has spaces or `: = < >` in it |

All terms must match. Nested JSON is flattened: `error.type=Timeout`.

## Keys

<p align="center"><img src="assets/screenshots/help.png" width="85%" alt="In-app help overlay"></p>

`/` filter · `p` patterns · `f` follow/pause · `enter` detail pane · `tab` move
focus · `shift+→`/`shift+←` (or `>`/`<`, a sideways swipe, shift+wheel) scroll
long lines sideways, `0` back to the start · `e`/`E` next/previous error · `z`
reset zoom · `C` clear filters · `y` copy line · `ctrl+s` save matches to a
file · `ctrl+p` command palette (also *Save as favorite…*) · `?` help · `q` quit

## Command line

```text
datatui                          start screen (favorites, k8s, docker, a file)
datatui [FILE...] [flags]        files and/or stdin
datatui k8s [POD...] [flags]     Kubernetes
datatui docker [CONTAINER...]    Docker
datatui cmd [flags] COMMAND...   run a command and read its output
datatui @NAME [flags]            open a favorite (-q replaces its filter)
datatui fav list                 list favorites
datatui fav add NAME [--force] -- ARGS
                                 save ARGS (what you would pass datatui) as a favorite
datatui fav rm NAME              delete a favorite

-q FILTER         start with a filter, e.g. -q 'level>=warn -msg:health'
-f                keep following files as they grow (survives rotation)
--max-lines N     keep at most N lines in memory (default 5000000)
--no-splash       skip the startup logo animation (or set DATATUI_NO_SPLASH=1)
--context NAME    kube context (default: current)
-n NAMESPACE      namespace · -A all namespaces
-l SELECTOR       label selector, e.g. app=api,tier!=cache
--pod REGEX       only pods whose name matches
-c CONTAINER      only this container
--since 10m       how far back to start (0 = all history)
--tail N          start with the last N lines per container (k8s: 0 = only new lines)
--level-field K   field(s) that hold the level, comma-separated (e.g. sev,log.sev)
--time-field K    field(s) that hold the time
--msg-field K     field(s) that hold the message
--version         print the version
```

The `--…-field` flags apply to this run only and are not saved.

In kitty and Ghostty (cmux too), a faded copy of the logo sits in the bottom
left corner of the sidebar when there is room for it. Set `DATATUI_NO_LOGO=1`
to hide it. It is never shown inside tmux or screen, or with `NO_COLOR` set.

## When detection gets it wrong

datatui finds the level, time and message on its own for the usual key names
(`level`, `severity`, `ts`, `msg`, `message`…). When a log uses something else,
say `"sev":"E"`, `"when":"…"` or `"text2":"…"`, tell it which field to use:

- **Right-click the field** (in the detail pane, the sidebar or a table cell)
  and pick *Use as level*, *Use as time* or *Use as message*. Every line is
  read again in the background, so levels, the histogram, patterns and filters
  like `level:error` work at once. Pick *Stop using as …* to undo it, or run
  *Reset field roles to automatic* from the command palette (`ctrl+p`).
- **Or follow the hint**: when most lines have no level (or time) but a field's
  values clearly are levels (or times), the sidebar suggests it under LEVELS.
  Click it to use it, or `×` to dismiss.
- **Or pass a flag**: `datatui --level-field sev app.log`.

The detail pane shows where each value came from (`level  error  ← sev`).
Nested keys use dots (`log.sev`) and names match in any case. Choices made in
the app are remembered in `config.json` in your user config directory
(`~/.config/datatui` on Linux, `~/Library/Application Support/datatui` on
macOS), or at the path in `DATATUI_CONFIG`:

```json
{"roles": {"level": ["sev"], "time": [], "msg": []}}
```

## Built to be robust

datatui is tested much harder than most terminal tools:

- **Fuzzing** of the parser, the filter language, pattern mining and rendering,
  compared against Go's own `encoding/json` where it applies. CI fuzzes every
  target on each push.
- **End-to-end tests** that run the real binary in a pseudo-terminal and check
  what is on screen, including that the terminal is restored on exit.
- **A random-input stress test** that throws thousands of keys, clicks, drags
  and resizes at the UI, from 1x1 up to 300x120.
- **Hostile input**: escape codes in log lines are cleaned before drawing,
  4 MiB lines, wide characters and emoji, invalid UTF-8, 500 sources and 300
  fields.
- Everything runs with the race detector, on Linux and macOS.

## Contributing

Bug reports and pull requests are welcome. See [CONTRIBUTING.md](CONTRIBUTING.md)
for the development setup, `make` targets and how the code is laid out, and
[docs/screenshots.md](docs/screenshots.md) for regenerating the images above.

## Support

datatui is free and always will be. If it saved you some time digging
through logs, you can say thanks with a coffee. It keeps the project going.

<p>
  <a href="https://buymeacoffee.com/nikobaf"><img src="https://img.shields.io/badge/Buy%20me%20a%20coffee-ffdd00?style=for-the-badge&logo=buymeacoffee&logoColor=black" alt="Buy me a coffee"></a>
</p>

Starring the repo, reporting bugs and telling a friend help just as much.

## License

[MIT](LICENSE)
