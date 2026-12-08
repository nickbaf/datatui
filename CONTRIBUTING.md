# Contributing to datatui

Thanks for helping out! Bug reports, ideas and pull requests are all welcome.
For anything bigger than a small fix, please open an issue first so we can
agree on the approach before you spend time on it.

## Development setup

You need **Go** at the version listed in [`go.mod`](go.mod) and `make`.
Docker and a Kubernetes cluster (for example [kind](https://kind.sigs.k8s.io))
are only needed if you are working on those sources.

```sh
git clone https://github.com/nickbaf/datatui
cd datatui
make build                                    # -> bin/datatui
go run ./cmd/loggen -rate 2000 | ./bin/datatui  # try it with fake logs
```

`cmd/loggen` produces realistic fake logs: `-rate` lines per second, `-n` total
lines, `-format json|logfmt|mixed`, and `-back` to backdate timestamps.

### Make targets

| Target | What it does |
|---|---|
| `make build` | Build `bin/datatui` |
| `make test` | All tests with the race detector (`go test -race ./...`) |
| `make test-short` | Quick tests only (`-short`), for a fast edit loop |
| `make fuzz` | Run every fuzz target for a short while |
| `make lint` | `gofmt`, `go vet`, `staticcheck` and `golangci-lint` (pinned, same as CI) |
| `make e2e` | End-to-end tests that drive the real binary |
| `make bench` | Benchmarks for parsing, filtering and the store |
| `make demo` | Launch datatui on generated logs |
| `make screenshots` | Regenerate the README images ([docs/screenshots.md](docs/screenshots.md)) |
| `make clean` | Remove `bin/`, `dist/` and `coverage.out` |

Before opening a pull request, run at least `make lint test`. CI runs the same
checks on Linux and macOS (see [`.github/workflows/ci.yml`](.github/workflows/ci.yml)).

## Architecture

Lines flow in one direction: **source → ingest → store → ui**.

| Package | Role |
|---|---|
| `main.go`, `favcmd.go` | Command line: reads flags, picks sources (stdin, files, `k8s`, `docker`, `cmd`, `@favorite`) and starts the UI, or the start screen when there is nothing to open; `datatui fav ...` manages favorites. |
| `internal/source` | Where lines come from: `Stdin`, `File` (follows and survives log rotation), `MergedFiles` (several files merged by timestamp), `K8s` (via client-go, picks up new pods; `Client` takes a fake clientset in tests), `Docker` (via the `docker` CLI; `Bin` points at a fake one in tests) and `Command` (runs a program in its own process group and reads its stdout and stderr; `StopCommands` stops them on exit). Each source pushes lines into a `Sink`. |
| `internal/favorites` | Turns saved favorites into sources and back (`Sources`, `FromSources`), and describes them for the start screen and `datatui fav list`. |
| `internal/ingest` | The `Pipeline`: batches raw lines, parses them in parallel, keeps lines from several sources in time order with a short reorder window, assigns each line a message pattern, and appends to the store. |
| `internal/parse` | Turns one raw line into an `Entry`. JSON and logfmt fields are read lazily and without copying (`walkJSON`, `findJSON`, `walkLogfmt`), so lines nobody looks at stay cheap. `SetRoleKeys` adds preferred keys for the level, time and message; `Entry.Reparse` applies a change to stored lines (the UI does this through `Pipeline.Reparse` and `Store.Rebuild`, copy-on-write). |
| `internal/query` | The filter language (`level>=warn -msg:health`): tokenizing, parsing, matching and highlight ranges. |
| `internal/store` | Append-only, chunked in-memory store. The UI reads from cheap `Snapshot` views while ingest keeps writing; old rows are evicted past `--max-lines`. Also keeps per-field statistics for the sidebar. |
| `internal/config` | The settings file (`config.json` in the user config dir, or `$DATATUI_CONFIG`): field roles chosen in the app and favorites. Written atomically; a bad file is reported, ignored and never overwritten; favorites it cannot use are skipped with a warning but kept. Tests always point `DATATUI_CONFIG` at a temporary path. |
| `internal/patterns` | A simplified [Drain](https://jiemingzhu.github.io/pub/pjhe_icws2017.pdf) miner that groups messages into templates like `connection to <*> failed`. |
| `internal/ui` | The Bubble Tea app: model, input handling, rendering, overlays (help, palette, detail, prompts), the start screen (`launcher.go`), favorites (`favorites.go`), the k8s/docker picker and background jobs. `ui_test.go` has a small harness (`newHarness`, `key`, `typeText`, `click`, `screen`) for driving the app in tests. |

## Tests

- Every bug fix should come with a regression test.
- Tests must be deterministic, fast and offline: no network, no real cluster,
  no sleeps that depend on machine speed.
- Fuzz targets (`func FuzzXxx`) need a seed corpus so they also run as normal
  tests. CI discovers every fuzz target automatically and fuzzes each for 20s.
  If CI finds a crash, the failing input is uploaded as the `fuzz-failures`
  artifact; drop it into `testdata/fuzz/<FuzzName>/` to reproduce it locally.

## Commit messages

Use [Conventional Commits](https://www.conventionalcommits.org): `feat:`,
`fix:`, `perf:`, `refactor:`, `docs:`, `test:`, `ci:`, `chore:`, `deps:`.
Release notes are grouped by these prefixes automatically.

## Releasing

Releases are built by [GoReleaser](https://goreleaser.com) from
[`.goreleaser.yaml`](.goreleaser.yaml) when a version tag is pushed.

1. Move the **Unreleased** notes in [`CHANGELOG.md`](CHANGELOG.md) under a new
   version heading with today's date, and commit.
2. Tag and push:
   ```sh
   git tag -a v1.0.0 -m "v1.0.0"
   git push origin v1.0.0
   ```
3. The [Release workflow](.github/workflows/release.yml) runs the tests, then
   builds Linux, macOS and Windows binaries (amd64 and arm64), and publishes a
   GitHub release with `.tar.gz` / `.zip` archives and `checksums.txt`.

To try the release build locally without publishing anything:

```sh
goreleaser check
goreleaser release --snapshot --clean   # output in dist/ (git-ignored)
```

### Homebrew tap (optional)

The release also generates a Homebrew cask for `nickbaf/homebrew-tap`, so
users can `brew install nickbaf/tap/datatui`. GoReleaser pushes it over SSH
with a deploy key that can write only to the tap:

1. The public repository `nickbaf/homebrew-tap` holds the casks.
2. An SSH key pair: the public half is a deploy key on the tap with write
   access, the private half is the Actions secret `HOMEBREW_TAP_SSH_KEY` here.
   To rotate it: `ssh-keygen -t ed25519 -N "" -f key`, then
   `gh repo deploy-key add key.pub -R nickbaf/homebrew-tap --allow-write` and
   `gh secret set HOMEBREW_TAP_SSH_KEY -R nickbaf/datatui < key`.

Without the secret the release still succeeds; GoReleaser just skips pushing
the cask (`skip_upload` in `.goreleaser.yaml`).
