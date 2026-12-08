#!/usr/bin/env python3
"""Generate the datatui brand SVGs: logo.svg, logo-wordmark.svg,
social-preview.svg and favicon.svg.

Style: 90s Saturday-morning cartoon. Chunky ink outlines, flat colors with a
hard cel-shade, a jagged starburst, halftone dots, and a bubbly tilted
wordmark with a block drop shadow.

All text is converted to outlines (SVG paths) so the files render the same
everywhere, including rsvg-convert and browsers without the fonts installed.

Requires fontTools (pip install fonttools) and two free fonts:
  Titan One     (SIL Open Font License)  - the wordmark
  Luckiest Guy  (Apache License 2.0)     - tagline and labels
Both are on Google Fonts (github.com/google/fonts: ofl/titanone, apache/luckiestguy).

usage: python3 compose.py [TitanOne-Regular.ttf] [LuckiestGuy-Regular.ttf]
Then run ../build.sh to export the PNGs.
"""
import math
import os
import random
import sys

from fontTools.pens.svgPathPen import SVGPathPen
from fontTools.pens.transformPen import TransformPen
from fontTools.ttLib import TTFont

HERE = os.path.dirname(os.path.abspath(__file__))
BRAND = os.path.dirname(HERE)
TITAN = sys.argv[1] if len(sys.argv) > 1 else "/tmp/dtfonts/TitanOne-Regular.ttf"
LUCKY = sys.argv[2] if len(sys.argv) > 2 else "/tmp/dtfonts/LuckiestGuy-Regular.ttf"

# ---- palette ---------------------------------------------------------------
INK = "#1a1024"        # outline "black" (a very dark purple reads warmer)
WHITE = "#fffaf0"
BEIGE, BEIGE_SH, BEIGE_DK = "#f4e6c4", "#dcc38f", "#c4a66e"
MAGENTA, MAGENTA_SH = "#ff3ea5", "#d61f82"
TEAL, TEAL_SH = "#19d3c5", "#0e9e98"
PURPLE, PURPLE_SH = "#7b3fe4", "#5a25b8"
YELLOW, YELLOW_SH = "#ffd23f", "#f0a81c"
LIME = "#a6e22e"
RED, RED_SH = "#ff4d4d", "#c92a3a"
SCREEN, SCREEN_LT = "#123a4a", "#1d5d6e"
GLASS = "#bff3ff"
TAGLINE = "Logs you can actually explore!"


def fmt(v):
    return ("%.1f" % v).rstrip("0").rstrip(".")


# ---- text to outlines ------------------------------------------------------
class Font:
    def __init__(self, path):
        self.font = TTFont(path)
        self.glyphs = self.font.getGlyphSet()
        self.cmap = self.font.getBestCmap()
        self.upm = self.font["head"].unitsPerEm

    def glyph(self, ch, size):
        """(advance, path d) for one glyph, baseline y=0, y grows down."""
        s = size / self.upm
        pen = SVGPathPen(self.glyphs, ntos=fmt)
        g = self.cmap[ord(ch)]
        self.glyphs[g].draw(TransformPen(pen, (s, 0, 0, -s, 0, 0)))
        return self.glyphs[g].width * s, pen.getCommands()

    def text(self, text, size, tracking=0.0):
        s = size / self.upm
        pen = SVGPathPen(self.glyphs, ntos=fmt)
        x = 0.0
        for ch in text:
            g = self.cmap[ord(ch)]
            self.glyphs[g].draw(TransformPen(pen, (s, 0, 0, -s, x, 0)))
            x += self.glyphs[g].width * s + tracking * size
        return x - tracking * size, pen.getCommands()


titan = Font(TITAN)
lucky = Font(LUCKY)


# ---- shapes ----------------------------------------------------------------
def starburst(cx, cy, r_out, r_in, n, seed, rot=0.0, jitter=0.12):
    rnd = random.Random(seed)
    pts = []
    for i in range(n * 2):
        a = rot + math.pi * i / n
        r = r_out if i % 2 == 0 else r_in
        r *= 1 + rnd.uniform(-jitter, jitter)
        a += rnd.uniform(-0.06, 0.06)
        pts.append((cx + r * math.cos(a), cy + r * math.sin(a)))
    return "M" + " L".join(f"{fmt(x)} {fmt(y)}" for x, y in pts) + " Z"


def halftone(pid, step, r, color, opacity=1.0, angle=30):
    return (
        f'<pattern id="{pid}" width="{step}" height="{step}" patternUnits="userSpaceOnUse" '
        f'patternTransform="rotate({angle})">'
        f'<circle cx="{step / 2}" cy="{step / 2}" r="{r}" fill="{color}" fill-opacity="{opacity}"/></pattern>'
    )


# ---- the mascot (512 x 512 coordinate space) --------------------------------
# A chunky beige CRT monitor with a face on its screen, white cartoon gloves,
# red high-top sneakers, inspecting log lines with a magnifying glass.
MONITOR = (
    "M118 118 Q112 104 128 100 L360 92 Q382 92 384 112 L392 318 Q394 340 372 342 "
    "L132 350 Q110 352 108 330 Z"
)
SIDE = "M372 98 Q404 108 420 132 L424 300 Q422 322 392 340 L384 112 Z"
SCREEN_P = (
    "M150 132 Q246 120 344 126 Q362 128 362 146 Q368 210 360 266 Q358 284 340 286 "
    "Q246 294 154 290 Q138 288 136 272 Q128 206 134 148 Q136 134 150 132 Z"
)
LENS_C = (414, 236)
LENS_R = 58


def mascot_defs(p):
    """defs used by the mascot; p is an id prefix so it can be embedded twice."""
    return f"""
    <clipPath id="{p}mon"><path d="{MONITOR}"/></clipPath>
    <clipPath id="{p}side"><path d="{SIDE}"/></clipPath>
    <clipPath id="{p}scr"><path d="{SCREEN_P}"/></clipPath>
    <clipPath id="{p}lens"><circle cx="{LENS_C[0]}" cy="{LENS_C[1]}" r="{LENS_R}"/></clipPath>
    <clipPath id="{p}burst"><path d="{starburst(256, 246, 250, 196, 13, 7, -0.3)}"/></clipPath>
    {halftone(p + "dots", 14, 3.4, MAGENTA_SH)}
    {halftone(p + "sdots", 7, 1.4, "#ffffff", 0.10, 0)}
    <filter id="{p}rim" x="-10%" y="-10%" width="120%" height="120%">
      <feMorphology in="SourceAlpha" operator="dilate" radius="7" result="grown"/>
      <feFlood flood-color="{WHITE}"/>
      <feComposite in2="grown" operator="in" result="rim"/>
      <feMorphology in="SourceAlpha" operator="dilate" radius="10" result="grown2"/>
      <feFlood flood-color="{INK}" flood-opacity="0.35"/>
      <feComposite in2="grown2" operator="in"/>
      <feOffset dx="5" dy="7" result="drop"/>
      <feMerge><feMergeNode in="drop"/><feMergeNode in="rim"/><feMergeNode in="SourceGraphic"/></feMerge>
    </filter>"""


def sparkle(x, y, r, color):
    """A four-point cartoon twinkle."""
    q = r * 0.28
    return (
        f'<path d="M{x} {y - r} Q{fmt(x + q)} {fmt(y - q)} {x + r} {y} Q{fmt(x + q)} {fmt(y + q)} {x} {y + r} '
        f'Q{fmt(x - q)} {fmt(y + q)} {x - r} {y} Q{fmt(x - q)} {fmt(y - q)} {x} {y - r} Z" '
        f'fill="{color}" stroke="{INK}" stroke-width="5" stroke-linejoin="round"/>'
    )


def glove_open(x, y, rot, p):
    """A white four-finger cartoon glove, palm facing out, centered at x,y."""
    return f"""
    <g transform="translate({x} {y}) rotate({rot})" stroke="{INK}" stroke-width="7" stroke-linejoin="round" stroke-linecap="round">
      <path d="M-14 22 L-16 34 Q0 42 16 34 L14 22 Z" fill="{WHITE}"/>
      <path d="M-22 6 Q-30 -10 -24 -26 Q-20 -36 -12 -30 L-10 -18 L-8 -38 Q-4 -48 4 -44 L6 -22 L10 -40 Q16 -48 22 -40 L20 -16 L26 -28 Q34 -32 34 -22 Q32 0 22 16 Q8 28 -8 24 Q-20 20 -22 6 Z" fill="{WHITE}"/>
      <path d="M-4 4 L-2 14 M6 2 L7 13" fill="none" stroke-width="4"/>
    </g>"""


def mascot(p):
    burst = starburst(256, 246, 250, 196, 13, 7, -0.3)
    burst2 = starburst(256, 246, 212, 176, 13, 11, -0.06, 0.08)
    lx, ly = LENS_C
    return f"""
  <g filter="url(#{p}rim)" stroke-linejoin="round" stroke-linecap="round">
    <!-- jagged 90s starburst with halftone shading -->
    <path d="{burst}" fill="{MAGENTA}" stroke="{INK}" stroke-width="10" stroke-linejoin="miter" stroke-miterlimit="10"/>
    <g clip-path="url(#{p}burst)">
      <path d="{burst}" fill="url(#{p}dots)" transform="translate(28 30)" opacity="0.9"/>
      <rect x="0" y="0" width="512" height="512" fill="url(#{p}dots)" clip-path="url(#{p}burst)" opacity="0"/>
    </g>

    {sparkle(66, 330, 16, YELLOW)}
    {sparkle(462, 404, 13, TEAL)}
    {sparkle(94, 92, 12, TEAL)}
    <!-- floor shadow -->
    <ellipse cx="258" cy="452" rx="138" ry="18" fill="{MAGENTA_SH}" clip-path="url(#{p}burst)"/>
    <g transform="rotate(-3 256 300)">

    <!-- legs (rubber hose) -->
    <path d="M206 344 Q200 372 186 396" fill="none" stroke="{INK}" stroke-width="17"/>
    <path d="M304 340 Q316 366 328 392" fill="none" stroke="{INK}" stroke-width="17"/>
    <!-- sneakers: chunky red high-tops -->
    {sneaker(176, 430, -1, p)}
    {sneaker(338, 426, 1, p)}


    <!-- left arm: thumbs up -->
    <path d="M116 232 Q70 236 58 192" fill="none" stroke="{INK}" stroke-width="16"/>
    {glove_thumb(56, 168, -8)}

    <!-- monitor side (depth) -->
    <path d="{SIDE}" fill="{BEIGE_SH}" stroke="{INK}" stroke-width="11"/>
    <g clip-path="url(#{p}side)">
      <path d="M392 120 L430 140 L430 340 L392 340 Z" fill="{BEIGE_DK}"/>
      <path d="M398 170 L414 176 M398 196 L414 202 M398 222 L414 228 M398 248 L414 254" stroke="{INK}" stroke-width="5" stroke-opacity="0.55"/>
    </g>
    <path d="{SIDE}" fill="none" stroke="{INK}" stroke-width="11"/>

    <!-- monitor front with cel shading -->
    <path d="{MONITOR}" fill="{BEIGE}"/>
    <g clip-path="url(#{p}mon)">
      <path d="M100 324 L400 312 L400 360 L100 360 Z" fill="{BEIGE_SH}"/>
      <path d="M370 90 L400 90 L400 360 L366 360 Z" fill="{BEIGE_SH}"/>
    </g>
    <path d="{MONITOR}" fill="none" stroke="{INK}" stroke-width="12"/>
    <path d="M124 300 L122 128 Q122 112 138 112 L230 108" fill="none" stroke="#ffffff" stroke-width="7" stroke-opacity="0.9"/>

    <!-- screen -->
    <path d="{SCREEN_P}" fill="{SCREEN}"/>
    <g clip-path="url(#{p}scr)">
      <rect x="120" y="120" width="260" height="180" fill="url(#{p}sdots)"/>
      <path d="M128 120 L250 120 L150 300 L128 300 Z" fill="{SCREEN_LT}" opacity="0.8"/>
      <!-- histogram glowing along the bottom of the screen -->
      <g stroke="none">
        <rect x="160" y="262" width="16" height="22" rx="3" fill="{TEAL}"/>
        <rect x="182" y="250" width="16" height="34" rx="3" fill="{TEAL}"/>
        <rect x="204" y="256" width="16" height="28" rx="3" fill="{LIME}"/>
        <rect x="226" y="240" width="16" height="44" rx="3" fill="{YELLOW}"/>
        <rect x="248" y="258" width="16" height="26" rx="3" fill="{TEAL}"/>
        <rect x="270" y="246" width="16" height="38" rx="3" fill="{MAGENTA}"/>
        <rect x="292" y="262" width="16" height="22" rx="3" fill="{TEAL}"/>
        <rect x="314" y="254" width="16" height="30" rx="3" fill="{LIME}"/>
      </g>
    </g>

    <!-- face on the screen -->
    <g stroke="{INK}" stroke-width="7">
      <!-- eyes: big, one squinting with attitude -->
      <ellipse cx="208" cy="186" rx="34" ry="42" fill="{WHITE}"/>
      <ellipse cx="294" cy="182" rx="36" ry="46" fill="{WHITE}"/>
      <circle cx="222" cy="194" r="17" fill="{INK}" stroke="none"/>
      <circle cx="310" cy="190" r="19" fill="{INK}" stroke="none"/>
      <circle cx="216" cy="186" r="6" fill="{WHITE}" stroke="none"/>
      <circle cx="303" cy="181" r="7" fill="{WHITE}" stroke="none"/>
      <!-- half-lowered lid on the left eye = "hmm, let's see..." -->
      <path d="M172 176 Q174 142 210 142 Q244 146 244 178 Q208 164 172 176 Z" fill="{SCREEN_LT}"/>
      <!-- brows -->
      <path d="M168 136 Q196 120 236 132" fill="none" stroke-width="10"/>
      <path d="M262 118 Q290 98 330 110" fill="none" stroke-width="10"/>
      <!-- smirk -->
      <path d="M214 226 Q256 238 300 218 Q296 250 262 254 Q228 254 214 226 Z" fill="{INK}" stroke="{WHITE}" stroke-width="6"/>
      <path d="M232 238 Q262 232 286 230 Q284 246 262 246 Q240 246 232 238 Z" fill="{MAGENTA}" stroke="none"/>
      <path d="M228 232 L252 234 L250 240 L230 238 Z" fill="{WHITE}" stroke="none"/>
    </g>
    <!-- glass glare -->
    <path d="M150 150 Q154 138 168 136" fill="none" stroke="#ffffff" stroke-width="7" stroke-opacity="0.85"/>
    <path d="M146 172 L148 162" fill="none" stroke="#ffffff" stroke-width="7" stroke-opacity="0.85"/>
    <path d="{SCREEN_P}" fill="none" stroke="{INK}" stroke-width="11"/>

    <!-- chin: logo badge, power button and LED -->
    <rect x="150" y="306" width="74" height="22" rx="6" fill="{BEIGE_SH}" stroke="{INK}" stroke-width="6"/>
    <path d="M160 317 L214 317" stroke="{INK}" stroke-width="4" stroke-dasharray="6 5"/>
    <circle cx="340" cy="316" r="13" fill="{RED}" stroke="{INK}" stroke-width="6"/>
    <circle cx="336" cy="312" r="4" fill="#ffffff" fill-opacity="0.8"/>
    <circle cx="308" cy="316" r="6" fill="{LIME}" stroke="{INK}" stroke-width="5"/>

    <!-- right arm reaches out with the magnifying glass -->
    <path d="M392 318 Q418 372 464 352" fill="none" stroke="{INK}" stroke-width="16"/>
    <!-- handle -->
    <path d="M{lx + 40} {ly + 42} L{lx + 70} {ly + 86}" stroke="{INK}" stroke-width="28"/>
    <path d="M{lx + 40} {ly + 42} L{lx + 70} {ly + 86}" stroke="{PURPLE}" stroke-width="15"/>
    <path d="M{lx + 38} {ly + 44} L{lx + 52} {ly + 64}" stroke="#ffffff" stroke-opacity="0.5" stroke-width="4"/>
    {glove_grip(lx + 58, ly + 70)}
    <!-- lens: magnified log lines -->
    <circle cx="{lx}" cy="{ly}" r="{LENS_R}" fill="{GLASS}"/>
    <g clip-path="url(#{p}lens)" stroke="none">
      <rect x="{lx - 50}" y="{ly - 34}" width="18" height="16" rx="5" fill="{LIME}"/>
      <rect x="{lx - 26}" y="{ly - 34}" width="62" height="16" rx="5" fill="{PURPLE}" fill-opacity="0.6"/>
      <rect x="{lx - 50}" y="{ly - 8}" width="18" height="16" rx="5" fill="{RED}"/>
      <rect x="{lx - 26}" y="{ly - 8}" width="80" height="16" rx="5" fill="{MAGENTA}"/>
      <rect x="{lx - 50}" y="{ly + 18}" width="18" height="16" rx="5" fill="{YELLOW_SH}"/>
      <rect x="{lx - 26}" y="{ly + 18}" width="44" height="16" rx="5" fill="{PURPLE}" fill-opacity="0.6"/>
      <path d="M{lx - 46} {ly + 4} L{lx + 2} {ly - 44}" stroke="#ffffff" stroke-opacity="0.8" stroke-width="13" stroke-linecap="round"/>
      <path d="M{lx - 30} {ly + 26} L{lx + 22} {ly - 26}" stroke="#ffffff" stroke-opacity="0.6" stroke-width="5" stroke-linecap="round"/>

    </g>
    <circle cx="{lx}" cy="{ly}" r="{LENS_R}" fill="none" stroke="{INK}" stroke-width="26"/>
    <circle cx="{lx}" cy="{ly}" r="{LENS_R}" fill="none" stroke="{YELLOW}" stroke-width="12"/>
    <path d="M{lx - 40} {ly - 26} A{LENS_R} {LENS_R} 0 0 1 {lx - 8} {ly - 57}" fill="none" stroke="#ffffff" stroke-width="4" stroke-opacity="0.9"/>

    </g>
    {sparkle(472, 150, 11, YELLOW)}

  </g>"""


def sneaker(x, y, d, p):
    """A chunky 90s high-top; d=-1 points left, 1 points right."""
    return f"""
    <g transform="translate({x} {y}) scale({d * 1.32} 1.32)" stroke="{INK}" stroke-width="7" stroke-linejoin="round" stroke-linecap="round">
      <path d="M-20 -26 L16 -28 Q20 -10 24 -4 Q52 -2 56 14 L58 22 L-28 22 Q-32 0 -20 -26 Z" fill="{RED}"/>
      <path d="M-26 10 L58 10" stroke-width="0"/>
      <path d="M-30 14 L60 14 Q62 30 50 30 L-26 30 Q-34 28 -30 14 Z" fill="{WHITE}"/>
      <path d="M-22 -16 L14 -18" stroke="{WHITE}" stroke-width="7"/>
      <path d="M-22 -16 L14 -18" fill="none" stroke-width="0"/>
      <path d="M22 -2 L30 -12 M34 0 L42 -8" stroke-width="5"/>
      <circle cx="-6" cy="0" r="6" fill="{YELLOW}" stroke-width="5"/>
      <path d="M-24 -22 L18 -24" fill="none" stroke-width="7"/>
    </g>"""


def glove_thumb(x, y, rot):
    """White glove giving a thumbs up."""
    return f"""
    <g transform="translate({x} {y}) rotate({rot})" stroke="{INK}" stroke-width="7" stroke-linejoin="round" stroke-linecap="round">
      <path d="M-16 26 L-18 40 Q0 48 18 40 L16 26 Z" fill="{WHITE}"/>
      <path d="M-22 -4 Q-24 -12 -16 -14 L-6 -14 L-8 -38 Q-8 -50 2 -50 Q12 -50 12 -36 L10 -14 L20 -14 Q30 -14 30 -4 Q30 4 24 6 Q32 10 28 18 Q32 24 24 30 L-14 30 Q-24 30 -24 18 Z" fill="{WHITE}"/>
      <path d="M2 -4 L24 -4 M4 8 L26 8 M4 19 L24 19" fill="none" stroke-width="5"/>
    </g>"""


def glove_grip(x, y):
    """White glove fist wrapped around the glass handle."""
    return f"""
    <g transform="translate({x} {y}) rotate(20)" stroke="{INK}" stroke-width="7" stroke-linejoin="round" stroke-linecap="round">
      <path d="M-6 26 L-4 42 Q12 48 26 40 L22 24 Z" fill="{WHITE}"/>
      <path d="M-20 -26 Q-6 -36 18 -30 Q32 -24 32 -6 Q32 14 22 26 Q6 32 -10 28 Z" fill="{WHITE}"/>
      <rect x="-34" y="-28" width="30" height="16" rx="8" fill="{WHITE}"/>
      <rect x="-36" y="-12" width="32" height="16" rx="8" fill="{WHITE}"/>
      <rect x="-34" y="4" width="30" height="16" rx="8" fill="{WHITE}"/>
      <rect x="-30" y="20" width="24" height="14" rx="7" fill="{WHITE}"/>
      <path d="M-8 -34 Q2 -46 14 -40 Q18 -32 8 -26" fill="{WHITE}"/>
    </g>"""


# ---- wordmark ----------------------------------------------------------------
WORD = [  # letter, face color, shade color, rotation, lift
    ("d", YELLOW, YELLOW_SH, -5, 0),
    ("a", YELLOW, YELLOW_SH, 4, -6),
    ("t", YELLOW, YELLOW_SH, -3, -2),
    ("a", YELLOW, YELLOW_SH, 5, -10),
    ("t", TEAL, TEAL_SH, -4, -4),
    ("u", TEAL, TEAL_SH, 3, -12),
    ("i", TEAL, TEAL_SH, -6, -6),
]


HI = (6, 7)  # cel highlight: the top-left sliver this deep stays white
SH = (-11, -13)  # cel shade: the bottom-right sliver this deep stays dark


def wordmark_defs(p, size):
    out = []
    for i, (ch, *_r) in enumerate(WORD):
        _, d = titan.glyph(ch, size)
        out.append(f'<path id="{p}g{i}" d="{d}"/>')
        out.append(f'<clipPath id="{p}c{i}"><use href="#{p}g{i}"/></clipPath>')
        k = size / 200
        out.append(f'<clipPath id="{p}h{i}"><use href="#{p}g{i}" transform="translate({fmt(HI[0] * k)} {fmt(HI[1] * k)})"/></clipPath>')
    return "\n    ".join(out)


def wordmark(p, size, x, y, tilt=-6, arc=0.0, depth=14):
    """Bubbly, bouncy wordmark: each letter has its own tilt and lift, a block
    extrusion in purple, chunky ink outline, white sticker rim and a cel shade."""
    k = size / 200
    letters = []
    xx = 0.0
    adv = []
    for ch, *_r in WORD:
        a, _ = titan.glyph(ch, size)
        adv.append(a)
    total = sum(adv) + 4 * k * (len(WORD) - 1)
    for i, (ch, face, shade, rot, lift) in enumerate(WORD):
        cx = xx + adv[i] / 2
        t = (cx / total) * 2 - 1
        dy = lift * k - arc * (1 - t * t) * size
        letters.append((i, xx, dy, rot, face, shade, adv[i]))
        xx += adv[i] + 4 * k
    ext = int(depth * k)
    layers = {"rim": [], "ext": [], "face": []}
    for i, lx, dy, rot, face, shade, a in letters:
        tr = f"translate({fmt(lx)} {fmt(dy)}) rotate({rot} {fmt(a / 2)} {fmt(-size * 0.35)})"
        ref = f'href="#{p}g{i}"'
        # white sticker rim + ink outline around the face and its extrusion
        steps = "".join(
            f'<use {ref} transform="translate({fmt(s)} {fmt(s)})"/>' for s in range(0, ext + 1, 2)
        )
        layers["rim"].append(f'<g transform="{tr}" stroke="{WHITE}" stroke-width="{fmt(40 * k)}" fill="{WHITE}">{steps}</g>')
        layers["ext"].append(f'<g transform="{tr}" stroke="{INK}" stroke-width="{fmt(20 * k)}" fill="{INK}">{steps}</g>')
        ext_fill = "".join(
            f'<use {ref} transform="translate({fmt(s)} {fmt(s)})"/>' for s in range(1, ext, 2)
        )
        layers["face"].append(
            f'<g transform="{tr}">'
            f'<g fill="{PURPLE}">{ext_fill}</g>'
            f'<use {ref} fill="{shade}" stroke="{INK}" stroke-width="{fmt(9 * k)}" stroke-linejoin="round"/>'
            f'<g clip-path="url(#{p}c{i})"><use {ref} fill="#ffffff"/>'
            f'<use {ref} fill="{shade}" transform="translate({fmt(HI[0] * k)} {fmt(HI[1] * k)})"/>'
            f'<g clip-path="url(#{p}h{i})"><use {ref} fill="{face}" transform="translate({fmt(SH[0] * k)} {fmt(SH[1] * k)})"/></g></g>'
            f'<use {ref} fill="none" stroke="{INK}" stroke-width="{fmt(9 * k)}" stroke-linejoin="round"/>'
            f"</g>"
        )
    body = "\n    ".join(layers["rim"] + layers["ext"] + layers["face"])
    return (
        f'<g transform="translate({x} {y}) rotate({tilt})" stroke-linejoin="round">\n    {body}\n  </g>',
        total,
    )


# ---- write files ---------------------------------------------------------------
def write(name, text):
    with open(os.path.join(BRAND, name), "w") as f:
        f.write(text)


write(
    "logo.svg",
    f"""<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 512 512" width="512" height="512">
  <title>datatui mascot</title>
  <defs>{mascot_defs("m")}
  </defs>{mascot("m")}
</svg>
""",
)

wm, _ = wordmark("w", 168, 0, 0, tilt=-6, arc=0.08)
write(
    "logo-wordmark.svg",
    f"""<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1200 400" width="1200" height="400">
  <title>datatui</title>
  <defs>{mascot_defs("m")}
    {wordmark_defs("w", 168)}
  </defs>
  <g transform="translate(10 14) scale(0.72)">{mascot("m")}</g>
  <g transform="translate(408 300)">{wm}</g>
</svg>
""",
)


def ribbon(x, y, text, size, fill, rot):
    """A notched banner with a block shadow and Luckiest Guy lettering."""
    w, d = lucky.text(text, size, 0.02)
    pad, h = size * 0.7, size * 1.45
    W = w + 2 * pad
    notch = h * 0.32
    shape = (
        f"M{fmt(-notch)} 0 L{fmt(W + notch)} 0 L{fmt(W)} {fmt(h / 2)} L{fmt(W + notch)} {fmt(h)} "
        f"L{fmt(-notch)} {fmt(h)} L0 {fmt(h / 2)} Z"
    )
    return f"""
  <g transform="translate({x} {y}) rotate({rot})" stroke="{INK}" stroke-width="6" stroke-linejoin="round">
    <path d="{shape}" fill="{WHITE}" stroke="{WHITE}" stroke-width="22"/>
    <path d="{shape}" transform="translate(9 10)" fill="{INK}"/>
    <path d="{shape}" fill="{fill}"/>
    <path d="M{fmt(4)} {fmt(h * 0.2)} L{fmt(W - 4)} {fmt(h * 0.2)}" stroke="#ffffff" stroke-opacity="0.7" stroke-width="5" stroke-linecap="round"/>
    <path transform="translate({fmt(pad)} {fmt(h * 0.5 + size * 0.36)})" d="{d}" fill="{INK}" stroke="none"/>
  </g>"""


def label(x, y, text, size, fill, rot):
    """A chunky sticker label, e.g. a log source."""
    w, d = lucky.text(text, size, 0.03)
    W, h = w + size * 1.1, size * 1.6
    r = h * 0.38
    return f"""
  <g transform="translate({fmt(x)} {y}) rotate({rot} {fmt(W / 2)} {fmt(h / 2)})" stroke="{INK}" stroke-width="5">
    <rect x="0" y="0" width="{fmt(W)}" height="{fmt(h)}" rx="{fmt(r)}" fill="{WHITE}" stroke="{WHITE}" stroke-width="16"/>
    <rect x="6" y="7" width="{fmt(W)}" height="{fmt(h)}" rx="{fmt(r)}" fill="{INK}"/>
    <rect x="0" y="0" width="{fmt(W)}" height="{fmt(h)}" rx="{fmt(r)}" fill="{fill}"/>
    <path transform="translate({fmt(size * 0.55)} {fmt(h * 0.5 + size * 0.38)})" d="{d}" fill="{INK}" stroke="none"/>
  </g>""", W


def confetti(seed, n, box, avoid):
    rnd = random.Random(seed)
    out = []
    colors = [TEAL, YELLOW, MAGENTA, LIME]
    x0, y0, x1, y1 = box
    placed = 0
    spots = []
    while placed < n:
        x, y = rnd.uniform(x0, x1), rnd.uniform(y0, y1)
        if any(ax0 < x < ax1 and ay0 < y < ay1 for ax0, ay0, ax1, ay1 in avoid):
            continue
        if any((x - sx) ** 2 + (y - sy) ** 2 < 70**2 for sx, sy in spots):
            continue
        spots.append((x, y))

        c = colors[placed % len(colors)]
        rot = rnd.uniform(0, 360)
        kind = placed % 4
        if kind == 0:  # triangle
            shape = '<path d="M0 -14 L13 9 L-13 9 Z"/>'
        elif kind == 1:  # squiggle
            shape = '<path d="M-22 0 Q-16 -10 -10 0 T2 0 T14 0 T26 0" fill="none" stroke-width="7"/>'
        elif kind == 2:  # ring
            shape = '<circle r="9" fill="none" stroke-width="7"/>'
        else:  # plus
            shape = '<path d="M-11 0 L11 0 M0 -11 L0 11" stroke-width="8"/>'
        if kind in (1, 2, 3):
            out.append(
                f'<g transform="translate({fmt(x)} {fmt(y)}) rotate({fmt(rot)})" stroke-linecap="round">'
                f'<g stroke="{INK}" stroke-width="13" fill="none">{shape.replace("stroke-width", "data-w")}</g>'
                f'<g stroke="{c}" fill="none">{shape}</g></g>'
            )
        else:
            out.append(
                f'<g transform="translate({fmt(x)} {fmt(y)}) rotate({fmt(rot)})" fill="{c}" stroke="{INK}" '
                f'stroke-width="5" stroke-linejoin="round">{shape}</g>'
            )
        placed += 1
    return "\n  ".join(out)


BG, BG_DOT = "#2a1458", "#3b2178"
zig = "M0 560 " + " ".join(
    f"L{x} {540 if i % 2 == 0 else 584}" for i, x in enumerate(range(40, 1321, 40))
) + " L1280 640 L0 640 Z"
swm, swm_w = wordmark("s", 146, 0, 0, tilt=-6, arc=0.08)
lab = []
lx = 628
for text, color, rot in [("KUBERNETES", TEAL, -4), ("DOCKER", MAGENTA, 3), ("FILES", LIME, -3), ("PIPES", YELLOW, 4)]:
    svg, W = label(lx, 424, text, 26, color, rot)

    lab.append(svg)
    lx += W + 22
write(
    "social-preview.svg",
    f"""<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1280 640" width="1280" height="640">
  <title>datatui: {TAGLINE}</title>
  <defs>{mascot_defs("m")}
    {wordmark_defs("s", 146)}
    {halftone("bgdots", 22, 4, BG_DOT, 1, 20)}
    {halftone("zdots", 12, 3, TEAL_SH, 1, 20)}
  </defs>
  <rect width="1280" height="640" fill="{BG}"/>
  <rect width="1280" height="640" fill="url(#bgdots)"/>
  <path d="{starburst(300, 330, 360, 300, 18, 3, 0.1, 0.08)}" fill="{PURPLE}" opacity="0.5"/>
  <path d="{zig}" fill="{TEAL}" stroke="{INK}" stroke-width="8" stroke-linejoin="miter"/>
  <path d="{zig}" fill="url(#zdots)" transform="translate(0 22)"/>
  {confetti(9, 14, (20, 16, 1262, 530), [(40, 30, 600, 640), (590, 110, 1270, 540), (560, 0, 1280, 30)])}
  <g transform="translate(36 50) scale(1.06)">{mascot("m")}</g>
  <g transform="translate(630 296)">{swm}</g>
  {ribbon(660, 330, TAGLINE.upper(), 30, YELLOW, -3)}
  {"".join(lab)}
</svg>
""",
)

# favicon: just the monitor face, simplified for tiny sizes
write(
    "favicon.svg",
    f"""<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="64" height="64">
  <title>datatui</title>
  <path d="{starburst(32, 32, 31, 25, 10, 4, 0, 0.06)}" fill="{MAGENTA}" stroke="{INK}" stroke-width="2.5" stroke-linejoin="miter"/>
  <g stroke="{INK}" stroke-linejoin="round" stroke-linecap="round">
    <path d="M10 15 Q10 11 14 11 L50 10 Q54 10 54 14 L55 46 Q55 50 51 50 L14 51 Q10 51 10 47 Z" fill="{BEIGE}" stroke-width="3.5"/>
    <path d="M16 16 L48 15 Q50 15 50 17 L50 38 Q50 40 48 40 L17 41 Q15 41 15 39 L15 17 Q15 16 16 16 Z" fill="{SCREEN}" stroke-width="3"/>
    <ellipse cx="25" cy="26" rx="5.5" ry="7" fill="{WHITE}" stroke-width="2"/>
    <ellipse cx="39" cy="25" rx="6" ry="7.5" fill="{WHITE}" stroke-width="2"/>
    <circle cx="27" cy="28" r="3" fill="{INK}" stroke="none"/>
    <circle cx="41" cy="27" r="3.2" fill="{INK}" stroke="none"/>
    <path d="M24 34 Q32 38 41 33" fill="none" stroke="{WHITE}" stroke-width="2.4"/>
    <circle cx="46" cy="45.5" r="2" fill="{RED}" stroke-width="1.5"/>
  </g>
</svg>
""",
)
print("wrote logo.svg, logo-wordmark.svg, social-preview.svg, favicon.svg")
