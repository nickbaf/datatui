#!/usr/bin/env python3
"""Drive the real datatui binary in a pty and render pixel-exact screenshots.

Every screenshot is the actual program output: the binary runs in a
pseudo-terminal, a scripted list of steps (keys, mouse clicks, drags, waits)
is played against it, and the emulated screen (pyte) is rendered to an SVG
that looks like a macOS terminal window. rsvg-convert then rasterises it to
a 2x PNG.

    python scripts/screenshot.py                 # every scene
    python scripts/screenshot.py hero filter     # just these
    python scripts/screenshot.py --list
    python scripts/screenshot.py --demo          # assets/demo/demo.gif

Requirements: pyte (pip install pyte), rsvg-convert, and ImageMagick
(`magick`) for the GIF. Build the binaries first (`make build` or
`go build -o bin/datatui . && go build -o bin/loggen ./cmd/loggen`).
See docs/screenshots.md.
"""
import argparse
import fcntl
import os
import pty
import re
import select
import shutil
import signal
import struct
import subprocess
import sys
import tempfile
import termios
import time
from html import escape

import pyte

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
BIN = os.path.join(ROOT, "bin", "datatui")
LOGGEN = os.path.join(ROOT, "bin", "loggen")
SHOTS = os.path.join(ROOT, "assets", "screenshots")
DEMO = os.path.join(ROOT, "assets", "demo")
DATA = os.environ.get("DATATUI_SHOT_DATA", "/tmp/datatui-shots")
KUBECONFIG = os.environ.get("DATATUI_SHOT_KUBECONFIG", "/tmp/datatui-kind.kubeconfig")

# ---------------------------------------------------------------- colours

BG = "#16181d"  # datatui's own background; used for "default" cells
FG = "#d7dae0"
ANSI = {
    "black": "#15161e", "red": "#f7768e", "green": "#9ece6a", "brown": "#e0af68",
    "yellow": "#e0af68", "blue": "#7aa2f7", "magenta": "#bb9af7", "cyan": "#7dcfff",
    "white": "#a9b1d6",
    "brightblack": "#414868", "brightred": "#ff7a93", "brightgreen": "#b9f27c",
    "brightbrown": "#ff9e64", "brightyellow": "#ff9e64", "brightblue": "#7da6ff",
    "brightmagenta": "#bb9af7", "bfightmagenta": "#bb9af7",  # sic: pyte typo
    "brightcyan": "#0db9d7", "brightwhite": "#c0caf5",
}


def color(c, default):
    if c in (None, "", "default"):
        return default
    if c in ANSI:
        return ANSI[c]
    if len(c) == 6 and all(ch in "0123456789abcdefABCDEF" for ch in c):
        return "#" + c.lower()
    return default


# ---------------------------------------------------------------- emulator


class Screen(pyte.Screen):
    """pyte.Screen plus the cursor/scroll sequences Bubble Tea v2's renderer
    uses that pyte lacks: CBT (CSI Z), CHT (CSI I), REP (CSI b), SU/SD
    (CSI S / CSI T). Without these, incremental redraws land in the wrong
    cells and screenshots show torn rows."""

    _last = " "

    def draw(self, data):
        if data:
            self._last = data[-1]
        super().draw(data)

    def cursor_back_tab(self, count=None, **_):
        for _ in range(count or 1):
            stops = [s for s in self.tabstops if s < self.cursor.x]
            self.cursor.x = max(stops) if stops else 0

    def cursor_forward_tab(self, count=None, **_):
        for _ in range(count or 1):
            self.tab()

    def repeat_last(self, count=None, **_):
        super().draw(self._last * (count or 1))

    def _region(self):
        if self.margins:
            return self.margins.top, self.margins.bottom
        return 0, self.lines - 1

    def scroll_up(self, count=None, **_):
        top, bottom = self._region()
        x, y = self.cursor.x, self.cursor.y
        self.cursor.y = bottom
        for _ in range(count or 1):
            self.index()
        self.cursor.x, self.cursor.y = x, y

    def scroll_down(self, count=None, **_):
        top, bottom = self._region()
        x, y = self.cursor.x, self.cursor.y
        self.cursor.y = top
        for _ in range(count or 1):
            self.reverse_index()
        self.cursor.x, self.cursor.y = x, y


class Stream(pyte.ByteStream):
    csi = dict(pyte.ByteStream.csi, Z="cursor_back_tab", I="cursor_forward_tab",
               b="repeat_last", S="scroll_up", T="scroll_down")


# ---------------------------------------------------------------- pty driver


class Term:
    """A datatui process attached to a pyte screen."""

    def __init__(self, cmd, cols=140, rows=40, cwd=None, env=None):
        self.cols, self.rows = cols, rows
        self.screen = Screen(cols, rows)
        self.stream = Stream(self.screen)
        self.last_out = time.time()
        e = dict(os.environ)
        e.update({"TERM": "xterm-256color", "COLORTERM": "truecolor", "TZ": "UTC",
                  "LANG": "en_US.UTF-8", "NO_COLOR": "",
                  # Screenshots need the app at once, not the startup splash.
                  "DATATUI_NO_SPLASH": "1"})
        e.pop("NO_COLOR")
        if env:
            e.update(env)
        self.pid, self.fd = pty.fork()
        if self.pid == 0:  # child: size the tty *before* exec so there is no resize race
            fcntl.ioctl(0, termios.TIOCSWINSZ, struct.pack("HHHH", rows, cols, 0, 0))
            if cwd:
                os.chdir(cwd)
            os.execvpe("/bin/sh", ["/bin/sh", "-c", cmd], e)

    def pump(self, t):
        end = time.time() + t
        while True:
            left = end - time.time()
            if left <= 0:
                return
            r, _, _ = select.select([self.fd], [], [], min(left, 0.05))
            if not r:
                continue
            try:
                data = os.read(self.fd, 1 << 16)
            except OSError:
                return
            if not data:
                return
            self.last_out = time.time()
            # pyte would read CSI > 4;2 m (xterm modifyOtherKeys) as SGR
            # underline; drop private-mode CSI sequences it doesn't understand.
            self.stream.feed(PRIVATE_CSI.sub(b"", data))
            # Minimal answers to terminal queries so nothing waits on us.
            if b"\x1b[6n" in data:
                os.write(self.fd, b"\x1b[%d;%dR" % (self.screen.cursor.y + 1, self.screen.cursor.x + 1))
            if b"\x1b[c" in data:
                os.write(self.fd, b"\x1b[?62;22c")

    def settle(self, idle=0.5, timeout=8.0):
        """Pump until the program has been quiet for `idle` seconds."""
        end = time.time() + timeout
        self.last_out = time.time()
        while time.time() < end:
            self.pump(0.1)
            if time.time() - self.last_out >= idle:
                return

    def wait_for(self, text, timeout=15.0):
        end = time.time() + timeout
        while time.time() < end:
            self.pump(0.1)
            if any(text in line for line in self.screen.display):
                return True
        return False

    def send(self, s):
        os.write(self.fd, s.encode() if isinstance(s, str) else s)

    def find(self, text):
        """(x, y) of the first occurrence of text on screen, 0-based."""
        for y, line in enumerate(self.screen.display):
            x = line.find(text)
            if x >= 0:
                return x, y
        return None

    def close(self):
        try:
            os.kill(self.pid, signal.SIGKILL)
        except OSError:
            pass
        for _ in range(50):
            try:
                if os.waitpid(self.pid, os.WNOHANG)[0]:
                    break
            except OSError:
                break
            time.sleep(0.05)
        try:
            os.close(self.fd)
        except OSError:
            pass


PRIVATE_CSI = re.compile(rb"\x1b\[[>=<][0-9;:]*[a-zA-Z]|\x1b\[\?[0-9;:]*[uW]")

KEYS = {"enter": "\r", "esc": "\x1b", "tab": "\t", "bs": "\x7f", "up": "\x1b[A",
        "down": "\x1b[B", "right": "\x1b[C", "left": "\x1b[D", "space": " ",
        "ctrl+p": "\x10", "ctrl+u": "\x15"}


def mouse(t, x, y, btn=0, kind="click"):
    """SGR mouse event at 0-based cell (x, y)."""
    X, Y = x + 1, y + 1
    if kind in ("press", "click"):
        t.send(f"\x1b[<{btn};{X};{Y}M")
    if kind == "motion":
        t.send(f"\x1b[<{32 + btn};{X};{Y}M")
    if kind == "hover":  # motion with no button held
        t.send(f"\x1b[<35;{X};{Y}M")
    if kind in ("release", "click"):
        t.send(f"\x1b[<{btn};{X};{Y}m")


def run_steps(t, steps):
    """Play steps. Each step is a tuple:
         ("keys", "text")          type text (one write per char, like a human)
         ("key", "enter")          a named key from KEYS
         ("wait", secs)            fixed pump
         ("settle",)               wait until output is idle
         ("waitfor", "text")       wait until text is on screen
         ("click", x, y[, btn])    click a cell (btn 2 = right)
         ("clickon", "text"[, dx, dy, btn])  click where text appears
         ("press"|"motion"|"release", x, y)  build drags by hand
         ("hover", x, y)           move the mouse with no button down
         ("fn", callable)          escape hatch, called with the Term
    """
    for s in steps:
        k = s[0]
        if k == "keys":
            for ch in s[1]:
                t.send(ch)
                t.pump(0.045)
        elif k == "key":
            t.send(KEYS.get(s[1], s[1]))
            t.pump(0.15)
        elif k == "wait":
            t.pump(s[1])
        elif k == "settle":
            t.settle(*s[1:])
        elif k == "waitfor":
            if not t.wait_for(s[1]):
                raise RuntimeError(f"timed out waiting for {s[1]!r}")
        elif k == "click":
            mouse(t, s[1], s[2], s[3] if len(s) > 3 else 0)
            t.pump(0.25)
        elif k == "clickon":
            pos = t.find(s[1])
            if pos is None:
                raise RuntimeError(f"{s[1]!r} not on screen")
            dx = s[2] if len(s) > 2 else 0
            dy = s[3] if len(s) > 3 else 0
            mouse(t, pos[0] + dx, pos[1] + dy, s[4] if len(s) > 4 else 0)
            t.pump(0.25)
        elif k in ("press", "motion", "release", "hover"):
            mouse(t, s[1], s[2], 0, k)
            t.pump(0.08)
        elif k == "fn":
            s[1](t)
        else:
            raise ValueError(f"unknown step {s!r}")


# ---------------------------------------------------------------- SVG render

FONT = 14.0            # px
CW = FONT * 0.6021     # Menlo / SF Mono / JetBrains Mono advance is ~0.60em
LH = 18.0              # row height
PAD = 14.0             # inner padding around the terminal grid
BAR = 34.0             # title bar height
MARGIN = 28.0          # transparent margin for the drop shadow
FAMILY = "'JetBrains Mono', 'SF Mono', Menlo, Monaco, 'DejaVu Sans Mono', monospace"

# Box drawing: char -> (up, right, down, left) weights (0 none, 1 light, 2 heavy).
BOX = {
    "─": (0, 1, 0, 1), "━": (0, 2, 0, 2), "│": (1, 0, 1, 0), "┃": (2, 0, 2, 0),
    "┌": (0, 1, 1, 0), "┐": (0, 0, 1, 1), "└": (1, 1, 0, 0), "┘": (1, 0, 0, 1),
    "├": (1, 1, 1, 0), "┤": (1, 0, 1, 1), "┬": (0, 1, 1, 1), "┴": (1, 1, 0, 1),
    "┼": (1, 1, 1, 1), "┏": (0, 2, 2, 0), "┓": (0, 0, 2, 2), "┗": (2, 2, 0, 0),
    "┛": (2, 0, 0, 2), "╴": (0, 0, 0, 1), "╶": (0, 1, 0, 0), "╵": (1, 0, 0, 0),
    "╷": (0, 0, 1, 0), "╸": (0, 0, 0, 2), "╺": (0, 2, 0, 0), "╹": (2, 0, 0, 0),
    "╻": (0, 0, 2, 0), "╼": (0, 2, 0, 1), "╾": (0, 1, 0, 2),
}
ROUND = {"╭": ("r", "d"), "╮": ("l", "d"), "╰": ("r", "u"), "╯": ("l", "u")}
DASH = {"┄": "h", "┈": "h", "╌": "h", "┅": "H", "┉": "H", "╍": "H",
        "┆": "v", "┊": "v", "╎": "v", "┇": "V", "┋": "V", "╏": "V"}


SHADES = "░▒▓"


def gauge_cells(line, cols):
    """Cells that belong to a horizontal meter like "████░░░░": a run of
    full blocks and shades that contains at least one shade. Those are drawn
    as slim bars so stacked rows don't merge into one solid slab."""
    out = set()
    x = 0
    while x < cols:
        if line[x].data in "█" + SHADES and line[x].data:
            x2 = x
            while x2 < cols and line[x2].data and line[x2].data in "█" + SHADES:
                x2 += 1
            # A meter's filled part is one colour; the splash logo's blocks
            # carry a per-cell gradient and must stay solid.
            fills = {line[i].fg for i in range(x, x2) if line[i].data == "█"}
            if any(line[i].data in SHADES for i in range(x, x2)) and len(fills) <= 1:
                out.update(range(x, x2))
            x = x2
        else:
            x += 1
    return out


def glyph_shape(ch, x, y, fg, gauge=False):
    """SVG for block / box-drawing glyphs, drawn as geometry so they tile
    seamlessly; None for ordinary text."""
    o = ord(ch)
    w, h = CW, LH
    e = 0.6  # overlap into neighbours so anti-aliasing leaves no seams
    if gauge:
        op = {"░": .22, "▒": .45, "▓": .7}.get(ch, 1)
        return (f'<rect x="{x - e / 2:.2f}" y="{y + h * .28:.2f}" width="{w + e:.2f}" height="{h * .44:.2f}" '
                f'fill="{fg}" fill-opacity="{op}"/>')
    if 0x2581 <= o <= 0x2588:  # lower eighths
        f = (o - 0x2580) / 8
        return f'<rect x="{x - e / 2:.2f}" y="{y + h * (1 - f):.2f}" width="{w + e:.2f}" height="{h * f + (e if f == 1 else 0):.2f}" fill="{fg}"/>'
    if 0x2589 <= o <= 0x258F:  # left eighths
        f = (0x2590 - o) / 8
        return f'<rect x="{x:.2f}" y="{y:.2f}" width="{w * f:.2f}" height="{h + .02:.2f}" fill="{fg}"/>'
    if ch == "▀":
        return f'<rect x="{x:.2f}" y="{y:.2f}" width="{w + .02:.2f}" height="{h / 2:.2f}" fill="{fg}"/>'
    if ch == "▐":
        return f'<rect x="{x + w / 2:.2f}" y="{y:.2f}" width="{w / 2:.2f}" height="{h + .02:.2f}" fill="{fg}"/>'
    if ch == "▔":
        return f'<rect x="{x:.2f}" y="{y:.2f}" width="{w + .02:.2f}" height="{h / 8:.2f}" fill="{fg}"/>'
    if ch == "▕":
        return f'<rect x="{x + w * 7 / 8:.2f}" y="{y:.2f}" width="{w / 8:.2f}" height="{h + .02:.2f}" fill="{fg}"/>'
    if ch in "░▒▓":
        op = {"░": .25, "▒": .5, "▓": .75}[ch]
        return f'<rect x="{x:.2f}" y="{y:.2f}" width="{w + .02:.2f}" height="{h + .02:.2f}" fill="{fg}" fill-opacity="{op}"/>'
    cx, cy = x + w / 2, y + h / 2
    if ch in BOX:
        up, rt, dn, lt = BOX[ch]
        parts = []

        def seg(x1, y1, x2, y2, wt):
            sw = 1.1 if wt == 1 else 2.2
            parts.append(f'<line x1="{x1:.2f}" y1="{y1:.2f}" x2="{x2:.2f}" y2="{y2:.2f}" stroke="{fg}" stroke-width="{sw}"/>')
        # Extend half a stroke past the centre so corners join cleanly.
        if up:
            seg(cx, y, cx, cy + .6, up)
        if dn:
            seg(cx, cy - .6, cx, y + h, dn)
        if lt:
            seg(x, cy, cx + .6, cy, lt)
        if rt:
            seg(cx - .6, cy, x + w, cy, rt)
        return "".join(parts)
    if ch in ROUND:
        hz, vt = ROUND[ch]
        ex = x + w if hz == "r" else x
        ey = y + h if vt == "d" else y
        r = min(w, h) / 2
        sx = cx + (r if hz == "r" else -r)
        sy = cy + (r if vt == "d" else -r)
        return (f'<path d="M{ex:.2f},{cy:.2f} L{sx:.2f},{cy:.2f} Q{cx:.2f},{cy:.2f} {cx:.2f},{sy:.2f} '
                f'L{cx:.2f},{ey:.2f}" fill="none" stroke="{fg}" stroke-width="1.1"/>')
    if ch in DASH:
        d = DASH[ch]
        sw = 2.2 if d.isupper() else 1.1
        if d.lower() == "h":
            return f'<line x1="{x:.2f}" y1="{cy:.2f}" x2="{x + w:.2f}" y2="{cy:.2f}" stroke="{fg}" stroke-width="{sw}" stroke-dasharray="{w / 4:.2f} {w / 4:.2f}" stroke-dashoffset="{-w / 8:.2f}"/>'
        return f'<line x1="{cx:.2f}" y1="{y:.2f}" x2="{cx:.2f}" y2="{y + h:.2f}" stroke="{fg}" stroke-width="{sw}" stroke-dasharray="{h / 6:.2f} {h / 6:.2f}" stroke-dashoffset="{-h / 12:.2f}"/>'
    return None


def cell_style(c):
    fg = color(c.fg, FG)
    bg = color(c.bg, BG)
    if c.reverse:
        fg, bg = bg, fg
    return fg, bg


def render_svg(screen, title, cursor=False, shadow=True):
    cols, rows = screen.columns, screen.lines
    M = MARGIN if shadow else 0.5  # GIF frames: no soft shadow (GIF alpha is 1-bit)
    gw, gh = cols * CW, rows * LH
    W = gw + 2 * PAD
    H = gh + 2 * PAD + BAR
    TW, TH = W + 2 * M, H + 2 * M
    ox, oy = M + PAD, M + BAR + PAD  # grid origin

    out = [f'<svg xmlns="http://www.w3.org/2000/svg" width="{TW:.0f}" height="{TH:.0f}" '
           f'viewBox="0 0 {TW:.2f} {TH:.2f}">',
           '<defs>'
           '<filter id="shadow" x="-10%" y="-10%" width="120%" height="130%">'
           '<feDropShadow dx="0" dy="8" stdDeviation="10" flood-color="#000" flood-opacity="0.45"/></filter>'
           f'<clipPath id="win"><rect x="{M}" y="{M}" width="{W:.2f}" height="{H:.2f}" rx="11"/></clipPath>'
           '</defs>',
           f'<rect x="{M}" y="{M}" width="{W:.2f}" height="{H:.2f}" rx="11" fill="{BG}"' + (' filter="url(#shadow)"' if shadow else "") + '/>',
           '<g clip-path="url(#win)">',
           f'<rect x="{M}" y="{M}" width="{W:.2f}" height="{BAR}" fill="#22252d"/>',
           f'<line x1="{M}" y1="{M + BAR - .5:.2f}" x2="{M + W:.2f}" y2="{M + BAR - .5:.2f}" stroke="#0e0f12" stroke-width="1"/>']
    for i, c in enumerate(("#ff5f57", "#febc2e", "#28c840")):
        out.append(f'<circle cx="{M + 20 + i * 20}" cy="{M + BAR / 2}" r="6.2" fill="{c}"/>')
    out.append(f'<text x="{M + W / 2:.2f}" y="{M + BAR / 2 + 4.6:.2f}" text-anchor="middle" '
               f'font-family="-apple-system, \'SF Pro Text\', \'Helvetica Neue\', Helvetica, Arial, sans-serif" '
               f'font-size="13" font-weight="600" fill="#9aa0ad">{escape(title)}</text>')

    buf = screen.buffer
    # Backgrounds: merge runs of the same colour per row.
    for y in range(rows):
        line = buf[y]
        x = 0
        while x < cols:
            _, bg = cell_style(line[x])
            x2 = x + 1
            while x2 < cols and cell_style(line[x2])[1] == bg:
                x2 += 1
            if bg != BG:
                out.append(f'<rect x="{ox + x * CW:.2f}" y="{oy + y * LH:.2f}" width="{(x2 - x) * CW + .4:.2f}" '
                           f'height="{LH + .4:.2f}" fill="{bg}"/>')
            x = x2

    # Foreground: geometry for block/box glyphs, positioned text for the rest.
    out.append(f'<g font-family="{FAMILY}" font-size="{FONT}" xml:space="preserve">')
    base = LH * 0.5 + FONT * 0.36  # baseline offset inside a row
    for y in range(rows):
        line = buf[y]
        gauge = gauge_cells(line, cols)
        run, run_key, run_x = [], None, []

        def flush():
            if not run:
                return
            fg, bold, ital, und = run_key
            attrs = f'fill="{fg}"'
            if bold:
                attrs += ' font-weight="bold"'
            if ital:
                attrs += ' font-style="italic"'
            if und:
                attrs += ' text-decoration="underline"'
            xs = " ".join(f"{v:.2f}" for v in run_x)
            out.append(f'<text x="{xs}" y="{oy + y * LH + base:.2f}" {attrs}>{escape("".join(run))}</text>')
            run.clear()
            run_x.clear()

        for x in range(cols):
            c = line[x]
            ch = c.data
            if ch == "" or ch == " ":
                flush()
                run_key = None
                continue
            fg, _ = cell_style(c)
            px, py = ox + x * CW, oy + y * LH
            shape = glyph_shape(ch, px, py, fg, x in gauge)
            if shape is not None:
                flush()
                run_key = None
                out.append(shape)
                if c.underscore:
                    out.append(f'<line x1="{px:.2f}" y1="{py + LH - 2:.2f}" x2="{px + CW:.2f}" y2="{py + LH - 2:.2f}" stroke="{fg}"/>')
                continue
            key = (fg, bool(c.bold), bool(c.italics), bool(c.underscore))
            if key != run_key:
                flush()
                run_key = key
            run.append(ch)
            run_x.append(px)
        flush()
    out.append("</g>")

    if cursor and not screen.cursor.hidden:
        cx, cy = screen.cursor.x, screen.cursor.y
        out.append(f'<rect x="{ox + cx * CW:.2f}" y="{oy + cy * LH + 1:.2f}" width="{CW:.2f}" height="{LH - 2:.2f}" '
                   f'fill="#c0caf5" fill-opacity="0.85"/>')
    out.append("</g>")
    # Hairline border on top for a crisp edge.
    out.append(f'<rect x="{M + .5}" y="{M + .5}" width="{W - 1:.2f}" height="{H - 1:.2f}" rx="10.5" '
               f'fill="none" stroke="#3a3f4b" stroke-opacity="0.9"/>')
    out.append("</svg>")
    return "\n".join(out)


def save(screen, path_noext, title, cursor=False, png=True, scale=2, shadow=True):
    svg = render_svg(screen, title, cursor, shadow)
    os.makedirs(os.path.dirname(path_noext), exist_ok=True)
    with open(path_noext + ".svg", "w") as f:
        f.write(svg)
    if png:
        subprocess.run(["rsvg-convert", "-z", str(scale), "-o", path_noext + ".png", path_noext + ".svg"], check=True)
        if scale > 1 and shutil.which("magick"):
            # 256-colour palette: ~3x smaller and indistinguishable for a dark UI.
            subprocess.run(["magick", path_noext + ".png", "-dither", "None", "-colors", "256",
                            "-define", "png:compression-level=9", "PNG8:" + path_noext + ".png"], check=True)
    return path_noext + ".png"


def dump(screen):
    return "\n".join(l.rstrip() for l in screen.display)


# ---------------------------------------------------------------- demo data


def ensure_data():
    pods = os.path.join(DATA, "pods")
    big = os.path.join(DATA, "app.jsonl")
    mixed = os.path.join(DATA, "mixed.log")
    if not os.path.isdir(pods) or len(os.listdir(pods)) < 8:
        subprocess.run([sys.executable, "-I", os.path.join(ROOT, "scripts", "gendata.py"), pods], check=True)
    if not os.path.exists(big):
        with open(big, "w") as f:
            subprocess.run([LOGGEN, "-n", "300000", "-back", "2h", "-rate", "0", "-format", "json"], stdout=f, check=True)
    if not os.path.exists(mixed):
        with open(mixed, "w") as f:
            subprocess.run([LOGGEN, "-n", "40000", "-back", "30m", "-rate", "0", "-format", "mixed"], stdout=f, check=True)
    return pods, big, mixed


# ---------------------------------------------------------------- scenes

COLS, ROWS = 140, 40


def pods_cmd(splash=False):
    # Stills skip the startup splash; the demo GIF opens with it.
    return f"exec {BIN} *" if splash else f"exec {BIN} --no-splash *"


def hist_x(t, frac):
    """x cell for a fraction (0..1) across the histogram."""
    return 1 + int((t.cols - 2) * frac)


SCENES = {}


def scene(name, title=None, cols=COLS, rows=ROWS, cmd=None, cwd="pods", env=None, cursor=False):
    def deco(fn):
        SCENES[name] = dict(fn=fn, cols=cols, rows=rows, cmd=cmd, cwd=cwd, env=env, cursor=cursor)
        return fn
    return deco


def shoot(name, out_dir=SHOTS, png=True):
    sc = SCENES[name]
    pods, big, mixed = ensure_data()
    cwd = {"pods": pods, "data": DATA}.get(sc["cwd"], sc["cwd"])
    cmd = sc["cmd"] or pods_cmd()
    for attempt in range(10):
        t = Term(cmd, sc["cols"], sc["rows"], cwd=cwd, env=sc["env"])
        try:
            title = sc["fn"](t)
            break
        except Retry as e:
            print(f"  {name}: retrying ({e})")
            t.close()
        except BaseException:
            t.close()
            raise
    else:
        raise RuntimeError(f"{name}: gave up after retries")
    try:
        if title is None:
            print(f"  skipped {name}")
            return None
        p = save(t.screen, os.path.join(out_dir, name), title, sc["cursor"], png)
        if os.environ.get("SHOT_DUMP"):
            print(dump(t.screen))
        print(f"  {name}: {os.path.relpath(p, ROOT)}")
        return p
    finally:
        t.close()


# ---------------------------------------------------------------- scene list


def hx(t, minute):
    """Histogram cell for a minute offset into the 2h demo window."""
    return 1 + round((t.cols - 2) * minute / 120.0)


class Retry(Exception):
    pass


def loaded(t):
    run_steps(t, [("waitfor", "END"), ("settle", 1.2)])
    # The top bar shows the ingest rate ("150k/s") for ~2s after loading;
    # wait for it to go so stills look calm.
    end = time.time() + 6
    while re.search(r"[0-9kM]/s ", t.screen.display[0]) and time.time() < end:
        t.pump(0.2)
    # datatui merges files by arrival time within a short window; if one file
    # finished loading well after the others the tail is a single pod. That
    # looks wrong in a screenshot, so start over until the tail is mixed.
    tail = t.screen.display[t.rows - 12:t.rows - 1]
    pods = {w for line in tail for w in line[30:].split() if "\u00b7" in w}
    if len(pods) < 3:
        raise Retry(f"tail shows only {sorted(pods)}")


@scene("hero")
def _hero(t):
    loaded(t)
    # Hover the first outage so the histogram tooltip shows error counts.
    run_steps(t, [("hover", hx(t, 36), 2), ("settle", 0.5)])
    return "datatui — ~/logs/shop"


@scene("filter")
def _filter(t):
    loaded(t)
    run_steps(t, [("key", "/"), ("keys", "level>=warn service:payments,checkout -msg:declined db"),
                  ("settle", 0.6), ("key", "enter"), ("settle", 1.0), ("keys", "kkkkkk"), ("settle", 0.4)])
    return "datatui — level>=warn service:payments,checkout -msg:declined db"


@scene("autocomplete")
def _autocomplete(t):
    loaded(t)
    run_steps(t, [("key", "/"), ("keys", "level>=warn service:"), ("settle", 1.0)])
    return "datatui — tab completes fields and values"


@scene("patterns")
def _patterns(t):
    loaded(t)
    run_steps(t, [("keys", "p"), ("settle", 0.6), ("keys", "jj"), ("settle", 0.4)])
    return "datatui — patterns"


@scene("detail")
def _detail(t):
    loaded(t)
    run_steps(t, [("key", "/"), ("keys", "has:db.host"), ("key", "enter"), ("settle", 1.0),
                  ("keys", "kkkk"), ("key", "enter"), ("settle", 0.6)])
    return "datatui — enter shows every field of a line"


@scene("zoom")
def _zoom(t):
    loaded(t)
    a, b = hx(t, 27), hx(t, 46)
    steps = [("press", a, 2)]
    for x in range(a + 1, b + 1, 3):
        steps.append(("motion", x, 2))
    steps += [("motion", b, 2), ("settle", 0.5)]
    run_steps(t, steps)
    return "datatui — drag the histogram to zoom"


@scene("menu")
def _menu(t):
    loaded(t)
    run_steps(t, [("click", 70, 30, 2), ("settle", 0.5), ("hover", 75, 31), ("settle", 0.4)])
    return "datatui — right-click anything"


@scene("help")
def _help(t):
    loaded(t)
    run_steps(t, [("keys", "?"), ("settle", 0.5)])
    return "datatui — help"


def _k8s_reachable():
    if not os.path.exists(KUBECONFIG) or not shutil.which("kubectl"):
        return False
    try:
        r = subprocess.run(["kubectl", "--kubeconfig", KUBECONFIG, "get", "ns", "shop", "--request-timeout=5s"],
                           capture_output=True, timeout=10)
        return r.returncode == 0
    except (OSError, subprocess.TimeoutExpired):
        return False


K8S = dict(cmd=f"exec {BIN} k8s --no-splash", cwd=None, env={"KUBECONFIG": KUBECONFIG})


@scene("k8s", cols=104, rows=18, **K8S)
def _k8s(t):
    if not _k8s_reachable():
        return None
    run_steps(t, [("waitfor", "context"), ("settle", 1.5), ("key", "enter"), ("waitfor", "shop"), ("settle", 1.0),
                  ("keys", "shop"), ("settle", 0.4), ("key", "enter"), ("waitfor", "Running"), ("settle", 1.0),
                  ("key", "down"), ("key", "space"), ("key", "down"), ("key", "down"), ("key", "down"),
                  ("key", "space"), ("key", "down"), ("settle", 0.5)])
    return "datatui k8s"


@scene("k8s-live", **K8S)
def _k8s_live(t):
    if not _k8s_reachable():
        return None
    run_steps(t, [("waitfor", "context"), ("settle", 1.5), ("key", "enter"), ("waitfor", "shop"), ("settle", 1.0),
                  ("keys", "shop"), ("settle", 0.4), ("key", "enter"), ("waitfor", "Running"), ("settle", 1.0),
                  ("key", "enter"), ("wait", 8.0), ("keys", "f"), ("settle", 0.8)])
    return "datatui k8s — kind-datatui-test › shop"


# ---------------------------------------------------------------- demo GIF


class Recorder:
    """Collects frames (SVG -> PNG at 1x) with per-frame delays."""

    def __init__(self, t, work):
        self.t, self.work, self.frames = t, work, []

    def snap(self, title, secs):
        path = os.path.join(self.work, f"f{len(self.frames):03d}")
        save(self.t.screen, path, title, scale=1, shadow=False)
        self.frames.append((path + ".png", max(2, round(secs * 100))))

    def type(self, text, title, every=2, secs=0.12):
        for i, ch in enumerate(text):
            self.t.send(ch)
            self.t.pump(0.06)
            if (i + 1) % every == 0 or i == len(text) - 1:
                # let the filter's debounce catch up on the final frame
                self.t.pump(0.6 if i == len(text) - 1 else 0.05)
                self.snap(title, secs)


def select_pattern(t, text):
    """Move the patterns-view selection onto the row containing text."""
    pos = t.find(text)
    if pos is None:
        raise RuntimeError(f"pattern {text!r} not on screen")
    first = t.find("PATTERNS")[1] + 1
    run_steps(t, [("keys", "g" + "j" * (pos[1] - first)), ("settle", 0.3)])


def build_demo(out=os.path.join(DEMO, "demo.gif")):
    pods, _, _ = ensure_data()
    work = tempfile.mkdtemp(prefix="datatui-demo-")
    for _ in range(10):
        t = Term(pods_cmd(splash=True), COLS, ROWS, cwd=pods, env={"DATATUI_NO_SPLASH": ""})
        r = Recorder(t, work)
        try:
            # The splash holds the logo for 1.5s, then dissolves over 0.7s.
            title = "datatui"
            t.pump(0.9)
            r.snap(title, 1.3)
            t.pump(0.75)
            r.snap(title, 0.12)
            t.pump(0.2)
            r.snap(title, 0.12)
            t.pump(0.2)
            r.snap(title, 0.12)
            loaded(t)
            break
        except Retry:
            t.close()
    try:
        r.snap("1 · open the logs — datatui *   (311k lines, 8 pods)", 1.8)
        run_steps(t, [("hover", hx(t, 36), 2), ("settle", 0.4)])
        r.snap("1 · the histogram shows when things went wrong", 1.4)

        run_steps(t, [("hover", 70, 20), ("key", "/"), ("settle", 0.3)])
        title = "2 · type a filter — it applies as you type"
        r.snap(title, 0.4)
        r.type("level>=warn", title, every=3)
        run_steps(t, [("settle", 0.6), ("key", "enter"), ("settle", 0.8)])
        r.snap("2 · type a filter — it applies as you type", 1.4)

        title = "3 · drag across the spike to zoom in"
        a, b = hx(t, 27), hx(t, 46)
        run_steps(t, [("press", a, 2)])
        for x in range(a + 4, b + 1, 5):
            run_steps(t, [("motion", x, 2)])
            t.pump(0.05)
            r.snap(title, 0.15)
        run_steps(t, [("motion", b, 2), ("settle", 0.3)])
        r.snap(title, 1.0)
        run_steps(t, [("release", b, 2), ("settle", 1.0)])
        r.snap("3 · zoomed to the incident window", 1.6)

        run_steps(t, [("keys", "p"), ("settle", 0.6)])
        r.snap("4 · p — group lines into patterns", 1.6)
        # Select the noisy slow-request warnings and hide them.
        select_pattern(t, "slow request took")
        r.snap("5 · x — hide a noisy pattern", 0.8)
        run_steps(t, [("keys", "x"), ("settle", 0.8)])
        r.snap("5 · x — hide a noisy pattern", 1.4)
        run_steps(t, [("keys", "p"), ("settle", 0.6)])
        r.snap("5 · back to the logs, minus the noise", 1.4)

        run_steps(t, [("keys", "kkk"), ("key", "enter"), ("settle", 0.8)])
        r.snap("6 · enter — every field of the line, click to filter", 2.6)
    finally:
        t.close()

    os.makedirs(os.path.dirname(out), exist_ok=True)
    cmd = ["magick"]
    for png, delay in r.frames:
        cmd += ["-delay", str(delay), png]
    cmd += ["-loop", "0", "-dither", "None", "-colors", "128", "-layers", "OptimizePlus", out]
    subprocess.run(cmd, check=True)
    shutil.rmtree(work, ignore_errors=True)
    print(f"  demo: {os.path.relpath(out, ROOT)}  ({os.path.getsize(out) / 1e6:.1f} MB, {len(r.frames)} frames)")


# ---------------------------------------------------------------- main


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("scenes", nargs="*")
    ap.add_argument("--list", action="store_true")
    ap.add_argument("--demo", action="store_true", help="build assets/demo/demo.gif")
    ap.add_argument("--no-png", action="store_true")
    a = ap.parse_args()
    if a.list:
        print("\n".join(SCENES))
        return
    for tool in ("rsvg-convert",) + (("magick",) if a.demo else ()):
        if not shutil.which(tool):
            sys.exit(f"{tool} not found on PATH")
    for b in (BIN, LOGGEN):
        if not os.path.exists(b):
            sys.exit("build first: go build -o bin/datatui . && go build -o bin/loggen ./cmd/loggen")
    if a.demo:
        build_demo()
        return
    for n in a.scenes or list(SCENES):
        if n not in SCENES:
            sys.exit(f"unknown scene {n!r}; try --list")
        shoot(n, png=not a.no_png)


if __name__ == "__main__":
    main()
