package wingui

// iconPixels draws the window's icon at size pixels square: frostroot's
// mark, a hexagon of ice in a darker rim with the root path's slash in it,
// the three shapes of docs/brand/frostroot-mark.svg. The pixels are the 32-bit rows Windows
// takes for an icon's color bitmap, top row first, each blue, green, red
// and alpha, with the color multiplied by the alpha.
func iconPixels(size int) []byte {
	const samples = 4 // per pixel and axis, for smooth edges
	// The mark is drawn on 64 units with its center at 32, 32. The hexagon
	// is 56 of them high, and is one pixel lower than the icon.
	hexagon := []markPoint{{32, 4}, {56.25, 18}, {56.25, 46}, {32, 60}, {7.75, 46}, {7.75, 18}}
	inner := []markPoint{{32, 8}, {52.75, 20}, {52.75, 44}, {32, 56}, {11.25, 44}, {11.25, 20}}
	slash := []markPoint{{36, 16}, {45, 16}, {28, 48}, {19, 48}}
	unitsPerPixel := 56 / float64(max(size-1, 1))
	center := float64(size) / 2
	pixels := make([]byte, size*size*4)
	for y := range size {
		for x := range size {
			var rim, ice, root int
			for subY := range samples {
				for subX := range samples {
					dx := float64(x) + (float64(subX)+0.5)/samples - center
					dy := float64(y) + (float64(subY)+0.5)/samples - center
					sample := markPoint{32 + dx*unitsPerPixel, 32 + dy*unitsPerPixel}
					if !insideConvex(hexagon, sample) {
						continue
					}
					switch {
					case !insideConvex(inner, sample):
						rim++
					case insideConvex(slash, sample):
						root++
					default:
						ice++
					}
				}
			}
			const total = samples * samples
			// Rim 0x3E8AC4, ice 0xBFE6FA and deep blue 0x1B4F8F, by how
			// much of the pixel each covers.
			blue := (0xC4*rim + 0xFA*ice + 0x8F*root) / total
			green := (0x8A*rim + 0xE6*ice + 0x4F*root) / total
			red := (0x3E*rim + 0xBF*ice + 0x1B*root) / total
			at := (y*size + x) * 4
			pixels[at], pixels[at+1], pixels[at+2], pixels[at+3] = byte(blue), byte(green), byte(red), byte(0xFF*(rim+ice+root)/total)
		}
	}
	return pixels
}

// markPoint is a point of the mark, in its 64 units, y downward.
type markPoint struct{ x, y float64 }

// insideConvex reports whether at is inside the convex polygon, whose
// corners are listed clockwise as the screen shows them.
func insideConvex(polygon []markPoint, at markPoint) bool {
	for i, from := range polygon {
		to := polygon[(i+1)%len(polygon)]
		cross := (to.x-from.x)*(at.y-from.y) - (to.y-from.y)*(at.x-from.x)
		if cross < 0 {
			return false
		}
	}
	return true
}
