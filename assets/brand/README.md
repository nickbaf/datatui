# datatui brand

Meet the datatui mascot: a little terminal-window critter with a magnifying glass
that zooms in on log lines, and a live histogram on its screen.

| File | Use |
| --- | --- |
| `logo.svg`, `logo-256.png`, `logo-512.png` | Mascot on its own (transparent background, works on light and dark) |
| `logo-wordmark.svg`, `wordmark-1200.png` | Mascot + "datatui" wordmark, for the README header |
| `social-preview.svg`, `social-preview.png` | 1280x640 GitHub social preview (Settings > Social preview) |
| `favicon.svg`, `favicon-64.png` | Simplified face for tiny sizes |

Palette: ink `#16181d`, blue `#7aa2f7`, purple `#bb9af7`, green `#9ece6a`,
amber `#e0af68`, pink-red `#f7768e`.

The wordmark and tagline are Quicksand Bold (SIL Open Font License) converted to
outlines, so they render the same everywhere without the font installed.

Rebuild: edit `logo.svg`, then `python3 src/compose.py` (needs `fonttools` and
Quicksand Bold) to regenerate the wordmark and social preview, and `./build.sh`
(needs `rsvg-convert`) to export the PNGs.
