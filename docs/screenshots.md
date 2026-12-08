# Screenshots and the demo GIF

Every image in `assets/screenshots/` and `assets/demo/demo.gif` is real
datatui output. A script starts the actual binary in a pseudo-terminal, plays
keys and mouse events at it, and turns the emulated screen into an SVG that
looks like a macOS terminal window. Nothing is drawn by hand, so when the UI
changes you can regenerate everything with one command.

## Regenerate

```sh
go build -o bin/datatui . && go build -o bin/loggen ./cmd/loggen
python3 -m venv /tmp/dtvenv && /tmp/dtvenv/bin/pip install pyte
/tmp/dtvenv/bin/python -I scripts/screenshot.py          # every scene (PNG + SVG)
/tmp/dtvenv/bin/python -I scripts/screenshot.py hero zoom # only some scenes
/tmp/dtvenv/bin/python -I scripts/screenshot.py --list    # scene names
/tmp/dtvenv/bin/python -I scripts/screenshot.py --demo    # assets/demo/demo.gif
```

You need `rsvg-convert` (librsvg) and, for the GIF, ImageMagick 7 (`magick`).
On macOS: `brew install librsvg imagemagick`.

Or run both with `make screenshots` (set `PYTHON=/tmp/dtvenv/bin/python` to
use the virtualenv above).

Stills run datatui with `--no-splash` (and `DATATUI_NO_SPLASH=1`) so they
show the app straight away. The demo GIF turns the splash back on and opens
with four frames of it: the logo, then its pixel dissolve into the app.
Build with `make build VERSION=dev` first so the splash shows a clean version
line.

The whole run takes about two minutes. Each scene waits for the screen to stop
changing before it takes the picture, so a slow machine only makes it slower,
not different.

## Scenes

| file | what it shows |
| --- | --- |
| `hero` | the main view: histogram with two incidents, sources, levels, fields, the table, a hover tooltip |
| `filter` | filter chips (including an excluded term) and highlighted matches |
| `autocomplete` | the filter bar open, suggesting values for `service:` |
| `patterns` | the patterns view (similar messages grouped together) |
| `detail` | the detail pane: every field plus the pretty JSON |
| `zoom` | dragging across the histogram, mid-drag ("release to zoom") |
| `menu` | the right-click menu on a cell |
| `help` | the `?` overlay |
| `k8s` | the pod picker of `datatui k8s` |
| `k8s-live` | live, paused tail of real pods |

The two `k8s` scenes need a reachable cluster with a `shop` namespace. By
default the script uses `/tmp/datatui-kind.kubeconfig` (override it with
`DATATUI_SHOT_KUBECONFIG`). If no cluster answers, those scenes are skipped
and the old images stay as they are.

To add a scene, write a function in `scripts/screenshot.py` with the
`@scene("name")` decorator. It gets the running terminal and returns the window
title, or `None` to skip. Steps are small tuples: `("keys", "abc")`,
`("key", "enter")`, `("click", x, y, button)`, `("press"/"motion"/"release", x, y)`,
`("hover", x, y)`, `("waitfor", "text")`, `("settle",)`. Coordinates are
0-based terminal cells. Set `SHOT_DUMP=1` to print each screen as text, which
makes it easy to find coordinates.

## Demo data

`scripts/gendata.py` writes about 310k JSON lines, split across eight files
named after pods (`checkout-766c7d6879-jwcrf`, ...). The data is seeded and the
timestamps are fixed, so the same command always produces the same files. The
two hours of traffic include:

* about 35 minutes in: payments and checkout lose their database (an error spike)
* about 80 minutes in: a bad checkout deploy makes requests slow (a warning bump)
* about 100 minutes in: a short burst of 503s from the gateway
* the last few minutes: the database problem starts again, so the newest lines are red

The files have no extension, so datatui shortens them to `checkout·jwcrf`
in the SOURCES list. Data lives in `/tmp/datatui-shots` (set
`DATATUI_SHOT_DATA` to move it). Delete that folder to rebuild it. The
script also writes a `loggen` file there for ad-hoc tries.

## How the rendering works

* **Emulator.** [pyte](https://github.com/selectel/pyte), plus a few terminal
  commands Bubble Tea v2 uses that pyte doesn't understand: back-tab (`CSI Z`),
  forward-tab (`CSI I`), repeat (`CSI b`), and scroll up/down (`CSI S`/`CSI T`).
  Without them, partial redraws land in the wrong place and rows look torn.
  The script also drops `CSI > 4;2 m` (a keyboard-mode request), which pyte
  would otherwise read as "underline everything".
* **Exact grid.** Each character is placed at its own x position, so a fallback
  font with different widths can't push text out of line. The font stack is
  JetBrains Mono, SF Mono, Menlo, and then any monospace font.
* **Box and block characters** (`│ ─ ╭ ╮ ━ ▁…█ ░`) are drawn as shapes instead
  of font glyphs. That way borders always join up and histogram bars have no
  gaps. Bar-and-track meters like `███░░░` are drawn as slim bars, so meters on
  neighbouring rows don't merge into one block.
* **Colours** come straight from each cell (datatui uses 24-bit colour), and
  bold is real bold.
* PNGs are rendered at 2x for sharp text on retina screens. The GIF is built
  at 1x without a soft shadow (GIF transparency is all-or-nothing) and stays
  under 5 MB.

## Known quirk

When datatui opens several large files at once, it sorts lines across files
only within a short window as they arrive. If one file finishes loading well
after the others, the newest rows can all come from that one file. The script
checks the bottom of the table and restarts the scene until it shows at least
three pods. You'll see `retrying` in the output when that happens.
