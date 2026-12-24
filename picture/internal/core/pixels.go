package core

import (
	"image"
	"image/draw"
)

// ToRGBA returns img as an *image.RGBA whose bounds start at the origin,
// converting it when it is another kind of image.
func ToRGBA(img image.Image) *image.RGBA {
	b := img.Bounds()
	if rgba, ok := img.(*image.RGBA); ok && b.Min == (image.Point{}) {
		return rgba
	}
	rgba := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(rgba, rgba.Rect, img, b.Min, draw.Src)
	return rgba
}

// Shrink returns src scaled to w x h by averaging the area each output
// pixel covers, which is exact for premultiplied pixels. It returns src
// when the size is already w x h.
func Shrink(src *image.RGBA, w, h int) *image.RGBA {
	if src.Rect.Dx() == w && src.Rect.Dy() == h {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	ShrinkInto(dst, src)
	return dst
}

// ShrinkInto scales src to the size of dst, whose bounds start at the
// origin, as Shrink does; it copies src when the sizes match.
func ShrinkInto(dst, src *image.RGBA) {
	sw, sh := src.Rect.Dx(), src.Rect.Dy()
	if sw == 0 || sh == 0 {
		return
	}
	ShrinkBytesInto(dst, src.Pix[src.PixOffset(src.Rect.Min.X, src.Rect.Min.Y):], sw, sh, src.Stride)
}

// ShrinkBytesInto scales sw x sh premultiplied RGBA pixels stored in pix
// with row stride into dst, whose bounds start at the origin, averaging the
// area each output pixel covers; it copies rows when the sizes match.
func ShrinkBytesInto(dst *image.RGBA, pix []byte, sw, sh, stride int) {
	w, h := dst.Rect.Dx(), dst.Rect.Dy()
	if sw == w && sh == h {
		for y := range h {
			copy(dst.Pix[y*dst.Stride:y*dst.Stride+4*w], pix[y*stride:y*stride+4*w])
		}
		return
	}
	// Measured in units of 1/w of a source column (1/h of a row), an
	// output column spans sw units and overlaps each source column by a
	// whole number of them, so the weights of one output pixel are
	// integers that sum to sw*sh.
	type tap struct{ x, weight int }
	cols := make([][]tap, w)
	for x := range w {
		lo, hi := x*sw, (x+1)*sw
		for i := lo / w; i*w < hi; i++ {
			cols[x] = append(cols[x], tap{i, min(hi, (i+1)*w) - max(lo, i*w)})
		}
	}
	sum := make([]uint64, 4*w)
	total := uint64(sw) * uint64(sh)
	for y := range h {
		clear(sum)
		lo, hi := y*sh, (y+1)*sh
		for j := lo / h; j*h < hi; j++ {
			wy := uint64(min(hi, (j+1)*h) - max(lo, j*h))
			row := pix[j*stride : j*stride+4*sw]
			for x, taps := range cols {
				s := sum[4*x : 4*x+4 : 4*x+4]
				for _, t := range taps {
					wt := wy * uint64(t.weight)
					p := row[4*t.x : 4*t.x+4 : 4*t.x+4]
					s[0] += uint64(p[0]) * wt
					s[1] += uint64(p[1]) * wt
					s[2] += uint64(p[2]) * wt
					s[3] += uint64(p[3]) * wt
				}
			}
		}
		out := dst.Pix[y*dst.Stride : y*dst.Stride+4*w]
		for i, v := range sum {
			out[i] = uint8((v + total/2) / total)
		}
	}
}

// Orient returns src turned upright for the EXIF orientation o (1 to 8;
// anything else leaves src as it is).
func Orient(src *image.RGBA, o int) *image.RGBA {
	if o < 2 || o > 8 {
		return src
	}
	sw, sh := src.Rect.Dx(), src.Rect.Dy()
	dw, dh := sw, sh
	if o >= 5 {
		dw, dh = sh, sw
	}
	// at maps an output pixel to the stored pixel shown there.
	var at func(x, y int) (int, int)
	switch o {
	case 2: // mirrored left to right
		at = func(x, y int) (int, int) { return sw - 1 - x, y }
	case 3: // turned half way
		at = func(x, y int) (int, int) { return sw - 1 - x, sh - 1 - y }
	case 4: // mirrored top to bottom
		at = func(x, y int) (int, int) { return x, sh - 1 - y }
	case 5: // stored rows are the columns, left to right
		at = func(x, y int) (int, int) { return y, x }
	case 6: // stored rows are the columns, right to left
		at = func(x, y int) (int, int) { return y, sh - 1 - x }
	case 7: // stored rows are the columns from the right, bottom to top
		at = func(x, y int) (int, int) { return sw - 1 - y, sh - 1 - x }
	case 8: // stored rows are the columns, bottom to top
		at = func(x, y int) (int, int) { return sw - 1 - y, x }
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := range dh {
		row := dst.Pix[y*dst.Stride:]
		for x := range dw {
			sx, sy := at(x, y)
			copy(row[4*x:4*x+4], src.Pix[src.PixOffset(src.Rect.Min.X+sx, src.Rect.Min.Y+sy):])
		}
	}
	return dst
}

// Premultiply multiplies the colour of straight-alpha RGBA (or BGRA)
// pixels by their alpha in place, rounding as image/color does.
func Premultiply(pix []byte) {
	for i := 0; i+3 < len(pix); i += 4 {
		a := uint32(pix[i+3])
		if a == 0xff {
			continue
		}
		pix[i] = uint8((uint32(pix[i])*a + 127) / 255)
		pix[i+1] = uint8((uint32(pix[i+1])*a + 127) / 255)
		pix[i+2] = uint8((uint32(pix[i+2])*a + 127) / 255)
	}
}

// Unpremultiplied returns img's pixels with straight alpha in rows of
// exactly 4*width bytes.
func Unpremultiplied(img *image.RGBA) []byte {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	out := make([]byte, 4*w*h)
	for y := range h {
		src := img.Pix[img.PixOffset(img.Rect.Min.X, img.Rect.Min.Y+y):][:4*w]
		dst := out[4*w*y : 4*w*(y+1)]
		for i := 0; i < len(src); i += 4 {
			a := uint32(src[i+3])
			switch a {
			case 0xff:
				copy(dst[i:i+4], src[i:i+4])
			case 0:
			default:
				dst[i] = uint8(min(255, (uint32(src[i])*255+a/2)/a))
				dst[i+1] = uint8(min(255, (uint32(src[i+1])*255+a/2)/a))
				dst[i+2] = uint8(min(255, (uint32(src[i+2])*255+a/2)/a))
				dst[i+3] = uint8(a)
			}
		}
	}
	return out
}

// Packed returns img's pixels in rows of exactly 4*width bytes, sharing
// them when img has no padding.
func Packed(img *image.RGBA) []byte {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	if img.Stride == 4*w && img.Rect.Min == (image.Point{}) {
		return img.Pix[:4*w*h]
	}
	out := make([]byte, 4*w*h)
	for y := range h {
		copy(out[4*w*y:4*w*(y+1)], img.Pix[img.PixOffset(img.Rect.Min.X, img.Rect.Min.Y+y):])
	}
	return out
}
