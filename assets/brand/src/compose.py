#!/usr/bin/env python3
"""Regenerate logo-wordmark.svg and social-preview.svg from logo.svg.

All text is converted to outlines (SVG paths) so the files render the same
everywhere, including rsvg-convert and browsers without the font installed.

Requires: fontTools (pip install fonttools) and Quicksand Bold
(SIL Open Font License, https://github.com/andrew-paglinawan/QuicksandFamily).

usage: python3 compose.py [path/to/Quicksand-Bold.ttf]
"""
import os
import sys

from fontTools.pens.svgPathPen import SVGPathPen
from fontTools.pens.transformPen import TransformPen
from fontTools.ttLib import TTFont

HERE = os.path.dirname(os.path.abspath(__file__))
BRAND = os.path.dirname(HERE)
FONT = sys.argv[1] if len(sys.argv) > 1 else "/Library/Fonts/Quicksand-Bold.ttf"

INK = "#16181d"
BLUE, PURPLE, GREEN, AMBER = "#7aa2f7", "#bb9af7", "#9ece6a", "#e0af68"
TAGLINE = "Logs you can actually explore."

font = TTFont(FONT)
glyphs = font.getGlyphSet()
cmap = font.getBestCmap()
upm = font["head"].unitsPerEm


def text_path(text, size, tracking=0.0):
    """Return (advance width, path d) for text; baseline at y=0, y grows down."""
    scale = size / upm
    pen = SVGPathPen(glyphs, ntos=lambda v: ("%.2f" % v).rstrip("0").rstrip("."))
    x = 0.0
    for ch in text:
        g = cmap[ord(ch)]
        glyphs[g].draw(TransformPen(pen, (scale, 0, 0, -scale, x, 0)))
        x += glyphs[g].width * scale + tracking * size
    return x - tracking * size, pen.getCommands()


logo = open(os.path.join(BRAND, "logo.svg")).read()
# mascot body: defs + shadow + figure, without the outer <svg> and <title>
mascot = logo.split("</title>", 1)[1].rsplit("</svg>", 1)[0]

data_w, data_d = text_path("data", 200, 0.05)
_, tui_d = text_path("tui", 200, 0.05)


def wordmark(x, y, s):
    # "data" blue + "tui" purple, thick ink outline, light sticker rim (filter from logo.svg)
    return (
        f'<g transform="translate({x} {y}) scale({s})" filter="url(#sticker)" '
        f'stroke="{INK}" stroke-width="16" stroke-linejoin="round" paint-order="stroke">\n'
        f'    <path d="{data_d}" fill="{BLUE}"/>\n'
        f'    <path transform="translate({data_w + 10:.1f} 0)" d="{tui_d}" fill="{PURPLE}"/>\n'
        f"  </g>"
    )


def chips(x, y, labels):
    out = []
    for text, color in labels:
        w, d = text_path(text, 24)
        pw = w + 36
        out.append(f'<rect x="{x:.1f}" y="{y}" width="{pw:.1f}" height="44" rx="22" fill="#1f2230" stroke="{color}" stroke-width="2.5"/>')
        out.append(f'<path transform="translate({x + 18:.1f} {y + 30})" d="{d}" fill="{color}"/>')
        x += pw + 14
    return "\n  ".join(out)


with open(os.path.join(BRAND, "logo-wordmark.svg"), "w") as f:
    f.write(
        f"""<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1200 400" width="1200" height="400">
  <title>datatui</title>
  <g transform="translate(52 36) scale(0.64)">{mascot}</g>
  {wordmark(420, 268, 0.95)}
</svg>
"""
    )

_, tag_d = text_path(TAGLINE, 40)
with open(os.path.join(BRAND, "social-preview.svg"), "w") as f:
    f.write(
        f"""<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1280 640" width="1280" height="640">
  <title>datatui: {TAGLINE}</title>
  <defs>
    <radialGradient id="glow" cx="0.5" cy="0.5" r="0.5">
      <stop offset="0" stop-color="{PURPLE}" stop-opacity="0.28"/>
      <stop offset="1" stop-color="{PURPLE}" stop-opacity="0"/>
    </radialGradient>
    <pattern id="dots" width="32" height="32" patternUnits="userSpaceOnUse">
      <circle cx="2" cy="2" r="1.6" fill="#2a2e3d"/>
    </pattern>
  </defs>
  <rect width="1280" height="640" fill="{INK}"/>
  <rect width="1280" height="640" fill="url(#dots)"/>
  <circle cx="300" cy="320" r="300" fill="url(#glow)"/>
  <g transform="translate(60 80) scale(0.94)">{mascot}</g>
  {wordmark(606, 292, 0.76)}
  <path transform="translate(610 370)" d="{tag_d}" fill="#c0caf5"/>
  {chips(606, 418, [("Kubernetes", BLUE), ("Docker", PURPLE), ("files", GREEN), ("pipes", AMBER)])}
</svg>
"""
    )
print("wrote logo-wordmark.svg, social-preview.svg")
