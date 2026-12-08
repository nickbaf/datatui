#!/usr/bin/env sh
# Export PNGs from the SVG sources. Needs rsvg-convert (brew install librsvg).
# To regenerate the wordmark/social SVGs from logo.svg first: python3 src/compose.py
set -eu
cd "$(dirname "$0")"
rsvg-convert -w 256  logo.svg           -o logo-256.png
rsvg-convert -w 512  logo.svg           -o logo-512.png
rsvg-convert -w 1200 logo-wordmark.svg  -o wordmark-1200.png
rsvg-convert -w 1280 -h 640 social-preview.svg -o social-preview.png
rsvg-convert -w 64   favicon.svg        -o favicon-64.png
echo "exported PNGs"
