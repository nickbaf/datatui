# Changelog

All notable changes to this project are documented here.
The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project follows [Semantic Versioning](https://semver.org/).

## [Unreleased]

## [1.0.1] - 2026-12-09

### Changed
- New slogans: the splash shows one of five at random on each start
  ("Tail it. Filter it. Fix it.", "Grep less. See more." and friends).

### Added
- Scroll long lines sideways: `shift+→`/`shift+←` or `>`/`<` move the message
  column by a third of its width, `0` goes back to the start, and a sideways
  trackpad swipe or shift+wheel over the table scrolls too. Time, level,
  source and field columns stay in place. A faint `‹` / `›` shows there is
  more to the left / right, and a right-click on a `key=value` after the
  message opens the menu for that field.

## [1.0.0] - 2026-12-08

First public release.

### Sources
- Read logs from a pipe (`kubectl logs -f ... | datatui`), from files
  (`datatui app.log other.jsonl`, with `-f` to keep following and survive log
  rotation), from Kubernetes (`datatui k8s`) and from Docker (`datatui docker`).
- `datatui k8s` opens a picker for context, namespace and pods, or tails pods
  directly with `-n`, `-A`, `-l`, `--pod`, `-c`, `--since` and `--tail`, and
  picks up new pods as they start (like stern).
- Lines from several sources are merged in time order.

### Exploring
- JSON and logfmt fields are detected automatically. Short, useful fields
  become columns; the rest are listed in a sidebar with their top values.
- Click a value to filter on it; right-click to hide it, add it as a column or
  copy it. Nested JSON is flattened (`error.type`).
- A live histogram of log volume with error spikes in red. Drag to zoom into a
  time range, click to jump.
- Pattern grouping (`p`) collapses similar messages into templates such as
  `connection to <*> failed` with counts; show or hide one pattern with a key.
- Detail pane, next/previous error (`e`/`E`), follow/pause (`f`), copy line
  (`y`), save matching lines to a file (`ctrl+s`), command palette (`ctrl+p`)
  and in-app help (`?`).

### Filtering
- A small filter language: free text, `"exact phrases"`, `/regex/`,
  `field:a,b`, `field=value`, number comparisons (`latency_ms>500`), log level
  ranges (`level>=warn`), time ranges (`time>=10:30`), `has:field`, and `-` to
  exclude.
- Filters are shown as chips you can flip or remove with the mouse; typing
  filters live, with Tab completion of field names and values.
- `-q` starts datatui with a filter already applied.

### Favorites and start screen
- Favorites: save the sources you have open (pods, containers, files or a
  command) and the current filter under a name with *Save as favorite…* in
  the command palette, then open them again with `datatui @name`. *Manage
  favorites…* renames and deletes them. `datatui fav list | add | rm` does the
  same from scripts. Favorites are kept in `config.json`.
- A start screen when datatui is run with nothing to open: your favorites,
  then Kubernetes…, Docker… and Open file… (with tab completion). Keyboard
  and mouse, search with `/`, delete with a confirmation.
- `datatui cmd '...'` reads the output of any command (`kubectl logs -f`,
  `stern`, `journalctl -f`, a pipeline). stdout and stderr become rows, a
  failure is reported with its exit status, and the command and its children
  are stopped when datatui quits.

### Field roles
- Right-click any field and choose *Use as level / time / message* when
  automatic detection picks the wrong one. Lines already loaded are re-read in
  the background, and the choice is remembered in `config.json`. The sidebar
  suggests likely candidates, *Reset field roles to automatic* undoes it, and
  `--level-field`, `--time-field` and `--msg-field` set them for one run.

### Look and feel
- A short logo splash on start (`--no-splash` or `DATATUI_NO_SPLASH=1` turns
  it off).
- In terminals that can show images (Ghostty, kitty), the logo sits faded in
  the sidebar's bottom-left corner when there is room (`DATATUI_NO_LOGO=1`
  turns it off).

### Performance
- Lazy, zero-copy field parsing, parallel ingest and a chunked in-memory store:
  about 2 million lines load in ~2 seconds and filter in under a quarter of a
  second. `--max-lines` caps memory use (default 5,000,000 lines).

### Project
- Prebuilt binaries for Linux, macOS and Windows (amd64 and arm64), with
  checksums, and a Homebrew formula.

[Unreleased]: https://github.com/nickbaf/datatui/compare/v1.0.1...HEAD
[1.0.1]: https://github.com/nickbaf/datatui/compare/v1.0.0...v1.0.1
[1.0.0]: https://github.com/nickbaf/datatui/releases/tag/v1.0.0
