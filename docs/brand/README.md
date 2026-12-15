# The frostroot logo

A hexagon of ice with the root path, `/`, in it: frost, and the root
filesystem it freezes. Six sides are a snow crystal's; the slash is the one
character that names what frostroot builds.

Where the mark is used:

- The README shows the logo at its top, the dark one on a dark page.
- The native window draws the mark as its icon, in code, at the size the
  screen asks for (`iconPixels` in `internal/wingui/icon.go`):
  `frostroot.exe` carries no resources, so no file is loaded. Its three
  polygons and three colours are the SVG's, written out again there.
- `gui`'s pages serve a copy of `frostroot-mark.svg` as their icon
  (`internal/gui/pages/favicon.svg`).

A change to the mark is made in all three: the SVG here, the copy in the
pages and the numbers in `iconPixels`.

## Files

| File | What it is |
|---|---|
| `frostroot-mark.svg` | The mark alone, square, 64 by 64 units. For light and dark backgrounds. |
| `frostroot-logo.svg` | The mark and the wordmark side by side, for a light background. |
| `frostroot-logo-dark.svg` | The same, for a dark background: only the wordmark's colour differs. |
| `frostroot-mark-16.png` … `-256.png` | The mark at 16, 24, 32, 48, 64, 128 and 256 pixels, on a transparent background. |

The SVGs are written by hand and are the source. The wordmark is drawn as
strokes, not set in a font, so it looks the same on a machine with any
fonts. The PNGs are the mark's polygons drawn with Pillow at 1024 pixels and
scaled down with its Lanczos filter; make them again after any change to
the mark.

## Colours

| Colour | Hex | Where |
|---|---|---|
| Rim | `#3E8AC4` | The hexagon's edge. |
| Ice | `#BFE6FA` | The hexagon inside its rim. |
| Deep blue | `#1B4F8F` | The slash; the wordmark on a light background. |
| Frost white | `#E6F4FC` | The wordmark on a dark background. |

The mark keeps its colours on every background. Ice alone was too pale to
see on a white title bar at 16 pixels, so the hexagon has a rim of a darker
blue, 3.5 units of the mark's 64 wide (the inner hexagon is the outer one
scaled about the centre to 20.75 units from it at the sides). Don't put the
mark on a background close to Rim or Ice.

## Clear space and minimum size

- Keep a quarter of the mark's height clear on every side, of the mark and
  of the logo: 16 units of the mark's 64.
- The mark is not shown smaller than 16 pixels. Use the PNG of the exact
  size where there is one, rather than scaling another.
- The logo is not shown lower than 20 pixels; below that, use the mark
  alone.
- Don't stretch, rotate or recolour either, redraw the wordmark in a font,
  or change the distance between the mark and the wordmark.
