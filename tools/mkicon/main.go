// mkicon draws the APK Runner icon (blue tile, yellow play mark) to ui/icon.png.
package main

import (
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
)

func main() {
	const n = 256
	img := image.NewRGBA(image.Rect(0, 0, n, n))
	top := [3]float64{0x2B, 0x6B, 0xFF}
	bot := [3]float64{0x0E, 0x2E, 0x9E}
	yel := [3]float64{0xFF, 0xC8, 0x2E}
	r := 56.0
	inRound := func(x, y float64) float64 { // coverage of rounded square, 4x4 supersampled by caller
		cx, cy := math.Max(r, math.Min(n-r, x)), math.Max(r, math.Min(n-r, y))
		if math.Hypot(x-cx, y-cy) <= r {
			return 1
		}
		return 0
	}
	// play triangle with rounded feel: points
	ax, ay := 98.0, 70.0
	bx, by := 98.0, 186.0
	cx, cy := 196.0, 128.0
	sign := func(px, py, x1, y1, x2, y2 float64) float64 { return (px-x2)*(y1-y2) - (x1-x2)*(py-y2) }
	inTri := func(x, y float64) bool {
		d1, d2, d3 := sign(x, y, ax, ay, bx, by), sign(x, y, bx, by, cx, cy), sign(x, y, cx, cy, ax, ay)
		neg := d1 < 0 || d2 < 0 || d3 < 0
		pos := d1 > 0 || d2 > 0 || d3 > 0
		return !(neg && pos)
	}
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			var cov, tri float64
			for sy := 0; sy < 4; sy++ {
				for sx := 0; sx < 4; sx++ {
					fx, fy := float64(x)+(float64(sx)+0.5)/4, float64(y)+(float64(sy)+0.5)/4
					c := inRound(fx, fy)
					cov += c
					if c > 0 && inTri(fx, fy) {
						tri++
					}
				}
			}
			cov /= 16
			tri /= 16
			if cov == 0 {
				continue
			}
			t := float64(y) / n
			var col [3]float64
			for i := range col {
				bg := top[i]*(1-t) + bot[i]*t
				col[i] = bg*(1-tri/math.Max(cov, 1e-9)) + yel[i]*(tri/math.Max(cov, 1e-9))
			}
			img.Set(x, y, color.NRGBA{uint8(col[0]), uint8(col[1]), uint8(col[2]), uint8(cov * 255)})
		}
	}
	f, _ := os.Create(os.Args[1])
	png.Encode(f, img)
	f.Close()
}
