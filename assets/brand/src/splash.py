#!/usr/bin/env python3
"""Print the terminal splash: chunky bubbly "datatui" block letters with a
shaded drop shadow, matching the wordmark, plus the tagline.

Letters are drawn on a pixel grid at twice the vertical resolution and packed
into half blocks, so the bowls get rounded corners.

usage: python3 splash.py > ../splash.txt
"""
import sys

BOWL = ["..######", ".#######", "###..###", "###..###", "###..###", "###..###", ".#######", "..######"]
L = {
    "d": [".....###", ".....###"] + BOWL,
    "a": ["........", "........"] + BOWL,
    "u": ["........", "........", "###..###", "###..###", "###..###", "###..###", "###..###", "###..###", ".#######", "..######"],
    "t": [".###..", ".###..", "######", "######", ".###..", ".###..", ".###..", ".###..", ".#####", "..####"],
    "i": ["###", "###", "...", "###", "###", "###", "###", "###", "###", "###"],
}
word = "datatui"
H = 10
rows = [""] * H
for n, ch in enumerate(word):
    for y in range(H):
        rows[y] += L[ch][y] + ("." if n < len(word) - 1 else "")
W = len(rows[0])
CH = H // 2
chars = [[" "] * (W + 1) for _ in range(CH + 1)]
occ = [[False] * (W + 1) for _ in range(CH + 1)]
for r in range(CH):
    for x in range(W):
        t, b = rows[2 * r][x] == "#", rows[2 * r + 1][x] == "#"
        if t or b:
            chars[r][x] = "█" if t and b else ("▀" if t else "▄")
            occ[r][x] = True
# drop shadow one cell down-right, in light shade
for r in range(CH):
    for x in range(W):
        if occ[r][x] and chars[r + 1][x + 1] == " ":
            chars[r + 1][x + 1] = "░"
lines = ["".join(c).rstrip() for c in chars]
width = max(len(l) for l in lines)
tag = "~ logs you can actually explore! ~"
lines.append(tag.center(width).rstrip())
print("\n".join(lines))
print("width", width, "rows", len(lines), file=sys.stderr)
