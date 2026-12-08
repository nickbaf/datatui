# Changelog

All notable changes to this project are documented here.
The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project follows [Semantic Versioning](https://semver.org/).

## [Unreleased]

## [1.0.0] - YYYY-MM-DD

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

### Performance
- Lazy, zero-copy field parsing, parallel ingest and a chunked in-memory store:
  about 2 million lines load in ~2 seconds and filter in under a quarter of a
  second. `--max-lines` caps memory use (default 5,000,000 lines).

### Project
- Prebuilt binaries for Linux, macOS and Windows (amd64 and arm64), with
  checksums, and a Homebrew formula.

[Unreleased]: https://github.com/nickbaf/datatui/compare/v1.0.0...HEAD
[1.0.0]: https://github.com/nickbaf/datatui/releases/tag/v1.0.0
