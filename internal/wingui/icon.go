package wingui

import "math"

// iconPixels draws the window's icon at size pixels square: a white
// snowflake of three strokes on a blue disc. The pixels are the 32-bit
// rows Windows takes for an icon's color bitmap, top row first, each blue,
// green, red and alpha, with the color multiplied by the alpha.
func iconPixels(size int) []byte {
	const samples = 4 // per pixel and axis, for smooth edges
	pixels := make([]byte, size*size*4)
	center := float64(size) / 2
	radius := center - 0.5
	stroke := math.Max(1, float64(size)/11)
	arm := radius * 0.68
	for y := range size {
		for x := range size {
			var disc, flake int
			for subY := range samples {
				for subX := range samples {
					dx := float64(x) + (float64(subX)+0.5)/samples - center
					dy := float64(y) + (float64(subY)+0.5)/samples - center
					if math.Hypot(dx, dy) > radius {
						continue
					}
					disc++
					if onSnowflake(dx, dy, arm, stroke) {
						flake++
					}
				}
			}
			const total = samples * samples
			// Blue 0x1F6FEB under white, by how much of the pixel each covers.
			blue := (0xEB*(disc-flake) + 0xFF*flake) / total
			green := (0x6F*(disc-flake) + 0xFF*flake) / total
			red := (0x1F*(disc-flake) + 0xFF*flake) / total
			at := (y*size + x) * 4
			pixels[at], pixels[at+1], pixels[at+2], pixels[at+3] = byte(blue), byte(green), byte(red), byte(0xFF*disc/total)
		}
	}
	return pixels
}

// onSnowflake reports whether the point is on one of the three strokes
// through the center, each arm long from it and stroke wide.
func onSnowflake(dx, dy, arm, stroke float64) bool {
	for _, degrees := range []float64{90, 30, 150} {
		angle := degrees * math.Pi / 180
		along := dx*math.Cos(angle) + dy*math.Sin(angle)
		across := -dx*math.Sin(angle) + dy*math.Cos(angle)
		if math.Abs(along) <= arm && math.Abs(across) <= stroke/2 {
			return true
		}
	}
	return false
}
