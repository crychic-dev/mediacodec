package videoframe

import (
	"image"
	"math"
)

// orient returns src mirrored left to right when mirror is set and then
// turned clockwise by rotation degrees (a multiple of 90), src itself when
// there is nothing to do.
func orient(src *image.RGBA, rotation int, mirror bool) *image.RGBA {
	turns := (rotation/90%4 + 4) % 4
	if turns == 0 && !mirror {
		return src
	}
	w, h := src.Rect.Dx(), src.Rect.Dy()
	dw, dh := w, h
	if turns%2 == 1 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := range h {
		row := src.Pix[src.PixOffset(src.Rect.Min.X, src.Rect.Min.Y+y):]
		for sx := range w {
			x := sx
			if mirror {
				x = w - 1 - sx
			}
			var dx, dy int
			switch turns {
			case 0:
				dx, dy = x, y
			case 1:
				dx, dy = h-1-y, x
			case 2:
				dx, dy = w-1-x, h-1-y
			case 3:
				dx, dy = y, w-1-x
			}
			o := dy*dst.Stride + dx*4
			copy(dst.Pix[o:o+4], row[sx*4:sx*4+4])
		}
	}
	return dst
}

// fit returns src averaged down so that its longer side is at most
// maxEdge pixels, src itself when it fits or maxEdge is 0. Every output
// pixel is the mean of the source pixels its area covers.
func fit(src *image.RGBA, maxEdge int) *image.RGBA {
	sw, sh := src.Rect.Dx(), src.Rect.Dy()
	if maxEdge <= 0 || max(sw, sh) <= maxEdge {
		return src
	}
	scale := float64(maxEdge) / float64(max(sw, sh))
	dw := max(int(math.Round(float64(sw)*scale)), 1)
	dh := max(int(math.Round(float64(sh)*scale)), 1)
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for dy := range dh {
		y0, y1 := dy*sh/dh, max((dy+1)*sh/dh, dy*sh/dh+1)
		for dx := range dw {
			x0, x1 := dx*sw/dw, max((dx+1)*sw/dw, dx*sw/dw+1)
			var sum [4]int64
			for y := y0; y < y1; y++ {
				row := src.Pix[src.PixOffset(src.Rect.Min.X+x0, src.Rect.Min.Y+y):]
				for i := 0; i < (x1-x0)*4; i += 4 {
					sum[0] += int64(row[i])
					sum[1] += int64(row[i+1])
					sum[2] += int64(row[i+2])
					sum[3] += int64(row[i+3])
				}
			}
			n := int64(y1-y0) * int64(x1-x0)
			o := dy*dst.Stride + dx*4
			for c := range 4 {
				dst.Pix[o+c] = uint8((sum[c] + n/2) / n)
			}
		}
	}
	return dst
}
