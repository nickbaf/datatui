# datatui brand

Meet the datatui mascot: a chunky 90s CRT monitor with a face on its screen,
white cartoon gloves and red high-tops, squinting at log lines through a
magnifying glass, with a glowing histogram along the bottom of the screen.
Style is Saturday-morning cartoon: thick ink outlines, flat colors with a hard
cel-shade, a jagged halftone starburst, and a white sticker rim so it reads on
both dark and light backgrounds.

| File | Use |
| --- | --- |
| `logo.svg`, `logo-256.png`, `logo-512.png` | Mascot sticker on its own (transparent background) |
| `logo-wordmark.svg`, `wordmark-1200.png` | Mascot + bouncy "datatui" wordmark, for the README header |
| `social-preview.svg`, `social-preview.png` | 1280x640 GitHub social preview (Settings > Social preview) |
| `favicon.svg`, `favicon-64.png` | Simplified face for tiny sizes |
| `splash.txt` | Block-letter "datatui" and tagline for the terminal splash screen |

Palette: ink `#1a1024`, magenta `#ff3ea5`, yellow `#ffd23f`, teal `#19d3c5`,
purple `#7b3fe4`, lime `#a6e22e`, red `#ff4d4d`, CRT beige `#f4e6c4`.

The wordmark is Titan One (SIL Open Font License) and the tagline and labels are
Luckiest Guy (Apache License 2.0), both converted to outlines so they render the
same everywhere without the fonts installed.

Rebuild: `python3 src/compose.py TitanOne-Regular.ttf LuckiestGuy-Regular.ttf`
(needs `fonttools`) writes all four SVGs, `python3 src/splash.py > splash.txt`
writes the splash, and `./build.sh` (needs `rsvg-convert`) exports the PNGs.
