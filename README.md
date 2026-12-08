# datatui

A log explorer for the terminal that feels like a modern app. Point it at Kubernetes, Docker, a file or a pipe, then search, filter and drill into JSON logs with the mouse or the keyboard.

```
kubectl logs -f deploy/api | datatui
datatui k8s                      # pick context → namespace → pods
datatui k8s -n shop -l app=api   # tail matching pods, follows new ones
datatui docker                   # pick local containers
datatui app.log other.jsonl -f   # files, keep following
```

## What makes it different

- **Fields become columns.** JSON keys are detected automatically. Short, useful fields appear as columns; the rest are listed in the sidebar with their top values. Click a value to filter on it, right-click to hide it, add it as a column, or copy it.
- **A live histogram.** The strip at the top shows log volume over time, with error spikes in red. Drag across it to zoom into a time range; click to jump there.
- **Pattern grouping.** Press `p` and 100,000 lines collapse into the handful of message shapes they really are (`connection to <*> failed: timeout after <*>` ×4,012). Show only one pattern, or hide noisy ones with one key.
- **Filters you can see.** Every filter is a chip in the filter bar. Click a chip to flip include/exclude, click × to remove it. Typing filters live, with Tab completion of field names and values.
- **Fast.** 2 million lines load in about 2 seconds and filter in under a quarter of a second.

## Filter language

| Type | Meaning |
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

All terms must match. Nested JSON is flattened: `error.type=Timeout`.

## Keys

`/` filter · `p` patterns · `f` follow/pause · `enter` detail pane · `tab` move focus · `e`/`E` next/previous error · `z` reset zoom · `C` clear filters · `y` copy line · `ctrl+s` save matches to a file · `ctrl+p` command palette · `?` help · `q` quit

## Build

```
go build -o bin/datatui .
go run ./cmd/loggen -rate 2000 | ./bin/datatui   # fake logs for trying it out
go test ./...
```
